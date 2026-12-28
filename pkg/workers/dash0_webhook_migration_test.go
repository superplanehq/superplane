package workers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/dash0"
	"github.com/superplanehq/superplane/pkg/models"
	workercontexts "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/encryption"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type mockedDash0Sync struct {
	core.Integration
	http core.HTTPContext
}

func (d mockedDash0Sync) Sync(ctx core.SyncContext) error {
	ctx.HTTP = d.http
	return d.Integration.Sync(ctx)
}

func TestDash0MigrationProvisionsAuthenticationAndRecovers(t *testing.T) {
	r := support.Setup(t)
	r.Encryptor = encryption.NewEncryptor()
	create := func(app string) *models.Integration {
		integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, app, support.RandomName(app), map[string]any{})
		require.NoError(t, err)
		return integration
	}
	legacy, pending, recoverable := create("dash0"), create("dash0"), create("dash0")
	deleted, unrelated, migrated := create("dash0"), create("dummy"), create("dash0")
	now := time.Now()
	for _, installation := range []*models.Integration{legacy, pending, recoverable, deleted, unrelated} {
		installation.Metadata = datatypes.NewJSONType(map[string]any{"notificationChannelId": "existing-channel"})
		require.NoError(t, database.Conn().Save(installation).Error)
	}
	require.NoError(t, pending.CreateSyncRequest(database.Conn(), &now))
	require.NoError(t, recoverable.CreateSyncRequest(database.Conn(), &now))
	require.NoError(t, database.Conn().Delete(deleted).Error)
	migrated.Metadata = datatypes.NewJSONType(map[string]any{"notificationChannelId": "existing-channel", "authenticatedWebhook": true})
	require.NoError(t, database.Conn().Save(migrated).Error)
	migration, err := os.ReadFile("../../db/migrations/20261228173933_authenticate-dash0-webhooks.up.sql")
	require.NoError(t, err)
	require.NoError(t, database.Conn().Exec(string(migration)).Error)
	require.NoError(t, database.Conn().Exec(string(migration)).Error)
	for _, test := range []struct {
		integration *models.Integration
		count       int64
	}{{legacy, 1}, {pending, 1}, {recoverable, 1}, {deleted, 0}, {unrelated, 0}, {migrated, 0}} {
		var count int64
		require.NoError(t, database.Conn().Model(&models.IntegrationRequest{}).Where("app_installation_id = ?", test.integration.ID).Count(&count).Error)
		require.Equal(t, test.count, count)
	}
	// Pre-upgrade workers only lease rows in the generic pending state.
	_, err = models.FindPendingRequestForIntegration(database.Conn(), legacy.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	ciphertext, err := r.Encryptor.Encrypt(context.Background(), []byte("dummy-provider-token"), []byte(legacy.ID.String()))
	require.NoError(t, err)
	legacy.Configuration = datatypes.NewJSONType(map[string]any{"apiToken": base64.StdEncoding.EncodeToString(ciphertext), "baseURL": "https://dash0.invalid"})
	require.NoError(t, database.Conn().Save(legacy).Error)
	worker := NewIntegrationRequestWorker(r.Encryptor, r.Registry, nil, "https://superplane.invalid", "https://superplane.invalid")
	oldRequest, err := models.FindPendingRequestForIntegration(database.Conn(), recoverable.ID)
	require.NoError(t, err)
	require.NoError(t, oldRequest.Complete(database.Conn()))

	require.NoError(t, models.EnqueueDash0WebhookBackfill(database.Conn()))
	require.NoError(t, models.EnqueueDash0WebhookBackfill(database.Conn()))
	for _, id := range []uuid.UUID{pending.ID, deleted.ID, unrelated.ID, migrated.ID} {
		var count int64
		require.NoError(t, database.Conn().Model(&models.IntegrationRequest{}).
			Where("app_installation_id = ? AND type = ?", id, models.IntegrationRequestTypeDash0WebhookBackfill).Count(&count).Error)
		require.Zero(t, count)
	}
	due, err := models.ListIntegrationRequests(database.Conn(), []string{"dash0"})
	require.NoError(t, err)
	var eligible []models.IntegrationRequest
	recoveryCount := 0
	for _, candidate := range due {
		if candidate.AppInstallationID == legacy.ID {
			eligible = append(eligible, candidate)
		}
		if candidate.AppInstallationID == recoverable.ID && candidate.Type == models.IntegrationRequestTypeDash0WebhookBackfill {
			recoveryCount++
		}
	}
	require.Equal(t, 1, recoveryCount)
	require.Len(t, eligible, 1)
	request := eligible[0]
	require.Equal(t, models.IntegrationRequestTypeDash0WebhookBackfill, request.Type)
	var persistedSecret string
	const providerErrorBody = `{"message":"synthetic provider error body"}`
	for attempt, status := range []int{http.StatusServiceUnavailable, http.StatusOK} {
		httpCtx := &testcontexts.HTTPContext{Responses: []*http.Response{
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":{"result":[]}}`))},
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"spec":{"type":"webhook","config":{}}}`))},
			{StatusCode: status, Body: io.NopCloser(strings.NewReader(providerErrorBody))},
		}}
		r.Registry.Integrations["dash0"] = mockedDash0Sync{Integration: &dash0.Dash0{}, http: httpCtx}
		startedAt := time.Now()
		require.NoError(t, worker.LockAndProcessRequest(request))
		var latest models.Integration
		require.NoError(t, database.Conn().First(&latest, legacy.ID).Error)
		ctx := workercontexts.NewIntegrationContext(database.Conn(), nil, &latest, r.Encryptor, r.Registry, nil)
		secret, err := ctx.Secrets().Get("webhookSecret")
		require.NoError(t, err)
		if attempt == 0 {
			persistedSecret = secret
		} else {
			require.Equal(t, persistedSecret, secret)
		}
		require.Len(t, secret, 43)
		metadata, err := json.Marshal(latest.Metadata.Data())
		require.NoError(t, err)
		require.NotContains(t, string(metadata), secret)
		require.Equal(t, attempt > 0, latest.Metadata.Data()["authenticatedWebhook"] == true)
		if attempt == 0 {
			require.Equal(t, models.IntegrationStateError, latest.State)
		}
		require.Len(t, httpCtx.Requests, 3)
		require.Equal(t, http.MethodPut, httpCtx.Requests[2].Method)
		require.Equal(t, "/api/notification-channels/existing-channel", httpCtx.Requests[2].URL.Path)
		var sent map[string]any
		require.NoError(t, json.NewDecoder(httpCtx.Requests[2].Body).Decode(&sent))
		spec := sent["spec"].(map[string]any)
		config := spec["config"].(map[string]any)
		require.Equal(t, secret, config["headers"].(map[string]any)["X-SuperPlane-Webhook-Secret"])
		require.Equal(t, "https://superplane.invalid/api/v1/integrations/"+legacy.ID.String()+"/webhook", config["url"])
		var stored []models.IntegrationSecret
		require.NoError(t, database.Conn().Where("installation_id = ?", legacy.ID).Find(&stored).Error)
		require.Len(t, stored, 1)
		require.NotEqual(t, []byte(secret), stored[0].Value)

		var saved models.IntegrationRequest
		require.NoError(t, database.Conn().First(&saved, request.ID).Error)
		if attempt == 0 {
			require.Equal(t, request.State, saved.State)
			require.NotContains(t, saved.Spec.Data().LastError, "synthetic provider error body")
			require.NotContains(t, latest.StateDescription, "synthetic provider error body")
			require.True(t, saved.RunAt.After(startedAt))
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				due, err := models.ListIntegrationRequests(database.Conn(), []string{"dash0"})
				if assert.NoError(c, err) {
					assert.True(c, slices.ContainsFunc(due, func(candidate models.IntegrationRequest) bool {
						return candidate.ID == request.ID
					}))
				}
			}, 10*time.Second, 50*time.Millisecond)
		} else {
			require.Equal(t, models.IntegrationRequestStateCompleted, saved.State)
			require.Equal(t, models.IntegrationStateReady, latest.State)
		}
	}

	// A terminal error from an upgraded worker must not start another backfill.
	failed, err := models.FindPendingRequestForIntegration(database.Conn(), pending.ID)
	require.NoError(t, err)
	require.NoError(t, worker.LockAndProcessRequest(*failed)) // This installation has no API token.
	require.NoError(t, database.Conn().First(failed, failed.ID).Error)
	require.Equal(t, models.IntegrationRequestStateFailed, failed.State)
	require.NoError(t, models.EnqueueDash0WebhookBackfill(database.Conn()))
	var count int64
	require.NoError(t, database.Conn().Model(&models.IntegrationRequest{}).
		Where("app_installation_id = ? AND type = ?", pending.ID, models.IntegrationRequestTypeDash0WebhookBackfill).Count(&count).Error)
	require.Zero(t, count)
}

func TestDash0ConcurrentSecretCreationAndDecryptionFailure(t *testing.T) {
	r := support.Setup(t)
	r.Encryptor = encryption.NewEncryptor()
	integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "dash0", support.RandomName("dash0"), map[string]any{})
	require.NoError(t, err)
	values := make([]string, 8)
	errors := make([]error, len(values))
	var group sync.WaitGroup
	for i := range values {
		group.Add(1)
		go func() {
			defer group.Done()
			ctx := workercontexts.NewIntegrationContext(database.Conn(), nil, integration, r.Encryptor, r.Registry, nil)
			values[i], errors[i] = ctx.Secrets().GetOrCreate("webhookSecret", func() (string, error) { return uuid.NewString(), nil })
		}()
	}
	group.Wait()
	for i := range values {
		require.NoError(t, errors[i])
		require.Equal(t, values[0], values[i])
	}
	var stored []models.IntegrationSecret
	require.NoError(t, database.Conn().Where("installation_id = ?", integration.ID).Find(&stored).Error)
	require.Len(t, stored, 1)
	require.NoError(t, database.Conn().Model(&stored[0]).Update("value", []byte("corrupt-ciphertext")).Error)
	ctx := workercontexts.NewIntegrationContext(database.Conn(), nil, integration, r.Encryptor, r.Registry, nil)
	_, err = ctx.Secrets().GetOrCreate("webhookSecret", func() (string, error) { t.Fatal("must not replace an unreadable secret"); return "", nil })
	require.Error(t, err)
}

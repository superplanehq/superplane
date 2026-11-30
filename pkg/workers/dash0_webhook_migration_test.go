package workers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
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
	legacy, pending, deleted, unrelated, migrated := create("dash0"), create("dash0"), create("dash0"), create("dummy"), create("dash0")
	now := time.Now()
	require.NoError(t, pending.CreateSyncRequest(database.Conn(), &now))
	require.NoError(t, database.Conn().Delete(deleted).Error)
	migrated.Metadata = datatypes.NewJSONType(map[string]any{"authenticatedWebhook": true})
	require.NoError(t, database.Conn().Save(migrated).Error)
	migration, err := os.ReadFile("../../db/migrations/20261130083245_authenticate-dash0-webhooks.up.sql")
	require.NoError(t, err)
	require.NoError(t, database.Conn().Exec(string(migration)).Error)
	require.NoError(t, database.Conn().Exec(string(migration)).Error)
	for _, test := range []struct {
		integration *models.Integration
		count       int64
	}{{legacy, 1}, {pending, 1}, {deleted, 0}, {unrelated, 0}, {migrated, 0}} {
		var count int64
		require.NoError(t, database.Conn().Model(&models.IntegrationRequest{}).Where("app_installation_id = ?", test.integration.ID).Count(&count).Error)
		require.Equal(t, test.count, count)
	}
	ciphertext, err := r.Encryptor.Encrypt(context.Background(), []byte("dummy-provider-token"), []byte(legacy.ID.String()))
	require.NoError(t, err)
	legacy.Configuration = datatypes.NewJSONType(map[string]any{"apiToken": base64.StdEncoding.EncodeToString(ciphertext), "baseURL": "https://dash0.invalid"})
	legacy.Metadata = datatypes.NewJSONType(map[string]any{"notificationChannelId": "existing-channel"})
	require.NoError(t, database.Conn().Save(legacy).Error)
	worker := NewIntegrationRequestWorker(r.Encryptor, r.Registry, nil, "https://superplane.invalid", "https://superplane.invalid")
	var persistedSecret string
	for attempt := 0; attempt < 3; attempt++ {
		status := http.StatusOK
		if attempt == 0 {
			status = http.StatusServiceUnavailable
		}
		httpCtx := &testcontexts.HTTPContext{Responses: []*http.Response{
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"status":"success","data":{"result":[]}}`))},
			{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{}`))},
		}}
		r.Registry.Integrations["dash0"] = mockedDash0Sync{Integration: &dash0.Dash0{}, http: httpCtx}
		if attempt > 0 {
			require.NoError(t, legacy.CreateSyncRequest(database.Conn(), &now))
		}
		request, err := models.FindPendingRequestForIntegration(database.Conn(), legacy.ID)
		require.NoError(t, err)
		require.NoError(t, worker.LockAndProcessRequest(*request))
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
		require.Len(t, httpCtx.Requests, 2)
		require.Equal(t, http.MethodPut, httpCtx.Requests[1].Method)
		require.Equal(t, "/api/notification-channels/existing-channel", httpCtx.Requests[1].URL.Path)
		var sent map[string]any
		require.NoError(t, json.NewDecoder(httpCtx.Requests[1].Body).Decode(&sent))
		spec := sent["spec"].(map[string]any)
		config := spec["config"].(map[string]any)
		require.Equal(t, secret, config["headers"].(map[string]any)["X-SuperPlane-Webhook-Secret"])
		require.Equal(t, "https://superplane.invalid/api/v1/integrations/"+legacy.ID.String()+"/webhook", config["url"])
		var stored []models.IntegrationSecret
		require.NoError(t, database.Conn().Where("installation_id = ?", legacy.ID).Find(&stored).Error)
		require.Len(t, stored, 1)
		require.NotEqual(t, []byte(secret), stored[0].Value)
	}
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

package public

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/proto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestGitHubPushQueuesMatchingWorkspacesBeforeAcknowledgement(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "github", "sync", map[string]any{})
	require.NoError(t, err)
	hookID := uuid.New()
	secret := []byte("repository-sync-secret")
	encrypted, err := r.Encryptor.Encrypt(t.Context(), secret, []byte(hookID.String()))
	require.NoError(t, err)
	hook := &models.Webhook{ID: hookID, State: models.WebhookStateReady, Secret: encrypted, OrganizationID: &r.Organization.ID, AppInstallationID: &integration.ID, Configuration: datatypes.NewJSONType[any](map[string]any{"type": "factory_configuration_sync", "installationID": 101, "repositoryID": 201, "repository": "acme/config"})}
	require.NoError(t, db.Create(hook).Error)
	var sources []*models.FactoryConfigurationSource
	for _, name := range []string{"First workspace", "Second workspace"} {
		factory, err := models.CreateFactory(db, r.Organization.ID, name, "", "")
		require.NoError(t, err)
		line, err := factory.CreateLine(db, "Delivery", nil)
		require.NoError(t, err)
		source := &models.FactoryConfigurationSource{OrganizationID: r.Organization.ID, FactoryID: factory.ID, LineID: line.ID, IntegrationID: integration.ID, InstallationID: 101, RepositoryID: 201, Repository: "acme/config", Branch: "main", ManifestPath: ".superplane/main.yml"}
		require.NoError(t, source.SaveConfiguration(db, time.Now()))
		require.NoError(t, db.Model(source).Updates(map[string]any{"run_at": nil, "status": models.FactoryConfigurationSyncStatusFailed}).Error)
		sources = append(sources, source)
	}
	var unrelated []*models.FactoryConfigurationSource
	for _, otherOrganization := range []bool{false, true} {
		organizationID := r.Organization.ID
		integrationID := uuid.New()
		if otherOrganization {
			organization, err := models.CreateOrganizationInTransaction(db, "Other organization", "")
			require.NoError(t, err)
			organizationID = organization.ID
			integrationID = integration.ID
		}
		factory, err := models.CreateFactory(db, organizationID, "Unrelated workspace", "", "")
		require.NoError(t, err)
		line, err := factory.CreateLine(db, "Delivery", nil)
		require.NoError(t, err)
		source := &models.FactoryConfigurationSource{OrganizationID: organizationID, FactoryID: factory.ID, LineID: line.ID, IntegrationID: integrationID, InstallationID: 101, RepositoryID: 201, Repository: "acme/config", Branch: "main", ManifestPath: ".superplane/main.yml"}
		require.NoError(t, source.SaveConfiguration(db, time.Now()))
		require.NoError(t, db.Model(source).Updates(map[string]any{"run_at": nil, "status": "successful"}).Error)
		unrelated = append(unrelated, source)
	}

	channel, queue := taskOwnerUpdateQueue(t)
	requireNoUpdate := func() {
		t.Helper()
		_, ok, err := channel.Get(queue, true)
		require.NoError(t, err)
		require.False(t, ok, "no configuration update published")
	}
	deliver := func(payload, signature, deliveryID string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/"+hookID.String(), strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", "push")
		req.Header.Set("X-GitHub-Delivery", deliveryID)
		if signature == "valid" {
			mac := hmac.New(sha256.New, secret)
			_, _ = mac.Write([]byte(payload))
			signature = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		req.Header.Set("X-Hub-Signature-256", signature)
		response := httptest.NewRecorder()
		req = mux.SetURLVars(req, map[string]string{"webhookID": hookID.String()})
		(&Server{encryptor: r.Encryptor}).HandleWebhook(response, req)
		return response.Code
	}
	matching := `{"installation":{"id":101},"repository":{"id":201},"ref":"refs/heads/main","commits":[]}`
	for _, payload := range []string{
		strings.Replace(matching, "refs/heads/main", "refs/tags/main", 1),
		strings.Replace(matching, `"commits":[]`, `"commits":[],"deleted":true`, 1),
		strings.Replace(matching, "refs/heads/main", "refs/heads/other", 1),
		strings.Replace(matching, `"id":201`, `"id":202`, 1),
		strings.Replace(matching, `"id":101`, `"id":102`, 1),
	} {
		require.Equal(t, http.StatusOK, deliver(payload, "valid", uuid.NewString()))
	}
	require.Equal(t, http.StatusForbidden, deliver(matching, "sha256=invalid", ""))
	ping := httptest.NewRequest(http.MethodPost, "/webhooks/"+hookID.String(), strings.NewReader(`{}`))
	ping = mux.SetURLVars(ping, map[string]string{"webhookID": hookID.String()})
	ping.Header.Set("X-GitHub-Event", "ping")
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(`{}`))
	ping.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	pingResponse := httptest.NewRecorder()
	(&Server{encryptor: r.Encryptor}).HandleWebhook(pingResponse, ping)
	require.Equal(t, http.StatusOK, pingResponse.Code)
	for _, source := range sources {
		current, err := models.FindFactoryConfigurationSource(db, r.Organization.ID, source.FactoryID)
		require.NoError(t, err)
		require.Nil(t, current.RunAt)
	}

	// A database failure must produce a retryable HTTP failure, never an acknowledgement.
	require.NoError(t, db.Exec(`CREATE OR REPLACE FUNCTION reject_configuration_enqueue() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'enqueue failed'; END $$ LANGUAGE plpgsql`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_configuration_enqueue BEFORE UPDATE ON factory_configuration_sources FOR EACH ROW EXECUTE FUNCTION reject_configuration_enqueue()`).Error)
	t.Cleanup(func() {
		cleanup := db.WithContext(context.Background())
		require.NoError(t, cleanup.Exec(`DROP TRIGGER IF EXISTS reject_configuration_enqueue ON factory_configuration_sources`).Error)
		require.NoError(t, cleanup.Exec(`DROP FUNCTION IF EXISTS reject_configuration_enqueue()`).Error)
	})
	require.Equal(t, http.StatusInternalServerError, deliver(matching, "valid", "delivery-1"))
	requireNoUpdate()
	require.NoError(t, db.Exec(`DROP TRIGGER reject_configuration_enqueue ON factory_configuration_sources`).Error)
	require.Equal(t, http.StatusOK, deliver(strings.Replace(matching, `"installation":{"id":101},`, "", 1), "valid", "delivery-1"))
	var updated []string
	for range sources {
		delivery, ok, err := channel.Get(queue, true)
		require.NoError(t, err)
		require.True(t, ok, "enqueue publishes a configuration update before any worker claims the job")
		var update pb.FactoryWorkOrderUpdatedMessage
		require.NoError(t, proto.Unmarshal(delivery.Body, &update))
		require.Equal(t, messages.FactoryConfigurationSourceReason, update.Reason)
		require.Empty(t, update.OrderId)
		updated = append(updated, update.FactoryId)
	}
	require.ElementsMatch(t, []string{sources[0].FactoryID.String(), sources[1].FactoryID.String()}, updated)
	for _, source := range sources {
		current, err := models.FindFactoryConfigurationSource(db, r.Organization.ID, source.FactoryID)
		require.NoError(t, err)
		require.NotNil(t, current.RunAt, "a repository Push can omit installation data")
		require.Equal(t, models.FactoryConfigurationSyncStatusPending, current.Status)
	}
	require.Equal(t, http.StatusOK, deliver(matching, "valid", "delivery-1"))
	requireNoUpdate()
	for _, source := range sources {
		current, err := models.FindFactoryConfigurationSource(db, r.Organization.ID, source.FactoryID)
		require.NoError(t, err)
		require.NotNil(t, current.RunAt)
		require.Equal(t, models.FactoryConfigurationSyncTriggerPush, current.Trigger)
	}
	for _, source := range unrelated {
		current, err := models.FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
		require.NoError(t, err)
		require.Nil(t, current.RunAt, "a repository hook cannot enqueue another integration or organization")
	}
	// A fresh worker session sees one durable job per workspace after duplicate deliveries.
	workerDB := db.Session(&gorm.Session{NewDB: true})
	for range sources {
		claim, err := models.ClaimFactoryConfigurationSync(workerDB, time.Now(), time.Minute)
		require.NoError(t, err)
		require.NotNil(t, claim)
	}
	claim, err := models.ClaimFactoryConfigurationSync(workerDB, time.Now(), time.Minute)
	require.NoError(t, err)
	require.Nil(t, claim)
	// A signed app-level Push no longer queues configuration sync.
	setGitHubAppEnvironment(t)
	req := httptest.NewRequest(http.MethodPost, "/github/app/webhook", strings.NewReader(matching))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitHub-Event", "push")
	mac = hmac.New(sha256.New, []byte("test-webhook-secret"))
	_, _ = mac.Write([]byte(matching))
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	response := httptest.NewRecorder()
	(&Server{}).HandleGitHubAppWebhook(response, req)
	require.Equal(t, http.StatusOK, response.Code)
	for _, source := range sources {
		current, err := models.FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
		require.NoError(t, err)
		require.Nil(t, current.RunAt)
	}
	// A removed connection cannot receive work through a retained hook.
	require.NoError(t, db.Model(integration).Update("deleted_at", time.Now()).Error)
	require.Equal(t, http.StatusOK, deliver(matching, "valid", "delivery-2"))
	requireNoUpdate()
	for _, source := range sources {
		current, err := models.FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
		require.NoError(t, err)
		require.Nil(t, current.RunAt)
	}
}

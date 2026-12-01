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

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestGitHubPushQueuesMatchingWorkspacesBeforeAcknowledgement(t *testing.T) {
	r := support.Setup(t)
	setGitHubAppEnvironment(t)
	db := database.DB(t.Context())
	var sources []*models.FactoryConfigurationSource
	for _, name := range []string{"First workspace", "Second workspace"} {
		factory, err := models.CreateFactory(db, r.Organization.ID, name, "", "")
		require.NoError(t, err)
		line, err := factory.CreateLine(db, "Delivery", nil)
		require.NoError(t, err)
		source := &models.FactoryConfigurationSource{OrganizationID: r.Organization.ID, FactoryID: factory.ID, LineID: line.ID, InstallationID: 101, RepositoryID: 201, Repository: "acme/config", Branch: "main", ManifestPath: ".superplane/main.yml"}
		require.NoError(t, source.SaveConfiguration(db, time.Now()))
		require.NoError(t, db.Model(source).Updates(map[string]any{"queued": false, "status": "successful"}).Error)
		sources = append(sources, source)
	}

	deliver := func(payload, signature string) int {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/github/app/webhook", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", "push")
		if signature == "valid" {
			mac := hmac.New(sha256.New, []byte("test-webhook-secret"))
			_, _ = mac.Write([]byte(payload))
			signature = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		req.Header.Set("X-Hub-Signature-256", signature)
		response := httptest.NewRecorder()
		(&Server{}).HandleGitHubAppWebhook(response, req)
		return response.Code
	}
	matching := `{"installation":{"id":101},"repository":{"id":201},"ref":"refs/heads/main","commits":[]}`
	for _, payload := range []string{
		strings.Replace(matching, "refs/heads/main", "refs/tags/main", 1),
		strings.Replace(matching, "refs/heads/main", "refs/heads/other", 1),
		strings.Replace(matching, `"id":201`, `"id":202`, 1),
		strings.Replace(matching, `"id":101`, `"id":102`, 1),
	} {
		require.Equal(t, http.StatusOK, deliver(payload, "valid"))
	}
	require.Equal(t, http.StatusBadRequest, deliver(matching, "sha256=invalid"))
	for _, source := range sources {
		current, err := models.FindFactoryConfigurationSource(db, r.Organization.ID, source.FactoryID)
		require.NoError(t, err)
		require.False(t, current.Queued)
	}

	// A database failure must produce a retryable HTTP failure, never an acknowledgement.
	require.NoError(t, db.Exec(`CREATE OR REPLACE FUNCTION reject_configuration_enqueue() RETURNS trigger AS $$ BEGIN RAISE EXCEPTION 'enqueue failed'; END $$ LANGUAGE plpgsql`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_configuration_enqueue BEFORE UPDATE ON factory_configuration_sources FOR EACH ROW EXECUTE FUNCTION reject_configuration_enqueue()`).Error)
	t.Cleanup(func() {
		cleanup := db.WithContext(context.Background())
		require.NoError(t, cleanup.Exec(`DROP TRIGGER IF EXISTS reject_configuration_enqueue ON factory_configuration_sources`).Error)
		require.NoError(t, cleanup.Exec(`DROP FUNCTION IF EXISTS reject_configuration_enqueue()`).Error)
	})
	require.Equal(t, http.StatusInternalServerError, deliver(matching, "valid"))
	require.NoError(t, db.Exec(`DROP TRIGGER reject_configuration_enqueue ON factory_configuration_sources`).Error)
	require.Equal(t, http.StatusOK, deliver(matching, "valid"))
	require.Equal(t, http.StatusOK, deliver(matching, "valid"))
	for _, source := range sources {
		current, err := models.FindFactoryConfigurationSource(db, r.Organization.ID, source.FactoryID)
		require.NoError(t, err)
		require.True(t, current.Queued)
		require.Equal(t, models.FactoryConfigurationSyncTriggerPush, current.Trigger)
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
}

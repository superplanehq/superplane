package runnerapi

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type claudeProviderTransport func(*http.Request) (*http.Response, error)

func (transport claudeProviderTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func TestClaudeRunProxiesAndReportsUsageOnlyForItsLease(t *testing.T) {
	resource := support.Setup(t)
	support.SetHostedDefaultModel(t, "sonnet")
	db := database.DB(t.Context())
	signer := jwt.NewSigner("test-claude-proxy")
	server := &Server{router: mux.NewRouter(), signer: signer, encryptor: resource.Encryptor}
	orgID := resource.Organization.ID
	now := time.Now()
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureClaudeCodeBYOS))
	connection, err := models.FindOrCreateClaudeConnection(db, orgID, resource.User, now)
	require.NoError(t, err)
	loginID := uuid.New()
	_, err = connection.BeginLogin(db, loginID, now)
	require.NoError(t, err)
	const providerToken = "sk-ant-oat01-synthetic-claude-proxy-token"
	sealed, err := resource.Encryptor.Encrypt(t.Context(), []byte(providerToken), []byte(connection.ID.String()))
	require.NoError(t, err)
	require.NoError(t, connection.StoreToken(db, loginID, connection.LoginGeneration, sealed, "", now))
	fleet := models.DefaultInstallationRunnerFleets(models.DefaultRunnerVersion)[0]
	require.NoError(t, fleet.Create(db))
	task := &models.RunnerTask{ID: uuid.New(), OrganizationID: orgID, FleetID: fleet.ID, Backend: models.RunnerTaskBackendIntegrated,
		State: models.RunnerTaskStateRunning, PayloadCiphertext: []byte("x"), QueuedAt: now}
	require.NoError(t, db.Create(task).Error)
	factory, err := models.CreateFactory(db, orgID, support.RandomName("Claude runs"), "", "")
	require.NoError(t, err)
	runID := support.CreateSubscriptionOwnedRunInWorkspace(t, db, orgID, resource.User, factory.ID, task.ID)
	mint := func(purpose string, taskID uuid.UUID, generation int64) string {
		grant, err := runneraction.MintClaudeSubscriptionToken(signer, runneraction.ClaudeSubscriptionScope{
			Purpose: purpose, OrganizationID: orgID, ConnectionID: connection.ID, TaskID: taskID, Generation: generation,
		}, time.Minute)
		require.NoError(t, err)
		return grant
	}
	token := mint(runneraction.ClaudeSubscriptionRunPurpose, task.ID, connection.CredentialVersion)
	upstreamStatus := http.StatusOK
	upstreamCalls := 0
	upstreamURL := "https://api.anthropic.com/v1/messages?beta=true"
	server.registerClaudeSubscriptionRoutes(claudeProviderTransport(func(r *http.Request) (*http.Response, error) {
		upstreamCalls++
		assert.Equal(t, upstreamURL, r.URL.String())
		assert.Equal(t, "Bearer "+providerToken, r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("X-Api-Key"))
		body := "event: message_stop\ndata: {}\n\n"
		if upstreamStatus == http.StatusUnauthorized {
			body = "Rejected token: " + providerToken
		}
		return &http.Response{StatusCode: upstreamStatus, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1,
			Header: http.Header{"Content-Type": {"text/event-stream"}, "Anthropic-Ratelimit-Unified-Status": {"allowed"}, "Set-Cookie": {"private=1"}}}, nil
	}))
	request := func(path, grant, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, api.ClaudeSubscriptionPath+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+grant)
		req.Header.Set("X-Api-Key", "client-key")
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, req)
		return response
	}
	proxy := func(grant string) *httptest.ResponseRecorder {
		return request("/v1/messages?beta=true", grant, `{"model":"claude-sonnet-4-6"}`)
	}
	require.Equal(t, http.StatusUnauthorized, proxy(mint(runneraction.ClaudeSubscriptionLoginPurpose, loginID, 1)).Code)
	require.Equal(t, http.StatusConflict, proxy(token).Code)
	assert.Zero(t, upstreamCalls)
	_, err = models.ReserveClaudeRunLease(db, orgID, factory.ID, runID, task.ID, "sonnet", now)
	require.NoError(t, err)
	_, err = connection.Disconnect(db, now)
	require.ErrorIs(t, err, models.ErrClaudeConnectionActive)
	require.Equal(t, http.StatusNotFound, request("/credentials", token, "").Code)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var order models.FactoryWorkOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&order, "source_run_id = ?", runID).Error; err != nil {
			return err
		}
		assert.Equal(t, http.StatusServiceUnavailable, proxy(token).Code)
		return nil
	}))
	response := proxy(token)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, "event: message_stop\ndata: {}\n\n", response.Body.String())
	assert.Equal(t, "allowed", response.Header().Get("Anthropic-Ratelimit-Unified-Status"))
	assert.Empty(t, response.Header().Get("Set-Cookie"))

	require.NoError(t, models.DisableExperimentalFeature(orgID, features.FeatureClaudeCodeBYOS))
	require.Equal(t, http.StatusConflict, proxy(token).Code)
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureClaudeCodeBYOS))
	observe := func(grant, window string, percent int) int {
		body := fmt.Sprintf(`{"model":"claude-sonnet-4-6","windows":[{"id":%q,"usedPercent":%d}]}`, window, percent)
		return request("/usage", grant, body).Code
	}
	require.Equal(t, http.StatusNoContent, observe(token, models.ClaudeUsageWindowFiveHour, 15))
	require.Equal(t, http.StatusNoContent, observe(token, models.ClaudeUsageWindowSevenDay, 40))
	stale := mint(runneraction.ClaudeSubscriptionRunPurpose, task.ID, connection.CredentialVersion+1)
	require.Equal(t, http.StatusConflict, observe(stale, models.ClaudeUsageWindowFiveHour, 99))
	reload := func() models.FactoryClaudeConnection {
		var saved models.FactoryClaudeConnection
		require.NoError(t, db.First(&saved, "id = ?", connection.ID).Error)
		return saved
	}
	recorded := reload()
	require.Len(t, recorded.UsageWindows, 2)
	assert.Equal(t, 15.0, recorded.UsageWindows[0].UsedPercent)
	assert.Equal(t, 40.0, recorded.UsageWindows[1].UsedPercent)
	require.Len(t, recorded.AvailableModels, 1)
	assert.Equal(t, "claude-sonnet-4-6", recorded.AvailableModels[0].ID)
	require.Equal(t, http.StatusNoContent, request("/usage", token, `{"model":"claude-opus-4-6"}`).Code)
	after := reload()
	require.Len(t, after.AvailableModels, 2)
	assert.Equal(t, recorded.UsageObservedAt, after.UsageObservedAt)
	assert.Equal(t, recorded.UsageWindows, after.UsageWindows)

	t.Run("workspace policy applies to messages and token counts", func(t *testing.T) {
		_, err := models.UpsertFactoryLLMModelAllowlist(db, orgID, factory.ID, models.UsageProviderAnthropic, models.UsageFundingSourceSubscription, []string{"sonnet"})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, proxy(token).Code)
		before := upstreamCalls
		for _, path := range []string{"/v1/messages?beta=true", "/v1/messages/count_tokens"} {
			response := request(path, token, `{"model":"claude-opus-4-6"}`)
			assert.Equal(t, http.StatusForbidden, response.Code, path)
		}
		for _, body := range []string{`{}`, `{"model":7}`, `{"model":"claude-sonnet-4-6","model":"claude-sonnet-4-6"}`} {
			assert.Equal(t, http.StatusBadRequest, request("/v1/messages?beta=true", token, body).Code)
		}
		require.Equal(t, before, upstreamCalls)
		upstreamURL = "https://api.anthropic.com/v1/messages/count_tokens"
		response := request("/v1/messages/count_tokens", token, `{"model":"claude-sonnet-4-6"}`)
		require.Equal(t, http.StatusOK, response.Code)
		assert.Equal(t, before+1, upstreamCalls)
		upstreamURL = "https://api.anthropic.com/v1/messages?beta=true"
	})
	t.Run("use the concrete model reported by the CLI catalog", func(t *testing.T) {
		require.NoError(t, connection.FinishCatalog(db, []models.ClaudeModel{{ID: "sonnet", DisplayName: "Claude Sonnet 5", ResolvedModel: "claude-sonnet-5"}}, now))
		response := request("/v1/messages?beta=true", token, `{"model":"claude-sonnet-5"}`)
		assert.Equal(t, http.StatusOK, response.Code)
		assert.Equal(t, http.StatusForbidden, proxy(token).Code)
		require.NoError(t, connection.FinishCatalog(db, []models.ClaudeModel{{ID: "sonnet", DisplayName: "Claude Sonnet 4.6", ResolvedModel: "claude-sonnet-4-6"}}, now))
	})

	upstreamStatus = http.StatusUnauthorized
	require.Equal(t, http.StatusConflict, proxy(stale).Code)
	assert.Equal(t, models.ClaudeConnectionStatusReady, reload().Status)
	response = proxy(token)
	require.Equal(t, http.StatusUnauthorized, response.Code)
	assert.NotContains(t, response.Body.String(), providerToken)
	assert.Equal(t, models.ClaudeConnectionStatusReconnectRequired, reload().Status)
	require.Equal(t, http.StatusConflict, proxy(token).Code)
}

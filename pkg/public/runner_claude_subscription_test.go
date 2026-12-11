package public

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/me"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/metadata"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const testClaudeToken = "sk-ant-oat01-0123456789abcdefABCDEF_-0123456789"

type claudeRunnerFixture struct {
	t          *testing.T
	r          *support.ResourceRegistry
	server     *Server
	signer     *jwt.Signer
	connection *models.FactoryClaudeConnection
	taskID     uuid.UUID
}

func newClaudeRunnerFixture(t *testing.T) *claudeRunnerFixture {
	t.Helper()
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	db := database.DB(t.Context())
	connection, err := models.FindOrCreateClaudeConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	taskID := uuid.New()
	fleet := models.DefaultInstallationRunnerFleets(models.DefaultRunnerVersion)[0]
	require.NoError(t, fleet.Create(db))
	require.NoError(t, db.Create(&models.RunnerTask{
		ID: taskID, OrganizationID: r.Organization.ID, FleetID: fleet.ID, Backend: models.RunnerTaskBackendIntegrated,
		State: models.RunnerTaskStateRunning, PayloadCiphertext: []byte("test"), QueuedAt: time.Now(),
	}).Error)
	_, err = connection.BeginLogin(db, taskID, time.Now())
	require.NoError(t, err)
	signer := jwt.NewSigner("test-claude-subscription")
	return &claudeRunnerFixture{t: t, r: r, server: &Server{jwt: signer, encryptor: r.Encryptor}, signer: signer, connection: connection, taskID: taskID}
}

func (f *claudeRunnerFixture) token(purpose string, generation int64) string {
	f.t.Helper()
	token, err := runneraction.MintClaudeSubscriptionToken(f.signer, runneraction.ClaudeSubscriptionScope{
		Purpose:        purpose,
		OrganizationID: f.r.Organization.ID,
		ConnectionID:   f.connection.ID,
		TaskID:         f.taskID,
		Generation:     generation,
	}, time.Hour)
	require.NoError(f.t, err)
	return token
}

func (f *claudeRunnerFixture) loginToken() string {
	return f.token(runneraction.ClaudeSubscriptionLoginPurpose, f.connection.LoginGeneration)
}

func (f *claudeRunnerFixture) call(handler http.HandlerFunc, method, token string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		encoded, err := json.Marshal(body)
		require.NoError(f.t, err)
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, "/api/v1/runner/claude-subscription", reader)
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response := httptest.NewRecorder()
	handler(response, request)
	return response
}

func (f *claudeRunnerFixture) reload() *models.FactoryClaudeConnection {
	f.t.Helper()
	var connection models.FactoryClaudeConnection
	require.NoError(f.t, database.DB(f.t.Context()).First(&connection, "id = ?", f.connection.ID).Error)
	return &connection
}

func TestClaudeRunnerEndpointsRequireTheLoginToken(t *testing.T) {
	f := newClaudeRunnerFixture(t)
	runToken := f.token(runneraction.ClaudeSubscriptionRunPurpose, 1)
	codexToken, err := runneraction.MintCodexSubscriptionToken(f.signer, runneraction.CodexSubscriptionScope{
		OrganizationID: f.r.Organization.ID, ConnectionID: f.connection.ID, TaskID: f.taskID, Generation: 1,
	}, time.Hour)
	require.NoError(t, err)
	for _, token := range []string{"", "not-a-jwt", runToken, codexToken} {
		assert.Equal(t, http.StatusUnauthorized, f.call(f.server.handleRunnerClaudeSubscriptionProgress, http.MethodPost, token, map[string]string{"authorizeUrl": "https://claude.ai/oauth/authorize?x"}).Code)
		assert.Equal(t, http.StatusUnauthorized, f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodGet, token, nil).Code)
		assert.Equal(t, http.StatusUnauthorized, f.call(f.server.handleRunnerClaudeSubscriptionCheckpoint, http.MethodPost, token, map[string]string{"token": testClaudeToken}).Code)
	}
	assert.Equal(t, http.StatusUnauthorized, f.call(f.server.handleRunnerClaudeSubscriptionAuthFailure, http.MethodPost, f.loginToken(), nil).Code)
}

func TestClaudeRunnerSignInFlow(t *testing.T) {
	f := newClaudeRunnerFixture(t)
	support.SetHostedDefaultModel(t, "")
	require.NoError(t, models.DisableExperimentalFeature(f.r.Organization.ID, features.FeatureClaudeCodeBYOS))
	token := f.loginToken()

	for _, url := range []string{
		"http://claude.ai/oauth/authorize?x",
		"https://evil.example/oauth/authorize",
		"https://claude.ai.evil.example/oauth/authorize",
		"https://claude.ai/settings?next=/oauth/authorize",
	} {
		assert.Equal(t, http.StatusBadRequest, f.call(f.server.handleRunnerClaudeSubscriptionProgress, http.MethodPost, token, map[string]any{"authorizeUrl": url, "attempt": 1}).Code, url)
	}
	link := map[string]any{"authorizeUrl": "https://claude.ai/oauth/authorize?abc", "attempt": 1}
	response := f.call(f.server.handleRunnerClaudeSubscriptionProgress, http.MethodPost, token, link)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, "https://claude.ai/oauth/authorize?abc", f.reload().AuthorizeURL)

	response = f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodGet, token, nil)
	require.Equal(t, http.StatusOK, response.Code)
	assert.JSONEq(t, `{"pending":true}`, response.Body.String())

	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(
		"x-organization-id", f.r.Organization.ID.String(), "x-user-id", f.r.User.String(),
	))
	_, err := me.SubmitClaudeConnectionCode(ctx, f.r.Encryptor, "code#state")
	require.NoError(t, err)
	catalog := []models.ClaudeModel{{ID: "fable", DisplayName: "Fable (claude-fable-5-2)"}}
	t.Run("hosted default requires opt-in", func(t *testing.T) {
		support.SetHostedDefaultModel(t, "sonnet")
		response := f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodGet, token, nil)
		require.Equal(t, http.StatusConflict, response.Code)
		assert.NotContains(t, response.Body.String(), "code#state")
		response = f.call(f.server.handleRunnerClaudeSubscriptionCheckpoint, http.MethodPost, token, map[string]any{"token": testClaudeToken, "models": catalog})
		require.Equal(t, http.StatusConflict, response.Code)
		assert.Empty(t, f.reload().TokenCiphertext)
	})
	t.Run("lost code response", func(t *testing.T) {
		// The request reached the server, but the runner did not receive the response.
		f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodGet, token, nil)
		response := f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodGet, token, nil)
		require.Equal(t, http.StatusOK, response.Code)
		assert.JSONEq(t, `{"code":"code#state"}`, response.Body.String())
	})
	t.Run("lost link response", func(t *testing.T) {
		// The member could already see the link and submit a code before this retry.
		response := f.call(f.server.handleRunnerClaudeSubscriptionProgress, http.MethodPost, token, link)
		require.Equal(t, http.StatusOK, response.Code)
		assert.True(t, f.reload().CodeSubmitted())
	})
	response = f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodGet, token, nil)
	require.Equal(t, http.StatusOK, response.Code)
	assert.JSONEq(t, `{"code":"code#state"}`, response.Body.String())
	assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	assert.Equal(t, http.StatusConflict, f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodPost, token, map[string]int{"attempt": 2}).Code)
	assert.JSONEq(t, `{"code":"code#state"}`, f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodGet, token, nil).Body.String())
	for range 2 { // The acknowledgement response can also be lost.
		response := f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodPost, token, map[string]int{"attempt": 1})
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}
	assert.JSONEq(t, `{"pending":true}`, f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodGet, token, nil).Body.String())
	assert.True(t, f.reload().CodeSubmitted(), "the member still sees verification in progress")

	assert.Equal(t, http.StatusBadRequest, f.call(f.server.handleRunnerClaudeSubscriptionCheckpoint, http.MethodPost, token, map[string]string{"token": "sk-ant-api03-key"}).Code)
	label := strings.Repeat("a", 255)
	response = f.call(f.server.handleRunnerClaudeSubscriptionCheckpoint, http.MethodPost, token, map[string]any{"token": testClaudeToken, "models": catalog, "accountLabel": label + "é"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	stored := f.reload()
	assert.Equal(t, label, stored.AccountLabel)
	assert.Equal(t, models.ClaudeConnectionStatusReady, stored.Status)
	assert.Equal(t, []string{"fable"}, stored.AvailableSubscriptionModels())
	plain, err := f.r.Encryptor.Decrypt(context.Background(), stored.TokenCiphertext, []byte(stored.ID.String()))
	require.NoError(t, err)
	assert.Equal(t, testClaudeToken, string(plain))

	assert.Equal(t, http.StatusConflict, f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodGet, token, nil).Code, "a finished sign-in stops the runner")
}

func TestClaudeRunnerProgressErrorEndsTheSignIn(t *testing.T) {
	f := newClaudeRunnerFixture(t)
	token := f.loginToken()
	message := strings.Repeat("a", 511)
	response := f.call(f.server.handleRunnerClaudeSubscriptionProgress, http.MethodPost, token, map[string]string{"error": message + "é"})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	stored := f.reload()
	assert.Equal(t, models.ClaudeConnectionStatusDisconnected, stored.Status)
	assert.Equal(t, message, stored.LoginError)
	assert.Equal(t, http.StatusConflict, f.call(f.server.handleRunnerClaudeSubscriptionCheckpoint, http.MethodPost, token, map[string]string{"token": testClaudeToken}).Code)
}

func TestClaudeRunnerSignInDoesNotBlockMemberRemoval(t *testing.T) {
	f := newClaudeRunnerFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	db := database.DB(ctx)
	var member models.User
	require.NoError(t, db.First(&member, "id = ?", f.r.User).Error)

	removal := db.Begin()
	require.NoError(t, removal.Error)
	defer removal.Rollback()
	_, err := models.LockOrganization(removal, f.r.Organization.ID)
	require.NoError(t, err)
	var removalPID int
	require.NoError(t, removal.Raw("SELECT pg_backend_pid()").Scan(&removalPID).Error)

	request := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/runner/claude-subscription/checkpoint", strings.NewReader(`{"token":"`+testClaudeToken+`"}`))
	request.Header.Set("Authorization", "Bearer "+f.loginToken())
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.server.handleRunnerClaudeSubscriptionCheckpoint(response, request)
	}()
	defer func() {
		cancel()
		<-done
	}()

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var waiting bool
		assert.NoError(c, db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", removalPID).Scan(&waiting).Error)
		assert.True(c, waiting, "the callback must overlap member removal")
	}, 5*time.Second, 10*time.Millisecond)

	require.NoError(t, member.SoftDelete(removal, time.Now(), ""), "member removal must not deadlock with the sign-in callback")
	require.NoError(t, removal.Commit().Error)
	<-done
	require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	assert.Empty(t, f.reload().TokenCiphertext)
}

func TestClaudeRunnerReplacedSignInIsStale(t *testing.T) {
	f := newClaudeRunnerFixture(t)
	oldToken := f.loginToken()
	_, err := f.connection.BeginLogin(database.DB(t.Context()), uuid.New(), time.Now())
	require.NoError(t, err)
	assert.Equal(t, http.StatusConflict, f.call(f.server.handleRunnerClaudeSubscriptionProgress, http.MethodPost, oldToken, map[string]any{"authorizeUrl": "https://claude.ai/oauth/authorize?x", "attempt": 1}).Code)
	assert.Equal(t, http.StatusConflict, f.call(f.server.handleRunnerClaudeSubscriptionCheckpoint, http.MethodPost, oldToken, map[string]string{"token": testClaudeToken}).Code)
	assert.Empty(t, f.reload().TokenCiphertext)
}

func TestStoppedClaudeRunnerCannotReadCodeOrSaveToken(t *testing.T) {
	for _, state := range []string{models.RunnerTaskStateRunning, models.RunnerTaskStateCanceled} {
		t.Run(state, func(t *testing.T) {
			f := newClaudeRunnerFixture(t)
			db := database.DB(t.Context())
			token := f.loginToken()
			link := map[string]any{"authorizeUrl": "https://claude.ai/oauth/authorize?x", "attempt": 1}
			require.Equal(t, http.StatusOK, f.call(f.server.handleRunnerClaudeSubscriptionProgress, http.MethodPost, token, link).Code)
			connection := f.reload()
			ciphertext, err := f.r.Encryptor.Encrypt(t.Context(), []byte("code#state"), []byte(connection.ID.String()))
			require.NoError(t, err)
			require.NoError(t, connection.SubmitCode(db, ciphertext, time.Now()))

			task, err := models.FindRunnerTask(db, f.taskID)
			require.NoError(t, err)
			if state == models.RunnerTaskStateRunning {
				require.NoError(t, task.RequestCancel(db, time.Now()))
			} else {
				require.NoError(t, db.Model(task).Update("state", state).Error)
			}

			read := f.call(f.server.handleRunnerClaudeSubscriptionCode, http.MethodGet, token, nil)
			assert.Equal(t, http.StatusConflict, read.Code)
			assert.NotContains(t, read.Body.String(), "code#state")
			assert.Equal(t, http.StatusConflict, f.call(f.server.handleRunnerClaudeSubscriptionCheckpoint, http.MethodPost, token, map[string]string{"token": testClaudeToken}).Code)
			assert.Empty(t, f.reload().TokenCiphertext)
		})
	}
}

func TestClaudeCatalogRefreshRequiresTheCurrentTaskAndCredential(t *testing.T) {
	f := newClaudeRunnerFixture(t)
	support.SetHostedDefaultModel(t, "sonnet")
	db := database.DB(t.Context())
	checkpoint := f.call(f.server.handleRunnerClaudeSubscriptionCheckpoint, http.MethodPost, f.loginToken(), map[string]any{"token": testClaudeToken, "models": []models.ClaudeModel{}})
	require.Equal(t, http.StatusOK, checkpoint.Code)
	c := f.reload()
	require.Empty(t, c.AvailableSubscriptionModels(), "an empty CLI catalog has no selectable models")
	loginTask, err := models.FindRunnerTask(db, f.taskID)
	require.NoError(t, err)
	task := &models.RunnerTask{ID: uuid.New(), OrganizationID: c.OrganizationID, FleetID: loginTask.FleetID, Backend: models.RunnerTaskBackendIntegrated,
		State: models.RunnerTaskStateRunning, PayloadCiphertext: []byte("test"), QueuedAt: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now()}
	require.NoError(t, db.Create(task).Error)
	f.taskID = task.ID
	token := f.token(runneraction.ClaudeSubscriptionCatalogPurpose, c.CredentialVersion)
	read := func(bearer string) *httptest.ResponseRecorder {
		return f.call(f.server.handleRunnerClaudeSubscriptionCatalog, http.MethodGet, bearer, nil)
	}
	require.Equal(t, http.StatusConflict, read(token).Code)
	require.NoError(t, c.StartCatalog(db, task.ID))
	require.Equal(t, http.StatusUnauthorized, read(f.loginToken()).Code)
	require.Equal(t, http.StatusConflict, read(f.token(runneraction.ClaudeSubscriptionCatalogPurpose, c.CredentialVersion+1)).Code)
	require.NoError(t, models.DisableExperimentalFeature(c.OrganizationID, features.FeatureClaudeCodeBYOS))
	require.Equal(t, http.StatusConflict, read(token).Code)
	require.NoError(t, models.EnableExperimentalFeature(c.OrganizationID, features.FeatureClaudeCodeBYOS))
	require.JSONEq(t, `{"token":"`+testClaudeToken+`"}`, read(token).Body.String())
	write := func(id string) *httptest.ResponseRecorder {
		return f.call(f.server.handleRunnerClaudeSubscriptionCatalog, http.MethodPost, token, map[string]any{"models": []models.ClaudeModel{{ID: id, DisplayName: "Model choice"}}})
	}
	require.Equal(t, http.StatusBadRequest, write("--invalid").Code)
	require.Equal(t, http.StatusOK, write("new-alias[1m]").Code)
	stored := f.reload()
	require.Equal(t, []string{"new-alias[1m]"}, stored.AvailableSubscriptionModels())
	require.Equal(t, c.CredentialVersion, stored.CredentialVersion)
	require.Equal(t, http.StatusConflict, read(token).Code)
}

func TestClaudeRunRestoresAndReportsOnlyItsLeasedToken(t *testing.T) {
	f := newClaudeRunnerFixture(t)
	db := database.DB(t.Context())
	sealed, err := f.r.Encryptor.Encrypt(t.Context(), []byte(testClaudeToken), []byte(f.connection.ID.String()))
	require.NoError(t, err)
	require.NoError(t, f.connection.StoreToken(db, f.taskID, f.connection.LoginGeneration, sealed, "", time.Now()))
	fleet := models.DefaultInstallationRunnerFleets(models.DefaultRunnerVersion)[0]
	require.NoError(t, fleet.Create(db))
	runTask := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: f.r.Organization.ID, FleetID: fleet.ID, Backend: models.RunnerTaskBackendIntegrated,
		State: models.RunnerTaskStateRunning, PayloadCiphertext: []byte("x"), QueuedAt: time.Now(), CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	require.NoError(t, db.Create(runTask).Error)
	f.taskID = runTask.ID
	factory, err := models.CreateFactory(db, f.r.Organization.ID, support.RandomName("Claude runs"), "", "")
	require.NoError(t, err)
	runID := support.CreateSubscriptionOwnedRunInWorkspace(t, db, f.r.Organization.ID, f.r.User, factory.ID, runTask.ID)
	token := f.token(runneraction.ClaudeSubscriptionRunPurpose, f.connection.CredentialVersion)
	restore := func() *httptest.ResponseRecorder {
		return f.call(f.server.handleRunnerClaudeSubscriptionCredentials, http.MethodGet, token, nil)
	}
	denied := restore()
	require.Equal(t, http.StatusConflict, denied.Code)
	assert.NotContains(t, denied.Body.String(), testClaudeToken)
	_, err = models.ReserveClaudeRunLease(db, f.r.Organization.ID, factory.ID, runID, runTask.ID, "sonnet", time.Now())
	require.NoError(t, err)
	_, err = f.connection.Disconnect(db, time.Now())
	require.ErrorIs(t, err, models.ErrClaudeConnectionActive)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var order models.FactoryWorkOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&order, "source_run_id = ?", runID).Error; err != nil {
			return err
		}
		busy := restore()
		assert.Equal(t, http.StatusServiceUnavailable, busy.Code)
		assert.NotContains(t, busy.Body.String(), testClaudeToken)
		return nil
	}))
	grant := restore()
	require.Equal(t, http.StatusOK, grant.Code, grant.Body.String())
	assert.JSONEq(t, `{"token":"`+testClaudeToken+`"}`, grant.Body.String())
	assert.Equal(t, "no-store", grant.Header().Get("Cache-Control"))

	require.NoError(t, models.DisableExperimentalFeature(f.r.Organization.ID, features.FeatureClaudeCodeBYOS))
	require.ErrorIs(t, runTask.RequireSubscriptionLeaseAdmission(db), models.ErrClaudeCodeBYOSDisabled)
	denied = restore()
	require.Equal(t, http.StatusConflict, denied.Code)
	assert.NotContains(t, denied.Body.String(), testClaudeToken)
	require.NoError(t, models.EnableExperimentalFeature(f.r.Organization.ID, features.FeatureClaudeCodeBYOS))

	observe := func(grant, window string, percent float64) *httptest.ResponseRecorder {
		return f.call(f.server.handleRunnerClaudeSubscriptionUsage, http.MethodPost, grant, map[string]any{
			"model":   "claude-sonnet-4-6",
			"windows": []map[string]any{{"id": window, "usedPercent": percent}},
		})
	}
	require.Equal(t, http.StatusNoContent, observe(token, models.ClaudeUsageWindowFiveHour, 15).Code)
	require.Equal(t, http.StatusNoContent, observe(token, models.ClaudeUsageWindowSevenDay, 40).Code)
	staleGrant := f.token(runneraction.ClaudeSubscriptionRunPurpose, f.connection.CredentialVersion+1)
	require.Equal(t, http.StatusConflict, observe(staleGrant, models.ClaudeUsageWindowFiveHour, 99).Code)
	recorded := f.reload()
	require.Len(t, recorded.UsageWindows, 2)
	assert.Equal(t, 15.0, recorded.UsageWindows[0].UsedPercent)
	assert.Equal(t, 40.0, recorded.UsageWindows[1].UsedPercent)
	require.Len(t, recorded.AvailableModels, 1)
	assert.Equal(t, "claude-sonnet-4-6", recorded.AvailableModels[0].ID)
	modelOnly := f.call(f.server.handleRunnerClaudeSubscriptionUsage, http.MethodPost, token, map[string]any{"model": "claude-opus-4-6"})
	require.Equal(t, http.StatusNoContent, modelOnly.Code)
	after := f.reload()
	require.Len(t, after.AvailableModels, 2)
	assert.Equal(t, recorded.UsageObservedAt, after.UsageObservedAt)
	assert.Equal(t, recorded.UsageWindows, after.UsageWindows)

	stale := f.call(f.server.handleRunnerClaudeSubscriptionAuthFailure, http.MethodPost, f.token(runneraction.ClaudeSubscriptionRunPurpose, f.connection.CredentialVersion+1), nil)
	require.Equal(t, http.StatusConflict, stale.Code, stale.Body.String())
	assert.Equal(t, models.ClaudeConnectionStatusReady, f.reload().Status)

	response := f.call(f.server.handleRunnerClaudeSubscriptionAuthFailure, http.MethodPost, f.token(runneraction.ClaudeSubscriptionRunPurpose, f.connection.CredentialVersion), nil)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Equal(t, models.ClaudeConnectionStatusReconnectRequired, f.reload().Status)
	require.Equal(t, http.StatusConflict, restore().Code)
}

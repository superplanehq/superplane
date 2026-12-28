package public

import (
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
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support"
)

func TestCodexRefreshKeepsRunSubscriptionAfterRoundRobinCreatesTasks(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	connection, factory, secret := readyCodexRun(t, r)
	lease, err := models.FindCodexRunLeaseBySecret(db, secret)
	require.NoError(t, err)
	task, err := models.FindRunnerTask(db, lease.TaskID)
	require.NoError(t, err)
	execution, err := task.FindExecution(db)
	require.NoError(t, err)
	require.NoError(t, db.Model(execution).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	memberIDs := []string{r.User.String()}
	for _, name := range []string{"Ben", "Chen"} {
		user := &models.User{ID: uuid.New(), OrganizationID: r.Organization.ID, Type: models.UserTypeHuman, Name: name}
		require.NoError(t, db.Create(user).Error)
		other, err := models.CreateCodexConnection(db, r.Organization.ID, user.ID, time.Now())
		require.NoError(t, err)
		require.NoError(t, db.Model(other).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte(name)}).Error)
		memberIDs = append(memberIDs, user.ID.String())
	}
	mode, enabled := models.FactoryCodexAssignmentModeRoundRobin, true
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &enabled, CodexAssignmentMode: &mode, CodexAssignmentMemberIDs: &memberIDs}))
	// Task creation must adopt the active lease before another Codex step or refresh.
	rotation, err := models.FindFactoryAssignmentRotation(db, factory.ID, models.AssignmentPurposeCodexSubscription)
	require.NoError(t, err)
	require.NoError(t, db.Model(rotation).Update("cursor", 1).Error)
	// A separate API key step publishes tasks while the Codex step holds the lease.
	run, err := models.FindUnscopedCanvasRun(db, execution.RunID)
	require.NoError(t, err)
	event := support.EmitCanvasEventForNode(t, execution.WorkflowID, execution.NodeID, "default", nil)
	publicationExecution := createExecutionForCanvasRun(t, run, event.ID, execution.NodeID)
	signer := jwt.NewSigner("test")
	server := &Server{jwt: signer, encryptor: r.Encryptor}
	token, err := runneraction.MintRunnerToken(signer, runneraction.RunnerScope{
		OrganizationID: factory.OrganizationID, FactoryID: factory.ID, CanvasID: execution.WorkflowID,
		CanvasRunID: run.ID, NodeExecutionID: publicationExecution.ID, NodeID: publicationExecution.NodeID,
		Flow: runneraction.RunnerFlowSchedule, Scopes: []runneraction.RunnerToolScope{runneraction.ScopeTasksCreate},
	}, time.Hour)
	require.NoError(t, err)
	token = bindPublicationTask(t, r, token, api.TaskPayload{})
	existing, err := factory.CreateWorkOrderWithOrigin(db, "Existing intake task", "", nil, []uuid.UUID{uuid.MustParse(memberIDs[2])}, nil, models.WorkOrderOrigin{URL: "https://example.com/issues/existing"})
	require.NoError(t, err)
	duplicate := httptest.NewRequest(http.MethodPost, "/api/v1/runner/tasks", strings.NewReader(`{"title":"Already imported","origin":"https://example.com/issues/existing"}`))
	duplicate.Header.Set("Authorization", "Bearer "+token)
	duplicateResponse := httptest.NewRecorder()
	server.handleRunnerCreateTask(duplicateResponse, duplicate)
	require.Equal(t, http.StatusOK, duplicateResponse.Code, duplicateResponse.Body.String())
	var found runnerCreateTaskView
	require.NoError(t, json.Unmarshal(duplicateResponse.Body.Bytes(), &found))
	assert.Equal(t, existing.ID.String(), found.ID)
	// Overlap the requests on the run lock before any can claim its first turn.
	locker := db.Begin()
	require.NoError(t, locker.Error)
	defer locker.Rollback()
	var lockerPID int
	require.NoError(t, locker.Raw("SELECT pg_backend_pid() FROM workflow_runs WHERE id = ? FOR NO KEY UPDATE", execution.RunID).Scan(&lockerPID).Error)
	responses := make(chan *httptest.ResponseRecorder, len(memberIDs))
	for range memberIDs {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/tasks", strings.NewReader(`{"title":"Created by running automation"}`))
		request.Header.Set("Authorization", "Bearer "+token)
		go func() {
			response := httptest.NewRecorder()
			server.handleRunnerCreateTask(response, request)
			responses <- response
		}()
	}
	require.Eventually(t, func() bool {
		var waiting bool
		require.NoError(t, db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", lockerPID).Scan(&waiting).Error)
		return waiting || len(responses) > 0
	}, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, locker.Commit().Error)

	ownersByNumber := map[int64]string{}
	for range memberIDs {
		response := <-responses
		require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
		var created runnerCreateTaskView
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
		order, err := factory.FindWorkOrder(db, uuid.MustParse(created.ID))
		require.NoError(t, err)
		owners, err := order.ListAssignees(db)
		require.NoError(t, err)
		require.Len(t, owners, 1)
		ownersByNumber[order.Number] = owners[0].UserID.String()
	}
	for i, expected := range memberIDs {
		assert.Equal(t, expected, ownersByNumber[existing.Number+int64(i)+1])
	}
	owner, err := models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, execution.RunID)
	require.NoError(t, err)
	assert.Equal(t, connection.OwnerUserID, owner, "the next Codex step must keep the active subscription")
	mode = ""
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexAssignmentMode: &mode}))
	nextAccess := codexTestAccessToken(time.Now().Add(time.Hour))
	server.codexTokenRefresh = func(_ context.Context, refreshToken string) (runneraction.CodexTokenSet, error) {
		assert.Equal(t, "openai-refresh", refreshToken, "the refresh must use the run owner's provider credentials")
		return runneraction.CodexTokenSet{AccessToken: nextAccess, RefreshToken: "rotated-refresh", IDToken: "identity"}, nil
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/codex-subscription/refresh", strings.NewReader(`{"refresh_token":"`+secret+`"}`))
	response := newCodexRefreshRecorder()
	server.handleRunnerCodexSubscriptionRefresh(response, request)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), nextAccess)
	require.NoError(t, db.First(connection, "id = ?", connection.ID).Error)
	assert.Contains(t, string(connection.BundleCiphertext), "rotated-refresh")
}

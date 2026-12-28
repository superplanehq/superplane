package public

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
)

func TestCodexRunCreatesTaskAfterCredentialRestore(t *testing.T) {
	for _, flow := range []runner.RunnerFlow{runner.RunnerFlowSchedule, runner.RunnerFlowTask} {
		t.Run(string(flow), func(t *testing.T) {
			testCodexRunCreatesTaskAfterCredentialRestore(t, flow)
		})
	}
}

func testCodexRunCreatesTaskAfterCredentialRestore(t *testing.T, flow runner.RunnerFlow) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	t.Setenv("SUPERPLANE_CODEX_SUBSCRIPTION_IMPLEMENT", "no")
	db := database.DB(t.Context())
	_, factory, order := mustTaskLinkedAgentRun(t, r)
	_, fleet := readyCodexConnection(t, r)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: new(true), CodexDefaultOwnerID: new(r.User.String()),
	}))
	signer := jwt.NewSigner("test")
	var legacyToken string
	if flow == runner.RunnerFlowTask {
		_, err := order.AssignOwner(db, models.TaskOwnerAssignment{UserID: r.User})
		require.NoError(t, err)
		legacyToken = manualTaskRunnerToken(t, order, models.CanvasColumnKeyBacklog)
	} else {
		legacyToken = noTaskRunnerToken(t, order, models.CanvasColumnKeyBacklog)
	}
	scope, err := runner.ParseRunnerToken(signer, legacyToken)
	require.NoError(t, err)
	require.Equal(t, flow, scope.Flow)
	id := uuid.New()
	scope.RunnerTaskID = id
	connection, err := models.ReserveFactoryCodexConnection(db, r.Organization.ID, factory.ID, scope.CanvasRunID, id, time.Now(), r.Encryptor)
	require.NoError(t, err)
	offer, err := runner.MintCodexSubscriptionToken(signer, runner.CodexSubscriptionScope{
		OrganizationID: r.Organization.ID, FactoryID: factory.ID, TaskID: id,
		ConnectionID: connection.ID, Generation: connection.ReservationGeneration,
	}, time.Hour)
	require.NoError(t, err)
	token, err := runner.MintRunnerToken(signer, *scope, time.Hour)
	require.NoError(t, err)
	auth, err := json.Marshal(scope)
	require.NoError(t, err)
	payload, err := json.Marshal(api.TaskPayload{ID: id.String(), Authorization: auth,
		Environment: []api.EnvironmentVariable{{Name: runner.EnvCodexSubscriptionToken, Value: offer}},
	})
	require.NoError(t, err)
	tasks := contexts.NewRunnerTaskContext(db, r.Encryptor, r.Organization.ID).WithRun(scope.CanvasRunID)
	require.NoError(t, tasks.Create(id.String(), fleet.Slug, payload))
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, scope.CanvasID, scope.NodeID, scope.NodeExecutionID, "task_id", id.String()))
	task, err := models.FindRunnerTask(db, id)
	require.NoError(t, err)
	var stored runner.StoredRunnerTaskPayload
	require.NoError(t, json.Unmarshal(task.PayloadCiphertext, &stored))
	// Simulate delivery. Only the restore endpoint can record the issued credentials.
	if stored.CodexPublication != nil {
		require.NoError(t, stored.CodexPublication.RecordOffer(offer))
	}
	encoded, err := json.Marshal(stored)
	require.NoError(t, err)
	require.NoError(t, db.Model(task).Updates(map[string]any{"payload_ciphertext": encoded, "state": models.RunnerTaskStateRunning, "started_at": time.Now()}).Error)
	require.NoError(t, db.Create(&models.RunnerTaskLogLifecycle{TaskID: id, ActiveStore: runnerlogs.StoreFS, State: models.RunnerTaskLogStateActive}).Error)

	server := newRunnerArtifactTestServer(t, r, signer)
	server.codexTokenRefresh = func(context.Context, string) (runner.CodexTokenSet, error) {
		return runner.CodexTokenSet{
			AccessToken: codexTestAccessToken(time.Now().Add(time.Hour)),
			IDToken:     "fixture-codex-identity", RefreshToken: "fixture-provider-refresh",
		}, nil
	}
	const path = "/api/v1/runner/tasks"
	const body = `{"title":"Check fixture-codex-identity","origin":"https://example.com/issues/123"}`
	before := runnerRequest(t, server, http.MethodPost, token, path, body)
	require.Equal(t, http.StatusForbidden, before.Code, before.Body.String())
	assert.Contains(t, before.Body.String(), "credential protection")
	credentials := runnerRequest(t, server, http.MethodGet, offer, "/api/v1/runner/codex-subscription/credentials", "")
	require.Equal(t, http.StatusOK, credentials.Code, credentials.Body.String())
	require.Contains(t, credentials.Body.String(), "fixture-codex-identity")
	created := runnerRequest(t, server, http.MethodPost, token, path, body)
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	draft := decodeRunnerTask(t, created.Body.Bytes())
	assert.Equal(t, "Check [REDACTED]", draft.Title)
	clean := runnerRequest(t, server, http.MethodPost, token, path, `{"title":"Clean follow-up"}`)
	require.Equal(t, http.StatusCreated, clean.Code, clean.Body.String())
	assert.Equal(t, "Clean follow-up", decodeRunnerTask(t, clean.Body.Bytes()).Title)
	if flow == runner.RunnerFlowTask {
		pr := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/pull-requests", `{"repository":"acme/api","head":"change","base":"main","title":"Clean change"}`)
		require.Equal(t, http.StatusForbidden, pr.Code, pr.Body.String())
		assert.Contains(t, pr.Body.String(), "credential protection")
	}
	// An older run without history can reuse an existing origin, but cannot publish new text.
	uncovered := noTaskRunnerToken(t, order, models.CanvasColumnKeyBacklog)
	reused := runnerRequest(t, server, http.MethodPost, uncovered, path, body)
	require.Equal(t, http.StatusOK, reused.Code, reused.Body.String())
	assert.Equal(t, draft.ID, decodeRunnerTask(t, reused.Body.Bytes()).ID)
}

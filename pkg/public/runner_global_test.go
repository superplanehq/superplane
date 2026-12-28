package public

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func enableRunnerTaskLabels(t *testing.T, orgID uuid.UUID) {
	t.Helper()
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureFactoryTaskLabels))
}

func TestRunnerTaskLabelsFollowCurrentOrganizationFlag(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	tools := listRunnerTools(t, server, token)
	require.NotContains(t, tools, "list_task_labels")
	require.NotContains(t, tools, "update_task_labels")

	enableRunnerTaskLabels(t, r.Organization.ID)
	token = runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	const labels = "/api/v1/runner/task/labels"
	rec := runnerRequest(t, server, http.MethodPatch, token, labels, `{"add":["Security"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// The same running agent has a valid token after an administrator turns the flag off.
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureFactoryTaskLabels))
	tools = listRunnerTools(t, server, token)
	require.NotContains(t, tools, "list_task_labels")
	require.NotContains(t, tools, "update_task_labels")
	for _, request := range []struct{ method, path, body string }{
		{http.MethodGet, labels, ""},
		{http.MethodPatch, labels, `{"remove":["Security"]}`},
		{http.MethodPost, "/api/v1/runner/tasks", `{"title":"Restricted","labels":["New"]}`},
		{http.MethodGet, "/api/v1/runner/tasks?label=Security", ""},
	} {
		rec = runnerRequest(t, server, request.method, token, request.path, request.body)
		require.Equal(t, http.StatusNotFound, rec.Code, "%s %s: %s", request.method, request.path, rec.Body.String())
	}
	for _, path := range []string{"/api/v1/runner/tasks", "/api/v1/runner/task/get?task=" + order.ID.String()} {
		rec = runnerRequest(t, server, http.MethodGet, token, path, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), order.ID.String())
		assert.NotContains(t, rec.Body.String(), `"labels"`)
	}
	enableRunnerTaskLabels(t, r.Organization.ID)
	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/get?task="+order.ID.String(), "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	task := decodeRunnerTask(t, rec.Body.Bytes())
	require.Len(t, task.Labels, 1)
	assert.Equal(t, "Security", task.Labels[0].Name)
}

func TestRunnerToolsFollowTheTokenScopes(t *testing.T) {
	r := support.Setup(t)
	enableRunnerTaskLabels(t, r.Organization.ID)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, _ := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	require.NotEmpty(t, token)

	assert.ElementsMatch(t, globalRunnerToolsWith("list_task_labels", "update_task_labels", "open_pull_request", "list_pull_requests", "move_task"), listRunnerTools(t, server, token))
	assert.Equal(t, http.StatusForbidden, runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks/import-pull-request", "{}").Code)

	scope, err := runner.ParseRunnerToken(jwt.NewSigner("test"), token)
	require.NoError(t, err)
	scope.Scopes = []runner.RunnerToolScope{runner.ScopeOwnerRead}
	readOnly, err := runner.MintRunnerToken(jwt.NewSigner("test"), *scope, time.Minute)
	require.NoError(t, err)

	assert.Equal(t, []string{"suggest_task_owner"}, listRunnerTools(t, server, readOnly))
	rec := suggestRunnerOwners(t, server, readOnly, `{}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = assignRunnerOwner(t, server, readOnly, `{"user":"`+r.User.String()+`","reason":"Owns pkg."}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = runnerRequest(t, server, http.MethodGet, readOnly, "/api/v1/runner/tasks", "")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = runnerRequest(t, server, http.MethodGet, readOnly, "/api/v1/runner/task/labels", "")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	limited := runnerTokenWithScopes(t, token, runner.ScopeTasksRead, runner.ScopeTasksCreate)
	tools := listRunnerTools(t, server, limited)
	assert.Contains(t, tools, "list_task_labels")
	assert.NotContains(t, tools, "update_task_labels")
	rec = runnerRequest(t, server, http.MethodPatch, limited, "/api/v1/runner/task/labels", `{"add":["private"]}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = runnerRequest(t, server, http.MethodPost, limited, "/api/v1/runner/tasks", `{"title":"Restricted","labels":["private"]}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = runnerRequest(t, server, http.MethodGet, limited, "/api/v1/runner/task/labels", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"labels":[],"total":0}`, rec.Body.String())

	rec = runnerRequest(t, server, http.MethodGet, "not-a-token", "/api/v1/runner/tools", "")
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestRunnerToolsRejectInactiveExecutions(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, _ := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	db := database.DB(t.Context())
	for _, state := range []string{models.CanvasNodeExecutionStatePending, models.CanvasNodeExecutionStateFinished} {
		require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", ctx.ID).Update("state", state).Error)
		require.Equal(t, http.StatusForbidden, runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tools", "").Code)
	}
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", ctx.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	for _, state := range []string{models.CanvasRunStateCancelling, models.CanvasRunStateFinished} {
		require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", ctx.RunID).Update("state", state).Error)
		require.Equal(t, http.StatusForbidden, runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tools", "").Code)
	}
}

// Runs that started before the global runner MCP server still hold the
// legacy owner token. They must finish on the legacy routes.
func TestLegacyOwnerTokenKeepsTheLegacyRoutes(t *testing.T) {
	r := support.Setup(t)
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	canvasID := uuid.MustParse(ctx.WorkflowID)
	token, err := runner.MintTaskOwnerToken(jwt.NewSigner("test"), runner.TaskOwnerScope{
		OrganizationID: r.Organization.ID, FactoryID: factory.ID, WorkOrderID: order.ID,
		CanvasID: canvasID, CanvasRunID: ctx.RunID, NodeExecutionID: ctx.ID, NodeID: ctx.NodeID,
	}, time.Minute)
	require.NoError(t, err)

	rec := postPlanningRunner(t, server, token, "/api/v1/runner/tasks/suggest-owners", `{}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	rec = suggestRunnerOwners(t, server, token, `{}`)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestPlanningRunnerTokenOwnsTheDraftTask(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, _, planningToken := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NotNil(t, session.CanvasID)
	require.NotNil(t, session.DraftWorkOrderID)
	run, err := models.FindUnscopedCanvasRun(db, *session.CanvasRunID)
	require.NoError(t, err)
	event := support.EmitCanvasEventForNode(t, *session.CanvasID, "start", "default", nil)
	execution := createExecutionForCanvasRun(t, run, event.ID, "start")
	ctx := core.ExecutionContext{
		ID: execution.ID, RunID: run.ID, WorkflowID: session.CanvasID.String(),
		OrganizationID: r.Organization.ID.String(), NodeID: "start", BaseURL: "http://app.test",
	}
	env := runner.AttachRunnerEnv(ctx, []runner.TaskEnvironmentVariable{
		{Name: runner.EnvSuperplanePlanningID, Value: session.ID.String()},
		{Name: runner.EnvSuperplaneRunToken, Value: planningToken},
	}, 60)
	token := runnerTokenFrom(env)
	require.NotEmpty(t, token)
	scope, err := runner.ParseRunnerToken(jwt.NewSigner("test"), token)
	require.NoError(t, err)
	assert.Equal(t, runner.RunnerFlowTask, scope.Flow)
	assert.Equal(t, uuid.Nil, scope.PlanningSessionID)

	owner := mustTaskOwnerMember(t, r, "planning-dev")
	rec := suggestRunnerOwners(t, server, token, `{"paths":["pkg/payments"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assertAssignedOwner(t, assignRunnerOwner(t, server, token, `{"user":"planning-dev","reason":"Owns pkg/payments."}`), owner.ID)
	factory, err := models.FindFactory(db, session.OrganizationID, session.FactoryID)
	require.NoError(t, err)
	draft, err := factory.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)
	assert.Contains(t, draft.AssigneeIDs(), owner.ID)
	scope.Flow = runner.RunnerFlowPlanning
	scope.PlanningSessionID = session.ID
	scope.WorkOrderID = uuid.Nil
	legacy, err := runner.MintRunnerToken(jwt.NewSigner("test"), *scope, time.Minute)
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, suggestRunnerOwners(t, server, legacy, `{}`).Code)
	assertAssignedOwner(t, assignRunnerOwner(t, server, legacy, `{"user":"planning-dev","reason":"Owns pkg/payments."}`), owner.ID)

	require.NoError(t, db.Model(session).Update("state", models.PlanningSessionStateEnded).Error)
	assert.Equal(t, http.StatusForbidden, suggestRunnerOwners(t, server, legacy, `{}`).Code)
	assert.True(t, runner.HasRunnerToken(runner.AttachRunnerEnv(ctx, env, 60)))
}

// everyGlobalRunnerTool lists the tools that every run receives.
var everyGlobalRunnerTool = []string{
	"list_members", "assign_task_owner", "suggest_task_owner", "list_tasks", "get_task", "create_task", "close_task",
	"list_checks", "add_checks", "remove_checks",
	"list_artifacts", "get_artifact", "add_artifact", "remove_artifact",
}

func globalRunnerToolsWith(tools ...string) []string {
	base := append(append([]string{}, everyGlobalRunnerTool...), tools...)
	return append(base, "ask_user", "post_message", "list_automations")
}

func listRunnerTools(t *testing.T, server *Server, token string) []string {
	t.Helper()
	rec := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tools", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Tools []string `json:"tools"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	return body.Tools
}

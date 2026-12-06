package public

import (
	"github.com/superplanehq/superplane/pkg/jwt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

// Exercise the real MCP transport, authorization, event creation, and prompt resolution.
// Retries must not create duplicate work or modify the reusable automation.
func TestTaskAssistantDelegatesAnAutomationOverStdio(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	server, session, factory, planningToken := mustPlanningRunnerSession(t, r)
	require.NoError(t, db.Model(session).Update("kind", models.PlanningSessionKindTaskAssistant).Error)
	run, err := models.FindUnscopedCanvasRun(db, *session.CanvasRunID)
	require.NoError(t, err)
	event := support.EmitCanvasEventForNode(t, *session.CanvasID, "start", "default", nil)
	execution := createExecutionForCanvasRun(t, run, event.ID, "start")
	ctx := core.ExecutionContext{ID: execution.ID, RunID: run.ID, WorkflowID: session.CanvasID.String(), OrganizationID: r.Organization.ID.String(), NodeID: "start", BaseURL: "http://app.test"}
	env := runner.AttachRunnerEnv(ctx, []runner.TaskEnvironmentVariable{
		{Name: runner.EnvSuperplanePlanningID, Value: session.ID.String()},
		{Name: runner.EnvSuperplaneRunToken, Value: planningToken},
		{Name: runner.EnvSuperplanePlanningSessionKind, Value: models.PlanningSessionKindTaskAssistant},
	}, 60)
	token := runnerTokenFrom(env)
	mcp := startGlobalMCP(t, server, token, runner.AppendGlobalMCP(env, nil))
	config := map[string]any{"steps": []any{map[string]any{"type": "prompt", "name": "Plan", "prompt": "Produce a plan."}, map[string]any{"type": "bash", "name": "Check", "command": "pwd"}}}
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: "on-task", Type: models.NodeTypeTrigger, Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "onRun"}}), Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(models.FactoryAppTemplateCustomAutomationID, 1))},
		{NodeID: "agent", Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "runnerClaudeCode"}}), Configuration: datatypes.NewJSONType(config)},
	}, nil)
	require.NoError(t, db.Model(canvas).Updates(map[string]any{"factory_id": factory.ID, "column_key": models.CanvasColumnKeyBacklog}).Error)
	listed := mcp.call("list_automations", map[string]any{})["automations"].([]any)
	assert.Contains(t, fieldValues(listed, "id"), canvas.ID.String())
	instructions := "Revise the acceptance criteria. Keep literal {{ not_an_expression }}."
	args := map[string]any{"automation_id": canvas.ID.String(), "instructions": instructions, "request_id": "revise-plan-1"}
	started := mcp.call("run_automation", args)
	assert.Equal(t, started["run_id"], mcp.call("run_automation", args)["run_id"])
	args["instructions"] = "Different request"
	assert.Contains(t, mcp.callError("run_automation", args), "request_id")
	childID := uuid.MustParse(started["run_id"].(string))
	resolved, err := contexts.NewNodeConfigurationBuilder(db, canvas.ID).WithNodeID("agent").WithRunID(childID).Build(config)
	require.NoError(t, err)
	steps := resolved["steps"].([]any)
	assert.Contains(t, steps[0].(map[string]any)["prompt"], instructions)
	assert.Equal(t, "pwd", steps[1].(map[string]any)["command"])
	node, err := models.FindCanvasNode(db, canvas.ID, "agent")
	require.NoError(t, err)
	assert.Equal(t, config, node.Configuration.Data())
	order, err := factory.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateDraft, order.State)
	history := mcp.call("list_automation_runs", map[string]any{})["runs"].([]any)
	assert.Contains(t, fieldValues(history, "id"), childID.String())
	other, err := factory.CreateWorkOrder(db, "Unrelated task", "", &r.User, nil, nil)
	require.NoError(t, err)
	otherRuns, err := other.ListRuns(db)
	require.NoError(t, err)
	assert.Empty(t, otherRuns)
	foreignFactory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("foreign"), "", "")
	require.NoError(t, err)
	foreignCanvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, foreignFactory.ID, "Foreign", "start")
	args["automation_id"] = foreignCanvas.ID.String()
	assert.Contains(t, mcp.callError("run_automation", args), "workspace")
	assert.NotContains(t, fieldValues(mcp.call("list_automations", map[string]any{})["automations"].([]any), "id"), foreignCanvas.ID.String())
	// Rerunning a Backlog automation after the task has started must not move it back.
	require.NoError(t, db.Model(order).Update("state", models.FactoryWorkOrderStateOpen).Error)
	args["automation_id"] = canvas.ID.String()
	args["request_id"] = "revision-after-start"
	later := mcp.call("run_automation", args)
	assert.NotEqual(t, started["run_id"], later["run_id"])
	reloaded, err := factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateOpen, reloaded.State)
	dispatches, err := models.ListWorkOrderLineDispatchesByWorkOrderIDs(db, []uuid.UUID{order.ID})
	require.NoError(t, err)
	assert.Empty(t, dispatches[order.ID])
	// Custom columns use on-run and task() rather than the Backlog trigger payload.
	stageConfig := map[string]any{"steps": []any{map[string]any{"type": "prompt", "prompt": "Review {{ task().id }}"}}}
	stageCanvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: "on-run", Type: models.NodeTypeTrigger, Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "onRun"}}), Metadata: datatypes.NewJSONType(models.FactoryAppTemplateMetadata(models.FactoryAppTemplateCustomAutomationID, 1))},
		{NodeID: "agent", Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "runnerClaudeCode"}}), Configuration: datatypes.NewJSONType(stageConfig)},
	}, nil)
	require.NoError(t, db.Model(stageCanvas).Updates(map[string]any{"factory_id": factory.ID, "column_key": "custom-review"}).Error)
	stageStarted := mcp.call("run_automation", map[string]any{"automation_id": stageCanvas.ID.String(), "instructions": "Check the deliverable.", "request_id": "custom-review"})
	stageRunID := uuid.MustParse(stageStarted["run_id"].(string))
	stageRoots, err := models.ListRootEventsForRuns(db, stageCanvas.ID, []uuid.UUID{stageRunID})
	require.NoError(t, err)
	stageRoot := stageRoots[stageRunID]
	stageRun, err := models.FindUnscopedCanvasRun(db, stageRunID)
	require.NoError(t, err)
	stageResolved, err := contexts.NewNodeConfigurationBuilder(db, stageCanvas.ID).WithNodeID("agent").WithRunID(stageRunID).WithRootEvent(&stageRoot.ID).Build(stageConfig)
	require.NoError(t, err)
	assert.Contains(t, stageResolved["steps"].([]any)[0].(map[string]any)["prompt"], order.ID.String())
	createExecutionForCanvasRun(t, stageRun, stageRoot.ID, "agent")
	stageScope, err := runner.ResolveArtifactRunContext(db, stageRunID)
	require.NoError(t, err)
	assert.Equal(t, order.ID, stageScope.WorkOrderID)
	dispatches, err = models.ListWorkOrderLineDispatchesByWorkOrderIDs(db, []uuid.UUID{order.ID})
	require.NoError(t, err)
	assert.Empty(t, dispatches[order.ID])
	args["automation_id"] = session.CanvasID.String()
	assert.Contains(t, mcp.callError("run_automation", args), "custom")
	// The same signed execution cannot delegate after its session ends.
	require.NoError(t, db.Model(session).Update("state", models.PlanningSessionStateEnded).Error)
	rec := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/automations", "")
	assert.NotEqual(t, http.StatusOK, rec.Code)
}

func TestAutomationToolsRejectNonAssistantRuns(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, _ := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	env := runner.AttachRunnerEnv(ctx, nil, 60)
	token := runnerTokenFrom(env)
	require.NotEmpty(t, token)
	assert.NotContains(t, listRunnerTools(t, server, token), "run_automation")
	forgedEnv := runner.AttachRunnerEnv(ctx, []runner.TaskEnvironmentVariable{{Name: runner.EnvSuperplanePlanningSessionKind, Value: models.PlanningSessionKindTaskAssistant}}, 60)
	assert.Empty(t, runnerTokenFrom(forgedEnv), "an environment flag cannot grant assistant privileges")
	scope, err := runner.ParseRunnerToken(jwt.NewSigner("test"), token)
	require.NoError(t, err)
	scope.Scopes = append(scope.Scopes, runner.ScopeAutomationsRead, runner.ScopeAutomationsRun)
	token, err = runner.MintRunnerToken(jwt.NewSigner("test"), *scope, time.Minute)
	require.NoError(t, err)
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/runner/automations"},
		{http.MethodGet, "/api/v1/runner/task/automation-runs"},
		{http.MethodPost, "/api/v1/runner/task/automation-runs"},
	} {
		rec := runnerRequest(t, server, route.method, token, route.path, "{}")
		assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	}
}

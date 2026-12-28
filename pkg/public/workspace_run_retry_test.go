package public

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/encoding/protojson"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestRetryWorkspaceRunGateway(t *testing.T) {
	r := support.Setup(t)
	server, account, cookie := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureFactories))
	workspace, err := models.CreateFactory(db, orgID, "Retry workspace", "", "RETRY")
	require.NoError(t, err)
	other, err := models.CreateFactory(db, orgID, "Other workspace", "", "OTHER")
	require.NoError(t, err)
	canvas, trigger := support.CreateFactoryAppWithOnRunTrigger(t, r, workspace.ID, "Retry automation", "start")
	event := support.EmitCanvasEventForNode(t, canvas.ID, trigger, "original", nil)
	name := "Original input"
	lineage := support.EmitCanvasEventForNode(t, canvas.ID, trigger, "earlier", nil).RunID
	require.NoError(t, db.Model(event).Updates(map[string]any{"custom_name": name, "source_run_id": lineage}).Error)
	order, err := workspace.CreateWorkOrder(db, "Retry task", "", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := workspace.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: trigger}})
	require.NoError(t, err)
	var step *models.FactoryLineStepResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := order.TransitionOnDispatch(tx, &r.User); err != nil {
			return err
		}
		var err error
		_, step, err = line.Dispatch(tx, order)
		return err
	}))
	post := func(workspace, runID string, organization uuid.UUID, scope string) *httptest.ResponseRecorder {
		t.Helper()
		params := requestParams{method: http.MethodPost, path: "/api/v1/factories/" + workspace + "/stage-runs/" + runID + "/retry",
			headers: map[string]string{"x-organization-id": organization.String()}}
		if scope == "" {
			params.authCookie = cookie
		} else {
			params.authToken, err = server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
				Subject: r.User.String(), OrgID: orgID.String(), Purpose: "run-retry-test", Scopes: []string{scope},
			}, time.Hour)
			require.NoError(t, err)
		}
		return execRequest(server, params)
	}
	check := func(w *httptest.ResponseRecorder, code int, text string) {
		t.Helper()
		require.Equal(t, code, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), text)
	}
	check(post(workspace.Key, "invalid-run-id", orgID, "canvases:update"), http.StatusBadRequest, "invalid run id")
	denied := post(workspace.Key, event.RunID.String(), orgID, "work_orders:update")
	check(denied, http.StatusNotFound, "Not found")
	for _, missing := range []*httptest.ResponseRecorder{
		post("MISS", event.RunID.String(), orgID, "work_orders:update"),
		post(workspace.Key, uuid.NewString(), orgID, "work_orders:update"),
	} {
		require.Equal(t, denied.Code, missing.Code)
		require.JSONEq(t, denied.Body.String(), missing.Body.String())
	}
	check(post(workspace.Key, step.Run.ID.String(), orgID, "canvases:update"), http.StatusNotFound, "Not found")
	check(post(workspace.Key, step.Run.ID.String(), orgID, "work_orders:update"), http.StatusBadRequest, "run is active")
	check(post(workspace.Key, event.RunID.String(), orgID, "canvases:update:"+uuid.NewString()), http.StatusNotFound, "Not found")
	check(post(other.Key, event.RunID.String(), orgID, ""), http.StatusNotFound, "Not found")
	foreign := support.CreateOrganization(t, r, r.User)
	member, err := models.CreateUser(foreign.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), models.RoleOrgAdmin, foreign.ID.String(), models.DomainTypeOrganization))
	check(post(workspace.ID.String(), event.RunID.String(), foreign.ID, ""), http.StatusNotFound, "Not found")
	check(post(workspace.Key, event.RunID.String(), orgID, ""), http.StatusBadRequest, "run is active")

	original, err := models.FindCanvasRunInTransaction(db, canvas.ID, event.RunID)
	require.NoError(t, err)
	finished := map[string]any{"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultPassed}
	require.NoError(t, db.Model(original).Updates(finished).Error)
	child := &models.CanvasRun{WorkflowID: canvas.ID, VersionID: original.VersionID, NodeID: trigger, ParentRunID: &original.ID, State: models.CanvasRunStateFinished, Result: models.CanvasRunResultFailed}
	require.NoError(t, db.Create(child).Error)
	planning := datatypes.NewJSONType(models.FactoryRunContext{FactoryID: workspace.ID.String(), PlanningSession: true})
	require.NoError(t, db.Model(original).Update("factory_context", planning).Error)
	check(post(workspace.Key, original.ID.String(), orgID, ""), http.StatusBadRequest, "Restart planning from the task")
	require.NoError(t, db.Model(original).Update("factory_context", datatypes.NewJSONType(models.FactoryRunContext{FactoryID: workspace.ID.String()})).Error)
	check(post(workspace.Key, child.ID.String(), orgID, ""), http.StatusBadRequest, "Retry an eligible parent run")

	backlog := support.EmitCanvasEventForNode(t, canvas.ID, trigger, "backlog", nil)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", backlog.RunID).Updates(map[string]any{
		"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultFailed,
	}).Error)
	// A Backlog custom automation records this link before the task moves to Implement.
	require.NoError(t, order.RecordRefinementRun(db, backlog.RunID))
	check(post(workspace.Key, backlog.RunID.String(), orgID, ""), http.StatusBadRequest, "Use the task action")
	var count int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", canvas.ID).Count(&count).Error)
	require.EqualValues(t, 5, count)

	// A task created as an output does not make the original invocation task-bound.
	_, err = workspace.CreateWorkOrder(db, "Task created by the run", "", &r.User, nil, &original.ID)
	require.NoError(t, err)
	response := post(workspace.Key, original.ID.String(), orgID, "canvases:update:"+canvas.ID.String())
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var receipt pb.RetryFactoryStageRunResponse
	require.NoError(t, protojson.Unmarshal(response.Body.Bytes(), &receipt))
	require.Equal(t, original.ID.String(), receipt.RetriedRunId)
	require.Empty(t, receipt.QueueItemId)
	require.NotEqual(t, original.ID.String(), receipt.RunId)
	require.Contains(t, receipt.Link, "stageRunExact="+receipt.RunId)
	replacement, err := models.FindCanvasRunInTransaction(db, canvas.ID, uuid.MustParse(receipt.RunId))
	require.NoError(t, err)
	replayed, err := replacement.RootEvent(db)
	require.NoError(t, err)
	require.Equal(t, event.Data.Data(), replayed.Data.Data())
	require.Equal(t, event.Channel, replayed.Channel)
	require.Equal(t, &name, replayed.CustomName)
	require.Equal(t, &lineage, replayed.SourceRunID)

	require.NoError(t, db.Model(step.Run).Updates(map[string]any{
		"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultFailed,
	}).Error)
	require.NoError(t, step.Execution.MarkFinished(db, models.CanvasRunResultFailed))
	response = post(workspace.Key, step.Run.ID.String(), orgID, "work_orders:update")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var stepReceipt pb.RetryFactoryStageRunResponse
	require.NoError(t, protojson.Unmarshal(response.Body.Bytes(), &stepReceipt))
	retriedStep, err := models.FindWorkOrderExecutionByRunID(db, uuid.MustParse(stepReceipt.GetRunId()))
	require.NoError(t, err)
	require.NotEqual(t, step.Execution.ID, retriedStep.ID)
	require.Equal(t, step.Execution.LineDispatchID, retriedStep.LineDispatchID)
}

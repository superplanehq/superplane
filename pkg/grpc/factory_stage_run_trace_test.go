package grpc

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

func TestFactoryStageRunTraceScopesOptionalIDs(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	workspace, err := models.CreateFactory(db, orgID, support.RandomName("workspace"), "", "TRCE")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, orgID, r.User, []models.CanvasNode{{NodeID: "trigger", Type: models.NodeTypeTrigger}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", workspace.ID).Error)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)
	order, err := workspace.CreateWorkOrder(db, "Historical task", "", &r.User, nil, &event.RunID)
	require.NoError(t, err)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, "trigger", event.ID, event.ID)
	require.NoError(t, db.Model(execution).Update("run_id", event.RunID).Error)
	execution.RunID = event.RunID
	require.NoError(t, contexts.NewExecutionStateContext(db, execution, nil).Emit("failed", "runnerBash.finished", []any{
		map[string]any{"status": "failed", "error": "runner task was lost", "result": "full result"},
	}))
	finished := *execution.UpdatedAt
	require.NoError(t, db.Model(execution).UpdateColumn("updated_at", finished.Add(time.Hour)).Error)
	require.NoError(t, db.Model(canvas).Update("deleted_at", time.Now()).Error)

	fleet := models.RunnerFleet{ID: uuid.New(), ScopeType: models.RunnerFleetScopeOrganization, ScopeID: &orgID, Slug: "trace-fleet", RunnerVersion: "dev"}
	require.NoError(t, db.Create(&fleet).Error)
	runner := models.Runner{ID: uuid.New(), FleetID: fleet.ID, State: models.RunnerStateIdle, RunnerVersion: "dev"}
	require.NoError(t, db.Create(&runner).Error)
	runnerTask := models.RunnerTask{ID: uuid.New(), OrganizationID: orgID, FleetID: fleet.ID, RunnerID: &runner.ID, Backend: models.RunnerTaskBackendLegacy, State: models.RunnerTaskStateSucceeded}
	require.NoError(t, db.Create(&runnerTask).Error)
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, canvas.ID, "trigger", execution.ID, "task_id", runnerTask.ID.String()))

	service := NewFactoryService(r.Registry, r.Encryptor, r.AuthService, "")
	ctx := context.WithValue(t.Context(), authorization.OrganizationContextKey, orgID.String())
	admin := metadata.NewIncomingContext(ctx, metadata.Pairs("x-user-id", r.User.String()))
	restricted := metadata.NewIncomingContext(ctx, metadata.Pairs("x-user-id", r.User.String(), authentication.TokenScopesMetadataKey, `["canvases:read"]`))
	req := &pb.DescribeFactoryStageRunRequest{FactoryId: workspace.Key, RunId: event.RunID.String(), IncludeTrace: true}

	trace, err := service.DescribeFactoryStageRun(admin, req)
	require.NoError(t, err)
	require.Empty(t, trace.GetRun().GetStageKey())
	require.Equal(t, orgID.String(), trace.GetTrace().GetOrganizationId())
	require.Equal(t, workspace.ID.String(), trace.GetTrace().GetWorkspaceId())
	require.Equal(t, []string{order.ID.String()}, trace.GetTrace().GetTaskIds())
	require.Len(t, trace.GetTrace().GetAttempts(), 1)
	require.Equal(t, runnerTask.ID.String(), trace.GetTrace().GetAttempts()[0].GetRunnerTaskId())
	require.Equal(t, runner.ID.String(), trace.GetTrace().GetAttempts()[0].GetRunnerId())
	require.Equal(t, fleet.Slug, trace.GetTrace().GetAttempts()[0].GetFleetId())

	trace, err = service.DescribeFactoryStageRun(restricted, req)
	require.NoError(t, err)
	require.Equal(t, event.RunID.String(), trace.GetRun().GetRun().GetId())
	require.Equal(t, canvas.ID.String(), trace.GetRun().GetRun().GetCanvasId())
	require.Len(t, trace.GetTrace().GetAttempts(), 1)
	require.Equal(t, execution.ID.String(), trace.GetTrace().GetAttempts()[0].GetExecutionId())
	require.Equal(t, "failed", trace.GetTrace().GetAttempts()[0].GetCompletionStatus())
	require.Equal(t, "runner task was lost", trace.GetTrace().GetAttempts()[0].GetFailureMessage())
	require.WithinDuration(t, finished, trace.GetTrace().GetAttempts()[0].GetFinishedAt().AsTime(), time.Microsecond)
	require.Empty(t, trace.GetTrace().GetAttempts()[0].GetRunnerTaskId())
	require.Empty(t, trace.GetTrace().GetTaskIds())
	require.Empty(t, trace.GetRun().GetCreatedTasks())
	require.Nil(t, trace.GetRun().GetRun().GetTask())
	history, err := service.ListFactoryStageRuns(restricted, &pb.ListFactoryStageRunsRequest{FactoryId: workspace.Key, WorkspaceHistory: true})
	require.NoError(t, err)
	require.Equal(t, workspace.ID.String(), history.GetWorkspaceId())
	require.Len(t, history.GetRuns(), 1)
	require.Equal(t, event.RunID.String(), history.GetRuns()[0].GetRun().GetId())
	require.Empty(t, history.GetRuns()[0].GetStageKey())
	board, err := service.ListFactoryStageRuns(restricted, &pb.ListFactoryStageRunsRequest{FactoryId: workspace.Key})
	require.NoError(t, err)
	require.Empty(t, board.GetRuns())
	_, err = service.ListFactoryStageRuns(restricted, &pb.ListFactoryStageRunsRequest{FactoryId: workspace.ID.String(), WorkOrderId: order.ID.String(), TaskHistory: true})
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))

	require.NoError(t, runner.Terminate(db, "Test fleet deletion"))
	require.NoError(t, fleet.DeleteOrganizationFleet(db))
	replacement := models.RunnerFleet{ID: uuid.New(), ScopeType: fleet.ScopeType, ScopeID: &orgID, Slug: fleet.Slug, RunnerVersion: fleet.RunnerVersion}
	require.NoError(t, db.Create(&replacement).Error)
	trace, err = service.DescribeFactoryStageRun(admin, req)
	require.NoError(t, err)
	require.Equal(t, runnerTask.ID.String(), trace.GetTrace().GetAttempts()[0].GetRunnerTaskId())
	require.Empty(t, trace.GetTrace().GetAttempts()[0].GetFleetId())

	other := support.CreateOrganization(t, r, r.User)
	otherCtx := context.WithValue(admin, authorization.OrganizationContextKey, other.ID.String())
	_, err = service.DescribeFactoryStageRun(otherCtx, req)
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))
	foreignTask := models.RunnerTask{ID: uuid.New(), OrganizationID: other.ID, FleetID: fleet.ID, Backend: models.RunnerTaskBackendLegacy, State: models.RunnerTaskStateSucceeded}
	require.NoError(t, db.Create(&foreignTask).Error)
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, canvas.ID, "trigger", execution.ID, "task_id", foreignTask.ID.String()))
	trace, err = service.DescribeFactoryStageRun(admin, req)
	require.NoError(t, err)
	require.Equal(t, execution.ID.String(), trace.GetTrace().GetAttempts()[0].GetExecutionId())
	require.Empty(t, trace.GetTrace().GetAttempts()[0].GetRunnerTaskId())
}

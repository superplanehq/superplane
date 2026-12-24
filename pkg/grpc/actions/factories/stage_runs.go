package factories

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/models"
	canvaspb "github.com/superplanehq/superplane/pkg/protos/canvases"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func ListFactoryStageRuns(ctx context.Context, organizationID string, req *pb.ListFactoryStageRunsRequest) (*pb.ListFactoryStageRunsResponse, error) {
	db, factory, err := stageRunFactory(ctx, organizationID, req.FactoryId, req.LineId)
	if err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"", "all", "active", "queued", "running", "cancelling", "completed", "failed", "cancelled"}, req.Status) {
		return nil, factoryErrorToStatus(invalidArgument("invalid run status"), "failed to list stage runs")
	}
	if req.AutomationId != "" {
		if _, err := uuid.Parse(req.AutomationId); err != nil {
			return nil, factoryErrorToStatus(invalidArgument("invalid automation id"), "failed to list stage runs")
		}
	}
	workOrderID, err := stageRunWorkOrder(db, factory, req.WorkOrderId)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list stage runs")
	}
	limit := min(int(req.Limit), 100)
	if limit <= 0 {
		limit = 50
	}
	filters := models.FactoryStageRunFilters{FactoryID: factory.ID, LineID: req.LineId, StageKey: req.StageKey, AutomationID: req.AutomationId, Status: req.Status, Search: strings.TrimSpace(req.Search), Cursor: req.Cursor, Limit: limit, WorkOrderID: workOrderID}
	runs, count, cursor, err := models.ListFactoryStageRuns(db, filters)
	if err != nil {
		if errors.Is(err, models.ErrFactoryStageRunCursor) {
			err = invalidArgument(err.Error())
		}
		return nil, factoryErrorToStatus(err, "failed to list stage runs")
	}
	var serialized []*pb.FactoryStageRun
	if workOrderID == uuid.Nil {
		serialized, err = serializeStageRuns(db, factory, runs)
	} else {
		serialized, err = serializeTaskStageRuns(db, factory, runs)
	}
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load stage run results")
	}
	automations, err := models.ListFactoryStageRunAutomations(db, filters)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load stage automations")
	}
	response := &pb.ListFactoryStageRunsResponse{Runs: serialized, TotalCount: uint32(count), NextCursor: cursor}
	for _, automation := range automations {
		response.Automations = append(response.Automations, &pb.FactoryStageRunAutomation{Id: automation.ID.String(), Name: automation.Name})
	}
	return response, nil
}

func ListFactoryStageRunSummaries(ctx context.Context, organizationID string, req *pb.ListFactoryStageRunSummariesRequest) (*pb.ListFactoryStageRunSummariesResponse, error) {
	db, factory, err := stageRunFactory(ctx, organizationID, req.FactoryId, req.LineId)
	if err != nil {
		return nil, err
	}
	active, err := models.ListFactoryStageActiveRuns(db, factory.ID, req.LineId)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load active runs")
	}
	runs := make([]models.CanvasRun, len(active))
	for i := range active {
		runs[i] = active[i].CanvasRun
	}
	serialized, err := serializeStageRuns(db, factory, runs)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load active run results")
	}
	response := &pb.ListFactoryStageRunSummariesResponse{}
	stages := map[string]*pb.FactoryStageRunSummary{}
	for i, run := range serialized {
		stage := stages[run.StageKey]
		if stage == nil {
			stage = &pb.FactoryStageRunSummary{StageKey: run.StageKey, ActiveCount: uint32(active[i].ActiveCount)}
			stages[run.StageKey] = stage
			response.Stages = append(response.Stages, stage)
		}
		stage.Runs = append(stage.Runs, run)
	}
	return response, nil
}

func DescribeFactoryStageRun(ctx context.Context, organizationID string, req *pb.DescribeFactoryStageRunRequest) (*pb.DescribeFactoryStageRunResponse, error) {
	db, factory, err := stageRunFactory(ctx, organizationID, req.FactoryId, "")
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(req.RunId)
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("invalid run id"), "failed to load stage run")
	}
	if req.IncludeQueued {
		// Read the queue first: admission deletes the item and creates the run in one transaction.
		item, err := models.FindFactoryWorkOrderQueueItem(db, factory.ID, id)
		if err == nil {
			return &pb.DescribeFactoryStageRunResponse{QueuedAutomationId: item.AppID.String()}, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, factoryErrorToStatus(err, "failed to load queued automation")
		}
	}
	run, err := models.FindFactoryStageRun(db, factory.ID, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		run, err = models.FactoryRunForNotification(db, id)
		if err == nil && run == nil {
			run, err = models.FindUnscopedCanvasRun(db, id)
			if err == nil {
				canvas, findErr := models.FindCanvasInTransaction(db.Unscoped(), factory.OrganizationID, run.WorkflowID)
				if findErr != nil {
					err = findErr
				} else if canvas.FactoryID == nil || *canvas.FactoryID != factory.ID {
					err = gorm.ErrRecordNotFound
				} else {
					// A direct historical link can show facts without inventing a stage for the history index.
					snapshot := datatypes.NewJSONType(models.FactoryRunContext{FactoryID: factory.ID.String(), AutomationName: canvas.Name, Trigger: "Unknown"})
					run.FactoryContext = &snapshot
				}
			}
		}
		if err == nil && (run == nil || run.FactoryContext.Data().FactoryID != factory.ID.String()) {
			err = gorm.ErrRecordNotFound
		}
	}
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load stage run")
	}
	serialized, err := serializeStageRuns(db, factory, []models.CanvasRun{*run})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load stage run results")
	}
	canvas, err := models.FindCanvasInTransaction(db.Unscoped(), factory.OrganizationID, run.WorkflowID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load run automation")
	}
	detail, err := canvases.DescribeRun(ctx, db, canvas, run.ID.String(), true)
	if err != nil {
		return nil, err
	}
	serialized[0].Run = detail.Run
	return &pb.DescribeFactoryStageRunResponse{Run: serialized[0]}, nil
}

func stageRunFactory(ctx context.Context, organizationID, factoryID, lineID string) (*gorm.DB, *models.Factory, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, nil, factoryErrorToStatus(err, "failed to load stage runs")
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, factoryID)
	if err != nil {
		return nil, nil, factoryErrorToStatus(err, "failed to load stage runs")
	}
	if lineID != "" {
		id, err := uuid.Parse(lineID)
		if err != nil {
			return nil, nil, factoryErrorToStatus(invalidArgument("invalid line id"), "failed to load stage runs")
		}
		if _, err := factory.FindLine(db, id); err != nil {
			return nil, nil, factoryErrorToStatus(err, "failed to load stage runs")
		}
	}
	return db, factory, nil
}

func stageRunWorkOrder(db *gorm.DB, factory *models.Factory, workOrderID string) (uuid.UUID, error) {
	if workOrderID == "" {
		return uuid.Nil, nil
	}
	id, err := uuid.Parse(workOrderID)
	if err != nil {
		return uuid.Nil, invalidArgument("invalid task id")
	}
	if _, err := factory.FindWorkOrder(db, id); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

func serializeStageRuns(db *gorm.DB, factory *models.Factory, runs []models.CanvasRun) ([]*pb.FactoryStageRun, error) {
	return serializeStageRunsWithEvents(db, factory, runs, false)
}

// Task run rows label each delivery with its root event name and link the
// GitHub comment that the run posted.
func serializeTaskStageRuns(db *gorm.DB, factory *models.Factory, runs []models.CanvasRun) ([]*pb.FactoryStageRun, error) {
	serialized, err := serializeStageRunsWithEvents(db, factory, runs, true)
	if err != nil {
		return nil, err
	}
	return serialized, attachGitHubComments(db, serialized)
}

func serializeStageRunsWithEvents(db *gorm.DB, factory *models.Factory, runs []models.CanvasRun, withRootEvents bool) ([]*pb.FactoryStageRun, error) {
	groups := map[uuid.UUID][]models.CanvasRun{}
	for _, run := range runs {
		groups[run.WorkflowID] = append(groups[run.WorkflowID], run)
	}
	byID := map[string]*canvaspb.CanvasRun{}
	for canvasID, group := range groups {
		ids := make([]uuid.UUID, len(group))
		for i := range group {
			ids[i] = group[i].ID
		}
		executions, err := models.ListExecutionsForRunsInTransaction(db, canvasID, ids)
		if err != nil {
			return nil, err
		}
		byRun := map[string][]models.CanvasNodeExecution{}
		for _, execution := range executions {
			byRun[execution.RunID.String()] = append(byRun[execution.RunID.String()], execution)
		}
		var rootEvents map[string]models.CanvasEvent
		if withRootEvents {
			events, err := models.ListRootEventsForRuns(db, canvasID, ids)
			if err != nil {
				return nil, err
			}
			rootEvents = make(map[string]models.CanvasEvent, len(events))
			for runID, event := range events {
				rootEvents[runID.String()] = event
			}
		}
		serialized, err := canvases.SerializeCanvasRuns(db, group, rootEvents, byRun, nil, nil, nil)
		if err != nil {
			return nil, err
		}
		for _, run := range serialized {
			byID[run.Id] = run
		}
	}
	tasks, err := models.ListFactoryStageRunTasks(db, factory.ID, runs)
	if err != nil {
		return nil, err
	}
	tasksByRun := map[string][]*pb.FactoryStageRunTask{}
	for _, task := range tasks {
		key := task.InvocationID.String()
		tasksByRun[key] = append(tasksByRun[key], &pb.FactoryStageRunTask{Id: task.ID.String(), Key: factory.WorkOrderKey(task.Number), Number: task.Number, Title: task.Title, StageKey: task.StageKey, CreatedAt: timestamppb.New(task.CreatedAt)})
	}
	result := make([]*pb.FactoryStageRun, 0, len(runs))
	for _, run := range runs {
		context := run.FactoryContext.Data()
		serialized := byID[run.ID.String()]
		outcome, summary := stageRunTaskOutcome(serialized, context.TemplateID, tasksByRun[serialized.Id])
		result = append(result, &pb.FactoryStageRun{Run: serialized, AutomationName: context.AutomationName, StageKey: context.StageKey, StageName: context.StageName, Trigger: context.Trigger, InitiatorId: context.InitiatorID, InitiatorName: context.InitiatorName, CreatedTasks: tasksByRun[serialized.Id], TaskOutcome: outcome, OutcomeSummary: summary, Status: stageRunStatus(serialized), TemplateId: context.TemplateID, WorkOrderId: context.WorkOrderID})
	}
	return result, nil
}

func stageRunStatus(run *canvaspb.CanvasRun) string {
	if run.State == canvaspb.CanvasRun_STATE_PENDING {
		return "queued"
	}
	if run.State == canvaspb.CanvasRun_STATE_CANCELLING {
		return "cancelling"
	}
	if run.State == canvaspb.CanvasRun_STATE_STARTED {
		if len(run.Executions) == 0 {
			return "queued"
		}
		return "running"
	}
	switch run.Result {
	case canvaspb.CanvasRun_RESULT_PASSED:
		return "completed"
	case canvaspb.CanvasRun_RESULT_FAILED:
		return "failed"
	case canvaspb.CanvasRun_RESULT_CANCELLED:
		return "cancelled"
	default:
		return "unknown"
	}
}

func stageRunTaskOutcome(run *canvaspb.CanvasRun, templateID string, tasks []*pb.FactoryStageRunTask) (string, string) {
	if len(tasks) > 0 {
		return "created", ""
	}
	if run.State != canvaspb.CanvasRun_STATE_FINISHED || run.Result != canvaspb.CanvasRun_RESULT_PASSED {
		return "unknown", ""
	}
	last := map[string]*canvaspb.CanvasNodeExecutionRef{}
	for _, execution := range run.Executions {
		previous := last[execution.NodeId]
		if previous == nil || execution.GetCreatedAt().AsTime().After(previous.GetCreatedAt().AsTime()) {
			last[execution.NodeId] = execution
		}
	}
	for _, execution := range last {
		if execution.Result != canvaspb.CanvasNodeExecution_RESULT_PASSED || !slices.Equal(execution.OutputChannels, []string{"false"}) {
			continue
		}
		if templateID == "scheduled-intake" && execution.NodeId == "has-proposal" {
			return "no-task", "The scheduled review finished without proposing a task."
		}
		if strings.HasPrefix(templateID, "intake:") && execution.ComponentName == "if" {
			return "no-task", "This source event did not match the intake filters."
		}
	}
	return "unknown", ""
}

const githubIssueCommentComponent = "github.createIssueComment"

func attachGitHubComments(db *gorm.DB, runs []*pb.FactoryStageRun) error {
	runByExecution := map[uuid.UUID]*pb.FactoryStageRun{}
	ids := []uuid.UUID{}
	for _, run := range runs {
		for _, execution := range run.GetRun().GetExecutions() {
			if execution.ComponentName != githubIssueCommentComponent || execution.Result != canvaspb.CanvasNodeExecution_RESULT_PASSED {
				continue
			}
			id, err := uuid.Parse(execution.Id)
			if err != nil {
				continue
			}
			runByExecution[id] = run
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	events, err := models.ListCanvasEventsForExecutionsInTransaction(db, ids)
	if err != nil {
		return err
	}
	slices.SortFunc(events, func(a, b models.CanvasEvent) int { return eventTime(a).Compare(eventTime(b)) })
	for _, event := range events {
		run := runByExecution[*event.ExecutionID]
		url := githubCommentURL(event.Data.Data())
		if run.GithubCommentUrl != "" || url == "" {
			continue
		}
		run.GithubCommentUrl = url
		run.GithubCommentAt = timestamppb.New(eventTime(event))
	}
	return nil
}

func eventTime(event models.CanvasEvent) time.Time {
	if event.CreatedAt == nil {
		return time.Time{}
	}
	return *event.CreatedAt
}

func githubCommentURL(data any) string {
	event, _ := data.(map[string]any)
	payload, _ := event["data"].(map[string]any)
	url, _ := payload["html_url"].(string)
	if !strings.HasPrefix(url, "https://") {
		return ""
	}
	return url
}

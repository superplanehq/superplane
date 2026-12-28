package factories

import (
	"context"
	"slices"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	pbFiles "github.com/superplanehq/superplane/pkg/protos/files"
	"github.com/superplanehq/superplane/pkg/storedfiles"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"
)

func loadAndSerializeWorkOrder(ctx context.Context, factory *models.Factory, order *models.FactoryWorkOrder) (*pb.WorkOrder, error) {
	db := database.DB(ctx)
	workOrderIDs := []uuid.UUID{order.ID}
	numbers := map[uuid.UUID]int64{order.ID: order.Number}

	g, gctx := errgroup.WithContext(ctx)

	g.Go(func() error {
		return loadWorkOrderAssigneeUsers(db.WithContext(gctx), order)
	})

	var start *models.FactoryWorkOrderStart
	g.Go(func() error {
		var err error
		start, err = order.StartAttribution(db.WithContext(gctx))
		return err
	})

	var dispatchesByOrderID map[uuid.UUID][]models.FactoryWorkOrderLineDispatchRecord
	var modelsByExecution map[uuid.UUID][]string
	g.Go(func() error {
		var err error
		dispatchesByOrderID, err = models.ListWorkOrderLineDispatchesByWorkOrderIDs(db.WithContext(gctx), workOrderIDs)
		if err != nil {
			return err
		}
		modelsByExecution = loadModelsForDispatches(db.WithContext(gctx), dispatchesByOrderID)
		return nil
	})

	var creatorAutomations map[uuid.UUID]*factoryevents.AutomationRef
	g.Go(func() error {
		var err error
		creatorAutomations, err = models.ResolveFactoryWorkOrderCreatorAutomations(db.WithContext(gctx), []models.FactoryWorkOrder{*order})
		return err
	})

	var usageByOrder map[uuid.UUID]models.UsageTotals
	g.Go(func() error {
		var err error
		usageByOrder, err = models.SumUsageForWorkOrders(db.WithContext(gctx), workOrderIDs)
		return err
	})

	var byModel map[uuid.UUID][]models.UsageByModel
	var byMachineType map[uuid.UUID][]models.UsageByMachineType
	g.Go(func() error {
		byModel, byMachineType = loadWorkOrderUsageBreakdowns(db.WithContext(gctx), workOrderIDs)
		return nil
	})

	var pullRequestsByOrder map[uuid.UUID][]*pb.FactoryPullRequest
	g.Go(func() error {
		var err error
		pullRequestsByOrder, err = loadSerializedPullRequestsByWorkOrderIDs(gctx, db.WithContext(gctx), workOrderIDs, numbers)
		return err
	})

	var checksByOrder map[uuid.UUID][]models.FactoryWorkOrderCheck
	g.Go(func() error {
		var err error
		checksByOrder, err = models.ListChecksForWorkOrders(db.WithContext(gctx), workOrderIDs)
		return err
	})

	var planningByOrder map[uuid.UUID]*pb.PlanningSessionSummary
	g.Go(func() error {
		var err error
		planningByOrder, err = planningSessionSummariesByWorkOrder(db.WithContext(gctx), workOrderIDs)
		return err
	})

	var refinements []models.FactoryWorkOrderExecutionRecord
	g.Go(func() error {
		var err error
		refinements, err = order.ListRefinementAttempts(db.WithContext(gctx))
		return err
	})
	var attachedRuns []models.FactoryWorkOrderAttachedRunRecord
	g.Go(func() error {
		var err error
		attachedRuns, err = models.ListWorkOrderAttachedRuns(db.WithContext(gctx), order.ID)
		return err
	})

	if err := g.Wait(); err != nil {
		return nil, err
	}
	singleLine, err := loadWorkOrderBookendLine(db, factory, *order)
	if err != nil {
		return nil, err
	}

	// Recorded aliases use a fixed versioned id. Today's selectable list must
	// not change the model shown for a past dispatch or usage row.
	dispatches := resolveDispatchModelAliases(dispatchesByOrderID[order.ID])
	usageModels := resolveUsageModelAliases(byModel[order.ID])
	executionModels := resolveExecutionModelAliases(modelsByExecution)

	serialized, err := serializeWorkOrder(
		factory,
		order,
		dispatches,
		creatorAutomations[order.ID],
		workOrderUsageView{
			Totals:            usageByOrder[order.ID],
			ByModel:           usageModels,
			ByMachineType:     byMachineType[order.ID],
			ModelsByExecution: executionModels,
		},
	)
	if err != nil {
		return nil, err
	}
	serialized.CurrentStage = order.CurrentStageLabel(dispatches, singleLine)
	if start != nil {
		serialized.AutoStarted = start.Automatic
		serialized.StartedAt = timestamppb.New(start.StartedAt)
		if starter := start.User; starter != nil {
			serialized.StartedBy = &pb.UserRef{
				Id: starter.ID.String(), Name: starter.Name,
				Deleted: loadedMemberDeleted(starter), FormerMember: loadedMemberFormer(starter),
			}
		}
	}
	serialized.PullRequests = pullRequestsByOrder[order.ID]
	if err := attachWorkOrderFiles(ctx, db, serialized, order.ID); err != nil {
		return nil, err
	}
	checks, err := serializeChecks(checksByOrder[order.ID])
	if err != nil {
		return nil, err
	}
	serialized.Checks = checks
	serialized.PlanningSession = planningByOrder[order.ID]
	if serialized.PlanningSession != nil && order.State != models.FactoryWorkOrderStateDraft {
		serialized.PlanningSession.Survey = nil
	}
	serialized.AttachedRuns = serializeAttachedRuns(attachedRuns)
	for _, record := range refinements {
		attempt := serializeWorkOrderExecution(record, nil)
		attempt.State = serializeAttachedRunState(record.RunState)
		attempt.Request = &pb.WorkOrderExecutionStep{Name: record.StepName}
		setCursorRequest(attempt.Request, record.CursorChoices)
		serialized.RefinementRuns = append(serialized.RefinementRuns, attempt)
	}
	return serialized, nil
}

func serializeAttachedRuns(records []models.FactoryWorkOrderAttachedRunRecord) []*pb.WorkOrderExecution {
	result := make([]*pb.WorkOrderExecution, 0, len(records))
	for _, record := range records {
		item := &pb.WorkOrderExecution{
			Id:        record.RunID.String(),
			Step:      record.CanvasName,
			StepIndex: -1,
			State:     serializeAttachedRunState(record.RunState),
			Result:    serializeWorkOrderExecutionResult("", record.RunResult),
			CreatedAt: timestamppb.New(record.CreatedAt),
			UpdatedAt: timestamppb.New(record.UpdatedAt),
			Run:       &pb.WorkOrderExecution_RunRef{Id: record.RunID.String(), AppId: record.CanvasID.String(), AppName: record.CanvasName},
			StageKey:  record.StageKey,
		}
		if record.FinishedAt != nil {
			item.FinishedAt = timestamppb.New(*record.FinishedAt)
			item.DurationSeconds = int64(record.FinishedAt.Sub(record.CreatedAt).Seconds())
		}
		result = append(result, item)
	}
	return result
}

func serializeAttachedRunState(state string) pb.WorkOrderExecution_State {
	switch state {
	case models.CanvasRunStatePending:
		return pb.WorkOrderExecution_STATE_PENDING
	case models.CanvasRunStateStarted:
		return pb.WorkOrderExecution_STATE_STARTED
	case models.CanvasRunStateCancelling:
		return pb.WorkOrderExecution_STATE_CANCELLING
	case models.CanvasRunStateFinished:
		return pb.WorkOrderExecution_STATE_FINISHED
	default:
		return pb.WorkOrderExecution_STATE_UNKNOWN
	}
}

func workOrderIDs(orders []models.FactoryWorkOrder) []uuid.UUID {
	ids := make([]uuid.UUID, len(orders))
	for i := range orders {
		ids[i] = orders[i].ID
	}
	return ids
}

// A non-nil dispatch map preserves the membership fields already loaded by the list transaction.
func loadAndSerializeWorkOrders(ctx context.Context, factory *models.Factory, orders []models.FactoryWorkOrder, dispatchesByOrderID map[uuid.UUID][]models.FactoryWorkOrderLineDispatchRecord) ([]*pb.WorkOrderSummary, error) {
	if len(orders) == 0 {
		return nil, nil
	}

	workOrderIDs := workOrderIDs(orders)
	numbers := make(map[uuid.UUID]int64, len(orders))
	for i := range orders {
		numbers[orders[i].ID] = orders[i].Number
	}

	db := database.DB(ctx)
	g, gctx := errgroup.WithContext(ctx)

	if dispatchesByOrderID == nil {
		orderRefs := make([]*models.FactoryWorkOrder, len(orders))
		for i := range orders {
			orderRefs[i] = &orders[i]
		}
		if err := loadWorkOrderAssigneeUsers(db, orderRefs...); err != nil {
			return nil, err
		}
		g.Go(func() error {
			var err error
			dispatchesByOrderID, err = models.ListWorkOrderLineDispatchesByWorkOrderIDs(db.WithContext(gctx), workOrderIDs)
			return err
		})
	}

	var creatorAutomations map[uuid.UUID]*factoryevents.AutomationRef
	g.Go(func() error {
		var err error
		creatorAutomations, err = models.ResolveFactoryWorkOrderCreatorAutomations(db.WithContext(gctx), orders)
		return err
	})

	var usageByOrder map[uuid.UUID]models.UsageTotals
	g.Go(func() error {
		var err error
		usageByOrder, err = models.SumUsageForWorkOrders(db.WithContext(gctx), workOrderIDs)
		return err
	})

	var pullRequestsByOrder map[uuid.UUID][]*pb.FactoryPullRequest
	g.Go(func() error {
		var err error
		pullRequestsByOrder, err = loadSerializedPullRequestsByWorkOrderIDs(gctx, db.WithContext(gctx), workOrderIDs, numbers)
		return err
	})

	var checksByOrder map[uuid.UUID][]models.FactoryWorkOrderCheck
	g.Go(func() error {
		var err error
		checksByOrder, err = models.ListChecksForWorkOrders(db.WithContext(gctx), workOrderIDs)
		return err
	})

	var planningByOrder map[uuid.UUID]*pb.PlanningSessionSummary
	g.Go(func() error {
		var err error
		planningByOrder, err = planningSessionSummariesByWorkOrder(db.WithContext(gctx), workOrderIDs)
		return err
	})

	if err := g.Wait(); err != nil {
		return nil, err
	}
	singleLine, err := loadWorkOrderBookendLine(db, factory, orders...)
	if err != nil {
		return nil, err
	}

	result := make([]*pb.WorkOrderSummary, len(orders))
	for i := range orders {
		serialized, err := serializeWorkOrderSummary(
			factory,
			&orders[i],
			dispatchesByOrderID[orders[i].ID],
			creatorAutomations[orders[i].ID],
			workOrderUsageView{Totals: usageByOrder[orders[i].ID]},
		)
		if err != nil {
			return nil, err
		}
		serialized.CurrentStage = orders[i].CurrentStageLabel(dispatchesByOrderID[orders[i].ID], singleLine)
		serialized.PullRequests = pullRequestsByOrder[orders[i].ID]
		serialized.CheckScores = serializeCheckScores(checksByOrder[orders[i].ID])
		serialized.PlanningSession = planningByOrder[orders[i].ID]
		if serialized.PlanningSession != nil && orders[i].State != models.FactoryWorkOrderStateDraft {
			serialized.PlanningSession.Survey = nil
		}
		result[i] = serialized
	}

	return result, nil
}

func loadWorkOrderBookendLine(db *gorm.DB, factory *models.Factory, orders ...models.FactoryWorkOrder) (*models.FactoryLine, error) {
	if !slices.ContainsFunc(orders, func(order models.FactoryWorkOrder) bool {
		return order.State == models.FactoryWorkOrderStateDraft || (order.State == models.FactoryWorkOrderStateClosed && !order.IsArchived())
	}) {
		return nil, nil
	}
	lines, err := factory.ListLines(db)
	if err != nil || len(lines) != 1 {
		return nil, err
	}
	return &lines[0], nil
}

func planningSessionSummariesByWorkOrder(db *gorm.DB, ids []uuid.UUID) (map[uuid.UUID]*pb.PlanningSessionSummary, error) {
	sessionsByOrder, err := models.ListAnalysisPlanningSessionsForWorkOrders(db, ids)
	if err != nil {
		return nil, err
	}
	sessions := make([]*models.FactoryPlanningSession, 0, len(sessionsByOrder))
	for _, session := range sessionsByOrder {
		sessions = append(sessions, session)
	}
	runtimes, err := planningSessionRuntimes(db, sessions)
	if err != nil {
		return nil, err
	}
	summaries := make(map[uuid.UUID]*pb.PlanningSessionSummary, len(sessionsByOrder))
	for orderID, session := range sessionsByOrder {
		summaries[orderID] = serializePlanningSessionSummary(session, runtimes[session.ID])
	}
	return summaries, nil
}

// loadWorkOrderAssigneeUsers reloads assignees with User so the API can
// return the owner name. Mutations such as Start rebuild the in-memory
// slice with IDs only.
func loadWorkOrderAssigneeUsers(db *gorm.DB, orders ...*models.FactoryWorkOrder) error {
	ids := make([]uuid.UUID, 0, len(orders))
	byID := make(map[uuid.UUID]*models.FactoryWorkOrder, len(orders))
	for _, order := range orders {
		if order == nil {
			continue
		}
		ids = append(ids, order.ID)
		byID[order.ID] = order
		order.Assignees = nil
	}
	if len(ids) == 0 {
		return nil
	}

	var assignees []models.FactoryWorkOrderAssignee
	if err := db.Preload("User", models.PreloadRemovedMember).Where("work_order_id IN ?", ids).Find(&assignees).Error; err != nil {
		return err
	}
	for i := range assignees {
		order := byID[assignees[i].WorkOrderID]
		if order == nil {
			continue
		}
		order.Assignees = append(order.Assignees, assignees[i])
	}
	return loadMissingWorkOrderCreators(db, orders)
}

func loadMissingWorkOrderCreators(db *gorm.DB, orders []*models.FactoryWorkOrder) error {
	ids := make([]uuid.UUID, 0)
	seen := make(map[uuid.UUID]struct{})
	for _, order := range orders {
		if order == nil || order.CreatedBy != nil || order.CreatedByID == nil {
			continue
		}
		if _, ok := seen[*order.CreatedByID]; ok {
			continue
		}
		seen[*order.CreatedByID] = struct{}{}
		ids = append(ids, *order.CreatedByID)
	}
	if len(ids) == 0 {
		return nil
	}

	users, err := models.FindUnscopedUsersByIDs(db, ids)
	if err != nil {
		return err
	}
	byID := make(map[uuid.UUID]*models.User, len(users))
	for i := range users {
		byID[users[i].ID] = &users[i]
	}
	for _, order := range orders {
		if order == nil || order.CreatedBy != nil || order.CreatedByID == nil {
			continue
		}
		order.CreatedBy = byID[*order.CreatedByID]
	}
	return nil
}

func attachWorkOrderFiles(ctx context.Context, db *gorm.DB, order *pb.WorkOrder, workOrderID uuid.UUID) error {
	records, err := models.ListReadyTaskFiles(db, workOrderID)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return nil
	}

	provider := blob.Current()
	files := make([]*pbFiles.File, 0, len(records))
	for i := range records {
		downloadURL, err := storedfiles.DownloadURL(ctx, provider, &records[i], blob.UIDownloadTTL)
		if err != nil {
			return err
		}
		item := &pbFiles.File{
			Id:          records[i].ID.String(),
			Filename:    records[i].Filename,
			ContentType: records[i].ContentType,
			SizeBytes:   records[i].SizeBytes,
			Scope:       records[i].Scope,
			State:       records[i].State,
			DownloadUrl: downloadURL,
			CreatedAt:   timestamppb.New(records[i].CreatedAt),
		}
		if records[i].Checksum != nil {
			item.Checksum = *records[i].Checksum
		}
		files = append(files, item)
	}
	order.Files = files
	return nil
}

func resolveDispatchModelAliases(
	dispatches []models.FactoryWorkOrderLineDispatchRecord,
) []models.FactoryWorkOrderLineDispatchRecord {
	for i := range dispatches {
		if slices.ContainsFunc(dispatches[i].Steps, func(step models.FactoryLineStep) bool { return len(step.CursorChoices) > 0 }) {
			continue
		}
		dispatches[i].Model = models.ConcreteClaudeModelID(dispatches[i].Model, nil)
	}
	return dispatches
}

func resolveUsageModelAliases(rows []models.UsageByModel) []models.UsageByModel {
	for i := range rows {
		if rows[i].Provider == models.UsageProviderCursor {
			continue
		}
		rows[i].Model = models.ConcreteClaudeModelID(rows[i].Model, nil)
	}
	return rows
}

func resolveExecutionModelAliases(byExecution map[uuid.UUID][]string) map[uuid.UUID][]string {
	if len(byExecution) == 0 {
		return byExecution
	}
	resolved := make(map[uuid.UUID][]string, len(byExecution))
	for id, names := range byExecution {
		seen := map[string]struct{}{}
		out := make([]string, 0, len(names))
		for _, name := range names {
			concrete := models.ConcreteClaudeModelID(name, nil)
			if _, dup := seen[concrete]; dup {
				continue
			}
			seen[concrete] = struct{}{}
			out = append(out, concrete)
		}
		resolved[id] = out
	}
	return resolved
}

func loadWorkOrderUsageBreakdowns(
	db *gorm.DB,
	workOrderIDs []uuid.UUID,
) (map[uuid.UUID][]models.UsageByModel, map[uuid.UUID][]models.UsageByMachineType) {
	byModel, err := models.ListUsageByModelForWorkOrders(db, workOrderIDs)
	if err != nil {
		log.WithError(err).Warnf(
			"work order listing: model usage breakdown unavailable for %d order(s)",
			len(workOrderIDs),
		)
		byModel = map[uuid.UUID][]models.UsageByModel{}
	}
	byMachine, err := models.ListUsageByMachineTypeForWorkOrders(db, workOrderIDs)
	if err != nil {
		log.WithError(err).Warnf(
			"work order listing: compute usage breakdown unavailable for %d order(s)",
			len(workOrderIDs),
		)
		byMachine = map[uuid.UUID][]models.UsageByMachineType{}
	}
	return byModel, byMachine
}

func loadModelsForDispatches(
	db *gorm.DB,
	dispatchesByOrderID map[uuid.UUID][]models.FactoryWorkOrderLineDispatchRecord,
) map[uuid.UUID][]string {
	ids := executionIDsFromDispatches(dispatchesByOrderID)
	modelsByExecution, err := models.ListModelsForWorkOrderExecutions(db, ids)
	if err != nil {
		log.WithError(err).Warnf(
			"work order listing: execution models unavailable for %d execution(s)",
			len(ids),
		)
		return map[uuid.UUID][]string{}
	}
	return modelsByExecution
}

func executionIDsFromDispatches(
	dispatchesByOrderID map[uuid.UUID][]models.FactoryWorkOrderLineDispatchRecord,
) []uuid.UUID {
	ids := make([]uuid.UUID, 0)
	for _, dispatches := range dispatchesByOrderID {
		for _, dispatch := range dispatches {
			for _, execution := range dispatch.Executions {
				ids = append(ids, execution.ID)
			}
		}
	}
	return ids
}

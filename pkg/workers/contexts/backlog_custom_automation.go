package contexts

import (
	"errors"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/components/factory"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

// StartBacklogCustomAutomation emits task context and stores task authority
// before the event is delivered to a runner.
func StartBacklogCustomAutomation(tx *gorm.DB, factoryModel *models.Factory, canvas *models.Canvas, order *models.FactoryWorkOrder, automatic bool) (*models.CanvasEvent, error) {
	return startBacklogCustomAutomation(tx, factoryModel, canvas, order, taskAutomationStartMode(automatic), automatic)
}

func startBacklogCustomAutomation(tx *gorm.DB, factoryModel *models.Factory, canvas *models.Canvas, order *models.FactoryWorkOrder, mode string, deduplicate bool) (*models.CanvasEvent, error) {
	if factoryModel == nil || canvas == nil || canvas.FactoryID == nil || *canvas.FactoryID != factoryModel.ID || canvas.ColumnKey == nil || *canvas.ColumnKey != models.CanvasColumnKeyBacklog || order == nil {
		return nil, grpcerrors.FailedPrecondition(errors.New("task is not in Backlog"), "The task is not in Backlog.")
	}
	node, err := taskAutomationEntry(tx, canvas, mode)
	if err != nil {
		return nil, err
	}
	var created []models.CanvasEvent
	err = tx.Transaction(func(db *gorm.DB) error {
		if err := order.LockForUpdate(db); err != nil {
			return err
		}
		if order.FactoryID != factoryModel.ID || order.OrganizationID != factoryModel.OrganizationID || order.State != models.FactoryWorkOrderStateDraft {
			return grpcerrors.FailedPrecondition(errors.New("task is not in Backlog"), "The task is not in Backlog.")
		}
		if err := order.RequireExecutionOwner(db, true); err != nil {
			return err
		}
		if err := order.ValidateSubscriptionCanvasModels(db, canvas.ID, ""); err != nil {
			return err
		}
		events := NewEventContext(db, node, nil, func(events []models.CanvasEvent) { created = append(created, events...) })
		payload := workOrderCreatedPayload(db, order)
		if deduplicate {
			entry, err := order.BacklogEntryID(db)
			if err != nil {
				return err
			}
			if err := events.EmitDeduplicated(factory.OnWorkOrderPayloadType, payload, order.ID.String()+"|"+entry); err != nil {
				return err
			}
		} else if err := events.Emit(factory.OnWorkOrderPayloadType, payload); err != nil {
			return err
		}
		for i := range created {
			event, err := models.FindCanvasEventForCanvas(db, canvas.ID, created[i].ID)
			if err != nil {
				return err
			}
			created[i] = *event
			run, err := models.FindCanvasRunInTransaction(db, canvas.ID, created[i].RunID)
			if err != nil {
				return err
			}
			if err := models.MaybeLinkCustomAutomationRun(db, canvas, &created[i], run); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || len(created) == 0 {
		return nil, err
	}
	return &created[0], nil
}

// StartTaskColumnCustomAutomation starts an Implement or Done automation for one task.
func StartTaskColumnCustomAutomation(tx *gorm.DB, factoryModel *models.Factory, canvas *models.Canvas, order *models.FactoryWorkOrder, automatic bool) (*models.CanvasEvent, error) {
	return startTaskColumnCustomAutomation(tx, factoryModel, canvas, order, taskAutomationStartMode(automatic), automatic, taskColumnDedupKey)
}

func startTaskColumnCustomAutomation(tx *gorm.DB, factoryModel *models.Factory, canvas *models.Canvas, order *models.FactoryWorkOrder, mode string, deduplicate bool, checkColumn func(*gorm.DB, *models.FactoryWorkOrder, string) (string, error)) (*models.CanvasEvent, error) {
	column, message, ok := taskColumnAutomation(canvas, factoryModel, order)
	if !ok {
		return nil, grpcerrors.FailedPrecondition(errors.New("task is not in this column"), "The task is not in this column.")
	}
	node, err := taskAutomationEntry(tx, canvas, mode)
	if err != nil {
		return nil, err
	}
	var created []models.CanvasEvent
	err = tx.Transaction(func(db *gorm.DB) error {
		if err := order.LockForUpdate(db); err != nil {
			return err
		}
		dedupKey, err := checkColumn(db, order, column)
		if err != nil {
			return grpcerrors.FailedPrecondition(err, message)
		}
		if err := order.RequireExecutionOwner(db, true); err != nil {
			return err
		}
		if err := order.ValidateSubscriptionCanvasModels(db, canvas.ID, ""); err != nil {
			return err
		}
		events := NewEventContext(db, node, nil, func(events []models.CanvasEvent) { created = append(created, events...) })
		payload := workOrderCreatedPayload(db, order)
		if deduplicate {
			if err := events.EmitDeduplicated(factory.OnWorkOrderPayloadType, payload, dedupKey); err != nil {
				return err
			}
		} else if err := events.Emit(factory.OnWorkOrderPayloadType, payload); err != nil {
			return err
		}
		for i := range created {
			event, err := models.FindCanvasEventForCanvas(db, canvas.ID, created[i].ID)
			if err != nil {
				return err
			}
			created[i] = *event
			run, err := models.FindCanvasRunInTransaction(db, canvas.ID, created[i].RunID)
			if err != nil {
				return err
			}
			if err := models.MaybeLinkCustomAutomationRun(db, canvas, &created[i], run); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || len(created) == 0 {
		return nil, err
	}
	return &created[0], nil
}

func CanStartTaskChatCustomAutomation(canvas *models.Canvas, version *models.CanvasVersion) bool {
	return taskChatCustomAutomationMode(canvas, version) != ""
}

func taskChatCustomAutomationMode(canvas *models.Canvas, version *models.CanvasVersion) string {
	if canvas.ColumnKey == nil || (*canvas.ColumnKey != models.CanvasColumnKeyBacklog && *canvas.ColumnKey != models.CanvasColumnKeyImplement) {
		return ""
	}
	for _, mode := range []string{"manual", "automatic"} {
		if taskAutomationEntryID(version, mode) != "" {
			return mode
		}
	}
	return ""
}

// StartTaskChatCustomAutomation explicitly starts the selected automation after
// placement. It does not consume the automatic start for a column entry.
func StartTaskChatCustomAutomation(tx *gorm.DB, factoryModel *models.Factory, canvas *models.Canvas, order *models.FactoryWorkOrder) (*models.CanvasEvent, error) {
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
	if err != nil {
		return nil, err
	}
	mode := taskChatCustomAutomationMode(canvas, version)
	if mode == "" {
		return nil, grpcerrors.FailedPrecondition(nil, "This automation does not start from the task chat.")
	}
	if *canvas.ColumnKey == models.CanvasColumnKeyBacklog {
		return startBacklogCustomAutomation(tx, factoryModel, canvas, order, mode, false)
	}
	return startTaskColumnCustomAutomation(tx, factoryModel, canvas, order, mode, false, checkChatImplementColumn)
}

func checkChatImplementColumn(tx *gorm.DB, order *models.FactoryWorkOrder, column string) (string, error) {
	dispatch, err := order.LatestLineDispatch(tx)
	if err != nil {
		return "", err
	}
	if order.State != models.FactoryWorkOrderStateOpen {
		return "", errors.New("task is not in Implement")
	}
	if dispatch.CurrentStageKey == column {
		return "", nil
	}
	for _, stage := range dispatch.StagesValue() {
		if stage.Key == dispatch.CurrentStageKey && stage.Kind == models.FactoryLineStagePhase && stage.StepIndex != nil && *stage.StepIndex == 0 {
			return "", nil
		}
	}
	return "", errors.New("task is not in Implement")
}

// EmitAutomaticTaskColumnCustomAutomations starts every automatic automation on one column.
// A task that is not in the column returns no events.
func EmitAutomaticTaskColumnCustomAutomations(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, column string) ([]models.CanvasEvent, error) {
	if factoryModel == nil || order == nil {
		return nil, nil
	}
	if column != models.CanvasColumnKeyImplement && column != models.CanvasColumnKeyDone {
		return nil, nil
	}
	canvases, err := factoryModel.ListCanvases(tx)
	if err != nil {
		return nil, err
	}
	live := make([]models.Canvas, 0, len(canvases))
	ids := make([]uuid.UUID, 0, len(canvases))
	for i := range canvases {
		if canvases[i].LiveVersionID == nil || canvases[i].ColumnKey == nil || *canvases[i].ColumnKey != column {
			continue
		}
		live = append(live, canvases[i])
		ids = append(ids, canvases[i].ID)
	}
	if len(live) == 0 {
		return nil, nil
	}
	specs, err := models.FindLiveCanvasSpecsByCanvasIDs(tx, ids)
	if err != nil {
		return nil, err
	}
	emitted := []models.CanvasEvent{}
	for i := range live {
		spec, ok := specs[live[i].ID]
		if !ok || models.FactoryAppTemplateID(spec.Nodes) != models.FactoryAppTemplateCustomAutomationID || !customAutomationSpecIsAutomatic(spec.Nodes) {
			continue
		}
		event, err := StartTaskColumnCustomAutomation(tx, factoryModel, &live[i], order, true)
		if err != nil {
			if code, _, ok := grpcerrors.HandlerStatus(err); ok && code == codes.FailedPrecondition {
				return emitted, nil
			}
			log.WithError(err).Warnf("failed to start %s custom automation %s for work order %s", column, live[i].ID, order.ID)
			continue
		}
		if event != nil {
			emitted = append(emitted, *event)
		}
	}
	return emitted, nil
}

// ColumnLeaveDedupKey identifies one departure from a column.
func ColumnLeaveDedupKey(orderID uuid.UUID, column, token string) string {
	return orderID.String() + "|leave|" + column + "|" + token
}

// EmitColumnLeaveCustomAutomations starts every leave automation on the column a task just left.
func EmitColumnLeaveCustomAutomations(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, column, dedupKey string) ([]models.CanvasEvent, error) {
	if factoryModel == nil || order == nil || dedupKey == "" || !columnLeaveAllowed(column) {
		return nil, nil
	}
	canvases, err := factoryModel.ListCanvases(tx)
	if err != nil {
		return nil, err
	}
	live := make([]models.Canvas, 0, len(canvases))
	ids := make([]uuid.UUID, 0, len(canvases))
	for i := range canvases {
		if canvases[i].LiveVersionID == nil || canvases[i].ColumnKey == nil || *canvases[i].ColumnKey != column {
			continue
		}
		live = append(live, canvases[i])
		ids = append(ids, canvases[i].ID)
	}
	if len(live) == 0 {
		return nil, nil
	}
	specs, err := models.FindLiveCanvasSpecsByCanvasIDs(tx, ids)
	if err != nil {
		return nil, err
	}
	emitted := []models.CanvasEvent{}
	for i := range live {
		spec, ok := specs[live[i].ID]
		if !ok || models.FactoryAppTemplateID(spec.Nodes) != models.FactoryAppTemplateCustomAutomationID || !customAutomationSpecHasMode(spec.Nodes, "leave") {
			continue
		}
		event, err := startColumnLeaveCustomAutomation(tx, factoryModel, &live[i], order, dedupKey)
		if err != nil {
			log.WithError(err).Warnf("failed to start %s leave automation %s for work order %s", column, live[i].ID, order.ID)
			continue
		}
		if event != nil {
			emitted = append(emitted, *event)
		}
	}
	return emitted, nil
}

func columnLeaveAllowed(column string) bool {
	switch column {
	case models.CanvasColumnKeyBacklog, models.CanvasColumnKeyImplement, models.CanvasColumnKeyVerify, models.CanvasColumnKeyDone:
		return true
	default:
		return false
	}
}

func startColumnLeaveCustomAutomation(tx *gorm.DB, factoryModel *models.Factory, canvas *models.Canvas, order *models.FactoryWorkOrder, dedupKey string) (*models.CanvasEvent, error) {
	if factoryModel == nil || canvas == nil || canvas.FactoryID == nil || *canvas.FactoryID != factoryModel.ID || order == nil {
		return nil, grpcerrors.FailedPrecondition(errors.New("task leave automation is incomplete"), "The task leave automation is incomplete.")
	}
	node, err := taskAutomationEntry(tx, canvas, "leave")
	if err != nil {
		return nil, err
	}
	var created []models.CanvasEvent
	err = tx.Transaction(func(db *gorm.DB) error {
		if err := order.LockForUpdate(db); err != nil {
			return err
		}
		if err := order.RequireExecutionOwner(db, true); err != nil {
			return err
		}
		if err := order.ValidateSubscriptionCanvasModels(db, canvas.ID, ""); err != nil {
			return err
		}
		events := NewEventContext(db, node, nil, func(events []models.CanvasEvent) { created = append(created, events...) })
		if err := events.EmitDeduplicated(factory.OnWorkOrderPayloadType, workOrderCreatedPayload(db, order), dedupKey); err != nil {
			return err
		}
		for i := range created {
			event, err := models.FindCanvasEventForCanvas(db, canvas.ID, created[i].ID)
			if err != nil {
				return err
			}
			created[i] = *event
			run, err := models.FindCanvasRunInTransaction(db, canvas.ID, created[i].RunID)
			if err != nil {
				return err
			}
			if err := models.MaybeLinkCustomAutomationRun(db, canvas, &created[i], run); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || len(created) == 0 {
		return nil, err
	}
	return &created[0], nil
}

func taskColumnAutomation(canvas *models.Canvas, factoryModel *models.Factory, order *models.FactoryWorkOrder) (string, string, bool) {
	if factoryModel == nil || canvas == nil || canvas.FactoryID == nil || *canvas.FactoryID != factoryModel.ID || canvas.ColumnKey == nil || order == nil {
		return "", "", false
	}
	switch *canvas.ColumnKey {
	case models.CanvasColumnKeyImplement:
		return models.CanvasColumnKeyImplement, "The task is not in Implement.", true
	case models.CanvasColumnKeyDone:
		return models.CanvasColumnKeyDone, "The task is not in Done.", true
	default:
		return "", "", false
	}
}

func taskAutomationStartMode(automatic bool) string {
	if automatic {
		return "automatic"
	}
	return "manual"
}

func taskAutomationEntry(db *gorm.DB, canvas *models.Canvas, mode string) (*models.CanvasNode, error) {
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
	if err != nil {
		return nil, err
	}
	if id := taskAutomationEntryID(version, mode); id != "" {
		return models.FindCanvasNode(db, canvas.ID, id)
	}
	return nil, grpcerrors.FailedPrecondition(errors.New("matching task trigger is missing"), "The automation has no matching task trigger.")
}

func taskAutomationEntryID(version *models.CanvasVersion, mode string) string {
	for _, node := range version.Nodes {
		if node.Type != models.NodeTypeTrigger || node.ComponentName() != factory.OnWorkOrderTriggerName || !customAutomationSpecHasMode([]models.Node{node}, mode) {
			continue
		}
		if models.CanvasTriggerReachesAgentRunner(version.Nodes, version.Edges, node.ID) {
			return node.ID
		}
	}
	return ""
}

func taskColumnDedupKey(tx *gorm.DB, order *models.FactoryWorkOrder, column string) (string, error) {
	switch column {
	case models.CanvasColumnKeyImplement:
		return implementColumnDedupKey(tx, order)
	case models.CanvasColumnKeyDone:
		if order.State != models.FactoryWorkOrderStateClosed || order.Result == models.FactoryWorkOrderResultArchived {
			return "", errors.New("task is not in Done")
		}
		return order.ID.String() + "|" + order.UpdatedAt.UTC().Format(time.RFC3339Nano), nil
	default:
		return "", errors.New("task is not in this column")
	}
}

func implementColumnDedupKey(tx *gorm.DB, order *models.FactoryWorkOrder) (string, error) {
	if order.State != models.FactoryWorkOrderStateOpen {
		return "", errors.New("task is not in Implement")
	}
	inVerify, err := order.IsWaitingAfterPassedStage(tx)
	if err != nil {
		return "", err
	}
	if inVerify {
		return "", errors.New("task is not in Implement")
	}
	grouped, err := models.ListWorkOrderLineDispatchesByWorkOrderIDs(tx, []uuid.UUID{order.ID})
	if err != nil {
		return "", err
	}
	dispatches := grouped[order.ID]
	if len(dispatches) == 0 {
		return "", errors.New("task is not in Implement")
	}
	current := dispatches[len(dispatches)-1]
	step, ok := currentImplementStep(current)
	if !ok || step != 0 {
		return "", errors.New("task is not in Implement")
	}
	return current.ID.String(), nil
}

func currentImplementStep(record models.FactoryWorkOrderLineDispatchRecord) (int, bool) {
	if record.QueueItem != nil {
		return record.QueueItem.StepIndex, true
	}
	if len(record.Executions) == 0 {
		return 0, false
	}
	active := -1
	furthest := record.Executions[0].FactoryWorkOrderExecution
	for i := range record.Executions {
		step := record.Executions[i].FactoryWorkOrderExecution
		if step.Status == models.FactoryWorkOrderExecutionStatusPending || step.Status == models.FactoryWorkOrderExecutionStatusRunning {
			active = step.StepIndex
		}
		if step.StepIndex > furthest.StepIndex || (step.StepIndex == furthest.StepIndex && step.UpdatedAt.After(furthest.UpdatedAt)) {
			furthest = step
		}
	}
	if active >= 0 {
		return active, true
	}
	return furthest.StepIndex, true
}

func customAutomationSpecIsAutomatic(nodes []models.Node) bool {
	return customAutomationSpecHasMode(nodes, "automatic")
}

func customAutomationSpecHasMode(nodes []models.Node, mode string) bool {
	for _, node := range nodes {
		template, _ := node.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
		if template["startMode"] == mode {
			return true
		}
		kinds, _ := template["triggerKinds"].([]any)
		for _, kind := range kinds {
			if kind == mode {
				return true
			}
		}
	}
	return false
}

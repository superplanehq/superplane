package factories

import (
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	workersctx "github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

// taskChatMove keeps what the column automations and the notification need
// after the transaction of a move commits.
type taskChatMove struct {
	token      string
	actor      uuid.UUID
	fromState  string
	leftColumn string
	entered    []string
}

// previewTaskChatMove adds the custom automations of the columns to the line
// effects of a move.
func previewTaskChatMove(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, stage string) (*models.TaskChatStartPreview, error) {
	preview, err := order.PreviewTaskChatMove(tx, stage)
	if err != nil || preview == nil {
		return nil, err
	}
	effects := &preview.SideEffects
	if effects.FromStage == effects.ToStage {
		return preview, nil
	}
	left, err := models.WorkOrderBoardColumn(tx, order)
	if err != nil {
		return nil, err
	}
	for _, source := range []struct {
		column, mode string
		ids          *[]string
	}{
		{left, "leave", &effects.LeaveAutomationIDs},
		{effects.ToStage, "automatic", &effects.EntryAutomationIDs},
		{effects.AutoAdvanceStage, "automatic", &effects.AutoAdvanceAutomationIDs},
	} {
		if source.column == "" {
			continue
		}
		automations, err := workersctx.ListColumnCustomAutomations(tx, factoryModel, source.column, source.mode)
		if err != nil {
			return nil, err
		}
		for _, automation := range automations {
			*source.ids = append(*source.ids, automation.ID.String())
		}
	}
	return preview, nil
}

// moveTaskFromChat moves the task. The caller publishes the effects after the
// transaction commits.
func moveTaskFromChat(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, stage string, actor uuid.UUID) (*TaskChatEffects, error) {
	move := &taskChatMove{token: uuid.NewString(), actor: actor, fromState: order.State}
	var err error
	if move.leftColumn, err = models.WorkOrderBoardColumn(tx, order); err != nil {
		return nil, err
	}
	moved, err := order.MoveToStage(tx, stage, &actor)
	if err != nil {
		return nil, err
	}
	effects := &TaskChatEffects{Cancellations: moved.Cancellations}
	for _, step := range moved.Started {
		if step != nil && step.Run != nil {
			effects.Runs = append(effects.Runs, step.Run)
		}
	}
	if !moved.Changed {
		return effects, nil
	}
	move.entered = moved.EnteredStages
	effects.move = move
	if order.State == models.FactoryWorkOrderStateDraft {
		effects.Events = workersctx.EmitBacklogCustomAutomations(tx, factoryModel, order)
	}
	return effects, nil
}

// publishTaskChatMove starts the leave and entry automations of the columns,
// as a move from a run does.
func publishTaskChatMove(factoryModel *models.Factory, order *models.FactoryWorkOrder, move *taskChatMove) {
	if move == nil {
		return
	}
	logger := log.WithField("work_order_id", order.ID)
	db := database.Conn()
	left := move.leftColumn
	for _, entered := range move.entered {
		if err := StartColumnLeaveCustomAutomations(db, factoryModel, order, left, move.token); err != nil {
			logger.WithError(err).Warn("Failed to start the leave automations of a chat move")
		}
		if err := StartAutomaticTaskColumnCustomAutomations(db, factoryModel, order, entered); err != nil {
			logger.WithError(err).Warn("Failed to start the entry automations of a chat move")
		}
		left = entered
	}
	if move.fromState == order.State {
		return
	}
	notification := messages.FactoryWorkOrderNotificationMessage{
		OrganizationID: order.OrganizationID.String(),
		FactoryID:      order.FactoryID.String(),
		OrderID:        order.ID.String(),
		EventType:      factoryevents.EventTypeOrderStatusUpdated,
		FromState:      move.fromState,
		ToState:        order.State,
		Result:         order.Result,
		ActorUserID:    move.actor.String(),
	}
	if err := notification.Publish(); err != nil {
		logger.WithError(err).Warn("Failed to publish the notification of a chat move")
	}
}

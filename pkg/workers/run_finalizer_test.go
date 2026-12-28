package workers

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/renderedtext/go-tackle"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/registry"
	testconsumer "github.com/superplanehq/superplane/test/consumer"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/protobuf/proto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func Test__RunFinalizer_FinalizesRunAfterTerminalExecutionEvent(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	amqpURL, _ := config.RabbitMQURL()
	router := NewEventRouter(amqpURL)
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	logger := log.NewEntry(log.New())

	trigger := "trigger-1"
	node := "component-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{NodeID: trigger, Type: models.NodeTypeTrigger},
			{NodeID: node, Type: models.NodeTypeComponent},
		},
		[]models.Edge{
			{SourceID: trigger, TargetID: node, Channel: "default"},
		},
	)

	triggerEvent := support.EmitCanvasEventForNode(t, canvas.ID, trigger, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), triggerEvent)
	require.NoError(t, err)
	require.NoError(t, triggerEvent.Routed())

	execution := support.CreateCanvasNodeExecution(t, canvas.ID, node, triggerEvent.ID, triggerEvent.ID)
	execution.RunID = run.ID
	require.NoError(t, database.Conn().Save(execution).Error)
	_, err = execution.Pass(map[string][]any{"default": {map[string]any{}}})
	require.NoError(t, err)

	events, err := models.ListCanvasEvents(database.Conn(), canvas.ID, node, 10, nil)
	require.NoError(t, err)
	require.Len(t, events, 1)

	err = router.LockAndProcessEvent(logger, events[0], time.Now())
	require.NoError(t, err)

	updatedRun, err := models.FindCanvasRunByRootEventInTransaction(database.Conn(), triggerEvent.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateStarted, updatedRun.State)

	require.NoError(t, finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerEventTerminal))

	updatedRun, err = models.FindCanvasRunByRootEventInTransaction(database.Conn(), triggerEvent.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateFinished, updatedRun.State)
	assert.Equal(t, models.CanvasRunResultPassed, updatedRun.Result)
	assert.NotNil(t, updatedRun.FinishedAt)
}

func Test__RunFinalizer_FinalizesRunAfterQueueItemDeleted(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)

	node := "component-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{NodeID: node, Type: models.NodeTypeComponent},
		},
		[]models.Edge{},
	)

	event := support.EmitCanvasEventForNode(t, canvas.ID, node, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), event)
	require.NoError(t, err)
	require.NoError(t, event.Routed())

	execution := support.CreateCanvasNodeExecution(t, canvas.ID, node, event.ID, event.ID)
	execution.RunID = run.ID
	require.NoError(t, database.Conn().Save(execution).Error)
	require.NoError(t, execution.Cancel(nil))

	body, err := proto.Marshal(&pb.CanvasNodeQueueItemMessage{
		Id:       event.ID.String(),
		CanvasId: canvas.ID.String(),
		NodeId:   node,
		RunId:    run.ID.String(),
	})
	require.NoError(t, err)

	require.NoError(t, finalizer.consumeQueueItemDeleted(tackle.NewFakeDelivery(body)))

	updatedRun, err := models.FindCanvasRunByRootEventInTransaction(database.Conn(), event.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateFinished, updatedRun.State)
	assert.Equal(t, models.CanvasRunResultCancelled, updatedRun.Result)
	assert.NotNil(t, updatedRun.FinishedAt)
}

func Test__RunFinalizer_RetriesTaskNotificationWhenRunFailsDespitePassedExecution(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.Conn()
	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	canvas, run, _ := setupPassedComponentRun(t, r)
	session := attachPlanningSessionToRun(t, r, canvas.ID, run.ID)
	factory, err := models.FindFactory(db, session.OrganizationID, session.FactoryID)
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Refine feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, db.Model(session).Update("draft_work_order_id", order.ID).Error)
	require.NoError(t, order.RecordRefinementRun(db, run.ID))
	require.NoError(t, db.Create(&models.FactoryWorkOrderAttachedRun{
		WorkOrderID: order.ID, RunID: run.ID, StageKey: "backlog",
	}).Error)
	attached, err := factory.CreateWorkOrder(db, "Waiting task", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.FactoryWorkOrderAttachedRun{
		WorkOrderID: attached.ID, RunID: run.ID, StageKey: "backlog",
	}).Error)
	require.NoError(t, run.AddError(db, "agent failed", config.MaxPayloadSize()))

	router := NewEventRouter(amqpURL)
	events, err := models.ListCanvasEvents(db, canvas.ID, "component-1", 10, nil)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.NoError(t, router.LockAndProcessEvent(finalizer.logger, events[0], time.Now()))

	var published []messages.FactoryWorkOrderNotificationMessage
	brokerUnavailable := true
	t.Cleanup(messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		if brokerUnavailable && message.OrderID == attached.ID.String() {
			return fmt.Errorf("broker unavailable")
		}
		published = append(published, message)
		return nil
	}))
	require.NoError(t, finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerEventTerminal))
	updatedRun, err := models.FindUnscopedCanvasRun(db, run.ID)
	require.NoError(t, err)
	require.Equal(t, models.CanvasRunResultFailed, updatedRun.Result)
	now := time.Now()
	require.NoError(t, finalizer.sweepRunFailureNotifications(t.Context(), now))
	require.Len(t, published, 1)
	require.Equal(t, order.ID.String(), published[0].OrderID)

	brokerUnavailable = false
	// A fresh worker can recover the pending notification without finalizing the run again.
	restarted := NewRunFinalizer(amqpURL, r.Registry)
	require.NoError(t, restarted.sweepRunFailureNotifications(t.Context(), now.Add(30*time.Second)))
	require.Len(t, published, 1)
	require.NoError(t, restarted.sweepRunFailureNotifications(t.Context(), now.Add(2*time.Minute)))
	require.NoError(t, restarted.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerSweep))
	require.NoError(t, restarted.sweepRunFailureNotifications(t.Context(), now.Add(3*time.Minute)))
	var notifiedOrders []string
	for _, message := range published {
		notifiedOrders = append(notifiedOrders, message.OrderID)
		assert.Equal(t, factoryevents.EventTypeOrderRunFailed, message.EventType)
		assert.Equal(t, run.ID.String(), message.RunID)
		assert.Equal(t, canvas.Name, message.AutomationName)
	}
	assert.ElementsMatch(t, []string{order.ID.String(), attached.ID.String()}, notifiedOrders)
}

func Test__RunFinalizer_NotifiesOnlyCommittedFailedInvocations(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.Conn()
	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement task", "onRun")
	published := captureWorkOrderNotifications(t)

	newRun := func(callbacks []core.RunCallback) *models.CanvasRun {
		run := createPendingRun(t, canvas.ID, entry, callbacks)
		require.NoError(t, run.Start(db))
		return run
	}
	visible := newRun(nil)
	require.NoError(t, visible.SetFactoryStage(db, factory.ID, uuid.Nil, order.ID, "implement", "Implement"))
	require.NoError(t, db.Model(visible).Update("factory_context", visible.FactoryContext).Error)

	// This child inherits the task association from the visible run.
	require.NoError(t, order.RecordRefinementRun(db, visible.ID))
	child := newRun(nil)
	require.NoError(t, db.Model(child).Updates(map[string]any{"parent_run_id": visible.ID, "factory_context": nil}).Error)
	require.NoError(t, child.AddError(db, "internal error", config.MaxPayloadSize()))
	require.NoError(t, finalizer.finalizeRun(canvas.ID, child.ID, runFinalizerTriggerEventTerminal))
	storedChild, err := models.FindUnscopedCanvasRun(db, child.ID)
	require.NoError(t, err)
	require.Equal(t, models.CanvasRunResultFailed, storedChild.Result)

	for _, scenario := range []struct {
		name       string
		result     string
		associated bool
		rollsBack  bool
	}{
		{name: "passed", result: models.CanvasRunResultPassed, associated: true},
		{name: "cancelled", result: models.CanvasRunResultCancelled, associated: true},
		{name: "unrelated failure", result: models.CanvasRunResultFailed},
		{name: "rolled back failure", result: models.CanvasRunResultFailed, associated: true, rollsBack: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var callbacks []core.RunCallback
			if scenario.rollsBack {
				callbacks = []core.RunCallback{{When: core.RunCallbackWhenFinished, On: "unsupported"}}
			}
			run := newRun(callbacks)
			if scenario.associated {
				require.NoError(t, order.RecordRefinementRun(db, run.ID))
			}
			switch scenario.result {
			case models.CanvasRunResultFailed:
				require.NoError(t, run.AddError(db, "run error", config.MaxPayloadSize()))
			case models.CanvasRunResultCancelled:
				require.NoError(t, db.Model(run).Update("state", models.CanvasRunStateCancelling).Error)
			}
			err := finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerEventTerminal)
			stored, loadErr := models.FindUnscopedCanvasRun(db, run.ID)
			require.NoError(t, loadErr)
			if scenario.rollsBack {
				require.Error(t, err)
				assert.Equal(t, models.CanvasRunStateStarted, stored.State)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, scenario.result, stored.Result)
		})
	}
	require.NoError(t, finalizer.sweepRunFailureNotifications(t.Context(), time.Now()))
	require.Empty(t, *published)

	// A distinct invocation for the same task gets its own notification.
	rerun := newRun(nil)
	require.NoError(t, rerun.SetFactoryStage(db, factory.ID, uuid.Nil, order.ID, "implement", "Implement"))
	require.NoError(t, db.Model(rerun).Update("factory_context", rerun.FactoryContext).Error)
	require.NoError(t, db.Model(canvas).Update("name", "Renamed automation").Error)
	for _, run := range []*models.CanvasRun{visible, rerun} {
		require.NoError(t, run.AddError(db, "run error", config.MaxPayloadSize()))
		require.NoError(t, finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerEventTerminal))
		require.NoError(t, finalizer.sweepRunFailureNotifications(t.Context(), time.Now()))
	}
	require.Len(t, *published, 2)
	assert.Equal(t, visible.ID.String(), (*published)[0].RunID)
	assert.Equal(t, rerun.ID.String(), (*published)[1].RunID)
	assert.Equal(t, visible.FactoryContext.Data().AutomationName, (*published)[0].AutomationName)
}

func captureWorkOrderNotifications(t *testing.T) *[]messages.FactoryWorkOrderNotificationMessage {
	t.Helper()
	var published []messages.FactoryWorkOrderNotificationMessage
	t.Cleanup(messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		published = append(published, message)
		return nil
	}))
	return &published
}

func Test__RunFinalizer_EndsPlanningSessionWhenRunIsCancelled(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	canvas, run := setupCancelledComponentRun(t, r)
	session := attachPlanningSessionToRun(t, r, canvas.ID, run.ID)

	require.NoError(t, finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerQueueItemDeleted))

	reloaded, err := models.FindPlanningSession(database.Conn(), session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	assert.Equal(t, models.PlanningSessionStateEnded, reloaded.State)
	require.NotNil(t, reloaded.EndedAt)
}

func Test__RunFinalizer_EndsPlanningSessionWhenRunPasses(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	amqpURL, _ := config.RabbitMQURL()
	router := NewEventRouter(amqpURL)
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	logger := log.NewEntry(log.New())
	canvas, run, rootEvent := setupPassedComponentRun(t, r)

	session := attachPlanningSessionToRun(t, r, canvas.ID, run.ID)

	events, err := models.ListCanvasEvents(database.Conn(), canvas.ID, "component-1", 10, nil)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.NoError(t, router.LockAndProcessEvent(logger, events[0], time.Now()))
	require.NoError(t, finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerEventTerminal))

	updatedRun, err := models.FindCanvasRunByRootEventInTransaction(database.Conn(), rootEvent.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunResultPassed, updatedRun.Result)

	reloaded, err := models.FindPlanningSession(database.Conn(), session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	assert.Equal(t, models.PlanningSessionStateEnded, reloaded.State)
	require.NotNil(t, reloaded.EndedAt)
}

func TestRunFinalizerRequiresScoresForInitialAnalysis(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.DB(t.Context())
	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Retry refunds", "", &r.User, nil, nil)
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "start", Type: models.NodeTypeTrigger}}, nil)
	for _, turn := range []string{"missing scores", "clarification", "answer only"} {
		run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
		require.NoError(t, err)
		session, err := factory.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
			CanvasID: canvas.ID, CanvasRunID: run.ID, WorkOrderID: order.ID, Repository: "acme/payments",
		})
		require.NoError(t, err)
		if turn == "answer only" {
			require.NoError(t, session.SendUserMessage(db, "What does the policy say?", r.User))
		}
		if turn == "clarification" {
			value := models.PlanningScoreValue{Score: 1, Summary: "The refund policy is unclear."}
			require.NoError(t, session.ProposeUpdate(db, models.PlanningSessionUpdate{
				Scores: &models.PlanningReviewScores{Clarity: value, Complexity: value, Verifiability: value},
			}))
		}
		require.NoError(t, session.RecordAgentMessage(db, "I checked the refund policy."))
		require.NoError(t, finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerEventTerminal))
		finished, err := models.FindUnscopedCanvasRun(db, run.ID)
		require.NoError(t, err)
		if turn == "missing scores" {
			assert.Equal(t, models.CanvasRunResultFailed, finished.Result)
			assert.Contains(t, finished.ErrorMessages(), "The planning agent did not publish the required scores.")
			continue
		}
		assert.Equal(t, models.CanvasRunResultPassed, finished.Result, turn)
	}
}

func Test__RunFinalizer_LeavesEndedPlanningSessionEnded(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	canvas, run := setupCancelledComponentRun(t, r)
	session := attachPlanningSessionToRun(t, r, canvas.ID, run.ID)
	require.NoError(t, session.End(database.Conn()))

	require.NoError(t, finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerQueueItemDeleted))

	reloaded, err := models.FindPlanningSession(database.Conn(), session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	assert.Equal(t, models.PlanningSessionStateEnded, reloaded.State)
}

func Test__RunFinalizer_SweepTouchesUpdatedAtWhenRunHasOpenWork(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)

	trigger := "trigger-1"
	node := "component-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{NodeID: trigger, Type: models.NodeTypeTrigger},
			{NodeID: node, Type: models.NodeTypeComponent},
		},
		[]models.Edge{
			{SourceID: trigger, TargetID: node, Channel: "default"},
		},
	)

	event := support.EmitCanvasEventForNode(t, canvas.ID, trigger, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), event)
	require.NoError(t, err)

	staleUpdatedAt := time.Now().Add(-time.Hour)
	require.NoError(t, database.Conn().Model(run).Update("updated_at", &staleUpdatedAt).Error)

	now := time.Now()
	queueItem := models.CanvasNodeQueueItem{
		WorkflowID:  canvas.ID,
		NodeID:      node,
		RootEventID: event.ID,
		RunID:       run.ID,
		EventID:     event.ID,
		CreatedAt:   &now,
	}
	require.NoError(t, database.Conn().Create(&queueItem).Error)

	require.NoError(t, finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerEventTerminal))

	unchangedRun, err := models.FindCanvasRunByRootEventInTransaction(database.Conn(), event.ID)
	require.NoError(t, err)
	assert.Equal(t, staleUpdatedAt.Unix(), unchangedRun.UpdatedAt.Unix())

	require.NoError(t, finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerSweep))

	touchedRun, err := models.FindCanvasRunByRootEventInTransaction(database.Conn(), event.ID)
	require.NoError(t, err)
	assert.True(t, touchedRun.UpdatedAt.After(staleUpdatedAt))
	assert.Equal(t, models.CanvasRunStateStarted, touchedRun.State)
}

func Test__RunFinalizer_FinalizesCancellingRunWithRequestedResult(t *testing.T) {
	for _, test := range []struct {
		name           string
		complete       bool
		expectedResult string
	}{
		{name: "cancellation", expectedResult: models.CanvasRunResultCancelled},
		{name: "completion", complete: true, expectedResult: models.CanvasRunResultPassed},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := support.Setup(t)
			defer r.Close()

			amqpURL, _ := config.RabbitMQURL()
			finalizer := NewRunFinalizer(amqpURL, r.Registry)

			node := "component-1"
			canvas, _ := support.CreateCanvas(
				t,
				r.Organization.ID,
				r.User,
				[]models.CanvasNode{{NodeID: node, Type: models.NodeTypeComponent}},
				[]models.Edge{},
			)

			event := support.EmitCanvasEventForNode(t, canvas.ID, node, "default", nil)
			run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), event)
			require.NoError(t, err)
			require.NoError(t, event.Routed())

			execution := support.CreateCanvasNodeExecution(t, canvas.ID, node, event.ID, event.ID)
			execution.RunID = run.ID
			require.NoError(t, database.Conn().Save(execution).Error)

			require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
				if test.complete {
					_, err := run.RequestCompletion(tx, &r.User)
					return err
				}

				_, err := run.RequestCancellation(tx, &r.User)
				return err
			}))
			require.NoError(t, execution.Cancel(nil))

			require.NoError(t, finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerExecutionFinished))

			updatedRun, err := models.FindCanvasRunInTransaction(database.Conn(), canvas.ID, run.ID)
			require.NoError(t, err)
			assert.Equal(t, models.CanvasRunStateFinished, updatedRun.State)
			assert.Equal(t, test.expectedResult, updatedRun.Result)
		})
	}
}

func Test__RunFinalizer_SweepCancellingRuns_DrainsOpenWorkAndPublishesMessages(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)

	executionCancellingConsumer := testconsumer.NewExecutions(amqpURL, messages.ExecutionCancellingRoutingKey)
	executionCancellingConsumer.Start()
	defer executionCancellingConsumer.Stop()

	queueItemDeletedConsumer := testconsumer.New(amqpURL, messages.CanvasQueueItemDeletedRoutingKey)
	queueItemDeletedConsumer.Start()
	defer queueItemDeletedConsumer.Stop()

	node := "component-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{NodeID: node, Type: models.NodeTypeComponent},
		},
		[]models.Edge{},
	)

	event := support.EmitCanvasEventForNode(t, canvas.ID, node, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), event)
	require.NoError(t, err)
	require.NoError(t, event.Routed())

	execution := support.CreateCanvasNodeExecution(t, canvas.ID, node, event.ID, event.ID)
	execution.RunID = run.ID
	execution.State = models.CanvasNodeExecutionStateStarted
	require.NoError(t, database.Conn().Save(execution).Error)

	now := time.Now()
	queueItem := models.CanvasNodeQueueItem{
		WorkflowID:  canvas.ID,
		NodeID:      node,
		RootEventID: event.ID,
		RunID:       run.ID,
		EventID:     event.ID,
		CreatedAt:   &now,
	}
	require.NoError(t, database.Conn().Create(&queueItem).Error)

	require.NoError(t, database.Conn().Model(run).Updates(map[string]any{
		"state":        models.CanvasRunStateCancelling,
		"cancelled_at": now,
		"cancelled_by": r.User,
	}).Error)

	require.NoError(t, finalizer.sweepCancellingRuns())

	assert.True(t, executionCancellingConsumer.HasReceivedMessage())
	assert.True(t, queueItemDeletedConsumer.HasReceivedMessage())

	updatedExecution, err := models.FindNodeExecution(canvas.ID, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasNodeExecutionStateCancelling, updatedExecution.State)

	var queueItemCount int64
	require.NoError(t, database.Conn().Model(&models.CanvasNodeQueueItem{}).Where("run_id = ?", run.ID).Count(&queueItemCount).Error)
	assert.Zero(t, queueItemCount)

	updatedRun, err := models.FindCanvasRunInTransaction(database.Conn(), canvas.ID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateCancelling, updatedRun.State)

	require.NoError(t, execution.Cancel(nil))

	require.NoError(t, finalizer.sweepCancellingRuns())

	updatedRun, err = models.FindCanvasRunInTransaction(database.Conn(), canvas.ID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateFinished, updatedRun.State)
	assert.Equal(t, models.CanvasRunResultCancelled, updatedRun.Result)
	assert.NotNil(t, updatedRun.FinishedAt)
}

func Test__RunFinalizer_SweepCancellingRuns_DoesNotBumpUpdatedAtWhenStillOpenAfterDrain(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)

	node := "component-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{NodeID: node, Type: models.NodeTypeComponent},
		},
		[]models.Edge{},
	)

	event := support.EmitCanvasEventForNode(t, canvas.ID, node, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), event)
	require.NoError(t, err)
	require.NoError(t, event.Routed())

	execution := support.CreateCanvasNodeExecution(t, canvas.ID, node, event.ID, event.ID)
	execution.RunID = run.ID
	execution.State = models.CanvasNodeExecutionStateStarted
	require.NoError(t, database.Conn().Save(execution).Error)

	staleUpdatedAt := time.Now().Add(-time.Hour)
	now := time.Now()
	require.NoError(t, database.Conn().Model(run).Updates(map[string]any{
		"state":        models.CanvasRunStateCancelling,
		"cancelled_at": now,
		"cancelled_by": r.User,
		"updated_at":   staleUpdatedAt,
	}).Error)

	require.NoError(t, finalizer.sweepCancellingRuns())

	unchangedRun, err := models.FindCanvasRunInTransaction(database.Conn(), canvas.ID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, staleUpdatedAt.Unix(), unchangedRun.UpdatedAt.Unix())
	assert.Equal(t, models.CanvasRunStateCancelling, unchangedRun.State)
}

func Test__RunFinalizer__CallsFinishedCallbackWhenConfigured(t *testing.T) {
	actionName := "run_finalizer_finished_cb_" + uuid.New().String()
	hookCalled := false
	var receivedCallback core.RunFinishedCallback

	registry.RegisterAction(actionName, impl.NewDummyAction(impl.DummyActionOptions{
		Name:  actionName,
		Hooks: []core.Hook{{Name: "onRunFinished", Type: core.HookTypeInternal}},
		HandleHookFunc: func(ctx core.ActionHookContext) error {
			hookCalled = true
			var err error
			receivedCallback, err = core.DecodeRunFinishedCallback(ctx.Parameters)
			return err
		},
	}))

	r := support.Setup(t)
	defer r.Close()

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)

	parentCanvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{NodeID: "trigger", Type: models.NodeTypeTrigger},
			{
				NodeID: "runApp",
				Type:   models.NodeTypeComponent,
				Ref:    datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: actionName}}),
			},
		},
		[]models.Edge{
			{SourceID: "trigger", TargetID: "runApp", Channel: "default"},
		},
	)
	childCanvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{NodeID: "entry", Type: models.NodeTypeTrigger},
			{NodeID: "component", Type: models.NodeTypeComponent},
		},
		[]models.Edge{
			{SourceID: "entry", TargetID: "component", Channel: "default"},
		},
	)

	parentRootEvent := support.EmitCanvasEventForNode(t, parentCanvas.ID, "trigger", "default", nil)
	parentRun, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), parentRootEvent)
	require.NoError(t, err)
	require.NoError(t, parentRootEvent.Routed())

	parentExecution := support.CreateCanvasNodeExecution(t, parentCanvas.ID, "runApp", parentRootEvent.ID, parentRootEvent.ID)
	parentExecution.RunID = parentRun.ID
	require.NoError(t, database.Conn().Save(parentExecution).Error)

	childRun := createSubRunWithCallbacks(t, subRunOptions{
		workflowID:        childCanvas.ID,
		nodeID:            "entry",
		parentRunID:       parentRun.ID,
		parentWorkflowID:  parentCanvas.ID,
		parentExecutionID: parentExecution.ID,
		state:             models.CanvasRunStateStarted,
		callbacks: []core.RunCallback{
			{
				When: core.RunCallbackWhenFinished,
				On:   core.RunCallbackOnParent,
				Hook: "onRunFinished",
			},
		},
	})

	childRootEvent := support.EmitCanvasEventForNode(t, childCanvas.ID, "entry", "default", nil)
	require.NoError(t, database.Conn().Model(&childRootEvent).Update("run_id", childRun.ID).Error)
	require.NoError(t, childRootEvent.Routed())

	childExecution := support.CreateCanvasNodeExecution(t, childCanvas.ID, "component", childRootEvent.ID, childRootEvent.ID)
	childExecution.RunID = childRun.ID
	require.NoError(t, database.Conn().Save(childExecution).Error)
	_, err = childExecution.Pass(map[string][]any{"default": {map[string]any{}}})
	require.NoError(t, err)

	events, err := models.ListCanvasEvents(database.Conn(), childCanvas.ID, "component", 10, nil)
	require.NoError(t, err)
	require.Len(t, events, 1)

	router := NewEventRouter(amqpURL)
	logger := log.NewEntry(log.New())
	require.NoError(t, router.LockAndProcessEvent(logger, events[0], time.Now()))

	require.NoError(t, finalizer.finalizeRun(childCanvas.ID, childRun.ID, runFinalizerTriggerEventTerminal))

	updatedChildRun, err := models.FindCanvasRunInTransaction(database.Conn(), childCanvas.ID, childRun.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateFinished, updatedChildRun.State)
	assert.Equal(t, models.CanvasRunResultPassed, updatedChildRun.Result)

	assert.True(t, hookCalled)
	assert.Equal(t, childRun.ID, receivedCallback.Run.ID)
	assert.Equal(t, childCanvas.ID, receivedCallback.Run.AppID)
	assert.Equal(t, models.CanvasRunResultPassed, receivedCallback.Run.Result)
	assert.Equal(t, "runApp", parentExecution.NodeID)
}

func Test__RunFinalizer__ExecuteNextFactoryLineStep(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(database.Conn(), "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)

	line, err := factory.CreateLine(database.Conn(), "ship", nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
	secondApp, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-two", "start-two")

	steps := []models.FactoryLineStep{
		{
			Type:       models.FactoryLineStepTypeRunApp,
			AppID:      firstApp.ID,
			Entrypoint: firstEntry,
		},
		{
			Type:       models.FactoryLineStepTypeRunApp,
			AppID:      secondApp.ID,
			Entrypoint: secondEntry,
		},
	}
	require.NoError(t, line.Update(database.Conn(), nil, steps, nil))

	var firstResult *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var startErr error
		_, firstResult, startErr = line.Dispatch(tx, order)
		return startErr
	}))

	now := time.Now()
	require.NoError(t, database.Conn().Model(firstResult.Run).Updates(map[string]any{
		"state":       models.CanvasRunStateFinished,
		"result":      models.CanvasRunResultPassed,
		"updated_at":  &now,
		"finished_at": &now,
	}).Error)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	var pending []factoryLinePendingRun
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var advanceErr error
		pending, _, advanceErr = finalizer.executeNextFactoryLineStep(tx, firstResult.Run.ID)
		return advanceErr
	}))

	require.Len(t, pending, 1)
	assert.Equal(t, secondApp.ID, pending[0].workflowID)

	firstExecution, err := models.FindWorkOrderExecutionByRunID(database.Conn(), firstResult.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusFinished, firstExecution.Status)
	assert.Equal(t, models.CanvasRunResultPassed, firstExecution.Result)

	secondExecution, err := models.FindWorkOrderExecutionByRunID(database.Conn(), pending[0].runID)
	require.NoError(t, err)
	assert.Equal(t, 1, secondExecution.StepIndex)
	assert.Equal(t, secondApp.Name, secondExecution.StepName)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusPending, secondExecution.Status)
	assert.Equal(t, firstExecution.LineDispatchID, secondExecution.LineDispatchID,
		"both steps of the same traversal share one line dispatch")

	dispatch, err := models.FindWorkOrderLineDispatch(database.Conn(), firstExecution.LineDispatchID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateActive, dispatch.State,
		"a passed step with a next step in the snapshot leaves the traversal active")
}

func Test__RunFinalizer__WaitsForEveryCustomStageAutomation(t *testing.T) {
	for _, manual := range []bool{false, true} {
		t.Run(fmt.Sprintf("manual=%t", manual), func(t *testing.T) {
			r := support.Setup(t)
			defer r.Close()
			db := database.Conn()

			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			order, err := factory.CreateWorkOrder(db, "Ship feature", "", &r.User, nil, nil)
			require.NoError(t, err)
			dispatchWorkOrderForTest(t, order)

			implement, implementEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "implement", "start")
			first, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "lint", "start")
			second, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "test", "start")
			line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
				Type: models.FactoryLineStepTypeRunApp, AppID: implement.ID, Entrypoint: implementEntry,
			}})
			require.NoError(t, err)

			stageID := uuid.New()
			stageKey := "custom-" + stageID.String()
			stages := line.StagesValue()
			stages = append(stages[:1], append([]models.FactoryLineStage{{
				ID: stageID, Key: stageKey, Name: "QA", Kind: models.FactoryLineStagePhase,
			}}, stages[1:]...)...)
			require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
			require.NoError(t, first.SetColumnKey(db, stageKey))
			require.NoError(t, second.SetColumnKey(db, stageKey))
			if manual {
				version, err := models.FindLiveCanvasVersionInTransaction(db, second.ID)
				require.NoError(t, err)
				version.Nodes[0].Metadata = map[string]any{models.FactoryAppTemplateMetadataKey: map[string]any{"startMode": "manual"}}
				require.NoError(t, db.Save(version).Error)
			}
			eventDriven := support.CreateFactoryCanvas(t, r, factory.ID, "External check")
			require.NoError(t, eventDriven.SetColumnKey(db, models.CanvasColumnKeyVerify))
			require.NoError(t, eventDriven.SetDisplayColumn(db, stageKey))

			var customRuns []*models.FactoryLineStepResult
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				_, customRuns, err = line.DispatchStage(tx, order)
				return err
			}))
			if manual {
				require.Len(t, customRuns, 1)
			} else {
				require.Len(t, customRuns, 2)
			}

			amqpURL, _ := config.RabbitMQURL()
			finalizer := NewRunFinalizer(amqpURL, r.Registry)
			finish := func(result *models.FactoryLineStepResult) []factoryLinePendingRun {
				t.Helper()
				now := time.Now()
				require.NoError(t, db.Model(result.Run).Updates(map[string]any{
					"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultPassed,
					"updated_at": &now, "finished_at": &now,
				}).Error)
				var pending []factoryLinePendingRun
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					pending, _, err = finalizer.executeNextFactoryLineStep(tx, result.Run.ID)
					return err
				}))
				return pending
			}

			assert.Empty(t, finish(customRuns[0]), "the stage waits for its other automation")
			reloaded, err := models.FindWorkOrderLineDispatch(db, customRuns[0].Execution.LineDispatchID)
			require.NoError(t, err)
			assert.Equal(t, stageKey, reloaded.CurrentStageKey)
			if manual {
				var manualRun *models.FactoryLineStepResult
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					manualRun, err = order.StartCustomStageAutomation(tx, second.ID, stageKey)
					return err
				}))
				customRuns = append(customRuns, manualRun)
			}
			pending := finish(customRuns[1])
			require.Len(t, pending, 1)
			assert.Equal(t, implement.ID, pending[0].workflowID)
			reloaded, err = models.FindWorkOrderLineDispatch(db, customRuns[0].Execution.LineDispatchID)
			require.NoError(t, err)
			assert.Equal(t, "phase-0", reloaded.CurrentStageKey)
			assert.Empty(t, finish(customRuns[1]), "a repeated completion does not start the next stage twice")
		})
	}
}

func Test__RunFinalizer__DoesNotAdvanceFailedCustomStage(t *testing.T) {
	testCustomStageStops(t, true, models.CanvasRunResultFailed)
}

func Test__RunFinalizer__DoesNotAdvanceWhenAutoAdvanceIsDisabled(t *testing.T) {
	testCustomStageStops(t, false, models.CanvasRunResultPassed)
}

func testCustomStageStops(t *testing.T, autoAdvance bool, firstResult string) {
	t.Helper()
	r := support.Setup(t)
	defer r.Close()
	db := database.Conn()

	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)
	implement, implementEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "implement", "start")
	first, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "lint", "start")
	second, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "test", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{
		Type: models.FactoryLineStepTypeRunApp, AppID: implement.ID, Entrypoint: implementEntry,
	}})
	require.NoError(t, err)

	stageID := uuid.New()
	stageKey := "custom-" + stageID.String()
	stages := line.StagesValue()
	stage := models.FactoryLineStage{
		ID: stageID, Key: stageKey, Name: "QA", Kind: models.FactoryLineStagePhase, AutoAdvance: &autoAdvance,
	}
	stages = append(stages[:1], append([]models.FactoryLineStage{stage}, stages[1:]...)...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	require.NoError(t, first.SetColumnKey(db, stageKey))
	require.NoError(t, second.SetColumnKey(db, stageKey))

	var runs []*models.FactoryLineStepResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, runs, err = line.DispatchStage(tx, order)
		return err
	}))
	require.Len(t, runs, 2)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	finish := func(run *models.FactoryLineStepResult, result string) []factoryLinePendingRun {
		t.Helper()
		now := time.Now()
		require.NoError(t, db.Model(run.Run).Updates(map[string]any{
			"state": models.CanvasRunStateFinished, "result": result,
			"updated_at": &now, "finished_at": &now,
		}).Error)
		var pending []factoryLinePendingRun
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			pending, _, err = finalizer.executeNextFactoryLineStep(tx, run.Run.ID)
			return err
		}))
		return pending
	}

	assert.Empty(t, finish(runs[0], firstResult))
	assert.Empty(t, finish(runs[1], models.CanvasRunResultPassed))
	reloaded, err := models.FindWorkOrderLineDispatch(db, runs[0].Execution.LineDispatchID)
	require.NoError(t, err)
	assert.Equal(t, stageKey, reloaded.CurrentStageKey)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, reloaded.State)
	assert.Equal(t, firstResult, reloaded.Result)
}

func Test__RunFinalizer__EmptyStageUsesAutoAdvanceSetting(t *testing.T) {
	for _, test := range []struct {
		name        string
		autoAdvance bool
		wantRuns    int
		wantStage   string
	}{
		{name: "enabled", autoAdvance: true, wantRuns: 1, wantStage: "phase-1"},
		{name: "disabled", autoAdvance: false, wantRuns: 0, wantStage: "custom-empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := support.Setup(t)
			defer r.Close()
			db := database.Conn()
			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			order, err := factory.CreateWorkOrder(db, "Ship feature", "", &r.User, nil, nil)
			require.NoError(t, err)
			dispatchWorkOrderForTest(t, order)
			first, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "first", "start-first")
			second, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "second", "start-second")
			line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
				{Type: models.FactoryLineStepTypeRunApp, AppID: first.ID, Entrypoint: firstEntry},
				{Type: models.FactoryLineStepTypeRunApp, AppID: second.ID, Entrypoint: secondEntry},
			})
			require.NoError(t, err)
			stages := line.StagesValue()
			empty := models.FactoryLineStage{
				ID: uuid.New(), Key: "custom-empty", Name: "Empty", Kind: models.FactoryLineStagePhase,
				AutoAdvance: &test.autoAdvance,
			}
			stages = append(stages[:2], append([]models.FactoryLineStage{empty}, stages[2:]...)...)
			require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))

			var dispatch *models.FactoryWorkOrderLineDispatch
			var result *models.FactoryLineStepResult
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				var dispatchErr error
				dispatch, result, dispatchErr = line.Dispatch(tx, order)
				return dispatchErr
			}))
			finishPassedRun(t, result.Run)
			amqpURL, _ := config.RabbitMQURL()
			finalizer := NewRunFinalizer(amqpURL, r.Registry)
			var pending []factoryLinePendingRun
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				pending, _, err = finalizer.executeNextFactoryLineStep(tx, result.Run.ID)
				return err
			}))
			assert.Len(t, pending, test.wantRuns)
			reloaded, err := models.FindWorkOrderLineDispatch(db, dispatch.ID)
			require.NoError(t, err)
			assert.Equal(t, test.wantStage, reloaded.CurrentStageKey)
		})
	}
}

func Test__RunFinalizer__ExecuteNextFactoryLineStep__StopsImplementWhenNoBranchIsSaved(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	refine, refineEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "refine", "start-refine")
	implement, implementEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "implement", "start-impl")
	require.NoError(t, implement.StampFactoryAppTemplate(database.Conn(), implementEntry, "line-implementation", 1))
	line, err := factory.CreateLine(database.Conn(), "ship", nil)
	require.NoError(t, err)
	steps := []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: refine.ID, Entrypoint: refineEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: implement.ID, Entrypoint: implementEntry},
	}
	require.NoError(t, line.Update(database.Conn(), nil, steps, nil))

	order, err := factory.CreateWorkOrder(database.Conn(), "Needs a branch", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)
	var firstResult *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var startErr error
		_, firstResult, startErr = line.Dispatch(tx, order)
		return startErr
	}))
	finishPassedRun(t, firstResult.Run)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	var pending []factoryLinePendingRun
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var advanceErr error
		pending, _, advanceErr = finalizer.executeNextFactoryLineStep(tx, firstResult.Run.ID)
		return advanceErr
	}))
	assert.Empty(t, pending)

	firstExecution, err := models.FindWorkOrderExecutionByRunID(database.Conn(), firstResult.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusFinished, firstExecution.Status)
	assert.Equal(t, models.CanvasRunResultPassed, firstExecution.Result)
	stopped, err := models.FindWorkOrderLineDispatch(database.Conn(), firstExecution.LineDispatchID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, stopped.State)
	assert.Equal(t, models.CanvasRunResultCancelled, stopped.Result)
	stoppedOrder, err := factory.FindWorkOrder(database.Conn(), order.ID)
	require.NoError(t, err)
	notes, err := stoppedOrder.StatusNotes()
	require.NoError(t, err)
	require.Len(t, notes, 1)
	assert.Equal(t, "Set the default branch", notes[0].Headline)
	assert.Equal(t, "Set the default branch in Workspace settings → Repository before you start Implement.", notes[0].Body)

	branch := "develop"
	require.NoError(t, factory.UpdateOnboarding(database.Conn(), models.FactoryOnboardingPatch{DefaultBranch: &branch}))
	nextOrder, err := factory.CreateWorkOrder(database.Conn(), "Has a branch", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, nextOrder)
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var startErr error
		_, firstResult, startErr = line.Dispatch(tx, nextOrder)
		return startErr
	}))
	finishPassedRun(t, firstResult.Run)
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var advanceErr error
		pending, _, advanceErr = finalizer.executeNextFactoryLineStep(tx, firstResult.Run.ID)
		return advanceErr
	}))
	require.Len(t, pending, 1)
	assert.Equal(t, implement.ID, pending[0].workflowID)
}

func finishPassedRun(t *testing.T, run *models.CanvasRun) {
	t.Helper()
	now := time.Now()
	require.NoError(t, database.Conn().Model(run).Updates(map[string]any{
		"state":       models.CanvasRunStateFinished,
		"result":      models.CanvasRunResultPassed,
		"updated_at":  &now,
		"finished_at": &now,
	}).Error)
}

// Test__RunFinalizer__ExecuteNextFactoryLineStep__FinishesDispatchOnLastStepPass
// covers acceptance criterion 2: a traversal whose steps all pass finishes
// as passed.
func Test__RunFinalizer__ExecuteNextFactoryLineStep__FinishesDispatchOnLastStepPass(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(database.Conn(), "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)

	onlyApp, onlyEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
	line, err := factory.CreateLine(database.Conn(), "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: onlyApp.ID, Entrypoint: onlyEntry},
	})
	require.NoError(t, err)

	var dispatch *models.FactoryWorkOrderLineDispatch
	var result *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var dispatchErr error
		dispatch, result, dispatchErr = line.Dispatch(tx, order)
		return dispatchErr
	}))

	now := time.Now()
	require.NoError(t, database.Conn().Model(result.Run).Updates(map[string]any{
		"state":       models.CanvasRunStateFinished,
		"result":      models.CanvasRunResultPassed,
		"updated_at":  &now,
		"finished_at": &now,
	}).Error)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	var pending []factoryLinePendingRun
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var advanceErr error
		pending, _, advanceErr = finalizer.executeNextFactoryLineStep(tx, result.Run.ID)
		return advanceErr
	}))
	assert.Empty(t, pending, "no next step, so nothing to run")

	reloaded, err := models.FindWorkOrderLineDispatch(database.Conn(), dispatch.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, reloaded.State)
	assert.Equal(t, models.CanvasRunResultPassed, reloaded.Result)
	assert.Equal(t, models.CanvasColumnKeyVerify, reloaded.CurrentStageKey)
	assert.NotNil(t, reloaded.FinishedAt)
	reloadedOrder, err := factory.FindWorkOrder(database.Conn(), order.ID)
	require.NoError(t, err)
	assert.True(t, reloadedOrder.IsOpen(), "Verify stops by default, so the task stays open")
}

func Test__RunFinalizer__AutoAdvanceIntoDoneClosesTask(t *testing.T) {
	for _, test := range []struct {
		name       string
		configure  func(stages []models.FactoryLineStage) []models.FactoryLineStage
		wantClosed bool
		wantStage  string
	}{
		{
			name: "stage before Done enabled",
			configure: func(stages []models.FactoryLineStage) []models.FactoryLineStage {
				// Remove Verify: Backlog, phase-0, Done.
				return []models.FactoryLineStage{stages[0], stages[1], stages[3]}
			},
			wantClosed: true,
			wantStage:  models.CanvasColumnKeyDone,
		},
		{
			name: "stage before Done disabled",
			configure: func(stages []models.FactoryLineStage) []models.FactoryLineStage {
				disabled := false
				stages[1].AutoAdvance = &disabled
				return []models.FactoryLineStage{stages[0], stages[1], stages[3]}
			},
			wantClosed: false,
			wantStage:  "phase-0",
		},
		{
			name: "Verify enabled",
			configure: func(stages []models.FactoryLineStage) []models.FactoryLineStage {
				enabled := true
				stages[2].AutoAdvance = &enabled
				return stages
			},
			wantClosed: true,
			wantStage:  models.CanvasColumnKeyDone,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := support.Setup(t)
			defer r.Close()
			db := database.Conn()
			factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			order, err := factory.CreateWorkOrder(db, "Ship feature", "", &r.User, nil, nil)
			require.NoError(t, err)
			dispatchWorkOrderForTest(t, order)
			app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
			line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
				{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry},
			})
			require.NoError(t, err)
			require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, test.configure(line.StagesValue())))

			var dispatch *models.FactoryWorkOrderLineDispatch
			var result *models.FactoryLineStepResult
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				var dispatchErr error
				dispatch, result, dispatchErr = line.Dispatch(tx, order)
				return dispatchErr
			}))
			finishPassedRun(t, result.Run)

			amqpURL, _ := config.RabbitMQURL()
			finalizer := NewRunFinalizer(amqpURL, r.Registry)
			var updates []factoryWorkOrderUpdate
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				var advanceErr error
				_, updates, advanceErr = finalizer.executeNextFactoryLineStep(tx, result.Run.ID)
				return advanceErr
			}))

			reloaded, err := models.FindWorkOrderLineDispatch(db, dispatch.ID)
			require.NoError(t, err)
			assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, reloaded.State)
			assert.Equal(t, models.CanvasRunResultPassed, reloaded.Result)
			assert.Equal(t, test.wantStage, reloaded.CurrentStageKey)
			reloadedOrder, err := factory.FindWorkOrder(db, order.ID)
			require.NoError(t, err)
			closedUpdates := slices.ContainsFunc(updates, func(update factoryWorkOrderUpdate) bool { return update.closed })
			assert.Equal(t, test.wantClosed, closedUpdates)
			if !test.wantClosed {
				assert.True(t, reloadedOrder.IsOpen())
				return
			}
			assert.Equal(t, models.FactoryWorkOrderStateClosed, reloadedOrder.State)
			assert.Equal(t, models.FactoryWorkOrderResultCompleted, reloadedOrder.Result)
		})
	}
}

// Test__RunFinalizer__ExecuteNextFactoryLineStep__FinishesDispatchOnFailure
// and Test__RunFinalizer__ExecuteNextFactoryLineStep__FinishesDispatchOnCancellation
// cover acceptance criterion 2's other two outcomes.
func Test__RunFinalizer__ExecuteNextFactoryLineStep__FinishesDispatchOnFailure(t *testing.T) {
	testExecuteNextFactoryLineStepFinishesDispatchWithResult(t, models.CanvasRunResultFailed)
}

func Test__RunFinalizer__ExecuteNextFactoryLineStep__FinishesDispatchOnCancellation(t *testing.T) {
	testExecuteNextFactoryLineStepFinishesDispatchWithResult(t, models.CanvasRunResultCancelled)
}

func Test__RunFinalizer__ExecuteNextFactoryLineStep__KeepsDispatchAfterSettledStepRetry(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(database.Conn(), "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)

	line, err := factory.CreateLine(database.Conn(), "ship", nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
	secondApp, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-two", "start-two")
	require.NoError(t, line.Update(database.Conn(), nil, []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: firstApp.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: secondApp.ID, Entrypoint: secondEntry},
	}, nil))

	var dispatch *models.FactoryWorkOrderLineDispatch
	var inFlight *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var dispatchErr error
		dispatch, _, dispatchErr = line.Dispatch(tx, order)
		if dispatchErr != nil {
			return dispatchErr
		}
		var startErr error
		inFlight, startErr = dispatch.EnqueueOrStartStep(tx, order, 1)
		return startErr
	}))
	require.NotNil(t, inFlight.Run)

	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		_, _, retryErr := order.RetryLineStep(tx, line, 1)
		return retryErr
	}))

	now := time.Now()
	require.NoError(t, database.Conn().Model(inFlight.Run).Updates(map[string]any{
		"state":       models.CanvasRunStateFinished,
		"result":      models.CanvasRunResultCancelled,
		"updated_at":  &now,
		"finished_at": &now,
	}).Error)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		_, _, advanceErr := finalizer.executeNextFactoryLineStep(tx, inFlight.Run.ID)
		return advanceErr
	}))

	reloaded, err := models.FindWorkOrderLineDispatch(database.Conn(), dispatch.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateActive, reloaded.State)
	assert.Empty(t, reloaded.Result)
}

func Test__RunFinalizer__StaleCompletionDoesNotAdvanceChangedStage(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.Conn()
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)
	first, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "first", "start-first")
	second, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "second", "start-second")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: first.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: second.ID, Entrypoint: secondEntry},
	})
	require.NoError(t, err)

	var dispatch *models.FactoryWorkOrderLineDispatch
	var result *models.FactoryLineStepResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var dispatchErr error
		dispatch, result, dispatchErr = line.Dispatch(tx, order)
		if dispatchErr != nil {
			return dispatchErr
		}
		return dispatch.EnterStage(tx, "phase-1")
	}))
	finishPassedRun(t, result.Run)
	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	var pending []factoryLinePendingRun
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		pending, _, err = finalizer.executeNextFactoryLineStep(tx, result.Run.ID)
		return err
	}))
	assert.Empty(t, pending)
	reloaded, err := models.FindWorkOrderLineDispatch(db, dispatch.ID)
	require.NoError(t, err)
	assert.Equal(t, "phase-1", reloaded.CurrentStageKey)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateActive, reloaded.State)
}

func Test__RunFinalizer__MovedExecutionCannotAdvanceAfterReturningToSourceStage(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Move task", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)
	first, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "first", "start")
	second, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "second", "start")
	line, err := factory.CreateLine(db, "move", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: first.ID, Entrypoint: entry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: second.ID, Entrypoint: secondEntry},
	})
	require.NoError(t, err)
	dispatch, original, err := line.Dispatch(db, order)
	require.NoError(t, err)
	var moved *models.FactoryTaskMoveResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		moved, err = order.MoveFromRun(tx, original.Run.ID, models.FactoryTaskMoveTo{Stage: "phase-1"})
		return err
	}))
	require.Len(t, moved.Started, 1)
	destination := moved.Started[0]
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := order.MoveFromRun(tx, destination.Run.ID, models.FactoryTaskMoveTo{Stage: "phase-0"})
		return err
	}))
	finishPassedRun(t, original.Run)
	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		pending, _, err := finalizer.executeNextFactoryLineStep(tx, original.Run.ID)
		assert.Empty(t, pending)
		return err
	}))
	reloaded, err := models.FindWorkOrderLineDispatch(db, dispatch.ID)
	require.NoError(t, err)
	assert.Equal(t, "phase-0", reloaded.CurrentStageKey)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateActive, reloaded.State)
}

// A rerun can start a step on the traversal while the run of an earlier
// step is finalized. The finalizer must leave that traversal alone: it
// must not cancel the live step, and it must not open a second one.
func Test__RunFinalizer__ExecuteNextFactoryLineStep__KeepsDispatchWithOpenStep(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(database.Conn(), "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)

	line, err := factory.CreateLine(database.Conn(), "ship", nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
	secondApp, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-two", "start-two")
	require.NoError(t, line.Update(database.Conn(), nil, []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: firstApp.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: secondApp.ID, Entrypoint: secondEntry},
	}, nil))

	var dispatch *models.FactoryWorkOrderLineDispatch
	var finalized *models.FactoryLineStepResult
	var stillOpen *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var dispatchErr error
		dispatch, finalized, dispatchErr = line.Dispatch(tx, order)
		if dispatchErr != nil {
			return dispatchErr
		}
		var startErr error
		stillOpen, startErr = dispatch.EnqueueOrStartStep(tx, order, 1)
		return startErr
	}))
	require.NotNil(t, finalized.Run)
	require.NotNil(t, stillOpen.Run)

	now := time.Now()
	require.NoError(t, database.Conn().Model(finalized.Run).Updates(map[string]any{
		"state":       models.CanvasRunStateFinished,
		"result":      models.CanvasRunResultCancelled,
		"updated_at":  &now,
		"finished_at": &now,
	}).Error)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		_, _, advanceErr := finalizer.executeNextFactoryLineStep(tx, finalized.Run.ID)
		return advanceErr
	}))

	reloaded, err := models.FindWorkOrderLineDispatch(database.Conn(), dispatch.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateActive, reloaded.State)
	assert.Empty(t, reloaded.Result)

	open, err := models.FindWorkOrderExecutionByRunID(database.Conn(), stillOpen.Run.ID)
	require.NoError(t, err)
	assert.NotEqual(t, models.FactoryWorkOrderExecutionStatusFinished, open.Status,
		"the step the rerun started keeps running")

	settled, err := models.FindWorkOrderExecutionByRunID(database.Conn(), finalized.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusFinished, settled.Status,
		"the finished run still records its own step as finished")
}

func testExecuteNextFactoryLineStepFinishesDispatchWithResult(t *testing.T, terminalResult string) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(database.Conn(), "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)

	line, err := factory.CreateLine(database.Conn(), "ship", nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
	secondApp, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-two", "start-two")
	require.NoError(t, line.Update(database.Conn(), nil, []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: firstApp.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: secondApp.ID, Entrypoint: secondEntry},
	}, nil))

	var dispatch *models.FactoryWorkOrderLineDispatch
	var result *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var dispatchErr error
		dispatch, result, dispatchErr = line.Dispatch(tx, order)
		return dispatchErr
	}))

	now := time.Now()
	require.NoError(t, database.Conn().Model(result.Run).Updates(map[string]any{
		"state":       models.CanvasRunStateFinished,
		"result":      terminalResult,
		"updated_at":  &now,
		"finished_at": &now,
	}).Error)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	var pending []factoryLinePendingRun
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var advanceErr error
		pending, _, advanceErr = finalizer.executeNextFactoryLineStep(tx, result.Run.ID)
		return advanceErr
	}))
	assert.Empty(t, pending, "a non-passed result never starts the next step")

	reloaded, err := models.FindWorkOrderLineDispatch(database.Conn(), dispatch.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, reloaded.State)
	assert.Equal(t, terminalResult, reloaded.Result)
}

// A work order can close while a step run is still executing. When that run
// later passes, the traversal must not advance — and it must not stay active
// either, or the reopened order could never dispatch again.
func Test__RunFinalizer__ExecuteNextFactoryLineStep__CancelsDispatchWhenOrderClosedMidTraversal(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(database.Conn(), "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)

	line, err := factory.CreateLine(database.Conn(), "ship", nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
	secondApp, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-two", "start-two")
	require.NoError(t, line.Update(database.Conn(), nil, []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: firstApp.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: secondApp.ID, Entrypoint: secondEntry},
	}, nil))

	var dispatch *models.FactoryWorkOrderLineDispatch
	var result *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var dispatchErr error
		dispatch, result, dispatchErr = line.Dispatch(tx, order)
		return dispatchErr
	}))

	_, err = order.Close(database.Conn(), models.FactoryWorkOrderResultCompleted, &r.User)
	require.NoError(t, err)

	now := time.Now()
	require.NoError(t, database.Conn().Model(result.Run).Updates(map[string]any{
		"state":       models.CanvasRunStateFinished,
		"result":      models.CanvasRunResultPassed,
		"updated_at":  &now,
		"finished_at": &now,
	}).Error)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	var pending []factoryLinePendingRun
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var advanceErr error
		pending, _, advanceErr = finalizer.executeNextFactoryLineStep(tx, result.Run.ID)
		return advanceErr
	}))
	assert.Empty(t, pending, "a closed order never starts the next step")

	reloaded, err := models.FindWorkOrderLineDispatch(database.Conn(), dispatch.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderLineDispatchStateFinished, reloaded.State,
		"an abandoned traversal must not stay active")
	assert.Equal(t, models.CanvasRunResultCancelled, reloaded.Result)
	assert.NotNil(t, reloaded.FinishedAt)
}

// Test__RunFinalizer__ExecuteNextFactoryLineStep__LineEditMidTraversalDoesNotChangeNextStep
// covers acceptance criterion 3: editing a line's steps while a work order
// is mid-traversal doesn't change which step runs next for that traversal.
func Test__RunFinalizer__ExecuteNextFactoryLineStep__LineEditMidTraversalDoesNotChangeNextStep(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(database.Conn(), "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)

	line, err := factory.CreateLine(database.Conn(), "ship", nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
	secondApp, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-two", "start-two")
	require.NoError(t, line.Update(database.Conn(), nil, []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: firstApp.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: secondApp.ID, Entrypoint: secondEntry},
	}, nil))

	var result *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var dispatchErr error
		_, result, dispatchErr = line.Dispatch(tx, order)
		return dispatchErr
	}))

	// Edit the line mid-traversal: insert a new first step and rename the
	// steps the snapshot already captured. The live line no longer agrees
	// with the dispatch's snapshot about what "step two" is.
	insertedApp, insertedEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "inserted", "start-inserted")
	require.NoError(t, line.Update(database.Conn(), nil, []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: insertedApp.ID, Entrypoint: insertedEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: firstApp.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: secondApp.ID, Entrypoint: secondEntry},
	}, nil))

	now := time.Now()
	require.NoError(t, database.Conn().Model(result.Run).Updates(map[string]any{
		"state":       models.CanvasRunStateFinished,
		"result":      models.CanvasRunResultPassed,
		"updated_at":  &now,
		"finished_at": &now,
	}).Error)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	var pending []factoryLinePendingRun
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var advanceErr error
		pending, _, advanceErr = finalizer.executeNextFactoryLineStep(tx, result.Run.ID)
		return advanceErr
	}))

	require.Len(t, pending, 1)
	assert.Equal(t, secondApp.ID, pending[0].workflowID,
		"advancement reads the dispatch's snapshot, not the edited live line")

	secondExecution, err := models.FindWorkOrderExecutionByRunID(database.Conn(), pending[0].runID)
	require.NoError(t, err)
	assert.Equal(t, 1, secondExecution.StepIndex)
	assert.Equal(t, secondApp.Name, secondExecution.StepName,
		"the snapshot's original automation name, unaffected by the later line edit")
}

// dispatchWorkOrderForTest promotes a draft order to open, mirroring
// the dispatch API — needed by tests that poke `StartStep` directly.
func dispatchWorkOrderForTest(t *testing.T, order *models.FactoryWorkOrder) {
	t.Helper()
	_, err := order.UpdateStatus(database.Conn(), models.FactoryWorkOrderStatusUpdate{
		ToState: models.FactoryWorkOrderStateOpen,
	})
	require.NoError(t, err)
}

func Test__RunFinalizer__FinalizeRunAdvancesFactoryLineInSameTransaction(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(database.Conn(), "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)

	line, err := factory.CreateLine(database.Conn(), "ship", nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
	secondApp, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-two", "start-two")

	steps := []models.FactoryLineStep{
		{
			Type:       models.FactoryLineStepTypeRunApp,
			AppID:      firstApp.ID,
			Entrypoint: firstEntry,
		},
		{
			Type:       models.FactoryLineStepTypeRunApp,
			AppID:      secondApp.ID,
			Entrypoint: secondEntry,
		},
	}
	require.NoError(t, line.Update(database.Conn(), nil, steps, nil))

	var firstResult *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var startErr error
		_, firstResult, startErr = line.Dispatch(tx, order)
		return startErr
	}))

	require.NoError(t, database.Conn().Model(firstResult.Run).Updates(map[string]any{
		"state": models.CanvasRunStateStarted,
	}).Error)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	require.NoError(t, finalizer.finalizeRun(firstApp.ID, firstResult.Run.ID, runFinalizerTriggerEventTerminal))

	updatedRun, err := models.FindCanvasRunInTransaction(database.Conn(), firstApp.ID, firstResult.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateFinished, updatedRun.State)
	assert.Equal(t, models.CanvasRunResultPassed, updatedRun.Result)

	firstExecution, err := models.FindWorkOrderExecutionByRunID(database.Conn(), firstResult.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusFinished, firstExecution.Status)

	var secondRun models.CanvasRun
	require.NoError(t, database.Conn().
		Where("workflow_id = ? AND state = ?", secondApp.ID, models.CanvasRunStatePending).
		First(&secondRun).Error)

	secondExecution, err := models.FindWorkOrderExecutionByRunID(database.Conn(), secondRun.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, secondExecution.StepIndex)
	assert.Equal(t, secondApp.Name, secondExecution.StepName)
}

func Test__RunFinalizer__FinalizeRunRollsBackWhenFactoryLineAdvanceFails(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(database.Conn(), "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)

	line, err := factory.CreateLine(database.Conn(), "ship", nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
	secondApp, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-two", "start-two")

	steps := []models.FactoryLineStep{
		{
			Type:       models.FactoryLineStepTypeRunApp,
			AppID:      firstApp.ID,
			Entrypoint: firstEntry,
		},
		{
			Type:       models.FactoryLineStepTypeRunApp,
			AppID:      secondApp.ID,
			Entrypoint: "missing-entrypoint",
		},
	}
	require.NoError(t, line.Update(database.Conn(), nil, steps, nil))

	var firstResult *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var startErr error
		_, firstResult, startErr = line.Dispatch(tx, order)
		return startErr
	}))

	require.NoError(t, database.Conn().Model(firstResult.Run).Updates(map[string]any{
		"state": models.CanvasRunStateStarted,
	}).Error)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	err = finalizer.finalizeRun(firstApp.ID, firstResult.Run.ID, runFinalizerTriggerEventTerminal)
	require.Error(t, err)

	updatedRun, err := models.FindCanvasRunInTransaction(database.Conn(), firstApp.ID, firstResult.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateStarted, updatedRun.State)

	firstExecution, err := models.FindWorkOrderExecutionByRunID(database.Conn(), firstResult.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderExecutionStatusPending, firstExecution.Status)
}

func Test__RunFinalizer__ExecuteNextFactoryLineStep__RollsUpUsageWhenAlreadyFinished(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(database.Conn(), "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)

	line, err := factory.CreateLine(database.Conn(), "ship", nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
	secondApp, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-two", "start-two")
	require.NoError(t, line.Update(database.Conn(), nil, []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: firstApp.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: secondApp.ID, Entrypoint: secondEntry},
	}, nil))

	var firstResult *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var startErr error
		_, firstResult, startErr = line.Dispatch(tx, order)
		return startErr
	}))

	recordFactoryLLMUsage(t, r.Organization.ID, firstResult.Run.ID)

	now := time.Now()
	require.NoError(t, database.Conn().Model(firstResult.Run).Updates(map[string]any{
		"state":       models.CanvasRunStateFinished,
		"result":      models.CanvasRunResultPassed,
		"updated_at":  &now,
		"finished_at": &now,
	}).Error)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		_, _, advanceErr := finalizer.executeNextFactoryLineStep(tx, firstResult.Run.ID)
		return advanceErr
	}))

	firstExecution, err := models.FindWorkOrderExecutionByRunID(database.Conn(), firstResult.Run.ID)
	require.NoError(t, err)
	clearFactoryExecutionUsageCache(t, firstExecution.ID)

	var pending []factoryLinePendingRun
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var advanceErr error
		pending, _, advanceErr = finalizer.executeNextFactoryLineStep(tx, firstResult.Run.ID)
		return advanceErr
	}))
	assert.Empty(t, pending)

	updated, err := models.FindWorkOrderExecutionByRunID(database.Conn(), firstResult.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1_000_000), updated.TotalTokens)
	assert.Equal(t, int64(300), updated.CostCents)

	var stepCount int64
	require.NoError(t, database.Conn().Model(&models.FactoryWorkOrderExecution{}).
		Where("line_dispatch_id = ?", firstExecution.LineDispatchID).
		Count(&stepCount).Error)
	assert.Equal(t, int64(2), stepCount)
}

func setupCancelledComponentRun(t *testing.T, r *support.ResourceRegistry) (*models.Canvas, *models.CanvasRun) {
	t.Helper()
	node := "component-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{NodeID: node, Type: models.NodeTypeComponent},
		},
		[]models.Edge{},
	)

	event := support.EmitCanvasEventForNode(t, canvas.ID, node, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), event)
	require.NoError(t, err)
	require.NoError(t, event.Routed())

	execution := support.CreateCanvasNodeExecution(t, canvas.ID, node, event.ID, event.ID)
	execution.RunID = run.ID
	require.NoError(t, database.Conn().Save(execution).Error)
	require.NoError(t, execution.Cancel(nil))
	return canvas, run
}

func setupPassedComponentRun(t *testing.T, r *support.ResourceRegistry) (*models.Canvas, *models.CanvasRun, *models.CanvasEvent) {
	t.Helper()
	trigger := "trigger-1"
	node := "component-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{NodeID: trigger, Type: models.NodeTypeTrigger},
			{NodeID: node, Type: models.NodeTypeComponent},
		},
		[]models.Edge{
			{SourceID: trigger, TargetID: node, Channel: "default"},
		},
	)

	triggerEvent := support.EmitCanvasEventForNode(t, canvas.ID, trigger, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(database.Conn(), triggerEvent)
	require.NoError(t, err)
	require.NoError(t, triggerEvent.Routed())

	execution := support.CreateCanvasNodeExecution(t, canvas.ID, node, triggerEvent.ID, triggerEvent.ID)
	execution.RunID = run.ID
	require.NoError(t, database.Conn().Save(execution).Error)
	_, err = execution.Pass(map[string][]any{"default": {map[string]any{}}})
	require.NoError(t, err)
	return canvas, run, triggerEvent
}

func attachPlanningSessionToRun(t *testing.T, r *support.ResourceRegistry, canvasID, runID uuid.UUID) *models.FactoryPlanningSession {
	t.Helper()
	factoryModel, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	now := time.Now()
	session := &models.FactoryPlanningSession{
		ID:              uuid.New(),
		OrganizationID:  r.Organization.ID,
		FactoryID:       factoryModel.ID,
		CreatedByUserID: &r.User,
		Repository:      "acme/payments",
		Kind:            models.PlanningSessionKindTaskCreation,
		State:           models.PlanningSessionStateRunning,
		CanvasID:        &canvasID,
		CanvasRunID:     &runID,
		HeartbeatAt:     now,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	require.NoError(t, database.Conn().Create(session).Error)
	return session
}

func Test__RunFinalizer__FinalizeRun__RollsUpUsageWhenAlreadyFinished(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factory.CreateWorkOrder(database.Conn(), "Ship feature", "", &r.User, nil, nil)
	require.NoError(t, err)
	dispatchWorkOrderForTest(t, order)

	line, err := factory.CreateLine(database.Conn(), "ship", nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-one", "start-one")
	secondApp, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "step-two", "start-two")
	require.NoError(t, line.Update(database.Conn(), nil, []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: firstApp.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: secondApp.ID, Entrypoint: secondEntry},
	}, nil))

	var firstResult *models.FactoryLineStepResult
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		var startErr error
		_, firstResult, startErr = line.Dispatch(tx, order)
		return startErr
	}))

	recordFactoryLLMUsage(t, r.Organization.ID, firstResult.Run.ID)
	require.NoError(t, database.Conn().Model(firstResult.Run).Updates(map[string]any{
		"state": models.CanvasRunStateStarted,
	}).Error)

	amqpURL, _ := config.RabbitMQURL()
	finalizer := NewRunFinalizer(amqpURL, r.Registry)
	require.NoError(t, finalizer.finalizeRun(firstApp.ID, firstResult.Run.ID, runFinalizerTriggerEventTerminal))

	firstExecution, err := models.FindWorkOrderExecutionByRunID(database.Conn(), firstResult.Run.ID)
	require.NoError(t, err)
	clearFactoryExecutionUsageCache(t, firstExecution.ID)

	require.NoError(t, finalizer.finalizeRun(firstApp.ID, firstResult.Run.ID, runFinalizerTriggerEventTerminal))

	updated, err := models.FindWorkOrderExecutionByRunID(database.Conn(), firstResult.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1_000_000), updated.TotalTokens)
	assert.Equal(t, int64(300), updated.CostCents)

	var stepCount int64
	require.NoError(t, database.Conn().Model(&models.FactoryWorkOrderExecution{}).
		Where("line_dispatch_id = ?", firstExecution.LineDispatchID).
		Count(&stepCount).Error)
	assert.Equal(t, int64(2), stepCount)
}

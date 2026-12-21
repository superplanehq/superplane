package factories

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
)

// Test__DispatchWorkOrder__CreatesLineDispatchWithSnapshot covers acceptance
// criterion 1: dispatching a work order creates one line dispatch with the
// line's current steps snapshotted, and step 1's execution references it.
func Test__DispatchWorkOrder__CreatesLineDispatchWithSnapshot(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	creator := support.CreateUser(t, r, r.Organization.ID)
	owner := support.CreateUser(t, r, r.Organization.ID)
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &creator.ID, []uuid.UUID{creator.ID, owner.ID}, nil)
	require.NoError(t, err)

	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	resp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)

	require.Len(t, resp.Order.LineDispatches, 1)
	dispatch := resp.Order.LineDispatches[0]
	assert.Equal(t, pb.WorkOrderLineDispatch_STATE_ACTIVE, dispatch.State)
	assert.Equal(t, line.Name, dispatch.Line.Name)
	assert.Empty(t, dispatch.Model)
	require.Len(t, dispatch.Steps, 1)
	assert.Equal(t, app.Name, dispatch.Steps[0].Name)
	require.Len(t, dispatch.StepExecutions, 1)
	assert.Equal(t, pb.WorkOrderExecution_STATE_PENDING, dispatch.StepExecutions[0].State)

	reloaded, err := factoryModel.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateOpen, reloaded.State)
	assert.ElementsMatch(t, []uuid.UUID{creator.ID, owner.ID}, reloaded.AssigneeIDs())

	active, err := order.FindActiveLineDispatch(db)
	require.NoError(t, err)
	assert.Equal(t, dispatch.Id, active.ID.String())
}

func TestDispatchNamesTheUserWhoPressedStartOnTheFirstRun(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(), OrderId: order.ID.String(), LineName: line.Name,
	})
	require.NoError(t, err)

	var run models.CanvasRun
	require.NoError(t, db.Where("factory_context->>'workOrderId' = ?", order.ID.String()).First(&run).Error)
	require.NotNil(t, run.FactoryContext)
	assert.Equal(t, r.User.String(), run.FactoryContext.Data().InitiatorID)
	assert.Equal(t, "Manual", run.FactoryContext.Data().Trigger)
}

func TestDispatchThinkingLevelsRequireCompatibleLineRunners(t *testing.T) {
	for _, components := range [][]string{
		{runnerCodex}, {runnerClaudeCode}, {models.SuperPlaneRunnerComponent}, {runnerOpenRouter}, {runnerCodex, runnerClaudeCode},
	} {
		for _, level := range []string{"minimal", "xhigh", "max", "high", "default"} {
			t.Run(strings.Join(components, "+")+"/"+level, func(t *testing.T) {
				r := support.Setup(t)
				db := database.DB(t.Context())
				factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
				require.NoError(t, err)
				order, err := factory.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
				require.NoError(t, err)
				var steps []models.FactoryLineStep
				for _, component := range components {
					app := createLineAppWithRunner(t, r, factory.ID, component, "integration", "")
					steps = append(steps, models.FactoryLineStep{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"})
				}
				line, err := factory.CreateLine(db, "ship", steps)
				require.NoError(t, err)
				ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
				response, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
					FactoryId: factory.ID.String(), OrderId: order.ID.String(), LineName: line.Name, ThinkingLevel: level,
				})
				codexOnly := len(components) == 1 && components[0] == runnerCodex
				if level == "high" || level == "default" || codexOnly && (level == "minimal" || level == "xhigh") {
					require.NoError(t, err)
					require.Len(t, response.Order.LineDispatches, 1)
					assert.Equal(t, level, response.Order.LineDispatches[0].ThinkingLevel)
					return
				}
				require.Error(t, err)
				code, _, ok := grpcerrors.HandlerStatus(err)
				require.True(t, ok)
				assert.Equal(t, codes.InvalidArgument, code)
				_, err = order.FindActiveLineDispatch(db)
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			})
		}
	}
}

func TestDispatchThinkingLevelsFollowClaudeTaskOwnerModel(t *testing.T) {
	r, factory := resetTestFactory(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
	subscription, provider := true, string(models.SubscriptionProviderClaude)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: &subscription, MemberSubscriptionProvider: &provider,
	}))
	owner := support.CreateUser(t, r, r.Organization.ID)
	connectClaudeForTest(t, db, r.Organization.ID, r.User)
	connectClaudeForTest(t, db, r.Organization.ID, owner.ID)
	connection, err := models.FindClaudeConnection(db, r.Organization.ID, owner.ID)
	require.NoError(t, err)
	catalog := []models.ClaudeModel{
		{ID: "opus", ResolvedModel: "claude-opus-5-5", SupportedEffortLevels: &[]string{"low", "medium", "high", "xhigh", "max"}},
		{ID: "sonnet", ResolvedModel: "claude-sonnet-5-5"},
		{ID: "haiku", ResolvedModel: "claude-haiku-4-5", SupportedEffortLevels: &[]string{}},
	}
	require.NoError(t, connection.FinishCatalog(db, catalog, time.Now()))
	app := createLineAppWithRunner(t, r, factory.ID, runnerClaudeCode, "subscription", "opus")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)
	noEffortApp := createLineAppWithRunner(t, r, factory.ID, runnerClaudeCode, "subscription", "haiku")
	laterStartLine, err := factory.CreateLine(db, "later-start", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: noEffortApp.ID, Entrypoint: "start"},
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	t.Run("later start skips the model with no effort options", func(t *testing.T) {
		order, err := factory.CreateWorkOrder(db, "Start at the second step", "", &r.User, []uuid.UUID{owner.ID}, nil)
		require.NoError(t, err)
		response, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
			FactoryId: factory.ID.String(), OrderId: order.ID.String(), LineName: laterStartLine.Name,
			StartStepIndex: 1, ThinkingLevel: "high",
		})
		require.NoError(t, err)
		require.Len(t, response.Order.LineDispatches, 1)
		dispatch := response.Order.LineDispatches[0]
		assert.Equal(t, "high", dispatch.ThinkingLevel)
		require.Len(t, dispatch.StepExecutions, 1)
		assert.Equal(t, int32(1), dispatch.StepExecutions[0].StepIndex)
	})

	t.Run("script-only step does not restrict prompt effort", func(t *testing.T) {
		scriptApp := createLineAppWithRunner(t, r, factory.ID, runnerClaudeCode, "subscription", "haiku")
		version, err := models.FindLiveCanvasVersionInTransaction(db, scriptApp.ID)
		require.NoError(t, err)
		for _, node := range version.Nodes {
			if node.ComponentName() == runnerClaudeCode {
				node.Configuration["steps"] = []any{map[string]any{"type": "bash", "script": "true"}}
			}
		}
		require.NoError(t, db.Save(version).Error)
		mixedLine, err := factory.CreateLine(db, "scripts-and-prompts", []models.FactoryLineStep{
			{Type: models.FactoryLineStepTypeRunApp, AppID: scriptApp.ID, Entrypoint: "start"},
			{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
		})
		require.NoError(t, err)
		order, err := factory.CreateWorkOrder(db, "Run scripts and prompts", "", &r.User, []uuid.UUID{owner.ID}, nil)
		require.NoError(t, err)

		options, err := ListFactoryLineRunnerModels(ctx, r.Organization.ID.String(), &pb.ListFactoryLineRunnerModelsRequest{
			FactoryId: factory.ID.String(), OrderId: order.ID.String(), LineName: mixedLine.Name,
		})
		require.NoError(t, err)
		assert.Contains(t, options.GetDefaultThinking().GetSupportedEffortLevels(), "max")

		response, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
			FactoryId: factory.ID.String(), OrderId: order.ID.String(), LineName: mixedLine.Name, ThinkingLevel: "max",
		})
		require.NoError(t, err)
		require.Len(t, response.Order.LineDispatches, 1)
		assert.Equal(t, "max", response.Order.LineDispatches[0].ThinkingLevel)
	})

	for _, scenario := range []struct {
		name  string
		model string
		level string
		allow bool
	}{
		{name: "inherited model supports max", level: "max", allow: true},
		{name: "selected model supports extra high", model: "opus", level: "xhigh", allow: true},
		{name: "selected model has unknown effort", model: "sonnet", level: "xhigh"},
		{name: "selected model has no effort options", model: "haiku", level: "low"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			order, err := factory.CreateWorkOrder(db, scenario.name, "", &r.User, []uuid.UUID{owner.ID}, nil)
			require.NoError(t, err)
			response, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
				FactoryId: factory.ID.String(), OrderId: order.ID.String(), LineName: line.Name,
				Model: scenario.model, ThinkingLevel: scenario.level,
			})
			if scenario.allow {
				require.NoError(t, err)
				require.Len(t, response.Order.LineDispatches, 1)
				assert.Equal(t, scenario.level, response.Order.LineDispatches[0].ThinkingLevel)
				dispatch, err := order.FindActiveLineDispatch(db)
				require.NoError(t, err)
				assert.Equal(t, scenario.model, dispatch.Model)
				return
			}
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
			_, err = order.FindActiveLineDispatch(db)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		})
	}

	t.Run("saved retry rejects effort removed from the owner's catalog", func(t *testing.T) {
		callerConnection, err := models.FindClaudeConnection(db, r.Organization.ID, r.User)
		require.NoError(t, err)
		savedModel := catalog[1]
		savedModel.SupportedEffortLevels = &[]string{"high", "max"}
		originalCatalog := []models.ClaudeModel{catalog[0], savedModel, catalog[2]}
		require.NoError(t, callerConnection.FinishCatalog(db, originalCatalog, time.Now()))

		order, err := factory.CreateWorkOrder(db, "Retry with saved effort", "", &r.User, []uuid.UUID{owner.ID}, nil)
		require.NoError(t, err)
		steps, err := laterStartLine.ExecutionPlan(db)
		require.NoError(t, err)
		prior := support.CreateFactoryLineDispatch(t, r.Organization.ID, factory.ID, order.ID, laterStartLine.ID, laterStartLine.Name, steps)
		require.NoError(t, db.Model(prior).Updates(map[string]any{
			"state": models.FactoryWorkOrderLineDispatchStateFinished, "model": savedModel.ID, "thinking_level": "max",
		}).Error)

		savedModel.SupportedEffortLevels = &[]string{"high"}
		require.NoError(t, connection.FinishCatalog(db, []models.ClaudeModel{catalog[0], savedModel, catalog[2]}, time.Now()))
		request := &pb.DispatchWorkOrderRequest{
			FactoryId: factory.ID.String(), OrderId: order.ID.String(), LineName: laterStartLine.Name,
			StartStepIndex: 1, ReplaceActive: true, Model: "opus", ThinkingLevel: "high",
		}
		_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), request)
		require.Error(t, err)
		assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
		assert.Contains(t, grpcerrors.StatusMessage(err), `do not support "max" thinking`)
		_, err = order.FindActiveLineDispatch(db)
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

		require.NoError(t, connection.FinishCatalog(db, originalCatalog, time.Now()))
		response, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), request)
		require.NoError(t, err)
		require.Len(t, response.Order.LineDispatches, 1)
		dispatch := response.Order.LineDispatches[0]
		assert.Equal(t, prior.ID.String(), dispatch.Id)
		assert.Equal(t, "max", dispatch.ThinkingLevel)
		require.Len(t, dispatch.StepExecutions, 1)
		assert.Equal(t, int32(1), dispatch.StepExecutions[0].StepIndex)
		active, err := order.FindActiveLineDispatch(db)
		require.NoError(t, err)
		assert.Equal(t, savedModel.ID, active.Model)
	})
}

func Test__DispatchWorkOrder__ClearsAutoStartLine(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)
	creator := support.CreateUser(t, r, r.Organization.ID)
	owner := support.CreateUser(t, r, r.Organization.ID)
	order, err := factoryModel.CreateWorkOrderWithAutoStart(db, "Ship it", "", &creator.ID, []uuid.UUID{creator.ID, owner.ID}, nil, &line.ID)
	require.NoError(t, err)
	require.NotNil(t, order.AutoStartLineID)

	resp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)
	assert.Empty(t, resp.Order.GetAutoStartLineId())

	reloaded, err := factoryModel.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateOpen, reloaded.State)
	assert.Nil(t, reloaded.AutoStartLineID)
	assert.ElementsMatch(t, []uuid.UUID{creator.ID, owner.ID}, reloaded.AssigneeIDs())
}

func Test__DispatchWorkOrder__CompletesActiveAnalysisRun(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)

	analysisCanvas := createOnWorkOrderCanvas(t, r, factoryModel.ID)
	analysisRun, err := models.CreateCanvasRunInTransaction(
		db,
		analysisCanvas.ID,
		"start",
		models.CanvasRunStateStarted,
		"",
	)
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    analysisCanvas.ID,
		CanvasRunID: analysisRun.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	event := support.EmitCanvasEventForNode(t, analysisCanvas.ID, "start", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, analysisCanvas.ID, backlogRefinementNodeID, event.ID, event.ID)
	require.NoError(t, db.Model(execution).Update("run_id", analysisRun.ID).Error)

	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)

	updatedSession, err := models.FindPlanningSession(db, r.Organization.ID, factoryModel.ID, session.ID)
	require.NoError(t, err)
	assert.Equal(t, models.PlanningSessionStateEnded, updatedSession.State)

	updatedRun, err := models.FindUnscopedCanvasRun(db, analysisRun.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateCancelling, updatedRun.State)
	assert.Equal(t, models.CanvasRunResultPassed, updatedRun.Result)
	result, err := updatedRun.CalculateResult(db)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunResultPassed, result)

	updatedExecution, err := models.FindNodeExecutionInTransaction(db, analysisCanvas.ID, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasNodeExecutionStateCancelling, updatedExecution.State)
}

// Test__DispatchWorkOrder__RejectsWhenAlreadyActive covers acceptance
// criterion 5: a work order with an active line dispatch cannot be
// dispatched again.
func Test__DispatchWorkOrder__RejectsWhenAlreadyActive(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)

	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)

	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.Error(t, err)
	code, _, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.FailedPrecondition, code)
}

// Test__DispatchWorkOrder__SecondDispatchAfterFirstFinishesCreatesSeparateTraversal
// covers acceptance criterion 4: dispatching a work order to the same line
// twice, after the first traversal finishes, produces two traversals shown
// separately by the API.
func Test__DispatchWorkOrder__SecondDispatchAfterFirstFinishesCreatesSeparateTraversal(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)

	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	firstResp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)
	require.Len(t, firstResp.Order.LineDispatches, 1)
	firstDispatchID := firstResp.Order.LineDispatches[0].Id

	firstDispatch, err := models.FindWorkOrderLineDispatch(db, uuid.MustParse(firstDispatchID))
	require.NoError(t, err)
	require.NoError(t, firstDispatch.Finish(db, models.CanvasRunResultFailed))

	secondResp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)

	require.Len(t, secondResp.Order.LineDispatches, 2,
		"two separate traversals of the same line, not one merged bucket")
	assert.Equal(t, firstDispatchID, secondResp.Order.LineDispatches[0].Id)
	assert.Equal(t, pb.WorkOrderLineDispatch_STATE_FINISHED, secondResp.Order.LineDispatches[0].State)
	assert.Equal(t, pb.WorkOrderLineDispatch_RESULT_FAILED, secondResp.Order.LineDispatches[0].Result)
	assert.NotEqual(t, firstDispatchID, secondResp.Order.LineDispatches[1].Id)
	assert.Equal(t, pb.WorkOrderLineDispatch_STATE_ACTIVE, secondResp.Order.LineDispatches[1].State)
}

func Test__DispatchWorkOrder__ReplaceActiveFinishesCurrentAndStartsAgain(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())

	factoryModel, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factoryModel.CreateWorkOrder(database.DB(t.Context()), "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)

	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	line, err := factoryModel.CreateLine(database.DB(t.Context()), "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	firstResp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)
	firstID := firstResp.Order.LineDispatches[0].Id

	resp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId:     factoryModel.ID.String(),
		OrderId:       order.ID.String(),
		LineName:      line.Name,
		ReplaceActive: true,
	})
	require.NoError(t, err)
	require.Len(t, resp.Order.LineDispatches, 2)
	assert.Equal(t, firstID, resp.Order.LineDispatches[0].Id)
	assert.Equal(t, pb.WorkOrderLineDispatch_STATE_FINISHED, resp.Order.LineDispatches[0].State)
	assert.Equal(t, pb.WorkOrderLineDispatch_STATE_ACTIVE, resp.Order.LineDispatches[1].State)
	assert.Equal(t, int32(0), resp.Order.LineDispatches[1].StepExecutions[0].StepIndex)
}

func Test__DispatchWorkOrder__StartsAtRequestedStep(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	secondApp, secondEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-two", "start-two")
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: firstApp.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: secondApp.ID, Entrypoint: secondEntry},
	})
	require.NoError(t, err)

	resp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId:      factoryModel.ID.String(),
		OrderId:        order.ID.String(),
		LineName:       line.Name,
		StartStepIndex: 1,
	})
	require.NoError(t, err)
	require.Len(t, resp.Order.LineDispatches, 1)
	require.Len(t, resp.Order.LineDispatches[0].StepExecutions, 1)
	assert.Equal(t, int32(1), resp.Order.LineDispatches[0].StepExecutions[0].StepIndex)
	assert.Equal(t, secondApp.Name, resp.Order.LineDispatches[0].StepExecutions[0].Step)
}

func Test__DispatchWorkOrder__RerunSavedStepAfterLineShortens(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	seedHostedModels(t, db, models.UsageProviderOpenRouter, "claude-sonnet-4-6", "claude-opus-4-6")

	order, err := factoryModel.CreateWorkOrder(db, "Improve AGENTS.md", "", &r.User, nil, nil)
	require.NoError(t, err)

	firstApp, firstEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "plan", "start-plan")
	secondApp := createLineAppWithRunner(t, r, factoryModel.ID, runnerOpenRouter, "hosted", "claude-sonnet-4-6")
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: firstApp.ID, Entrypoint: firstEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: secondApp.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	firstResp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId:     factoryModel.ID.String(),
		OrderId:       order.ID.String(),
		LineName:      line.Name,
		Model:         "claude-sonnet-4-6",
		ThinkingLevel: "low",
	})
	require.NoError(t, err)
	require.Len(t, firstResp.Order.LineDispatches, 1)
	firstID := firstResp.Order.LineDispatches[0].Id

	firstDispatch, err := models.FindWorkOrderLineDispatch(db, uuid.MustParse(firstID))
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, startErr := firstDispatch.EnqueueOrStartStep(tx, order, 1)
		if startErr != nil {
			return startErr
		}
		return firstDispatch.Finish(tx, models.CanvasRunResultFailed)
	}))
	require.NoError(t, line.Update(db, nil, line.Steps[:1], nil))

	resp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId:      factoryModel.ID.String(),
		OrderId:        order.ID.String(),
		LineName:       line.Name,
		StartStepIndex: 1,
		ReplaceActive:  true,
		Model:          "claude-opus-4-6",
		ThinkingLevel:  "high",
	})
	require.NoError(t, err)

	require.Len(t, resp.Order.LineDispatches, 1)
	dispatch := resp.Order.LineDispatches[0]
	assert.Equal(t, firstID, dispatch.Id)
	assert.Equal(t, "claude-sonnet-4-6", dispatch.Model)
	assert.Equal(t, "low", dispatch.ThinkingLevel)
	var stepIndices []int32
	for _, execution := range dispatch.StepExecutions {
		stepIndices = append(stepIndices, execution.StepIndex)
	}
	assert.ElementsMatch(t, []int32{0, 1, 1}, stepIndices)
}

func Test__DispatchWorkOrder__KeepsSavedOwnersOfOpenTaskOutsideSubscriptionWorkspaces(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	creator := support.CreateUser(t, r, r.Organization.ID)
	owner := support.CreateUser(t, r, r.Organization.ID)
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &creator.ID, []uuid.UUID{creator.ID, owner.ID}, nil)
	require.NoError(t, err)
	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)

	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)

	reloaded, err := factoryModel.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{creator.ID, owner.ID}, reloaded.AssigneeIDs())
}

func Test__DispatchWorkOrder__ReturnsOwnerNameAfterStart(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", nil, nil, nil)
	require.NoError(t, err)

	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	resp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)
	require.Len(t, resp.Order.Assignees, 1)
	assert.Equal(t, r.User.String(), resp.Order.Assignees[0].Id)
	assert.Equal(t, r.UserModel.Name, resp.Order.Assignees[0].Name)
	assert.NotEqual(t, r.User.String(), resp.Order.Assignees[0].Name)
}

func Test__DispatchWorkOrder__PersistsChosenModel(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	seedHostedModels(t, db, models.UsageProviderOpenRouter, "claude-sonnet-4-6", "claude-opus-4-6")

	app := createLineAppWithRunner(t, r, factoryModel.ID, runnerOpenRouter, "hosted", "claude-sonnet-4-6")
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	resp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
		Model:     "claude-opus-4-6",
	})
	require.NoError(t, err)
	require.Len(t, resp.Order.LineDispatches, 1)
	assert.Equal(t, "claude-opus-4-6", resp.Order.LineDispatches[0].Model)

	active, err := order.FindActiveLineDispatch(db)
	require.NoError(t, err)
	assert.Equal(t, "claude-opus-4-6", active.Model)
}

func Test__DispatchWorkOrder__RejectsModelNotOnLine(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	seedHostedModels(t, db, models.UsageProviderOpenRouter, "claude-sonnet-4-6")
	seedHostedModels(t, db, models.UsageProviderOpenAI, "gpt-5")

	app := createLineAppWithRunner(t, r, factoryModel.ID, runnerOpenRouter, "hosted", "claude-sonnet-4-6")
	order, err := factoryModel.CreateWorkOrder(db, "Ship it", "", &r.User, nil, nil)
	require.NoError(t, err)
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
		Model:     "gpt-5",
	})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
}

func Test__DispatchWorkOrder__FillsMissingTitleBeforeStart(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	longLine := strings.Repeat("a", 300)
	skippedLead := "\n\n  ![shot](sp-file://abc)\nnull\nUntitled task\nn/a\n"
	tests := []struct {
		name        string
		title       string
		description string
		wantTitle   string
	}{
		{
			name:        "empty title",
			title:       "",
			description: "Refunds fail on retry.\n\nMore context.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "null",
			title:       "null",
			description: "Refunds fail on retry.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "unknown",
			title:       "unknown",
			description: "Refunds fail on retry.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "Unknown",
			title:       "Unknown",
			description: "Refunds fail on retry.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "quoted null",
			title:       `"null"`,
			description: "Refunds fail on retry.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "n/a",
			title:       "n/a",
			description: "Refunds fail on retry.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "quoted null with trailing punctuation",
			title:       `"null."`,
			description: "Refunds fail on retry.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "meaningful title stays",
			title:       "Ship the retry fix",
			description: "A different first line.",
			wantTitle:   "Ship the retry fix",
		},
		{
			name:        "null pointer stays",
			title:       "null pointer",
			description: "A different first line.",
			wantTitle:   "null pointer",
		},
		{
			name:        "skips blank image and placeholder lines",
			title:       "",
			description: skippedLead + "Fix the checkout retry.",
			wantTitle:   "Fix the checkout retry.",
		},
		{
			name:        "heading line",
			title:       "",
			description: "## Refunds fail on retry.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "fully wrapped emphasis",
			title:       "null",
			description: "## **Refunds fail on retry.**",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "collapses whitespace",
			title:       "",
			description: "Refunds   fail\ton retry.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "cuts a long derived title",
			title:       "unknown",
			description: longLine + "\nMore context.",
			wantTitle:   longLine[:workOrderTitleMaxLength],
		},
		{
			name:        "untitled task is still a placeholder",
			title:       "Untitled task",
			description: "Refunds fail on retry.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "skips a list placeholder",
			title:       "null",
			description: "- n/a\nRefunds fail on retry.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "skips an attachment file link",
			title:       "unknown",
			description: "[notes.pdf](sp-file://aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee)\nRefunds fail on retry.",
			wantTitle:   "Refunds fail on retry.",
		},
		{
			name:        "attachment only becomes untitled task",
			title:       "",
			description: "[notes.pdf](sp-file://aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee)",
			wantTitle:   untitledWorkOrderTitle,
		},
		{
			name:        "no real description line",
			title:       "",
			description: skippedLead,
			wantTitle:   untitledWorkOrderTitle,
		},
		{
			name:        "title with no letter or digit",
			title:       "???",
			description: "Refunds fail on retry.",
			wantTitle:   "Refunds fail on retry.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			order, err := factoryModel.CreateWorkOrder(db, "Seed title", tc.description, &r.User, nil, nil)
			require.NoError(t, err)
			title := tc.title
			require.NoError(t, order.UpdateContent(db, &title, nil))

			resp, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
				FactoryId: factoryModel.ID.String(),
				OrderId:   order.ID.String(),
				LineName:  line.Name,
			})
			require.NoError(t, err)
			assert.Equal(t, tc.wantTitle, resp.Order.Title)
			require.NotEmpty(t, resp.Order.LineDispatches)
			assert.Equal(t, pb.WorkOrderLineDispatch_STATE_ACTIVE, resp.Order.LineDispatches[0].State)

			reloaded, err := models.FindUnscopedWorkOrder(db, order.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.wantTitle, reloaded.Title)
			assert.Equal(t, tc.description, reloaded.Description)
			assert.Equal(t, models.FactoryWorkOrderStateOpen, reloaded.State)
		})
	}
}

func Test__DispatchWorkOrder__ReplaceActiveLogsAdmittedRunOnItsOrder(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())
	logs := capturePublishedRunLogs(t)

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
	limit := 1
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint, MaxParallelism: &limit},
	})
	require.NoError(t, err)

	running, err := factoryModel.CreateWorkOrder(db, "Running", "", &r.User, nil, nil)
	require.NoError(t, err)
	queued, err := factoryModel.CreateWorkOrder(db, "Queued", "", &r.User, nil, nil)
	require.NoError(t, err)

	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   running.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)

	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   queued.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)

	var queuedBefore int64
	require.NoError(t, db.Model(&models.FactoryWorkOrderExecution{}).Where("work_order_id = ?", queued.ID).Count(&queuedBefore).Error)
	require.Zero(t, queuedBefore, "the second order must wait for the step slot")

	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId:     factoryModel.ID.String(),
		OrderId:       running.ID.String(),
		LineName:      line.Name,
		ReplaceActive: true,
	})
	require.NoError(t, err)

	var admitted models.FactoryWorkOrderExecution
	require.NoError(t, db.Where("work_order_id = ?", queued.ID).First(&admitted).Error)
	require.NotNil(t, admitted.RunID)

	orderID, ok := logs.orderIDForRun(*admitted.RunID)
	require.True(t, ok, "replacing a dispatch must log the admitted run")
	assert.Equal(t, queued.ID, orderID)
}

type publishedRunLogHook struct {
	mu      sync.Mutex
	entries []map[string]any
}

func (h *publishedRunLogHook) Levels() []log.Level {
	return []log.Level{log.InfoLevel, log.ErrorLevel}
}

func (h *publishedRunLogHook) Fire(entry *log.Entry) error {
	if !strings.Contains(entry.Message, "pending canvas run") {
		return nil
	}

	copied := make(map[string]any, len(entry.Data))
	for key, value := range entry.Data {
		copied[key] = value
	}

	h.mu.Lock()
	h.entries = append(h.entries, copied)
	h.mu.Unlock()
	return nil
}

func (h *publishedRunLogHook) orderIDForRun(runID uuid.UUID) (uuid.UUID, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for _, entry := range h.entries {
		loggedRun, ok := uuidField(entry["run_id"])
		if !ok || loggedRun != runID {
			continue
		}
		orderID, ok := uuidField(entry["order_id"])
		return orderID, ok
	}

	return uuid.Nil, false
}

func capturePublishedRunLogs(t *testing.T) *publishedRunLogHook {
	t.Helper()

	hook := &publishedRunLogHook{}
	logger := log.StandardLogger()
	previous := logger.ReplaceHooks(make(log.LevelHooks))
	for _, hooks := range previous {
		for _, existing := range hooks {
			logger.AddHook(existing)
		}
	}
	logger.AddHook(hook)
	t.Cleanup(func() {
		logger.ReplaceHooks(previous)
	})
	return hook
}

func Test__DispatchWorkOrder__RequiresASavedBranchBeforeImplement(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "implement", "start-impl")
	require.NoError(t, app.StampFactoryAppTemplate(db, entrypoint, "line-implementation", 1))
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	pinnedRepo := "acme/api"
	pinnedBranch := "develop"
	pinned, err := factoryModel.CreateWorkOrder(db, "Pinned task", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, db.Model(pinned).Updates(map[string]any{
		"repository":     pinnedRepo,
		"default_branch": pinnedBranch,
	}).Error)
	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   pinned.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)

	order, err := factoryModel.CreateWorkOrder(db, "Needs a branch", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.ErrorContains(t, err, "Set the default branch in Workspace settings → Repository before you start Implement.")
	code, _, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.InvalidArgument, code)

	reloaded, err := factoryModel.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateDraft, reloaded.State)
	_, err = order.FindActiveLineDispatch(db)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

	branch := "develop"
	require.NoError(t, factoryModel.UpdateOnboarding(db, models.FactoryOnboardingPatch{DefaultBranch: &branch}))
	response, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)
	require.Len(t, response.Order.LineDispatches, 1)

	openOrder, err := factoryModel.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	_, err = openOrder.SetStatusNote(db, models.FactoryWorkOrderStatusNoteParams{
		Key:      missingImplementBranchNoteKey,
		Headline: "Set the default branch",
		Body:     missingImplementBranchMessage,
	})
	require.NoError(t, err)
	active, err := openOrder.FindActiveLineDispatch(db)
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return active.Finish(tx, models.CanvasRunResultCancelled)
	}))
	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.NoError(t, err)
	openOrder, err = factoryModel.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	notes, err := openOrder.StatusNotes()
	require.NoError(t, err)
	assert.Empty(t, notes)
}

func Test__DispatchWorkOrder__RequiresASavedBranchBeforeALaterImplementStep(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(t.Context())

	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	refine, refineEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "refine", "start-refine")
	implement, implementEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "implement", "start-impl")
	require.NoError(t, implement.StampFactoryAppTemplate(db, implementEntry, "line-implementation", 1))
	line, err := factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: refine.ID, Entrypoint: refineEntry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: implement.ID, Entrypoint: implementEntry},
	})
	require.NoError(t, err)

	order, err := factoryModel.CreateWorkOrder(db, "Needs a branch", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  line.Name,
	})
	require.ErrorContains(t, err, "Set the default branch in Workspace settings → Repository before you start Implement.")
	reloaded, err := factoryModel.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateDraft, reloaded.State)

	readOnly, err := factoryModel.CreateLine(db, "refine-only", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: refine.ID, Entrypoint: refineEntry},
	})
	require.NoError(t, err)
	response, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factoryModel.ID.String(),
		OrderId:   order.ID.String(),
		LineName:  readOnly.Name,
	})
	require.NoError(t, err)
	require.NotEmpty(t, response.Order.LineDispatches)
}

func uuidField(value any) (uuid.UUID, bool) {
	switch typed := value.(type) {
	case uuid.UUID:
		return typed, typed != uuid.Nil
	case string:
		parsed, err := uuid.Parse(typed)
		if err != nil || parsed == uuid.Nil {
			return uuid.Nil, false
		}
		return parsed, true
	default:
		return uuid.Nil, false
	}
}

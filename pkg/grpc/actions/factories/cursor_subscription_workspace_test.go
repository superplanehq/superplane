package factories

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	runnerapi "github.com/superplanehq/superplane/pkg/runners/api"
	runnermodels "github.com/superplanehq/superplane/pkg/runners/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func connectCursorForTest(t *testing.T, db *gorm.DB, orgID, ownerID uuid.UUID, catalog ...cursor.Model) {
	t.Helper()
	login, started, err := models.BeginCursorLogin(db, orgID, ownerID, time.Now())
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, login.CompleteLogin(db, []byte("fixture"), time.Now().Add(time.Hour), time.Now()))
	claim, started, err := models.ClaimCursorCatalogRefresh(db, orgID, ownerID)
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, claim.FinishCatalogRefresh(db, catalog, nil))
}

func TestCursorRoundRobinRequiresAnEligibleWorkspaceMember(t *testing.T) {
	r, factory := resetTestFactory(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	other := support.CreateUser(t, r, orgID)
	connectCursorForTest(t, db, orgID, r.User, cursor.Model{ID: "allowed", Default: true})
	connectCursorForTest(t, db, orgID, other.ID, cursor.Model{ID: "excluded", Default: true})
	_, _, err := SwitchFactoryModelSourceInTransaction(ctx, r.Registry, orgID.String(), factory.ID.String(), "cursor-subscription", "", "", "", r.User.String())
	require.NoError(t, err)
	require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)
	_, err = UpdateFactoryLLMModels(ctx, orgID.String(), &pb.UpdateFactoryLLMModelsRequest{
		FactoryId: factory.ID.String(), Provider: models.UsageProviderCursor, FundingSource: models.UsageFundingSourceSubscription,
		InheritParent: proto.Bool(false), AllowedModels: []string{"allowed"},
	})
	require.NoError(t, err)

	preview, err := ListFactoryOwnerEligibility(ctx, orgID.String(), &pb.ListFactoryOwnerEligibilityRequest{
		FactoryId: factory.ID.String(), ProspectiveSubscription: true, ProspectiveSubscriptionProvider: "cursor",
	})
	require.NoError(t, err)
	eligible := map[string]bool{}
	for _, member := range preview.Members {
		eligible[member.UserId] = member.Eligible
	}
	require.True(t, eligible[r.User.String()])
	require.Contains(t, eligible, other.ID.String())
	require.False(t, eligible[other.ID.String()])

	req := &pb.UpdateFactoryOnboardingRequest{
		Id: factory.ID.String(), CodexAssignmentMode: proto.String(models.FactoryCodexAssignmentModeRoundRobin),
		CodexAssignmentMemberIds: []string{other.ID.String()},
	}
	_, err = UpdateFactoryOnboarding(ctx, onboardingDeps(r), orgID.String(), req)
	require.ErrorIs(t, err, errInvalidArgument, "a connection with no permitted model cannot fund the rotation")
	req.CodexAssignmentMemberIds = append(req.CodexAssignmentMemberIds, r.User.String())
	response, err := UpdateFactoryOnboarding(ctx, onboardingDeps(r), orgID.String(), req)
	require.NoError(t, err)
	require.Equal(t, req.GetCodexAssignmentMode(), response.Factory.Onboarding.CodexAssignmentMode)
	require.Equal(t, req.CodexAssignmentMemberIds, response.Factory.Onboarding.CodexAssignmentMemberIds)
	assignee, err := factory.NextSubscriptionAssignee(db, false)
	require.NoError(t, err)
	require.Equal(t, r.User, assignee)
}

func TestCursorSwitchPreviewIncludesGitHubIssueIntake(t *testing.T) {
	r := support.Setup(t)
	support.SetHostedDefaultModel(t, "hosted-model")
	factory, intakeID := createGitHubIssuesIntake(t, r, r.Organization.ID, r.User)
	intake := canvasByID(t, r.Organization.ID, intakeID)

	preview, err := ListFactoryOwnerEligibility(onboardingContext(r), r.Organization.ID.String(), &pb.ListFactoryOwnerEligibilityRequest{
		FactoryId: factory.ID.String(), ProspectiveSubscription: true, ProspectiveSubscriptionProvider: "cursor",
	})
	require.NoError(t, err)
	require.Contains(t, preview.AffectedAutomations, intake.Name)
}

func TestCursorSwitchRejectsIncompatibleFleetsAtomically(t *testing.T) {
	r, factory := setupAutomationFleetAccess(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	require.NoError(t, support.SetRunnerAccess(db, orgID, true))
	connectCursorForTest(t, db, orgID, r.User, cursor.Model{ID: "default", Default: true})

	setFleet := func(version *models.CanvasVersion, fleet string) {
		findIntakeNode(version.Nodes, "agent").Configuration["machineType"] = fleet
		require.NoError(t, db.Model(version).UpdateColumn("nodes", version.Nodes).Error)
	}
	shared := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	setFleet(resetTestLiveVersion(t, shared), "shared-builds")
	owned := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	setFleet(resetTestLiveVersion(t, owned), "own-builds")
	disabled := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	setFleet(resetTestLiveVersion(t, disabled), "disabled-builds")

	req := &pb.SwitchFactoryModelSourceRequest{
		Id: factory.ID.String(), Source: "cursor-subscription", DefaultOwnerId: r.User.String(),
	}
	_, err := SwitchFactoryModelSource(ctx, r.Registry, orgID.String(), req)
	requireStatusCode(t, err, codes.InvalidArgument)
	require.ErrorContains(t, err, owned.Name)
	require.ErrorContains(t, err, disabled.Name)
	require.NotContains(t, err.Error(), shared.Name)
	for _, app := range []*models.Canvas{shared, owned, disabled} {
		require.Equal(t, *app.LiveVersionID, resetTestLiveVersion(t, app).ID)
	}
	saved, err := models.FindFactory(db, orgID, factory.ID)
	require.NoError(t, err)
	require.Empty(t, saved.SubscriptionProvider())

	const fleetExpression = `{{ "shared" }}-builds`
	setFleet(resetTestLiveVersion(t, owned), fleetExpression)
	setFleet(resetTestLiveVersion(t, disabled), "shared-builds")
	_, err = SwitchFactoryModelSource(ctx, r.Registry, orgID.String(), req)
	require.NoError(t, err)
	for app, fleet := range map[*models.Canvas]string{shared: "shared-builds", owned: fleetExpression, disabled: "shared-builds"} {
		agent := findIntakeNode(resetTestLiveVersion(t, app).Nodes, "agent")
		require.Equal(t, models.CursorRunnerComponent, agent.ComponentName())
		require.Equal(t, fleet, agent.Configuration["machineType"])
	}
}

func TestCursorOwnerReplacementAllowsDisabledFleet(t *testing.T) {
	r, factory := resetTestFactory(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	app := createHostedAppForCursorSwitch(t, r, factory.ID)
	connectCursorForTest(t, db, orgID, r.User, cursor.Model{ID: "composer", Default: true})
	req := &pb.SwitchFactoryModelSourceRequest{
		Id: factory.ID.String(), Source: modelSourceCursorSubscription, DefaultOwnerId: r.User.String(),
	}
	_, err := SwitchFactoryModelSource(ctx, r.Registry, orgID.String(), req)
	require.NoError(t, err)
	live := resetTestLiveVersion(t, app)
	agent := findIntakeNode(live.Nodes, "agent")
	agent.Configuration["model"] = "composer"
	require.NoError(t, db.Model(live).UpdateColumn("nodes", live.Nodes).Error)
	fleet, err := models.FindEnabledRunnerFleetForOrganization(db, orgID, "e1-large-amd64")
	require.NoError(t, err)
	require.NoError(t, db.Model(fleet).UpdateColumn("enabled", false).Error)

	incompatible := support.CreateUser(t, r, orgID)
	connectCursorForTest(t, db, orgID, incompatible.ID, cursor.Model{ID: "other", Default: true})
	req.DefaultOwnerId = incompatible.ID.String()
	_, err = SwitchFactoryModelSource(ctx, r.Registry, orgID.String(), req)
	requireStatusCode(t, err, codes.InvalidArgument)
	require.ErrorContains(t, err, "composer")

	replacement := support.CreateUser(t, r, orgID)
	connectCursorForTest(t, db, orgID, replacement.ID, cursor.Model{ID: "composer", Default: true})
	req.DefaultOwnerId = replacement.ID.String()
	_, err = SwitchFactoryModelSource(ctx, r.Registry, orgID.String(), req)
	require.NoError(t, err)
	saved, err := models.FindFactory(db, orgID, factory.ID)
	require.NoError(t, err)
	require.Equal(t, replacement.ID.String(), saved.OnboardingConfigValue().CodexDefaultOwnerID)
}

func TestCursorSwitchPreviewAndAssignedDispatch(t *testing.T) {
	r, factory := resetTestFactory(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	support.SetHostedDefaultModel(t, "")
	require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)
	owner := support.CreateUser(t, r, orgID)
	app := createHostedAppForCursorSwitch(t, r, factory.ID)
	original := *app.LiveVersionID
	other, err := models.CreateFactory(db, orgID, support.RandomName("other"), "", "")
	require.NoError(t, err)
	otherApp := createLineAppWithRunner(t, r, other.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	connectCursorForTest(t, db, orgID, r.User, cursor.Model{ID: "mine", Default: true})
	connectCursorForTest(t, db, orgID, owner.ID, cursor.Model{ID: "theirs", Default: true}, cursor.Model{ID: "chosen", Variants: []cursor.Variant{{Name: "High", Params: []cursor.Parameter{{ID: "thinking", Value: "high"}}}}})
	preview, err := ListFactoryOwnerEligibility(ctx, orgID.String(), &pb.ListFactoryOwnerEligibilityRequest{
		FactoryId: factory.ID.String(), ProspectiveSubscription: true, ProspectiveSubscriptionProvider: "cursor",
	})
	require.NoError(t, err)
	require.Contains(t, preview.AffectedAutomations, app.Name)
	change := func(ownerID uuid.UUID, source string) error {
		_, _, err := SwitchFactoryModelSourceInTransaction(ctx, r.Registry, orgID.String(), factory.ID.String(), source, "", "", "", ownerID.String())
		return err
	}
	require.Error(t, change(uuid.New(), "cursor-subscription"))
	require.Equal(t, original, resetTestLiveVersion(t, app).ID)
	require.NoError(t, change(owner.ID, "cursor-subscription"))
	live := resetTestLiveVersion(t, app)
	require.NotEqual(t, original, live.ID)
	require.Equal(t, models.CursorRunnerComponent, findIntakeNode(live.Nodes, "agent").ComponentName())
	require.NoError(t, change(owner.ID, "cursor-subscription"))
	require.Equal(t, live.ID, resetTestLiveVersion(t, app).ID)
	require.Equal(t, *otherApp.LiveVersionID, resetTestLiveVersion(t, otherApp).ID)
	factory, err = models.FindFactory(db, orgID, factory.ID)
	require.NoError(t, err)
	require.Equal(t, "cursor", string(factory.SubscriptionProvider()))
	seedHostedModels(t, db, models.UsageProviderOpenRouter, "openai/gpt-5")
	hosted := createLineAppWithRunner(t, r, factory.ID, runnerCodex, "hosted", "openai/gpt-5")
	hostedVersion := resetTestLiveVersion(t, hosted)
	hostedConfig := findIntakeNode(hostedVersion.Nodes, "agent").Configuration
	hostedConfig[models.AutomationRequestedModelKey] = "gpt-5"
	require.NoError(t, db.Model(hostedVersion).UpdateColumn("nodes", hostedVersion.Nodes).Error)
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
		{Type: models.FactoryLineStepTypeRunApp, AppID: hosted.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Run Cursor", "", &r.User, []uuid.UUID{owner.ID}, nil)
	require.NoError(t, err)
	choices, err := ListFactoryLineRunnerModels(ctx, orgID.String(), &pb.ListFactoryLineRunnerModelsRequest{FactoryId: factory.ID.String(), LineName: line.Name, OrderId: order.ID.String()})
	require.NoError(t, err)
	require.Equal(t, []string{"chosen", "theirs"}, codexLineModelIDs(choices.Models))
	require.True(t, choices.UsesHostedFunding)
	require.Equal(t, "theirs", choices.EffectiveDefaultModelId)
	req := &pb.DispatchWorkOrderRequest{FactoryId: factory.ID.String(), OrderId: order.ID.String(), LineName: line.Name, Model: "mine"}
	_, err = DispatchWorkOrder(ctx, orgID.String(), req)
	require.Error(t, err)
	req.Model = "chosen"
	req.ThinkingLevel = "high"
	_, err = DispatchWorkOrder(ctx, orgID.String(), req)
	require.Error(t, err)
	req.ThinkingLevel = ""
	req.CursorVariant = "thinking=low"
	_, err = DispatchWorkOrder(ctx, orgID.String(), req)
	require.Error(t, err)
	require.Len(t, choices.Models[0].CursorVariants, 1)
	req.CursorVariant = choices.Models[0].CursorVariants[0].Id
	req.ThinkingLevel = "default"
	// A caller can start another member's assigned task after disconnecting.
	// Only the persisted owner funds the run and supplies its model catalog.
	caller, err := models.FindCursorConnection(db, orgID, r.User)
	require.NoError(t, err)
	require.NoError(t, caller.Disconnect(db, time.Now()))
	response, err := DispatchWorkOrder(ctx, orgID.String(), req)
	require.NoError(t, err)
	require.Len(t, response.Order.LineDispatches, 1)
	step := response.Order.LineDispatches[0].Steps[0]
	require.Equal(t, "cursor", step.Provider)
	require.Equal(t, []string{"chosen"}, step.RequestedModels)
	require.Equal(t, []string{"High"}, step.RequestedCursorVariants)
	require.Empty(t, response.Order.LineDispatches[0].StepExecutions[0].ExecutedModels)

	dispatch, err := order.FindActiveLineDispatch(db)
	require.NoError(t, err)
	var hostedStep *models.FactoryLineStepResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		hostedStep, err = dispatch.StartStep(tx, order, 1)
		return err
	}))
	require.NotNil(t, hostedStep.Run)
	checkHostedModel := func(runID uuid.UUID) {
		t.Helper()
		root := support.EmitCanvasEventForNode(t, hosted.ID, "start", "default", nil)
		require.NoError(t, db.Model(root).UpdateColumn("run_id", runID).Error)
		built, err := contexts.NewNodeConfigurationBuilder(db, hosted.ID).WithNodeID("agent").WithRootEvent(&root.ID).Build(hostedConfig)
		require.NoError(t, err)
		require.Equal(t, "openai/gpt-5", built["model"])
	}
	checkHostedModel(hostedStep.Run.ID)

	hostedOrder, err := factory.CreateWorkOrder(db, "Start at hosted step", "", &r.User, []uuid.UUID{owner.ID}, nil)
	require.NoError(t, err)
	hostedRequest := &pb.DispatchWorkOrderRequest{
		FactoryId: factory.ID.String(), OrderId: hostedOrder.ID.String(), LineName: line.Name, Model: "chosen", CursorVariant: "thinking=low", StartStepIndex: 1,
	}
	_, err = DispatchWorkOrder(ctx, orgID.String(), hostedRequest)
	require.ErrorContains(t, err, models.ErrCursorVariantUnavailable.Error())
	hostedRequest.CursorVariant = req.CursorVariant
	hostedResponse, err := DispatchWorkOrder(ctx, orgID.String(), hostedRequest)
	require.NoError(t, err)
	require.Len(t, hostedResponse.Order.LineDispatches, 1)
	executions := hostedResponse.Order.LineDispatches[0].StepExecutions
	require.Len(t, executions, 1)
	hostedRunID, err := uuid.Parse(executions[0].GetRun().GetId())
	require.NoError(t, err)
	checkHostedModel(hostedRunID)

	hostedProvider, hostedModel := models.UsageProviderOpenRouter, "openai/gpt-5"
	_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{
		DefaultHostedProvider: &hostedProvider, DefaultHostedModel: &hostedModel,
	})
	require.NoError(t, err)
	require.NoError(t, change(uuid.Nil, "hosted"))
	history, err := DescribeWorkOrder(ctx, orgID.String(), &pb.DescribeWorkOrderRequest{FactoryId: factory.ID.String(), OrderId: order.ID.String()})
	require.NoError(t, err)
	require.Equal(t, []string{"chosen"}, history.Order.LineDispatches[0].Steps[0].RequestedModels)
}

func TestCursorModelsForCustomStage(t *testing.T) {
	r, factory := resetTestFactory(t)
	support.SetHostedDefaultModel(t, "hosted-model")
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	connectCursorForTest(t, db, orgID, r.User, cursor.Model{ID: "composer"})
	app := createHostedAppForCursorSwitch(t, r, factory.ID)
	_, _, err := SwitchFactoryModelSourceInTransaction(ctx, r.Registry, orgID.String(), factory.ID.String(), "cursor-subscription", "", "", "", r.User.String())
	require.NoError(t, err)
	line, err := factory.CreateLine(db, "QA", nil)
	require.NoError(t, err)
	stage := models.FactoryLineStage{ID: uuid.New(), Key: "custom-qa", Name: "QA", Kind: models.FactoryLineStagePhase}
	stages := append([]models.FactoryLineStage{line.StagesValue()[0], stage}, line.StagesValue()[1:]...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	require.NoError(t, app.SetColumnKey(db, stage.Key))
	choices, err := ListFactoryLineRunnerModels(ctx, orgID.String(), &pb.ListFactoryLineRunnerModelsRequest{
		FactoryId: factory.ID.String(), LineName: line.Name,
	})
	require.NoError(t, err)
	require.Equal(t, "composer", choices.EffectiveDefaultModelId)
	require.Equal(t, []string{"composer"}, codexLineModelIDs(choices.Models))
}

func TestCursorQueueAndRetryPreserveTheOriginalChoice(t *testing.T) {
	t.Run("explicit variant", func(t *testing.T) {
		checkCursorQueueAndRetryPreserveTheOriginalChoice(t, "thinking=high")
	})
	t.Run("no variant", func(t *testing.T) {
		checkCursorQueueAndRetryPreserveTheOriginalChoice(t, "")
	})
}

func checkCursorQueueAndRetryPreserveTheOriginalChoice(t *testing.T, variant string) {
	t.Helper()
	r, factory := resetTestFactory(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	chosen := cursor.Model{ID: "chosen", Variants: []cursor.Variant{{Name: "High", Params: []cursor.Parameter{{ID: "thinking", Value: "high"}}}}}
	connectCursorForTest(t, db, orgID, r.User, cursor.Model{ID: "old", Default: true}, chosen)
	app := createHostedAppForCursorSwitch(t, r, factory.ID)
	_, _, err := SwitchFactoryModelSourceInTransaction(ctx, r.Registry, orgID.String(), factory.ID.String(), "cursor-subscription", "", "", "", r.User.String())
	require.NoError(t, err)
	factory, err = models.FindFactory(db, orgID, factory.ID)
	require.NoError(t, err)
	limit := 1
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start", MaxParallelism: &limit}})
	require.NoError(t, err)
	start := func(name string, opts models.FactoryLineStartOptions) (*models.FactoryWorkOrder, *models.FactoryLineStepResult) {
		order, err := factory.CreateWorkOrder(db, name, "", &r.User, []uuid.UUID{r.User}, nil)
		require.NoError(t, err)
		var results []*models.FactoryLineStepResult
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			if err := order.TransitionOnDispatch(tx, &r.User); err != nil {
				return err
			}
			_, results, err = line.DispatchStageWithOptions(tx, order, 0, opts)
			return err
		}))
		require.Len(t, results, 1)
		return order, results[0]
	}
	_, active := start("Active", models.FactoryLineStartOptions{})
	owners, err := factory.TasklessCreationAssignees(db, active.Run.ID)
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{r.User}, owners)
	queued, result := start("Queued", models.FactoryLineStartOptions{Model: "chosen", CursorVariant: variant})
	require.NotNil(t, result.QueueItem)
	require.Nil(t, result.Execution)
	history, err := DescribeWorkOrder(ctx, orgID.String(), &pb.DescribeWorkOrderRequest{FactoryId: factory.ID.String(), OrderId: queued.ID.String()})
	require.NoError(t, err)
	require.Equal(t, []string{"chosen"}, history.Order.LineDispatches[0].Steps[0].RequestedModels)
	require.Empty(t, history.Order.LineDispatches[0].StepExecutions)
	// The first attempt must remain visible if a retry replaces the queue item.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, _, err := queued.RetryLineStep(tx, line, 0)
		return err
	}))
	history, err = DescribeWorkOrder(ctx, orgID.String(), &pb.DescribeWorkOrderRequest{FactoryId: factory.ID.String(), OrderId: queued.ID.String()})
	require.NoError(t, err)
	dispatch := history.Order.LineDispatches[0]
	require.NotNil(t, dispatch.QueueItem)
	require.Len(t, dispatch.StepExecutions, 1)
	require.Equal(t, pb.WorkOrderExecution_RESULT_CANCELLED, dispatch.StepExecutions[0].Result)
	require.Nil(t, dispatch.StepExecutions[0].Run)
	require.Empty(t, dispatch.StepExecutions[0].ExecutedModels)
	// A node added while queued must be recorded on the same dispatch when it
	// first runs. The existing node keeps its originally captured variant.
	live := resetTestLiveVersion(t, app)
	added := *findIntakeNode(live.Nodes, "agent")
	added.ID = "second-agent"
	live.Nodes = append(live.Nodes, added)
	require.NoError(t, db.Model(live).UpdateColumn("nodes", datatypes.NewJSONSlice(live.Nodes)).Error)

	claim, started, err := models.ClaimCursorCatalogRefresh(db, orgID, r.User)
	require.NoError(t, err)
	require.True(t, started)
	chosen.Variants[0].Default = true
	require.NoError(t, claim.FinishCatalogRefresh(db, []cursor.Model{{ID: "new", Default: true}, chosen}, nil))
	require.NoError(t, active.Execution.MarkFinished(db, models.CanvasRunResultPassed))
	var admitted []*models.FactoryLineStepResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		admitted, err = models.AdmitQueuedForStep(tx, line.ID, app.ID, result.QueueItem.StageKey)
		return err
	}))
	require.Len(t, admitted, 1)
	check := func(result *models.FactoryLineStepResult) {
		require.NotNil(t, result.Run)
		cfg := findIntakeNode(resetTestLiveVersion(t, app).Nodes, "agent").Configuration
		built, err := contexts.NewNodeConfigurationBuilder(db, app.ID).WithRunID(result.Run.ID).WithNodeID("agent").Build(cfg)
		require.NoError(t, err)
		require.Equal(t, "chosen", built["model"])
		require.Equal(t, variant, built["cursorVariant"])
	}
	check(admitted[0])
	if variant == "" {
		history, err = DescribeWorkOrder(ctx, orgID.String(), &pb.DescribeWorkOrderRequest{FactoryId: factory.ID.String(), OrderId: queued.ID.String()})
		require.NoError(t, err)
		choices := history.Order.LineDispatches[0].Steps[0].RequestedCursorChoices
		require.Len(t, choices, 2)
		require.Equal(t, "agent", choices[0].NodeId)
		require.Empty(t, choices[0].VariantId)
		require.Equal(t, "second-agent", choices[1].NodeId)
		require.Equal(t, "chosen", choices[1].Model)
		require.Equal(t, "thinking=high", choices[1].VariantId)
		claim, started, err = models.ClaimCursorCatalogRefresh(db, orgID, r.User)
		require.NoError(t, err)
		require.True(t, started)
		chosen.Variants[0].Default = false
		require.NoError(t, claim.FinishCatalogRefresh(db, []cursor.Model{chosen}, nil))
	}
	require.NoError(t, admitted[0].Execution.MarkFinished(db, models.CanvasRunResultFailed))
	var retry *models.FactoryLineStepResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		retry, _, err = queued.RetryLineStep(tx, line, 0)
		return err
	}))
	check(retry)
	built, err := contexts.NewNodeConfigurationBuilder(db, app.ID).WithRunID(retry.Run.ID).WithNodeID(added.ID).Build(added.Configuration)
	require.NoError(t, err)
	require.Equal(t, "thinking=high", built["cursorVariant"])
}

func TestCursorLateStepRetainsStartVariantAndRecordsEachAttempt(t *testing.T) {
	r, factory := resetTestFactory(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	const variant = "thinking=high"
	chosen := cursor.Model{ID: "chosen", Default: true, Variants: []cursor.Variant{
		{Name: "Low", Default: true, Params: []cursor.Parameter{{ID: "thinking", Value: "low"}}},
		{Name: "High", Params: []cursor.Parameter{{ID: "thinking", Value: "high"}}},
	}}
	connectCursorForTest(t, db, orgID, r.User, chosen)
	_, _, err := SwitchFactoryModelSourceInTransaction(ctx, r.Registry, orgID.String(), factory.ID.String(), "cursor-subscription", "", "", "", r.User.String())
	require.NoError(t, err)
	first := createLineAppWithRunner(t, r, factory.ID, models.CursorRunnerComponent, "subscription", "")
	later := createLineAppWithRunner(t, r, factory.ID, "noop", "", "")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: first.ID, Entrypoint: "start"},
		{Type: models.FactoryLineStepTypeRunApp, AppID: later.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Dispatch with a variant", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	var dispatch *models.FactoryWorkOrderLineDispatch
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := order.TransitionOnDispatch(tx, &r.User); err != nil {
			return err
		}
		dispatch, _, err = line.DispatchStageWithOptions(tx, order, 0, models.FactoryLineStartOptions{Model: chosen.ID, CursorVariant: variant})
		return err
	}))
	live := resetTestLiveVersion(t, later)
	node := *findIntakeNode(resetTestLiveVersion(t, first).Nodes, "agent")
	publishNode := func(id string) {
		t.Helper()
		node.ID = id
		live.Nodes[1] = node
		require.NoError(t, db.Model(live).UpdateColumn("nodes", datatypes.NewJSONSlice(live.Nodes)).Error)
	}
	publishNode("late-agent")
	var original *models.FactoryLineStepResult
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		original, err = dispatch.EnqueueOrStartStep(tx, order, 1)
		return err
	}))
	require.NotNil(t, original.Run)
	require.Equal(t, variant, original.Run.FactoryContext.Data().CursorChoices[node.ID].Variant)

	// A replacement node still uses the Start override. If the catalog
	// no longer has that variant, preflight must leave the open run alone.
	publishNode("replacement-agent")
	refresh := func(model cursor.Model) {
		t.Helper()
		claim, started, err := models.ClaimCursorCatalogRefresh(db, orgID, r.User)
		require.NoError(t, err)
		require.True(t, started)
		require.NoError(t, claim.FinishCatalogRefresh(db, []cursor.Model{model}, nil))
	}
	withoutHigh := chosen
	withoutHigh.Variants = chosen.Variants[:1]
	refresh(withoutHigh)
	retry := func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			_, _, err := order.RetryLineStep(tx, line, 1)
			return err
		})
	}
	require.ErrorIs(t, retry(), models.ErrCursorVariantUnavailable)
	var stored models.FactoryWorkOrderExecution
	require.NoError(t, db.First(&stored, "id = ?", original.Execution.ID).Error)
	require.Equal(t, models.FactoryWorkOrderExecutionStatusPending, stored.Status)
	refresh(chosen)
	require.NoError(t, retry())

	history, err := DescribeWorkOrder(ctx, orgID.String(), &pb.DescribeWorkOrderRequest{FactoryId: factory.ID.String(), OrderId: order.ID.String()})
	require.NoError(t, err)
	runs := history.Order.LineDispatches[0]
	require.Len(t, runs.Steps[1].RequestedCursorChoices, 2)
	require.Len(t, runs.StepExecutions, 3)
	for i, id := range []string{"late-agent", "replacement-agent"} {
		attempt := runs.StepExecutions[i+1]
		choices := attempt.GetRequest().GetRequestedCursorChoices()
		require.Len(t, choices, 1)
		require.Equal(t, id, choices[0].NodeId)
		require.Equal(t, variant, choices[0].VariantId)
	}

	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := original.Run.DeleteChain(tx)
		return err
	}))
	history, err = DescribeWorkOrder(ctx, orgID.String(), &pb.DescribeWorkOrderRequest{FactoryId: factory.ID.String(), OrderId: order.ID.String()})
	require.NoError(t, err)
	runs = history.Order.LineDispatches[0]
	require.Len(t, runs.Steps[1].RequestedCursorChoices, 2)
	require.Len(t, runs.StepExecutions, 3)
	require.Empty(t, runs.StepExecutions[1].GetRequest().GetRequestedCursorChoices())
	require.Len(t, runs.StepExecutions[2].GetRequest().GetRequestedCursorChoices(), 1)
}

func TestCursorPlanningRetainsQueuedModelWhenDraftChanges(t *testing.T) {
	r, factory := resetTestFactory(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	connectCursorForTest(t, db, orgID, r.User, cursor.Model{ID: "default", Default: true}, cursor.Model{
		ID: "chosen", Variants: []cursor.Variant{{Name: "High", Default: true, Params: []cursor.Parameter{{ID: "thinking", Value: "high"}}}},
	})
	app := createHostedAppForCursorSwitch(t, r, factory.ID)
	_, _, err := SwitchFactoryModelSourceInTransaction(ctx, r.Registry, orgID.String(), factory.ID.String(), "cursor-subscription", "", "", "", r.User.String())
	require.NoError(t, err)
	factory, err = models.FindFactory(db, orgID, factory.ID)
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Plan a change", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	require.Error(t, order.SetRefinementModel(db, "removed"))
	require.NoError(t, order.SetRefinementModel(db, "chosen"))
	run, err := models.CreateCanvasRunInTransaction(db, app.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	_, err = factory.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{CanvasID: app.ID, CanvasRunID: run.ID, WorkOrderID: order.ID, Repository: "acme/app"})
	require.NoError(t, err)
	runs, _, _, err := models.ListFactoryStageRuns(db, models.FactoryStageRunFilters{FactoryID: factory.ID, AutomationID: app.ID.String(), Limit: 10})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	placement := runs[0].FactoryContext.Data()
	require.Equal(t, models.CanvasColumnKeyBacklog, placement.StageKey)
	require.Equal(t, app.Name, placement.AutomationName)
	require.NotEmpty(t, placement.Trigger)
	require.NoError(t, order.SetRefinementModel(db, "default"))
	cfg := findIntakeNode(resetTestLiveVersion(t, app).Nodes, "agent").Configuration
	built, err := contexts.NewNodeConfigurationBuilder(db, app.ID).WithRunID(run.ID).WithNodeID("agent").Build(cfg)
	require.NoError(t, err)
	require.Equal(t, "chosen", built["model"])
	require.Equal(t, "thinking=high", built["cursorVariant"])
	history, err := DescribeWorkOrder(ctx, orgID.String(), &pb.DescribeWorkOrderRequest{FactoryId: factory.ID.String(), OrderId: order.ID.String()})
	require.NoError(t, err)
	require.Len(t, history.Order.RefinementRuns, 1)
	require.Equal(t, []string{"chosen"}, history.Order.RefinementRuns[0].Request.RequestedModels)
	require.Equal(t, []string{"High"}, history.Order.RefinementRuns[0].Request.RequestedCursorVariants)
	require.Empty(t, history.Order.RefinementRuns[0].ExecutedModels)
}

func createHostedAppForCursorSwitch(t *testing.T, r *support.ResourceRegistry, factoryID uuid.UUID) *models.Canvas {
	t.Helper()
	const fleet = "e1-large-amd64"
	seedAutomationTestFleets(t, fleet)
	app := createLineAppWithRunner(t, r, factoryID, models.SuperPlaneRunnerComponent, "hosted", "")
	live := resetTestLiveVersion(t, app)
	findIntakeNode(live.Nodes, "agent").Configuration["machineType"] = fleet
	require.NoError(t, database.DB(t.Context()).Model(live).UpdateColumn("nodes", live.Nodes).Error)
	return app
}

func TestCursorPlanningDescendantsKeepRestrictedRunnerPermissions(t *testing.T) {
	r, factory := resetTestFactory(t)
	db := database.DB(onboardingContext(r))
	orgID := r.Organization.ID
	connectCursorForTest(t, db, orgID, r.User, cursor.Model{ID: "chosen", Default: true})
	_, _, err := SwitchFactoryModelSourceInTransaction(onboardingContext(r), r.Registry, orgID.String(), factory.ID.String(), "cursor-subscription", "", "", "", r.User.String())
	require.NoError(t, err)
	factory, err = models.FindFactory(db, orgID, factory.ID)
	require.NoError(t, err)
	app := createLineAppWithRunner(t, r, factory.ID, models.CursorRunnerComponent, "subscription", "")
	order, err := factory.CreateWorkOrder(db, "Plan a change", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	newRun := func(parent *models.CanvasRun) *models.CanvasRun {
		t.Helper()
		run, err := models.CreateCanvasRunInTransaction(db, app.ID, "start", models.CanvasRunStateStarted, "")
		require.NoError(t, err)
		if parent != nil {
			require.NoError(t, db.Model(run).Update("parent_run_id", parent.ID).Error)
		}
		return run
	}
	root := newRun(nil)
	integration, err := models.CreateIntegration(uuid.New(), orgID, models.ProviderGitHub, "test-github", nil)
	require.NoError(t, err)
	integration.State = models.IntegrationStateReady
	setup := datatypes.NewJSONType(models.SetupState{})
	integration.SetupState = &setup
	integration.Properties = datatypes.JSONSlice[core.IntegrationPropertyDefinition]{
		{Name: githubcommon.PropertyAuthMethod, Value: githubcommon.AuthMethodPAT},
	}
	require.NoError(t, db.Save(integration).Error)
	require.NoError(t, contexts.NewIntegrationSecretStorage(db, r.Encryptor, integration).Create(core.IntegrationSecretDefinition{
		Name: githubcommon.SecretPAT, Value: "fixture-github-token",
	}))
	resolveGitHubSecrets := func(runID uuid.UUID) (core.IntegrationSecrets, error) {
		return contexts.NewSecretsContext(db, r.Registry, orgID, r.Encryptor).WithRun(runID).GetIntegrationSecrets(integration.InstallationName)
	}
	secrets, err := resolveGitHubSecrets(root.ID)
	require.NoError(t, err)
	require.Contains(t, secrets.Values, "GITHUB_TOKEN")

	session, err := factory.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{CanvasID: app.ID, CanvasRunID: root.ID, WorkOrderID: order.ID})
	require.NoError(t, err)
	child := newRun(root)
	grandchild := newRun(child)
	assertRestricted := func(t *testing.T, run *models.CanvasRun) {
		t.Helper()
		execution := &models.CanvasNodeExecution{
			ID: uuid.New(), WorkflowID: app.ID, RunID: run.ID, NodeID: "agent", State: models.CanvasNodeExecutionStateStarted,
			Configuration: datatypes.NewJSONType(map[string]any{
				"credentials": map[string]any{"source": "subscription"},
				"machineType": "e1-large-amd64",
				"steps":       []map[string]any{{"name": "Read", "type": "prompt", "prompt": "Read the checkout"}},
			}),
		}
		exec := core.ExecutionContext{
			ID: execution.ID, RunID: run.ID, NodeID: execution.NodeID, WorkflowID: app.ID.String(), OrganizationID: orgID.String(),
			Metadata: &testcontexts.MetadataContext{}, ExecutionState: &testcontexts.ExecutionStateContext{}, Requests: &testcontexts.RequestContext{},
		}
		captured := &testcontexts.RunnerTaskContext{}
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			if err := contexts.PrepareCursorSubscription(tx, &exec, execution, contexts.NewRunnerTaskContext(tx, r.Encryptor, orgID)); err != nil {
				return err
			}
			exec.RunnerTasks = captured
			return contexts.FactoryActionRegistry(r.Registry).Actions[models.CursorRunnerComponent].Execute(exec)
		}))
		var payload runnerapi.TaskPayload
		require.NoError(t, json.Unmarshal(captured.Payload, &payload))
		require.True(t, payload.IsolateRefinementEnv)
		require.Empty(t, payload.Authorization)
		require.True(t, slices.ContainsFunc(payload.Commands, func(command runnermodels.CommandSpec) bool {
			return strings.Contains(command.Command, "SUPERPLANE_CURSOR_TASK_TOOLS=no") &&
				strings.Contains(command.Command, "SUPERPLANE_CURSOR_PLANNING_READ_ONLY=yes")
		}))
	}
	t.Run("child of attached planning run", func(t *testing.T) {
		_, err := resolveGitHubSecrets(child.ID)
		require.ErrorContains(t, err, "requires a GitHub App connection")
		assertRestricted(t, child)
	})
	require.NoError(t, session.DetachAgentRun(db))
	require.NoError(t, order.TransitionOnDispatch(db, &r.User))
	t.Run("grandchild after planning run detaches", func(t *testing.T) {
		_, err := resolveGitHubSecrets(grandchild.ID)
		require.ErrorContains(t, err, "requires a GitHub App connection")
		assertRestricted(t, grandchild)
	})
}

func TestCursorOnboardingKeepsSelectedOwnerWhenSetupResumes(t *testing.T) {
	r, factory := setupAutomationFleetAccess(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	orgID := r.Organization.ID
	require.NoError(t, support.SetRunnerAccess(db, orgID, true))
	support.SetHostedDefaultModel(t, "sonnet")
	owner := support.CreateUser(t, r, orgID)
	appID, lineID := createOnboardingResources(t, r, factory)
	app := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	live := resetTestLiveVersion(t, app)
	setFleet := func(fleet string) {
		findIntakeNode(live.Nodes, "agent").Configuration["machineType"] = fleet
		require.NoError(t, db.Model(live).UpdateColumn("nodes", live.Nodes).Error)
	}
	setFleet("own-builds")
	req := readyOnboardingRequest(factory.ID.String(), createReadyOnboardingIntegration(t, orgID, "github"), "", appID, lineID)
	harness := pb.FactoryOnboarding_AGENT_HARNESS_CURSOR
	req.AgentHarness = &harness
	req.CodexSubscription = proto.Bool(true)
	req.DefaultOwnerId = proto.String(owner.ID.String())
	_, err := UpdateFactoryOnboarding(ctx, onboardingDeps(r), orgID.String(), req)
	require.ErrorIs(t, err, models.ErrCursorSubscriptionOwner)
	connectCursorForTest(t, db, orgID, owner.ID, cursor.Model{ID: "composer", Default: true})
	_, err = UpdateFactoryOnboarding(ctx, onboardingDeps(r), orgID.String(), req)
	require.NoError(t, err)
	replacement := support.CreateUser(t, r, orgID)
	connectCursorForTest(t, db, orgID, replacement.ID, cursor.Model{ID: "composer", Default: true})
	_, err = UpdateFactoryOnboarding(ctx, onboardingDeps(r), orgID.String(), &pb.UpdateFactoryOnboardingRequest{
		Id: factory.ID.String(), DefaultOwnerId: proto.String(replacement.ID.String()),
	})
	require.NoError(t, err)
	complete := &pb.UpdateFactoryOnboardingRequest{Id: factory.ID.String(), Complete: proto.Bool(true)}
	_, err = UpdateFactoryOnboarding(ctx, onboardingDeps(r), orgID.String(), complete)
	require.ErrorIs(t, err, errInvalidArgument)
	require.ErrorContains(t, err, app.Name)
	require.Equal(t, live.ID, resetTestLiveVersion(t, app).ID)
	saved, err := models.FindFactory(db, orgID, factory.ID)
	require.NoError(t, err)
	require.False(t, saved.IsOnboardingComplete())

	setFleet("shared-builds")
	completed, err := UpdateFactoryOnboarding(ctx, onboardingDeps(r), orgID.String(), complete)
	require.NoError(t, err)
	require.Equal(t, "cursor", completed.Factory.Onboarding.SubscriptionProvider)
	require.Equal(t, replacement.ID.String(), completed.Factory.Onboarding.CodexDefaultOwnerId)
	require.Equal(t, models.CursorRunnerComponent, findIntakeNode(resetTestLiveVersion(t, app).Nodes, "agent").ComponentName())
}

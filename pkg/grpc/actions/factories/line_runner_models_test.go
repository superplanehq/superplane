package factories

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
)

func Test__ListLineRunnerModels__ClaudeLineUsesAnthropicBYOKAllowlist(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderAnthropic, "claude-sonnet-4-6", "claude-opus-4-6")
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderOpenAI, "gpt-5")

	app := createLineAppWithRunner(t, r, factoryModel.ID, runnerClaudeCode, "integration", "claude-sonnet-4-6")
	_, err = factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	ids, usesHostedFunding, err := listLineRunnerModels(db, r.Organization.ID, factoryModel.ID, "ship")
	require.NoError(t, err)
	assert.Equal(t, []string{"claude-opus-4-6", "claude-sonnet-4-6"}, ids)
	assert.NotContains(t, ids, "gpt-5")
	assert.False(t, usesHostedFunding)
}

func Test__ListLineRunnerModels__CodexLineOmitsClaudeAliases(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderAnthropic, "sonnet", "opus")
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderOpenAI, "gpt-5", "gpt-5-mini")

	app := createLineAppWithRunner(t, r, factoryModel.ID, runnerCodex, "integration", "gpt-5")
	_, err = factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	ids, usesHostedFunding, err := listLineRunnerModels(db, r.Organization.ID, factoryModel.ID, "ship")
	require.NoError(t, err)
	assert.Equal(t, []string{"gpt-5", "gpt-5-mini"}, ids)
	assert.NotContains(t, ids, "sonnet")
	assert.NotContains(t, ids, "opus")
	assert.False(t, usesHostedFunding)
}

func Test__ListLineRunnerModels__OpenRouterLineUsesOpenRouterIds(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	seedHostedModels(t, db, models.UsageProviderOpenRouter, "anthropic/claude-sonnet-4-6", "openai/gpt-5")

	app := createLineAppWithRunner(t, r, factoryModel.ID, runnerOpenRouter, "hosted", "anthropic/claude-sonnet-4-6")
	_, err = factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	ids, usesHostedFunding, err := listLineRunnerModels(db, r.Organization.ID, factoryModel.ID, "ship")
	require.NoError(t, err)
	assert.Equal(t, []string{"anthropic/claude-sonnet-4-6", "openai/gpt-5"}, ids)
	assert.True(t, usesHostedFunding)
}

func Test__ListLineRunnerModels__CustomProviderUsesItsAllowlistOnOpenCode(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenRouter, datatypes.JSONSlice[string]{"openrouter-only"})
	require.NoError(t, err)
	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderCustom, datatypes.JSONSlice[string]{"zeta-model", "alpha-model"})
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOKCustomProvider))

	app := createLineAppWithRunner(t, r, factoryModel.ID, runnerOpenRouter, "integration", "zeta-model")
	live, err := models.FindLiveCanvasVersionInTransaction(db, app.ID)
	require.NoError(t, err)
	for i := range live.Nodes {
		if live.Nodes[i].ID != "agent" {
			continue
		}
		live.Nodes[i].Configuration["llmProvider"] = models.UsageProviderCustom
	}
	require.NoError(t, db.Save(live).Error)
	_, err = factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	ids, usesHostedFunding, err := listLineRunnerModels(db, r.Organization.ID, factoryModel.ID, "ship")
	require.NoError(t, err)
	assert.Equal(t, []string{"alpha-model", "zeta-model"}, ids)
	assert.NotContains(t, ids, "openrouter-only")
	assert.False(t, usesHostedFunding)
}

func Test__ListLineRunnerModels__MixedLineOmitsOverridesWithoutACommonModel(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderAnthropic, "claude-sonnet-4-6")
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderOpenAI, "gpt-5")

	claudeApp := createLineAppWithRunner(t, r, factoryModel.ID, runnerClaudeCode, "integration", "claude-sonnet-4-6")
	codexApp := createLineAppWithRunner(t, r, factoryModel.ID, runnerCodex, "integration", "gpt-5")
	_, err = factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: claudeApp.ID, Entrypoint: "start"},
		{Type: models.FactoryLineStepTypeRunApp, AppID: codexApp.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	ids, usesHostedFunding, err := listLineRunnerModels(db, r.Organization.ID, factoryModel.ID, "ship")
	require.NoError(t, err)
	assert.Empty(t, ids)
	assert.False(t, usesHostedFunding)
}

func TestLineRunnerModelsFollowSelectedEntrypoint(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	workspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	const model = "openai/gpt-5"
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderOpenRouter, model)
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderAnthropic, "claude-sonnet-4-6")
	app := createLineAppWithRunner(t, r, workspace.ID, runnerOpenRouter, "integration", model)
	version := resetTestLiveVersion(t, app)
	version.Nodes = append(version.Nodes,
		models.Node{ID: "other-start", Type: models.NodeTypeTrigger, Ref: models.NodeRef{Trigger: &models.TriggerRef{Name: "onRun"}}},
		models.Node{ID: "claude", Type: models.NodeTypeComponent, Ref: models.NodeRef{Component: &models.ComponentRef{Name: runnerClaudeCode}},
			Configuration: map[string]any{"credentials": map[string]any{"source": "integration"}}},
	)
	version.Edges = append(version.Edges, models.Edge{SourceID: "other-start", TargetID: "claude", Channel: "default"})
	require.NoError(t, db.Save(version).Error)
	line, err := workspace.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)
	order, err := workspace.CreateWorkOrder(db, "Ship changes", "", &r.User, nil, nil)
	require.NoError(t, err)
	orgID, factoryID, orderID := r.Organization.ID.String(), workspace.ID.String(), order.ID.String()
	request := &pb.ListFactoryLineRunnerModelsRequest{FactoryId: factoryID, OrderId: orderID, LineName: line.Name}

	catalog, err := ListFactoryLineRunnerModels(ctx, orgID, request)
	require.NoError(t, err)
	require.Equal(t, []string{model}, codexLineModelIDs(catalog.Models))
	_, err = DispatchWorkOrder(ctx, orgID, &pb.DispatchWorkOrderRequest{
		FactoryId: factoryID, OrderId: orderID, LineName: line.Name, Model: model,
	})
	require.NoError(t, err)

	version.Edges = append(version.Edges, models.Edge{SourceID: "start", TargetID: "claude", Channel: "default"})
	require.NoError(t, db.Save(version).Error)
	catalog, err = ListFactoryLineRunnerModels(ctx, orgID, request)
	require.NoError(t, err)
	assert.Empty(t, catalog.Models, "every reachable branch must accept the override")
}

func TestLineRunnerModelsStartAtPendingImplementation(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	const model = "anthropic/claude-sonnet-4-6"
	seedHostedModels(t, db, models.UsageProviderOpenRouter, model)
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderOpenAI, "gpt-5")
	plan := createLineAppWithRunner(t, r, factory.ID, runnerCodex, "integration", "gpt-5")
	implement := createLineAppWithRunner(t, r, factory.ID, runnerOpenRouter, "hosted", model)
	require.NoError(t, implement.StampFactoryAppTemplate(db, "start", lineImplementationTemplateID, 1))
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: plan.ID, Entrypoint: "start"},
		{Type: models.FactoryLineStepTypeRunApp, AppID: implement.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Ship changes", "", &r.User, nil, nil)
	require.NoError(t, err)
	request := &pb.ListFactoryLineRunnerModelsRequest{FactoryId: factory.ID.String(), LineName: line.Name, OrderId: order.ID.String()}
	orgID := r.Organization.ID.String()
	catalog, err := ListFactoryLineRunnerModels(ctx, orgID, request)
	require.NoError(t, err)
	assert.Empty(t, catalog.GetModels())

	require.NoError(t, order.SetPendingHandOff(db, models.NewPendingHandOff(line.ID, HandOffColumnImplement, nil)))
	catalog, err = ListFactoryLineRunnerModels(ctx, orgID, request)
	require.NoError(t, err)
	assert.Equal(t, []string{model}, codexLineModelIDs(catalog.GetModels()))
	assert.True(t, catalog.GetUsesHostedFunding())

	_, err = factory.CreateLine(db, "build", line.Steps)
	require.NoError(t, err)
	for _, name := range []string{"build", "missing"} {
		request.LineName = name
		_, err = ListFactoryLineRunnerModels(ctx, orgID, request)
		require.ErrorContains(t, err, `"ship"`)
	}
}

func Test__ListLineRunnerModels__MixedFundingLineUsesHostedFunding(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	const shared = "anthropic/claude-sonnet-4-6"
	seedHostedModels(t, db, models.UsageProviderOpenRouter, shared, "anthropic/claude-haiku-4-5")
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderOpenRouter, shared, "anthropic/claude-opus-4-6")

	hostedApp := createLineAppWithRunner(t, r, factoryModel.ID, runnerOpenRouter, "hosted", shared)
	byokApp := createLineAppWithRunner(t, r, factoryModel.ID, runnerOpenRouter, "integration", "anthropic/claude-opus-4-6")
	_, err = factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: hostedApp.ID, Entrypoint: "start"},
		{Type: models.FactoryLineStepTypeRunApp, AppID: byokApp.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	ids, usesHostedFunding, err := listLineRunnerModels(db, r.Organization.ID, factoryModel.ID, "ship")
	require.NoError(t, err)
	assert.Equal(t, []string{shared}, ids)
	assert.True(t, usesHostedFunding)
}

func TestLineRunnerModelsDispatchSharedNativeOpenRouterID(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Ship changes", "", &r.User, nil, nil)
	require.NoError(t, err)
	const shared = "anthropic/claude-sonnet-4-6"
	const byokOnly = "anthropic/claude-opus-4-6"
	seedHostedModels(t, db, models.UsageProviderOpenRouter, shared, "openai/gpt-5")
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderOpenRouter, shared, byokOnly)
	hosted := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", shared)
	version := resetTestLiveVersion(t, hosted)
	version.Nodes[1].Configuration["hostedProvider"] = models.UsageProviderOpenRouter
	require.NoError(t, db.Save(version).Error)
	byok := createLineAppWithRunner(t, r, factory.ID, runnerOpenRouter, "integration", byokOnly)
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: byok.ID, Entrypoint: "start"},
		{Type: models.FactoryLineStepTypeRunApp, AppID: hosted.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	orgID, factoryID, orderID := r.Organization.ID.String(), factory.ID.String(), order.ID.String()
	catalog, err := ListFactoryLineRunnerModels(ctx, orgID, &pb.ListFactoryLineRunnerModelsRequest{
		FactoryId: factoryID, OrderId: orderID, LineName: line.Name,
	})
	require.NoError(t, err)
	require.Equal(t, []string{shared}, codexLineModelIDs(catalog.Models))
	result, err := DispatchWorkOrder(ctx, orgID, &pb.DispatchWorkOrderRequest{
		FactoryId: factoryID, OrderId: orderID, LineName: line.Name, Model: shared,
	})
	require.NoError(t, err)
	require.Len(t, result.Order.LineDispatches, 1)
	assert.Equal(t, shared, result.Order.LineDispatches[0].Model)
}

func TestLineRunnerModelsDispatchAcrossPortableRoutes(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Ship changes", "", &r.User, nil, nil)
	require.NoError(t, err)
	const model = "claude-sonnet-4-6"
	const hostedModel = "anthropic/" + model
	hostedKey := models.FormatSelectableLLMModelKey(models.UsageFundingSourceHosted, models.UsageProviderOpenRouter, hostedModel)
	seedHostedModels(t, db, models.UsageProviderOpenRouter, hostedModel, "openai/gpt-5")
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderAnthropic, model, "claude-opus-4-6")
	hosted := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", hostedKey)
	byok := createLineAppWithRunner(t, r, factory.ID, runnerClaudeCode, "integration", model)
	for _, app := range []*models.Canvas{hosted, byok} {
		version, err := models.FindLiveCanvasVersionInTransaction(db, app.ID)
		require.NoError(t, err)
		version.Nodes[1].Configuration[models.AutomationRequestedModelKey] = model
		require.NoError(t, db.Save(version).Error)
	}
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: byok.ID, Entrypoint: "start"},
		{Type: models.FactoryLineStepTypeRunApp, AppID: hosted.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	orgID, factoryID, orderID := r.Organization.ID.String(), factory.ID.String(), order.ID.String()
	catalog, err := ListFactoryLineRunnerModels(ctx, orgID, &pb.ListFactoryLineRunnerModelsRequest{
		FactoryId: factoryID, OrderId: orderID, LineName: line.Name,
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{model, hostedKey}, codexLineModelIDs(catalog.Models))
	result, err := DispatchWorkOrder(ctx, orgID, &pb.DispatchWorkOrderRequest{
		FactoryId: factoryID, OrderId: orderID, LineName: line.Name, Model: hostedKey,
	})
	require.NoError(t, err)
	require.Len(t, result.Order.LineDispatches, 1)
	assert.Equal(t, hostedKey, result.Order.LineDispatches[0].Model)
}

func TestLineRunnerModelPolicyReadsDoNotGrowWithCatalogSize(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	const model = "openai/gpt-5"
	key := models.FormatSelectableLLMModelKey(models.UsageFundingSourceHosted, models.UsageProviderOpenRouter, model)
	app := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", key)
	version := resetTestLiveVersion(t, app)
	version.Nodes[1].Configuration[models.AutomationRequestedModelKey] = model
	require.NoError(t, db.Save(version).Error)
	for _, provider := range []string{models.UsageProviderAnthropic, models.UsageProviderOpenAI} {
		inherit := false
		_, err := models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, provider, models.UsageFundingSourceHosted, nil, &inherit)
		require.NoError(t, err)
	}
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	type counterKey struct{}
	const callback = "test:line_runner_model_policy_reads"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if reads, ok := tx.Statement.Context.Value(counterKey{}).(*atomic.Int64); ok && tx.Statement.Table == "factory_llm_model_allowlists" {
			reads.Add(1)
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })

	orgID, factoryID := r.Organization.ID.String(), factory.ID.String()
	measure := func(wantModels int) (listReads, dispatchReads int64) {
		t.Helper()
		order, err := factory.CreateWorkOrder(db, "Ship changes", "", &r.User, nil, nil)
		require.NoError(t, err)
		orderID := order.ID.String()
		var listing atomic.Int64
		catalog, err := ListFactoryLineRunnerModels(context.WithValue(ctx, counterKey{}, &listing), orgID, &pb.ListFactoryLineRunnerModelsRequest{
			FactoryId: factoryID, OrderId: orderID, LineName: line.Name,
		})
		require.NoError(t, err)
		require.Len(t, catalog.Models, wantModels)
		require.Contains(t, codexLineModelIDs(catalog.Models), key)

		var dispatch atomic.Int64
		result, err := DispatchWorkOrder(context.WithValue(ctx, counterKey{}, &dispatch), orgID, &pb.DispatchWorkOrderRequest{
			FactoryId: factoryID, OrderId: orderID, LineName: line.Name, Model: key,
		})
		require.NoError(t, err)
		require.Len(t, result.Order.LineDispatches, 1)
		require.Equal(t, key, result.Order.LineDispatches[0].Model)
		return listing.Load(), dispatch.Load()
	}
	seedHostedModels(t, db, models.UsageProviderOpenRouter, model)
	singleList, singleDispatch := measure(1)
	seedHostedModels(t, db, models.UsageProviderOpenRouter, model, "anthropic/claude-sonnet-4-6", "google/gemini-2.5-pro")
	manyList, manyDispatch := measure(3)
	require.Positive(t, singleList)
	require.Positive(t, singleDispatch)
	assert.LessOrEqual(t, manyList, singleList, "listing policy reads must not grow with the number of models")
	assert.LessOrEqual(t, manyDispatch, singleDispatch, "dispatch policy reads must not grow with the number of models")
}

func Test__ListLineRunnerModels__BYOKLineSkipsHostedFunding(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))

	app := createLineAppWithRunner(t, r, factoryModel.ID, runnerClaudeCode, "integration", "claude-sonnet-4-6")
	_, err = factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	_, usesHostedFunding, err := listLineRunnerModels(db, r.Organization.ID, factoryModel.ID, "ship")
	require.NoError(t, err)
	assert.False(t, usesHostedFunding)
}

func TestDispatchWorkOrderValidatesModelsFromSelectedStage(t *testing.T) {
	r := support.Setup(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	workspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := workspace.CreateWorkOrder(db, "Start at Codex", "", &r.User, nil, nil)
	require.NoError(t, err)
	const model = "gpt-5.4"
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderAnthropic, "claude-sonnet-4-6")
	seedLineBYOKModels(t, db, r.Organization.ID, models.UsageProviderOpenAI, model)
	claude := createLineAppWithRunner(t, r, workspace.ID, runnerClaudeCode, "integration", "")
	codex := createLineAppWithRunner(t, r, workspace.ID, runnerCodex, "integration", "")
	line, err := workspace.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: claude.ID, Entrypoint: "start"},
		{Type: models.FactoryLineStepTypeRunApp, AppID: codex.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	req := &pb.DispatchWorkOrderRequest{FactoryId: workspace.ID.String(), OrderId: order.ID.String(), LineName: line.Name, Model: model}
	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), req)
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))

	req.StartStepIndex = 1
	result, err := DispatchWorkOrder(ctx, r.Organization.ID.String(), req)
	require.NoError(t, err)
	require.Len(t, result.Order.LineDispatches, 1)
	dispatch := result.Order.LineDispatches[0]
	assert.Equal(t, model, dispatch.Model)
	require.Len(t, dispatch.StepExecutions, 1)
	assert.Equal(t, int32(1), dispatch.StepExecutions[0].StepIndex)
}

func Test__ListLineRunnerModels__StoredBYOKModelsRespectAllowlists(t *testing.T) {
	for _, tc := range []struct {
		name               string
		organizationModels []string
		factoryModels      []string
		want               []string
	}{
		{name: "missing organization allowlist"},
		{name: "empty organization allowlist", organizationModels: []string{}},
		{
			name:               "organization excludes stored model",
			organizationModels: []string{"claude-sonnet-4-6"},
			want:               []string{"claude-sonnet-4-6"},
		},
		{
			name:               "factory excludes stored model",
			organizationModels: []string{"claude-opus-4-6", "claude-sonnet-4-6"},
			factoryModels:      []string{"claude-sonnet-4-6"},
			want:               []string{"claude-sonnet-4-6"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
			factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
			require.NoError(t, err)
			if tc.organizationModels != nil {
				_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, tc.organizationModels)
				require.NoError(t, err)
			}
			if tc.factoryModels != nil {
				_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factoryModel.ID, models.UsageProviderAnthropic, models.UsageFundingSourceBYOK, tc.factoryModels)
				require.NoError(t, err)
			}

			planning := createLineAppWithRunner(t, r, factoryModel.ID, runnerClaudeCode, "integration", "claude-opus-4-6")
			implement := createLineAppWithRunner(t, r, factoryModel.ID, runnerClaudeCode, "integration", "claude-sonnet-4-6")
			_, err = factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
				{Type: models.FactoryLineStepTypeRunApp, AppID: planning.ID, Entrypoint: "start"},
				{Type: models.FactoryLineStepTypeRunApp, AppID: implement.ID, Entrypoint: "start"},
			})
			require.NoError(t, err)

			ids, usesHostedFunding, err := listLineRunnerModels(db, r.Organization.ID, factoryModel.ID, "ship")
			require.NoError(t, err)
			assert.Equal(t, tc.want, ids)
			assert.False(t, usesHostedFunding)
		})
	}
}

func Test__ListLineRunnerModels__DropsStoredBYOKModelWithoutAccess(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	upsertHostedOnboardingProvider(t, db)
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, datatypes.JSONSlice[string]{"opus"})
	require.NoError(t, err)

	planning := createLineAppWithRunner(t, r, factoryModel.ID, runnerClaudeCode, "integration", "opus")
	_, err = factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: planning.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	ids, usesHostedFunding, err := listLineRunnerModels(db, r.Organization.ID, factoryModel.ID, "ship")
	require.NoError(t, err)
	assert.Empty(t, ids)
	assert.False(t, usesHostedFunding)
}

func Test__ListLineRunnerModels__SuperPlaneLineUsesHostedSelectableKeys(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	seedHostedModels(t, db, models.UsageProviderAnthropic, "claude-sonnet-4-6")
	seedHostedModels(t, db, models.UsageProviderOpenRouter, "x-ai/grok-4.6")

	app := createLineAppWithRunner(t, r, factoryModel.ID, models.SuperPlaneRunnerComponent, "hosted", models.FormatSelectableLLMModelKey(models.UsageFundingSourceHosted, models.UsageProviderOpenAI, "excluded-model"))
	_, err = factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)

	ids, usesHostedFunding, err := listLineRunnerModels(db, r.Organization.ID, factoryModel.ID, "ship")
	require.NoError(t, err)
	assert.Equal(t, []string{
		models.FormatSelectableLLMModelKey(models.UsageFundingSourceHosted, models.UsageProviderOpenRouter, "x-ai/grok-4.6"),
	}, ids)
	assert.True(t, usesHostedFunding)
}

func Test__SerializeLineRunnerModels__NamesHostedSelectableKeys(t *testing.T) {
	modelsProto := serializeLineRunnerModels([]string{
		models.FormatSelectableLLMModelKey(models.UsageFundingSourceHosted, models.UsageProviderOpenRouter, "x-ai/grok-4.6"),
		"opus",
	}, nil)
	require.Len(t, modelsProto, 2)
	assert.Equal(t, "hosted::openrouter::x-ai/grok-4.6", modelsProto[0].GetId())
	assert.Equal(t, "x-ai/grok-4.6", modelsProto[0].GetName())
	assert.Equal(t, "opus", modelsProto[1].GetId())
	assert.Equal(t, "opus", modelsProto[1].GetName())
}

func TestLineRunnerModelsKeepSubscriptionAndAPIKeyCatalogsSeparate(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderOpenAI, []string{"gpt-4o"})
	require.NoError(t, err)
	connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, connection.StoreUsage(db, nil, []models.CodexModel{{Model: "gpt-5.4"}}, time.Now()))
	require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
	for _, source := range []string{"subscription", "integration", "secret"} {
		app := createLineAppWithRunner(t, r, factory.ID, runnerCodex, source, "")
		_, err = factory.CreateLine(db, source, []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"}})
		require.NoError(t, err)
		ids, hosted, err := listLineRunnerModels(db, r.Organization.ID, factory.ID, source, r.User)
		require.NoError(t, err)
		assert.False(t, hosted)
		if source == "subscription" {
			assert.Equal(t, []string{"gpt-5.4"}, ids)
			continue
		}
		assert.Equal(t, []string{"gpt-4o"}, ids)
	}
}

func TestListFactoryLineRunnerModelsReturnsClaudeSubscriptionNamesAndEfforts(t *testing.T) {
	r, factory := resetTestFactory(t)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	subscription, provider := true, string(models.SubscriptionProviderClaude)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: &subscription, MemberSubscriptionProvider: &provider,
	}))
	connectClaudeForTest(t, db, r.Organization.ID, r.User)
	connection, err := models.FindClaudeConnection(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.NoError(t, connection.FinishCatalog(db, []models.ClaudeModel{
		{ID: "sonnet[1m]", DisplayName: "Claude Sonnet 5 (1M context)", ResolvedModel: "claude-sonnet-5", SupportedEffortLevels: &[]string{"low", "high"}},
		{ID: "opus", DisplayName: "Claude Opus 5.5", ResolvedModel: "claude-opus-5-5", SupportedEffortLevels: &[]string{"low", "medium", "high", "xhigh", "max"}},
		{ID: "haiku", ResolvedModel: "claude-haiku-4-5", SupportedEffortLevels: &[]string{}},
		{ID: "sonnet", ResolvedModel: "claude-sonnet-5-5"},
	}, time.Now()))
	app := createLineAppWithRunner(t, r, factory.ID, runnerClaudeCode, "subscription", "sonnet[1m]")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)
	const hostedModel = "hosted::openrouter::claude-sonnet-4-6"
	seedHostedModels(t, db, models.UsageProviderOpenRouter, "claude-sonnet-4-6")
	script := createLineAppWithRunner(t, r, factory.ID, models.SuperPlaneRunnerComponent, "hosted", "")
	stage := models.FactoryLineStage{ID: uuid.New(), Key: "custom-qa", Name: "QA", Kind: models.FactoryLineStagePhase}
	stages := append([]models.FactoryLineStage{line.StagesValue()[0], stage}, line.StagesValue()[1:]...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	require.NoError(t, script.SetColumnKey(db, stage.Key))
	version := resetTestLiveVersion(t, script)
	configuration := findIntakeNode(version.Nodes, "agent").Configuration
	configuration["steps"] = []any{map[string]any{"type": "bash", "script": "true"}}
	require.NoError(t, db.Model(version).UpdateColumn("nodes", version.Nodes).Error)

	draft, err := factory.CreateWorkOrder(db, "Unassigned Claude draft", "", &r.User, []uuid.UUID{}, nil)
	require.NoError(t, err)
	response, err := ListFactoryLineRunnerModels(ctx, r.Organization.ID.String(), &pb.ListFactoryLineRunnerModelsRequest{
		FactoryId: factory.ID.String(), LineName: "ship", OrderId: draft.ID.String(),
	})
	require.NoError(t, err)
	names := make(map[string]string, len(response.Models))
	for _, model := range response.Models {
		names[model.GetId()] = model.GetName()
	}
	assert.Equal(t, "Claude Sonnet 5 (1M context)", names["sonnet[1m]"])
	assert.NotContains(t, names, hostedModel)
	assert.False(t, response.GetUsesHostedFunding())
	assert.Equal(t, []string{"low", "high"}, response.GetDefaultThinking().GetSupportedEffortLevels())
	assert.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, response.GetThinkingByModel()["opus"].GetSupportedEffortLevels())
	require.Contains(t, response.GetThinkingByModel(), "haiku", "reported no support is distinct from unknown support")
	assert.Empty(t, response.GetThinkingByModel()["haiku"].GetSupportedEffortLevels())
	assert.NotContains(t, response.GetThinkingByModel(), "sonnet")
	assignees, err := draft.ListAssignees(db)
	require.NoError(t, err)
	assert.Empty(t, assignees)

	configuration[models.EnableReviewerField] = true
	require.NoError(t, db.Model(version).UpdateColumn("nodes", version.Nodes).Error)
	response, err = ListFactoryLineRunnerModels(ctx, r.Organization.ID.String(), &pb.ListFactoryLineRunnerModelsRequest{
		FactoryId: factory.ID.String(), LineName: "ship", OrderId: draft.ID.String(),
	})
	require.NoError(t, err)
	assert.Empty(t, response.Models)
	assert.True(t, response.GetUsesHostedFunding())

	_, err = DispatchWorkOrder(ctx, r.Organization.ID.String(), &pb.DispatchWorkOrderRequest{
		FactoryId: factory.ID.String(), LineName: "ship", OrderId: draft.ID.String(), Model: hostedModel,
	})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
}

func TestDispatchWorkOrderAcceptsAdvertisedHostedKeyOnClaudeSubscriptionLine(t *testing.T) {
	r, workspace := resetTestFactory(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	ctx := onboardingContext(r)
	db := database.DB(ctx)
	subscription, provider := true, string(models.SubscriptionProviderClaude)
	require.NoError(t, workspace.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: &subscription, MemberSubscriptionProvider: &provider,
	}))
	connectClaudeForTest(t, db, r.Organization.ID, r.User)
	connection, err := models.FindClaudeConnection(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	const model = "claude-sonnet-4-6"
	const hostedKey = "hosted::openrouter::anthropic/" + model
	require.NoError(t, connection.FinishCatalog(db, []models.ClaudeModel{{ID: model, ResolvedModel: model}}, time.Now()))
	seedHostedModels(t, db, models.UsageProviderOpenRouter, "anthropic/"+model)
	claude := createLineAppWithRunner(t, r, workspace.ID, runnerClaudeCode, "subscription", model)
	hosted := createLineAppWithRunner(t, r, workspace.ID, models.SuperPlaneRunnerComponent, "hosted", hostedKey)
	for _, app := range []*models.Canvas{claude, hosted} {
		require.NoError(t, app.StampFactoryAppTemplate(db, "start", "test-stage", 1))
	}
	line, err := workspace.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: claude.ID, Entrypoint: "start"},
		{Type: models.FactoryLineStepTypeRunApp, AppID: hosted.ID, Entrypoint: "start"},
	})
	require.NoError(t, err)
	draft, err := workspace.CreateWorkOrder(db, "Start with advertised model", "", &r.User, nil, nil)
	require.NoError(t, err)

	orgID, factoryID, orderID := r.Organization.ID.String(), workspace.ID.String(), draft.ID.String()
	catalog, err := ListFactoryLineRunnerModels(ctx, orgID, &pb.ListFactoryLineRunnerModelsRequest{
		FactoryId: factoryID, OrderId: orderID, LineName: line.Name,
	})
	require.NoError(t, err)
	require.Contains(t, codexLineModelIDs(catalog.Models), hostedKey)
	result, err := DispatchWorkOrder(ctx, orgID, &pb.DispatchWorkOrderRequest{
		FactoryId: factoryID, OrderId: orderID, LineName: line.Name, Model: hostedKey,
	})
	require.NoError(t, err)
	require.Len(t, result.Order.LineDispatches, 1)
	assert.Equal(t, hostedKey, result.Order.LineDispatches[0].Model)

	script := createLineAppWithRunner(t, r, workspace.ID, runnerClaudeCode, "subscription", "")
	version := resetTestLiveVersion(t, script)
	version.Nodes[1].Configuration["steps"] = []any{map[string]any{"type": "bash", "script": "true"}}
	require.NoError(t, db.Save(version).Error)
	steps := append([]models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: script.ID, Entrypoint: "start"}}, line.Steps...)
	scriptLine, err := workspace.CreateLine(db, "scripts-and-prompts", steps)
	require.NoError(t, err)
	draft, err = workspace.CreateWorkOrder(db, "Start with a script", "", &r.User, nil, nil)
	require.NoError(t, err)
	result, err = DispatchWorkOrder(ctx, orgID, &pb.DispatchWorkOrderRequest{
		FactoryId: factoryID, OrderId: draft.ID.String(), LineName: scriptLine.Name, Model: hostedKey,
	})
	require.NoError(t, err)
	require.Len(t, result.Order.LineDispatches, 1)
	assert.Equal(t, hostedKey, result.Order.LineDispatches[0].Model)
}

func Test__ListLineRunnerModels__NoRunnerNodesReturnsEmpty(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	seedHostedModels(t, db, models.UsageProviderAnthropic, "claude-sonnet-4-6")

	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "plain", "start")
	_, err = factoryModel.CreateLine(db, "ship", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	ids, usesHostedFunding, err := listLineRunnerModels(db, r.Organization.ID, factoryModel.ID, "ship")
	require.NoError(t, err)
	assert.Empty(t, ids)
	assert.False(t, usesHostedFunding)
}

func TestCustomStageRunnerModelCanBeListedAndDispatched(t *testing.T) {
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	workspace, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := workspace.CreateWorkOrder(db, "Run QA", "", &r.User, nil, nil)
	require.NoError(t, err)
	const model = "claude-sonnet-4-6"
	seedHostedModels(t, db, models.UsageProviderOpenRouter, model)
	app := createLineAppWithRunner(t, r, workspace.ID, runnerOpenRouter, "hosted", model)
	line, err := workspace.CreateLine(db, "QA", nil)
	require.NoError(t, err)
	stage := models.FactoryLineStage{ID: uuid.New(), Key: "custom-qa", Name: "QA", Kind: models.FactoryLineStagePhase}
	stages := append([]models.FactoryLineStage{line.StagesValue()[0], stage}, line.StagesValue()[1:]...)
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, stages))
	require.NoError(t, app.SetColumnKey(db, stage.Key))

	orgID, factoryID, orderID := r.Organization.ID.String(), workspace.ID.String(), order.ID.String()
	catalog, err := ListFactoryLineRunnerModels(ctx, orgID, &pb.ListFactoryLineRunnerModelsRequest{
		FactoryId: factoryID, OrderId: orderID, LineName: line.Name,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{model}, codexLineModelIDs(catalog.Models))
	result, err := DispatchWorkOrder(ctx, orgID, &pb.DispatchWorkOrderRequest{
		FactoryId: factoryID, OrderId: orderID, LineName: line.Name, Model: model,
	})
	require.NoError(t, err)
	require.Len(t, result.Order.LineDispatches, 1)
	assert.Equal(t, model, result.Order.LineDispatches[0].Model)
}

func listLineRunnerModels(tx *gorm.DB, orgID, factoryID uuid.UUID, lineName string, ownerIDs ...uuid.UUID) ([]string, bool, error) {
	factory, err := models.FindFactory(tx, orgID, factoryID)
	if err != nil {
		return nil, false, err
	}
	var owners lineRunnerModelOwners
	if len(ownerIDs) == 1 {
		owners = lineRunnerModelOwners{subscription: ownerIDs[0], cursor: ownerIDs[0]}
	}
	catalog, err := loadLineRunnerModelCatalog(tx, factory, lineName, owners, nil)
	return catalog.ids(), catalog.usesHostedFunding, err
}

func seedLineBYOKModels(t *testing.T, db *gorm.DB, orgID uuid.UUID, provider string, modelIDs ...string) {
	t.Helper()
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureOrganizationBYOK))
	_, err := models.UpsertOrganizationBYOKModelAllowlist(db, orgID, provider, modelIDs)
	require.NoError(t, err)
}

func seedHostedModels(t *testing.T, db *gorm.DB, provider string, modelsIDs ...string) {
	t.Helper()
	var previous models.HostedLLMProvider
	hadPrevious := db.Where("provider = ?", provider).First(&previous).Error == nil
	t.Cleanup(func() {
		if hadPrevious {
			_, _ = models.UpsertHostedLLMProvider(database.Conn(), previous)
			return
		}
		_ = database.Conn().Where("provider = ?", provider).Delete(&models.HostedLLMProvider{})
	})
	_, err := models.UpsertHostedLLMProvider(db, models.HostedLLMProvider{
		Provider:      provider,
		Enabled:       true,
		APIKey:        []byte("encrypted"),
		ManagementKey: []byte("encrypted"),
		AllowedModels: datatypes.JSONSlice[string](modelsIDs),
	})
	require.NoError(t, err)
}

func createLineAppWithRunner(
	t *testing.T,
	r *support.ResourceRegistry,
	factoryID uuid.UUID,
	component string,
	credentialSource string,
	model string,
) *models.Canvas {
	t.Helper()
	now := time.Now()
	liveVersionID := uuid.New()
	canvas := &models.Canvas{
		ID:             uuid.New(),
		OrganizationID: r.Organization.ID,
		LiveVersionID:  &liveVersionID,
		FactoryID:      &factoryID,
		Name:           support.RandomName("app"),
		CreatedBy:      &r.User,
		CreatedAt:      &now,
		UpdatedAt:      &now,
	}
	require.NoError(t, database.Conn().Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(canvas).Error; err != nil {
			return err
		}
		if err := tx.Create(&models.CanvasNode{
			WorkflowID: canvas.ID,
			NodeID:     "start",
			Name:       "start",
			Type:       models.NodeTypeTrigger,
			State:      models.CanvasNodeStateReady,
			Ref: datatypes.NewJSONType(models.NodeRef{
				Trigger: &models.TriggerRef{Name: "onRun"},
			}),
			CreatedAt: &now,
			UpdatedAt: &now,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&models.CanvasNode{
			WorkflowID: canvas.ID,
			NodeID:     "agent",
			Name:       "agent",
			Type:       models.NodeTypeComponent,
			State:      models.CanvasNodeStateReady,
			Ref: datatypes.NewJSONType(models.NodeRef{
				Component: &models.ComponentRef{Name: component},
			}),
			CreatedAt: &now,
			UpdatedAt: &now,
		}).Error; err != nil {
			return err
		}
		return tx.Create(&models.CanvasVersion{
			ID:         liveVersionID,
			WorkflowID: canvas.ID,
			OwnerID:    &r.User,
			Nodes: datatypes.NewJSONSlice([]models.Node{
				{
					ID:   "start",
					Name: "start",
					Type: models.NodeTypeTrigger,
					Ref:  models.NodeRef{Trigger: &models.TriggerRef{Name: "onRun"}},
				},
				{
					ID:   "agent",
					Name: "agent",
					Type: models.NodeTypeComponent,
					Ref:  models.NodeRef{Component: &models.ComponentRef{Name: component}},
					Configuration: map[string]any{
						"model": model,
						"credentials": map[string]any{
							"source": credentialSource,
						},
					},
				},
			}),
			Edges:     datatypes.NewJSONSlice([]models.Edge{{SourceID: "start", TargetID: "agent", Channel: "default"}}),
			CreatedAt: &now,
			UpdatedAt: &now,
		}).Error
	}))
	return canvas
}

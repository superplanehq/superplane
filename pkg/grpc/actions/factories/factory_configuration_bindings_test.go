package factories

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"gorm.io/datatypes"
)

func TestFactoryConfigurationNewSentryIntakeRequiresSettings(t *testing.T) {
	f := configurationCatalogFixture(t)
	// A single matching organization connection is not a workspace default.
	integration := createReadyOnboardingIntegration(t, f.r.Organization.ID, "sentry")
	configureConfigurationCatalogIntegration(t, f, integration, "sentry")
	templateID := intakeTemplateID(models.FactoryIntakeSourceSentryExceptions)
	automation := configurationCatalogEntry(t, templateID)
	automation.Binding = &factoryConfigurationBinding{ResourceID: "project"}
	bundle := configurationCatalogBundle(t, f, automation, templateID)
	before := configurationResourceCounts(t)
	plan := f.plan(t, bundle)
	require.Len(t, plan.Diagnostics, 1)
	require.Equal(t, "stages[0].automations[0].uses", plan.Diagnostics[0].Field)
	require.Contains(t, plan.Diagnostics[0].Message, "intake settings")
	require.Empty(t, plan.BaseStateToken)
	_, err := f.apply(bundle, "invalid")
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	require.Equal(t, before, configurationResourceCounts(t))
}

func TestFactoryConfigurationKeepsInstalledUnboundIntake(t *testing.T) {
	f := configurationCatalogFixture(t)
	orgID, factoryID := f.r.Organization.ID.String(), f.factory.ID.String()
	created, err := CreateFactoryIntake(f.ctx, testIntakeDependencies(f.r), orgID, &pb.CreateFactoryIntakeRequest{
		FactoryId: factoryID, Name: "Unbound intake", Source: pb.FactoryIntake_SOURCE_SENTRY_EXCEPTIONS, SkipInitialImport: true,
	})
	require.NoError(t, err)
	bundle := f.export(t)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	canvas := configurationCanvasByName(t, f, created.Intake.Name)
	id := configurationMapping(t, canvas).ManifestID
	configurationUpdateCatalogAutomation(t, bundle, id, func(automation *factoryConfigurationAutomation) {
		if automation.With == nil {
			automation.With = map[string]any{}
		}
		automation.With["intake"] = map[string]any{"confidence_pct": 37, "paused": true, "default_owner_email": f.r.Account.Email}
	})
	applyConfigurationBundle(t, f, bundle)
	list, err := ListFactoryIntakes(f.ctx, orgID, &pb.ListFactoryIntakesRequest{FactoryId: factoryID})
	require.NoError(t, err)
	require.Len(t, list.Intakes, 1)
	require.Empty(t, list.Intakes[0].GetIntegrationId())
	require.Equal(t, int32(37), list.Intakes[0].GetSettings().GetConfidencePct())
	require.True(t, list.Intakes[0].GetPaused())
	require.Equal(t, f.r.User.String(), list.Intakes[0].GetSettings().GetDefaultOwnerId())
}

func TestFactoryConfigurationRetainsIntakeAndRunnerConnections(t *testing.T) {
	f := configurationCatalogFixture(t)
	db := database.DB(t.Context())
	deps := testIntakeDependencies(f.r)
	orgID, factoryID := f.r.Organization.ID.String(), f.factory.ID.String()
	intake, connection := configurationCatalogInstalledIntake(t, f, intakeTemplateID(models.FactoryIntakeSourceSentryExceptions))
	canvas := configurationCanvasByName(t, f, intake.Name)
	owner := configurationMapping(t, canvas)
	// Older YAML stored the pin on the ownership record as well as the graph.
	owner.Binding = datatypes.JSONMap{"integration_id": connection}
	require.NoError(t, owner.Save(db))
	handler, err := CreateFactoryPRFeedbackHandler(f.ctx, deps, orgID, &pb.CreateFactoryPRFeedbackHandlerRequest{
		FactoryId: factoryID, Source: pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS,
		Settings: &pb.FactoryPRFeedbackHandler_Settings{Checks: &pb.FactoryPRFeedbackHandler_CheckSettings{Names: []string{"CI"}}},
	})
	require.NoError(t, err)
	bundle := f.export(t)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)

	updatedHandler, err := UpdateFactoryPRFeedbackHandler(f.ctx, deps, orgID, &pb.UpdateFactoryPRFeedbackHandlerRequest{
		FactoryId: factoryID, HandlerId: handler.Handler.Id,
		Settings: &pb.FactoryPRFeedbackHandler_Settings{
			Subject: handler.Handler.Settings.Subject,
			Checks:  &pb.FactoryPRFeedbackHandler_CheckSettings{Names: []string{"CI"}, RunnerIntegrationIds: []string{connection}},
		},
	})
	require.NoError(t, err)
	require.Equal(t, []string{connection}, updatedHandler.Handler.Settings.Checks.RunnerIntegrationIds)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	bundle = f.export(t)
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	require.NotContains(t, bundle.Files[0].Content, "runner_integration_ids")
	require.NotContains(t, bundle.Files[0].Content, "integration_name")
	require.NotContains(t, bundle.Files[0].Content, "integration_id")
	configurationUpdateCatalogAutomation(t, bundle, intake.ID, func(candidate *factoryConfigurationAutomation) {
		candidate.With["intake"].(map[string]any)["paused"] = true
	})
	checks := configurationCanvasByName(t, f, handler.Handler.Name)
	configurationUpdateCatalogAutomation(t, bundle, configurationMapping(t, checks).ManifestID, func(candidate *factoryConfigurationAutomation) {
		candidate.With["pr_feedback"].(map[string]any)["check_names"] = []string{"build"}
	})
	applyConfigurationBundle(t, f, bundle)
	for _, reset := range []bool{false, true} {
		if reset {
			require.NoError(t, resetTestOrganization(t, f.r))
		}
		intakes, err := ListFactoryIntakes(f.ctx, orgID, &pb.ListFactoryIntakesRequest{FactoryId: factoryID})
		require.NoError(t, err)
		require.Equal(t, connection, intakes.Intakes[0].GetIntegrationId())
		require.True(t, intakes.Intakes[0].GetPaused())
		require.Equal(t, connection, configurationMapping(t, canvas).Binding["integration_id"])
		handlers, err := ListFactoryPRFeedbackHandlers(f.ctx, orgID, &pb.ListFactoryPRFeedbackHandlersRequest{FactoryId: factoryID})
		require.NoError(t, err)
		require.Equal(t, []string{"build"}, handlers.Handlers[0].Settings.Checks.Names)
		require.Equal(t, []string{connection}, handlers.Handlers[0].Settings.Checks.RunnerIntegrationIds)
	}
	// An intake created by older YAML can subsequently change connection in settings.
	another := createReadyOnboardingIntegration(t, f.r.Organization.ID, "sentry")
	configureConfigurationCatalogIntegration(t, f, another, "sentry")
	intakes, err := f.factory.ListIntakes(db)
	require.NoError(t, err)
	updated, err := UpdateFactoryIntake(f.ctx, deps, orgID, &pb.UpdateFactoryIntakeRequest{
		FactoryId: factoryID, IntakeId: intakes[0].ID.String(), IntegrationId: &another, ResourceId: proto.String("second"),
	})
	require.NoError(t, err)
	require.Equal(t, another, updated.Intake.GetIntegrationId())
	plan = f.plan(t, f.export(t))
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
}

func TestFactoryConfigurationPreservesBitbucketDiscussionRepository(t *testing.T) {
	f := configurationCatalogFixture(t)
	db := database.DB(t.Context())
	provider := models.ProviderBitbucket
	integrationID := createReadyOnboardingIntegration(t, f.r.Organization.ID, provider)
	configureConfigurationCatalogIntegration(t, f, integrationID, provider)
	require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSProvider: &provider, VCSIntegrationID: &integrationID}))
	repository := f.factory.OnboardingConfigValue().BacklogRepository
	created, err := CreateFactoryPRFeedbackHandler(f.ctx, testIntakeDependencies(f.r), f.factory.OrganizationID.String(), &pb.CreateFactoryPRFeedbackHandlerRequest{
		FactoryId: f.factory.ID.String(), Name: "Saved discussion repository",
		Settings: &pb.FactoryPRFeedbackHandler_Settings{Subject: &pb.FactoryPRFeedbackHandler_SubjectSettings{Repository: repository}},
	})
	require.NoError(t, err)
	require.Equal(t, repository, created.GetHandler().GetSettings().GetSubject().GetRepository())
	canvas := configurationCanvasByName(t, f, "Saved discussion repository")
	// This repository was selected in settings before the workspace had a manifest.
	require.NoError(t, resetTestOrganization(t, f.r))
	live := resetTestLiveVersion(t, canvas)
	spec := models.LiveCanvasSpec{Nodes: live.Nodes, Edges: live.Edges}
	require.Equal(t, repository, prFeedbackSettingsFromGraph(resolvePRFeedbackGraph(spec), spec).Repository)

	// An older v2 manifest pinned the original repository and VCS connection.
	f.export(t)
	owner := configurationMapping(t, canvas)
	owner.Binding = datatypes.JSONMap{"resource_id": repository, "integration_id": integrationID}
	require.NoError(t, owner.Save(db))
	workspaceConnection := createReadyOnboardingIntegration(t, f.r.Organization.ID, provider)
	configureConfigurationCatalogIntegration(t, f, workspaceConnection, provider)
	require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &workspaceConnection}))
	repository = f.factory.OnboardingConfigValue().AppRepository
	edited, err := UpdateFactoryPRFeedbackHandler(f.ctx, testIntakeDependencies(f.r), f.factory.OrganizationID.String(), &pb.UpdateFactoryPRFeedbackHandlerRequest{
		FactoryId: f.factory.ID.String(), HandlerId: created.Handler.Id,
		Settings: &pb.FactoryPRFeedbackHandler_Settings{Subject: &pb.FactoryPRFeedbackHandler_SubjectSettings{Repository: repository}},
	})
	require.NoError(t, err)
	require.Equal(t, repository, edited.Handler.GetSettings().GetSubject().GetRepository())
	runner := findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, prFeedbackRunnerNodeID)
	require.NotNil(t, runner)
	require.Equal(t, []any{map[string]any{"source": "integration", "integration": map[string]any{
		"name": integrationName(t, f.r.Organization.ID, integrationID),
	}}}, runner.Configuration["environmentFrom"])
	exported := f.export(t)
	configurationUpdateCatalogAutomation(t, exported, owner.ManifestID, func(automation *factoryConfigurationAutomation) {
		automation.With = map[string]any{"pr_feedback": map[string]any{"mention": "@team"}}
	})
	applyConfigurationBundle(t, f, exported)
	for _, reset := range []bool{false, true} {
		if reset {
			require.NoError(t, resetTestOrganization(t, f.r))
		}
		live := resetTestLiveVersion(t, canvas)
		spec := models.LiveCanvasSpec{Nodes: live.Nodes, Edges: live.Edges}
		require.Equal(t, repository, prFeedbackSettingsFromGraph(resolvePRFeedbackGraph(spec), spec).Repository)
	}
}

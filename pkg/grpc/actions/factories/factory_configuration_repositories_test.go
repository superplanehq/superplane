package factories

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

func TestFactoryConfigurationRepositoryRoundTrip(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	for _, repository := range []struct {
		name, access string
		enabled      bool
	}{
		{"acme/docs", "read", true}, {"acme/tools", "write", true}, {"acme/disabled", "read", false},
	} {
		_, err := f.factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", repository.enabled, models.FactoryAgentResourceConfig{Repository: repository.name, Ref: "release", Access: repository.access})
		require.NoError(t, err)
	}
	before, err := f.factory.ListContextRepos(db)
	require.NoError(t, err)
	config := f.factory.OnboardingConfigValue()
	bundle := f.export(t)
	require.NotContains(t, bundle.Files[0].Content, "repositories:")
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages[1].Name = "Updated implementation"
	})
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Len(t, plan.Changes, 1)
	checkWrite := func(tx *gorm.DB) {
		if tx.Statement.Table == "factories" || tx.Statement.Table == "factory_agent_resources" || tx.Statement.Table == "vcs_provider_integration_repositories" {
			t.Errorf("apply wrote repository table %s", tx.Statement.Table)
		}
	}
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("reject_repository_write", checkWrite))
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("reject_repository_write", checkWrite))
	require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("reject_repository_write", checkWrite))
	defer db.Callback().Create().Remove("reject_repository_write")
	defer db.Callback().Update().Remove("reject_repository_write")
	defer db.Callback().Delete().Remove("reject_repository_write")
	result, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	after, err := f.factory.ListContextRepos(db)
	require.NoError(t, err)
	require.Equal(t, before, after)
	factory, err := models.FindFactory(db, f.r.Organization.ID, f.factory.ID)
	require.NoError(t, err)
	require.Equal(t, config, factory.OnboardingConfigValue())
}

func TestFactoryConfigurationRejectsRepositoryChangesAfterPlan(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	resource, err := f.factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{Repository: "acme/docs", Ref: "main", Access: "read"})
	require.NoError(t, err)
	bundle := f.export(t)
	editConfigurationManifest(t, bundle, func(m *factoryConfigurationManifest) {
		m.Stages[1].Name = "Updated implementation"
	})
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	updated := resource.Config.Data()
	updated.Ref = "saved-in-ui"
	require.NoError(t, resource.Update(db, nil, nil, &updated))
	before := configurationResourceCounts(t)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	require.Equal(t, before, configurationResourceCounts(t))
}

func TestFactoryConfigurationIntakeKeepsWorkspaceConnectionChoice(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		t.Run(map[bool]string{false: "inherited", true: "explicit"}[pinned], func(t *testing.T) {
			f := newConfigurationFixture(t)
			db := database.DB(t.Context())
			previous := f.factory.OnboardingConfigValue()
			connection := previous.VCSIntegrationID
			bundle := f.export(t)
			editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
				manifest.Stages[0].Automations = append(manifest.Stages[0].Automations, factoryConfigurationAutomation{
					ID: "issues", Name: "Workspace issues", Uses: "@superplane/intake/github-issues",
				})
			})
			applyConfigurationBundle(t, f, bundle)
			canvas := configurationCanvasByName(t, f, "Workspace issues")
			if pinned {
				owner := configurationMapping(t, canvas)
				owner.Binding["integration_id"] = connection
				require.NoError(t, owner.Save(db))
			}
			bundle = f.export(t)
			editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
				manifest.Stages[1].Name = "Updated implementation"
			})
			applyConfigurationBundle(t, f, bundle)
			owner, err := models.FindFactoryConfigurationAutomationByCanvas(db, canvas.ID)
			require.NoError(t, err)
			_, stillPinned := owner.Binding["integration_id"]
			require.Equal(t, pinned, stillPinned)
			newConnection := createReadyOnboardingIntegration(t, f.factory.OrganizationID, models.ProviderGitHub)
			require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &newConnection}))
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				return reconcileFactoryRepository(f.ctx, tx, testIntakeDependencies(f.r), f.factory, f.r.User,
					connection, newConnection, previous.AppRepository, previous.BacklogRepository, previous.DefaultBranch, previous.AppRepository, false)
			}))
			trigger := findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, intakeTriggerNodeID)
			require.NotNil(t, trigger)
			if pinned {
				require.Equal(t, connection, *trigger.IntegrationID)
			} else {
				require.Equal(t, newConnection, *trigger.IntegrationID)
			}
		})
	}
}

package factories

import (
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
)

func TestFactoryConfigurationPreservesOwnersSelectedInSettings(t *testing.T) {
	for _, source := range []string{models.FactoryIntakeSourceGitHubIssues, models.FactoryIntakeSourceSentryExceptions, models.FactoryIntakeSourceWebhook, scheduledIntakeTemplateID} {
		for _, empty := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/empty=%t", source, empty), func(t *testing.T) {
				f := configurationCatalogFixture(t)
				db := database.DB(t.Context())
				owner := support.CreateUser(t, f.r, f.r.Organization.ID)
				selected := owner.ID.String()
				if empty {
					selected = ""
				} else {
					for _, member := range []uuid.UUID{f.r.User, owner.ID} {
						connection, err := models.CreateCodexConnection(db, f.r.Organization.ID, member, time.Now())
						require.NoError(t, err)
						require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
					}
				}
				require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: proto.Bool(!empty), CodexDefaultOwnerID: proto.String(f.r.User.String())}))
				canvas := configurationOwnerCanvas(t, f, source, selected)
				bundle := f.export(t)
				for _, file := range bundle.Files {
					require.NotContains(t, file.Content, "default_owner_id")
					require.NotContains(t, file.Content, "default_owner_email")
					require.NotContains(t, file.Content, owner.ID.String())
					require.NotContains(t, file.Content, owner.GetEmail())
					require.NotContains(t, file.Content, f.r.User.String())
					require.NotContains(t, file.Content, f.r.UserModel.GetEmail())
				}
				plan := f.plan(t, bundle)
				require.Empty(t, plan.Diagnostics)
				require.Empty(t, plan.Changes)
				configurationUpdateCatalogAutomation(t, bundle, configurationMapping(t, canvas).ManifestID, func(automation *factoryConfigurationAutomation) {
					if automation.With == nil {
						automation.With = map[string]any{}
					}
					if source == scheduledIntakeTemplateID {
						automation.With["template"] = map[string]any{"prompt": "Inspect recent changes for accessibility defects."}
						return
					}
					automation.With["intake"] = map[string]any{"confidence_pct": 37}
				})
				plan = f.plan(t, bundle)
				require.Empty(t, plan.Diagnostics)
				require.NotEmpty(t, plan.Changes)
				result, err := f.apply(bundle, plan.BaseStateToken)
				require.NoError(t, err)
				require.True(t, result.Changed)
				createNode := intakeCreateNodeID
				if source == scheduledIntakeTemplateID {
					createNode = "create-task"
				}
				require.Equal(t, selected, findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, createNode).Configuration["defaultOwnerId"])
				plan = f.plan(t, bundle)
				require.Empty(t, plan.Diagnostics)
				require.Empty(t, plan.Changes)
				result, err = f.apply(bundle, plan.BaseStateToken)
				require.NoError(t, err)
				require.False(t, result.Changed)
				require.NoError(t, resetTestOrganization(t, f.r))
				require.Equal(t, selected, findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, createNode).Configuration["defaultOwnerId"])
			})
		}
	}
}

func TestFactoryConfigurationRejectsPlanAfterOwnerSettingsChange(t *testing.T) {
	f := configurationCatalogFixture(t)
	canvas := configurationOwnerCanvas(t, f, models.FactoryIntakeSourceGitHubIssues, f.r.User.String())
	bundle := f.export(t)
	configurationUpdateCatalogAutomation(t, bundle, configurationMapping(t, canvas).ManifestID, func(automation *factoryConfigurationAutomation) {
		if automation.With == nil {
			automation.With = map[string]any{}
		}
		automation.With["intake"] = map[string]any{"confidence_pct": 37}
	})
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	owner := support.CreateUser(t, f.r, f.r.Organization.ID)
	intakes, err := f.factory.ListIntakes(database.DB(t.Context()))
	require.NoError(t, err)
	require.Len(t, intakes, 1)
	_, err = UpdateFactoryIntake(f.ctx, testIntakeDependencies(f.r), f.r.Organization.ID.String(), &pb.UpdateFactoryIntakeRequest{
		FactoryId: f.factory.ID.String(), IntakeId: intakes[0].ID.String(), Settings: &pb.FactoryIntake_Settings{DefaultOwnerId: proto.String(owner.ID.String())},
	})
	require.NoError(t, err)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	require.ErrorIs(t, err, ErrFactoryConfigurationStalePlan)
	fresh := f.plan(t, bundle)
	require.Empty(t, fresh.Diagnostics)
	_, err = f.apply(bundle, fresh.BaseStateToken)
	require.NoError(t, err)
	require.Equal(t, owner.ID.String(), findIntakeNode(resetTestLiveVersion(t, canvas).Nodes, intakeCreateNodeID).Configuration["defaultOwnerId"])
}

func TestFactoryConfigurationRejectsOwnerSelectionsBeforeWrites(t *testing.T) {
	f := configurationCatalogFixture(t)
	before := configurationResourceCounts(t)
	for _, section := range []string{"intake", "template"} {
		for _, field := range []string{"default_owner_id", "default_owner_email"} {
			selected := f.r.User.String()
			if field == "default_owner_email" {
				selected = f.r.UserModel.GetEmail()
			}
			for _, value := range []string{"", selected} {
				t.Run(section+"/"+field+"/"+value, func(t *testing.T) {
					bundle := f.export(t)
					editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
						manifest.Name = "Must not apply"
						uses := "@superplane/intake/github-issues"
						if section == "template" {
							uses = "@superplane/scheduled-intake"
						}
						manifest.Stages[0].Automations = []factoryConfigurationAutomation{{ID: "intake", Name: "Intake", Uses: uses, With: map[string]any{section: map[string]any{field: value}}}}
					})
					plan := f.plan(t, bundle)
					require.Len(t, plan.Diagnostics, 1)
					require.Equal(t, "stages[0].automations[0].with."+section+"."+field, plan.Diagnostics[0].Field)
					require.Contains(t, plan.Diagnostics[0].Message, "settings")
					require.Empty(t, plan.BaseStateToken)
					_, err := f.apply(bundle, "invalid")
					require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
					require.Equal(t, before, configurationResourceCounts(t))
					stored, err := models.FindFactory(database.DB(t.Context()), f.r.Organization.ID, f.factory.ID)
					require.NoError(t, err)
					require.Equal(t, f.factory.Name, stored.Name)
				})
			}
		}
	}
}

func configurationOwnerCanvas(t *testing.T, f configurationFixture, source, owner string) *models.Canvas {
	t.Helper()
	deps := testIntakeDependencies(f.r)
	if source == scheduledIntakeTemplateID {
		created, err := CreateFactoryAutomation(f.ctx, deps, f.r.Organization.ID.String(), &pb.CreateFactoryAutomationRequest{
			FactoryId: f.factory.ID.String(), Name: "Saved scheduled intake", TemplateId: scheduledIntakeTemplateID,
			InstallParams: map[string]string{"hour": "9", "minute": "0", "timezone": "0", "prompt": "Inspect recent changes.", "defaultOwnerId": owner},
		})
		require.NoError(t, err)
		return configurationCanvasByName(t, f, created.Automation.Name)
	}
	request := &pb.CreateFactoryIntakeRequest{
		FactoryId: f.factory.ID.String(), Name: "Saved intake", Source: serializeFactoryIntakeSource(source), SkipInitialImport: true,
		Settings: &pb.FactoryIntake_Settings{DefaultOwnerId: proto.String(owner)},
	}
	if source == models.FactoryIntakeSourceWebhook {
		webhook, err := CreateFactoryWebhook(f.ctx, deps, f.r.Organization.ID.String(), &pb.CreateFactoryWebhookRequest{
			FactoryId: f.factory.ID.String(), Name: "Saved webhook", Authentication: pb.FactoryWebhook_AUTHENTICATION_BEARER,
		})
		require.NoError(t, err)
		request.ResourceId = webhook.Webhook.Id
	}
	created, err := CreateFactoryIntake(f.ctx, deps, f.r.Organization.ID.String(), request)
	require.NoError(t, err)
	return configurationCanvasByName(t, f, created.Intake.Name)
}

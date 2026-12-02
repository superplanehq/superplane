package factories

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/proto"
)

func TestFactoryConfigurationOwnerEmailRoundTrip(t *testing.T) {
	f := configurationCatalogFixture(t)
	db := database.DB(t.Context())
	account, err := models.CreateAccount("Owner", "owner@example.com")
	require.NoError(t, err)
	owner, err := models.CreateUser(f.r.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	for _, tc := range []struct{ id, uses, section, createNode string }{
		{"issues", "@superplane/intake/github-issues", "intake", intakeCreateNodeID},
		{"scheduled", "@superplane/scheduled-intake", "template", "create-task"},
	} {
		bundle := f.export(t)
		editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
			manifest.Stages[0].Automations = append(manifest.Stages[0].Automations, factoryConfigurationAutomation{
				ID: tc.id, Name: tc.id, Uses: tc.uses,
				With: map[string]any{tc.section: map[string]any{"default_owner_email": strings.ToUpper(owner.GetEmail())}},
			})
		})
		plan := f.plan(t, bundle)
		require.Empty(t, plan.Diagnostics)
		_, err := f.apply(bundle, plan.BaseStateToken)
		require.NoError(t, err)
		canvas, err := models.FindCanvasByName(db, f.r.Organization.ID, &f.factory.ID, tc.id)
		require.NoError(t, err)
		live := resetTestLiveVersion(t, canvas)
		require.Equal(t, owner.ID.String(), findIntakeNode(live.Nodes, tc.createNode).Configuration["defaultOwnerId"])
		exported := f.export(t)
		automation := configurationManifestAutomation(t, exported, "backlog", tc.id)
		require.Equal(t, owner.GetEmail(), automation.With[tc.section].(map[string]any)["default_owner_email"])
		require.NotContains(t, exported.Files[0].Content, "default_owner_id")
		plan = f.plan(t, exported)
		require.Empty(t, plan.Diagnostics)
		require.Empty(t, plan.Changes)
		result, err := f.apply(exported, plan.BaseStateToken)
		require.NoError(t, err)
		require.False(t, result.Changed)
		require.Equal(t, live.ID, resetTestLiveVersion(t, canvas).ID)
		require.NoError(t, canvas.SoftDeleteInTransaction(db))
		plan = f.plan(t, exported)
		require.Empty(t, plan.Diagnostics)
		_, err = f.apply(exported, plan.BaseStateToken)
		require.NoError(t, err)
		restored, err := models.FindCanvasByName(db, f.r.Organization.ID, &f.factory.ID, tc.id)
		require.NoError(t, err)
		require.NotEqual(t, canvas.ID, restored.ID)
		require.Equal(t, owner.ID.String(), findIntakeNode(resetTestLiveVersion(t, restored).Nodes, tc.createNode).Configuration["defaultOwnerId"])
	}
	require.NoError(t, owner.Delete())
	_, err = ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{
		FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(),
	})
	require.ErrorContains(t, err, "default_owner_email")
	require.ErrorContains(t, err, "active organization member")
}

func TestFactoryConfigurationRejectsInvalidOwnerEmail(t *testing.T) {
	f := configurationCatalogFixture(t)
	db := database.DB(t.Context())
	require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: proto.Bool(true), CodexDefaultOwnerID: proto.String(f.r.User.String()),
	}))
	connection, err := models.CreateCodexConnection(db, f.r.Organization.ID, f.r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("test-bundle"),
	}).Error)
	foreign, err := models.CreateOrganization(support.RandomName("foreign"), support.RandomName("foreign"))
	require.NoError(t, err)
	foreignOwner := support.CreateUser(t, f.r, foreign.ID)
	deleted := support.CreateUser(t, f.r, f.r.Organization.ID)
	require.NoError(t, deleted.Delete())
	service := support.CreateUser(t, f.r, f.r.Organization.ID)
	require.NoError(t, database.DB(t.Context()).Model(service).Update("type", models.UserTypeAPIKey).Error)
	disconnected := support.CreateUser(t, f.r, f.r.Organization.ID)
	for _, tc := range []struct {
		name    string
		value   any
		message string
	}{
		{"invalid", "not-an-email", "active organization member"},
		{"unknown", "unknown@example.com", "active organization member"},
		{"foreign", foreignOwner.GetEmail(), "active organization member"},
		{"deleted", deleted.GetEmail(), "active organization member"},
		{"service", service.GetEmail(), "must be a person"},
		{"disconnected", disconnected.GetEmail(), "Codex connected"},
		{"empty subscription owner", "", "Codex connected"},
		{"wrong type", 42, "value"},
		{"null", nil, "explicit"},
	} {
		for _, section := range []string{"intake", "template"} {
			t.Run(section+"/"+tc.name, func(t *testing.T) {
				bundle := f.export(t)
				uses := "@superplane/intake/github-issues"
				if section == "template" {
					uses = "@superplane/scheduled-intake"
				}
				editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
					manifest.Stages[0].Automations = []factoryConfigurationAutomation{{
						ID: "invalid-owner", Name: "Invalid owner", Uses: uses,
						With: map[string]any{section: map[string]any{"default_owner_email": tc.value}},
					}}
				})
				before := configurationResourceCounts(t)
				plan := f.plan(t, bundle)
				require.Len(t, plan.Diagnostics, 1)
				require.Equal(t, "stages[0].automations[0].with."+section+".default_owner_email", plan.Diagnostics[0].Field)
				require.Contains(t, plan.Diagnostics[0].Message, tc.message)
				require.Empty(t, plan.BaseStateToken)
				_, err := f.apply(bundle, "")
				require.ErrorContains(t, err, "with."+section+".default_owner_email")
				require.Equal(t, before, configurationResourceCounts(t))
			})
		}
	}
}

func TestFactoryConfigurationOwnerEmailClearsInstalledWebhookOwner(t *testing.T) {
	f := newConfigurationFixture(t)
	deps := testIntakeDependencies(f.r)
	webhook, err := CreateFactoryWebhook(f.ctx, deps, f.r.Organization.ID.String(), &pb.CreateFactoryWebhookRequest{
		FactoryId: f.factory.ID.String(), Name: "Tracker", Authentication: pb.FactoryWebhook_AUTHENTICATION_BEARER,
	})
	require.NoError(t, err)
	created, err := CreateFactoryIntake(f.ctx, deps, f.r.Organization.ID.String(), &pb.CreateFactoryIntakeRequest{
		FactoryId: f.factory.ID.String(), Source: pb.FactoryIntake_SOURCE_WEBHOOK, ResourceId: webhook.Webhook.Id,
		Settings: &pb.FactoryIntake_Settings{DefaultOwnerId: proto.String(f.r.User.String())},
	})
	require.NoError(t, err)
	bundle := f.export(t)
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		for i := range manifest.Stages[0].Automations {
			automation := &manifest.Stages[0].Automations[i]
			if automation.Uses == "@superplane/intake/webhook" {
				automation.With["intake"].(map[string]any)["default_owner_email"] = ""
			}
		}
	})
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	response, err := ListFactoryIntakes(f.ctx, f.r.Organization.ID.String(), &pb.ListFactoryIntakesRequest{FactoryId: f.factory.ID.String()})
	require.NoError(t, err)
	require.Len(t, response.Intakes, 1)
	require.Equal(t, created.Intake.Id, response.Intakes[0].Id)
	require.Empty(t, response.Intakes[0].GetSettings().GetDefaultOwnerId())
}

func TestFactoryConfigurationIgnoresUnusedDeletedDefaultOwner(t *testing.T) {
	f := configurationCatalogFixture(t)
	db := database.DB(t.Context())
	owner := support.CreateUser(t, f.r, f.r.Organization.ID)
	connection, err := models.CreateCodexConnection(db, f.r.Organization.ID, owner.ID, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("test-bundle"),
	}).Error)
	require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexSubscription: proto.Bool(true), CodexDefaultOwnerID: proto.String(owner.ID.String()),
	}))
	bundle := f.export(t)
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		manifest.Stages[0].Automations = []factoryConfigurationAutomation{
			{ID: "issues", Name: "issues", Uses: "@superplane/intake/github-issues", With: map[string]any{"intake": map[string]any{"default_owner_email": owner.GetEmail()}}},
			{ID: "scheduled", Name: "scheduled", Uses: "@superplane/scheduled-intake", With: map[string]any{"template": map[string]any{"default_owner_email": owner.GetEmail()}}},
		}
	})
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	deleted := support.CreateUser(t, f.r, f.r.Organization.ID)
	require.NoError(t, f.factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		CodexDefaultOwnerID: proto.String(deleted.ID.String()),
	}))
	require.NoError(t, deleted.Delete())
	exported := f.export(t)
	for _, tc := range []struct{ id, section string }{{"issues", "intake"}, {"scheduled", "template"}} {
		automation := configurationManifestAutomation(t, exported, "backlog", tc.id)
		require.Equal(t, owner.GetEmail(), automation.With[tc.section].(map[string]any)["default_owner_email"])
	}
	plan = f.plan(t, exported)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	result, err := f.apply(exported, plan.BaseStateToken)
	require.NoError(t, err)
	require.False(t, result.Changed)
}

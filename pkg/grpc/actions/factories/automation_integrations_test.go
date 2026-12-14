package factories

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
)

func TestAutomationIntegrationPublication(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	seedAutomationTestFleets(t, "e1-large-amd64")
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	require.NoError(t, db.Model(&models.Integration{}).Where("id = ?", vcsID).Update("installation_name", "engineering-github").Error)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	upsertHostedOnboardingProvider(t, db)
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: deps}}
	source := `apiVersion: v2
kind: Automation
name: Integration SDK
integrations:
  github:
    uses: engineering-github
  gitlab:
    uses: engineering-gitlab
triggers: [{uses: manual}]
steps: [{name: Read, javascript: 'console.log("ready")'}]
`
	gitlab := models.NewIntegration(uuid.New(), r.Organization.ID, "gitlab", "engineering-gitlab", nil)
	gitlab.State = models.IntegrationStateReady
	require.NoError(t, db.Create(gitlab).Error)
	created, err := service.Create(ctx, automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyVerify}, r.User, source)
	require.NoError(t, err)
	readBindings := func() map[string]runner.PublishedIntegrationBinding {
		t.Helper()
		version, err := models.FindLiveCanvasVersionInTransaction(db, created.ID)
		require.NoError(t, err)
		for _, node := range version.Nodes {
			if isFactoryAgentHarness(node.ComponentName()) {
				return runner.NodeIntegrationBindings(node.Metadata)
			}
		}
		t.Fatal("runner missing")
		return nil
	}
	require.Equal(t, uuid.MustParse(vcsID), readBindings()["github"].ID)
	require.Equal(t, gitlab.ID, readBindings()["gitlab"].ID)
	otherOrg := support.CreateOrganization(t, r, r.User)
	foreign := models.NewIntegration(uuid.New(), otherOrg.ID, "github", "other-org-connection", nil)
	foreign.State = models.IntegrationStateReady
	require.NoError(t, db.Create(foreign).Error)
	// Failed publications do not change the existing pinned connection.
	for _, invalid := range []string{"missing", "other-org-connection"} {
		_, err := service.Update(ctx, r.Organization.ID, created.ID, r.User, strings.Replace(source, "engineering-github", invalid, 1), nil)
		require.Error(t, err)
		require.Equal(t, uuid.MustParse(vcsID), readBindings()["github"].ID)
	}
	require.NoError(t, db.Model(&models.Integration{}).Where("id = ?", vcsID).Update("installation_name", "renamed").Error)
	read, err := service.Read(ctx, r.Organization.ID, created.ID)
	require.NoError(t, err)
	require.Contains(t, read.YAML, "uses: engineering-github")
	require.Equal(t, uuid.MustParse(vcsID), readBindings()["github"].ID)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, source, nil)
	require.Error(t, err)
	replacement := models.NewIntegration(uuid.New(), r.Organization.ID, "github", "engineering-github", nil)
	replacement.State = models.IntegrationStateReady
	require.NoError(t, db.Create(replacement).Error)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, source, nil)
	require.NoError(t, err)
	require.Equal(t, replacement.ID, readBindings()["github"].ID)
	require.Equal(t, gitlab.ID, readBindings()["gitlab"].ID)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, strings.Replace(source, "  gitlab:\n    uses: engineering-gitlab\n", "", 1), nil)
	require.NoError(t, err)
	require.NotContains(t, readBindings(), "gitlab")
	require.Equal(t, replacement.ID, readBindings()["github"].ID)
}

func TestFactoryConfigurationIntegrationBindingReplacement(t *testing.T) {
	for _, provider := range []string{"datadog", "slack", "gitlab", "linear", "sentry"} {
		t.Run(provider, func(t *testing.T) { testFactoryConfigurationIntegrationBindingReplacement(t, provider) })
	}
}

func testFactoryConfigurationIntegrationBindingReplacement(t *testing.T, provider string) {
	t.Helper()
	f := newConfigurationLifecycleFixture(t)
	db := database.DB(t.Context())
	name := "engineering-" + provider
	connection := models.NewIntegration(uuid.New(), f.r.Organization.ID, provider, name, nil)
	connection.State = models.IntegrationStateReady
	require.NoError(t, db.Create(connection).Error)
	otherProvider := "sentry"
	if provider == "sentry" {
		otherProvider = "slack"
	}
	otherName := "engineering-" + otherProvider
	otherConnection := models.NewIntegration(uuid.New(), f.r.Organization.ID, otherProvider, otherName, nil)
	otherConnection.State = models.IntegrationStateReady
	require.NoError(t, db.Create(otherConnection).Error)
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "sdk", "SDK integrations")
	bundle.Files[1].Content += fmt.Sprintf("integrations: {%s: {uses: %s}, %s: {uses: %s}}\n", provider, name, otherProvider, otherName)
	plan := f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	_, err := f.apply(bundle, plan.BaseStateToken)
	require.NoError(t, err)
	canvas, err := models.FindCanvasByName(db, f.r.Organization.ID, &f.factory.ID, "SDK integrations")
	require.NoError(t, err)
	pinnedID := func(provider string) uuid.UUID {
		t.Helper()
		version, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
		require.NoError(t, err)
		for _, node := range version.Nodes {
			if isFactoryAgentHarness(node.ComponentName()) {
				return runner.NodeIntegrationBindings(node.Metadata)[provider].ID
			}
		}
		t.Fatal("runner missing")
		return uuid.Nil
	}
	require.Equal(t, connection.ID, pinnedID(provider))
	require.Equal(t, otherConnection.ID, pinnedID(otherProvider))
	exported, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{FactoryId: f.factory.ID.String(), LineId: f.line.ID.String()})
	require.NoError(t, err)
	fileIndex := -1
	for i, file := range exported.Bundle.Files {
		if file.Path == exported.Bundle.ManifestPath {
			continue
		}
		document, err := automationspec.Parse(file.Content)
		require.NoError(t, err)
		if document.Name == "SDK integrations" {
			fileIndex = i
			require.Equal(t, name, document.Integrations[provider].Uses)
			require.Equal(t, otherName, document.Integrations[otherProvider].Uses)
			require.NotContains(t, file.Content, connection.ID.String())
			require.NotContains(t, file.Content, otherConnection.ID.String())
		}
	}
	require.NotEqual(t, -1, fileIndex)
	_, err = ResetOrganizationBuiltInAutomations(f.ctx, f.r.Organization.ID, testIntakeDependencies(f.r))
	require.NoError(t, err)
	require.Equal(t, connection.ID, pinnedID(provider))
	require.Equal(t, otherConnection.ID, pinnedID(otherProvider))
	bundle = exported.Bundle
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.Empty(t, plan.Changes)
	file := bundle.Files[fileIndex]
	file.Content = strings.Replace(file.Content, "SDK integrations", "SDK integrations edited", 1)
	edited := f.plan(t, bundle)
	require.Empty(t, edited.Diagnostics)
	_, err = f.apply(bundle, edited.BaseStateToken)
	require.NoError(t, err)
	require.Equal(t, connection.ID, pinnedID(provider))
	plan = f.plan(t, bundle)
	require.Empty(t, plan.Diagnostics)
	require.NoError(t, db.Model(connection).Update("installation_name", "retired").Error)
	replacement := models.NewIntegration(uuid.New(), f.r.Organization.ID, provider, name, nil)
	replacement.State = models.IntegrationStateReady
	require.NoError(t, db.Create(replacement).Error)
	require.Equal(t, connection.ID, pinnedID(provider))
	_, err = f.apply(bundle, plan.BaseStateToken)
	require.ErrorIs(t, err, ErrFactoryConfigurationStalePlan)
	fresh := f.plan(t, bundle)
	require.Empty(t, fresh.Diagnostics)
	require.NotEmpty(t, fresh.Changes)
	result, err := f.apply(bundle, fresh.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	require.Equal(t, replacement.ID, pinnedID(provider))
	require.Equal(t, otherConnection.ID, pinnedID(otherProvider))
	document, err := automationspec.Parse(file.Content)
	require.NoError(t, err)
	document.Definition.Integrations = nil
	file.Content, err = automationspec.Encode(document.Definition)
	require.NoError(t, err)
	removal := f.plan(t, bundle)
	require.Empty(t, removal.Diagnostics)
	_, err = f.apply(bundle, removal.BaseStateToken)
	require.NoError(t, err)
	require.Equal(t, uuid.Nil, pinnedID(provider))
	require.Equal(t, uuid.Nil, pinnedID(otherProvider))
}

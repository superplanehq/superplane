package factories

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestCanvasAutomationResolvesCurrentHostedProviderForPortableModel(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	upsertHostedOnboardingProvider(t, db)
	seedHostedModels(t, db, models.UsageProviderOpenAI, "sonnet")

	const source = `apiVersion: v2
kind: Automation
name: Inspect task
agent: {model: sonnet}
triggers: [{uses: manual}]
steps: [{name: Inspect, prompt: Inspect the changes.}]
`
	ctx := onboardingContext(r)
	backend := CanvasAutomationBackend{Deps: onboardingDeps(r)}
	service := automations.Service{Backend: backend}
	placement := automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyBacklog}
	qualified := strings.Replace(source, "model: sonnet", "model: openai::sonnet", 1)
	created, err := service.Create(ctx, placement, r.User, qualified)
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	require.Equal(t, "hosted::openrouter::sonnet", intakeAgentFromCanvasNodes(live.Nodes).Model)
	provider, model := models.UsageProviderOpenAI, "sonnet"
	_, err = models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{DefaultHostedProvider: &provider, DefaultHostedModel: &model})
	require.NoError(t, err)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, source, nil)
	require.NoError(t, err)
	live, err = models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	require.Equal(t, "hosted::openrouter::sonnet", intakeAgentFromCanvasNodes(live.Nodes).Model)
	legacy, err := backend.FindLegacy(ctx, db, r.Organization.ID, created.ID)
	require.NoError(t, err)
	exported, err := backend.ImportLegacy(ctx, db, legacy)
	require.NoError(t, err)
	doc, err := automationspec.Parse(exported)
	require.NoError(t, err)
	require.Equal(t, "sonnet", doc.Agent.Model)

	// A direct provider that offers the same ID cannot bypass workspace policy.
	inherit := false
	_, err = models.UpsertFactoryLLMModelAllowlist(db, r.Organization.ID, factory.ID, models.UsageProviderOpenRouter, models.UsageFundingSourceHosted, nil, &inherit)
	require.NoError(t, err)
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, source, nil)
	require.ErrorContains(t, err, "model is unavailable")
}

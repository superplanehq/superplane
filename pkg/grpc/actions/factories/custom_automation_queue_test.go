package factories

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestOpenCodeReviewUsesOneRunnerQueue(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integration := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integration}))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	upsertHostedOnboardingProvider(t, db)
	yaml, err := os.ReadFile("../../../../.superplane/automations/review-pull-request.yaml")
	require.NoError(t, err)
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: onboardingDeps(r)}}
	created, err := service.Create(onboardingContext(r), automations.Placement{
		OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyVerify,
	}, r.User, string(yaml))
	require.NoError(t, err)
	version, err := models.FindLiveCanvasVersionInTransaction(db, created.ID)
	require.NoError(t, err)
	manual := taskCustomAutomationEntryID(version, "manual")
	require.NotEmpty(t, manual)
	require.Equal(t, manual, taskCustomAutomationEntryID(version, "automatic"))
	require.Len(t, version.Edges, 1)
	node, err := models.FindCanvasNode(db, created.ID, version.Edges[0].TargetID)
	require.NoError(t, err)
	require.Equal(t, 1, node.ConcurrencySpec().EffectiveMax())
}

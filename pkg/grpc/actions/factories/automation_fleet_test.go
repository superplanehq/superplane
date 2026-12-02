package factories

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
)

func TestAutomationSaveValidatesFleetAccess(t *testing.T) {
	r, factory := setupAutomationFleetAccess(t)
	source := "apiVersion: v2\nkind: Automation\nname: Fleet check\nfleet: shared-builds\ntriggers: [{uses: manual}]\nsteps: [{name: Inspect, bash: echo ok}]\n"
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: onboardingDeps(r)}}
	ctx := onboardingContext(r)
	placement := automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: "implement"}
	created, err := service.Create(ctx, placement, r.User, source)
	require.NoError(t, err)
	for _, fleet := range []string{"misspelled", "disabled-builds", "foreign-builds", "own-builds"} {
		t.Run(fleet, func(t *testing.T) {
			invalid := strings.Replace(source, "fleet: shared-builds", "fleet: "+fleet, 1)
			_, err := service.Update(ctx, r.Organization.ID, created.ID, r.User, invalid, nil)
			var diagnostic *automationspec.Diagnostic
			require.ErrorAs(t, err, &diagnostic)
			require.Equal(t, "fleet", diagnostic.Path)
			require.Equal(t, 4, diagnostic.Line)
			saved, err := service.Read(ctx, r.Organization.ID, created.ID)
			require.NoError(t, err)
			require.Equal(t, created.Revision, saved.Revision)
			require.Equal(t, source, saved.YAML)
		})
	}
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationRunners))
	_, err = service.Update(ctx, r.Organization.ID, created.ID, r.User, strings.Replace(source, "shared-builds", "own-builds", 1), nil)
	require.NoError(t, err)
}

func TestFormAutomationSaveValidatesFleetAccess(t *testing.T) {
	r, factory := setupAutomationFleetAccess(t)
	db := database.DB(t.Context())
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureFactoryAsCode))
	ctx, deps, orgID := onboardingContext(r), onboardingDeps(r), r.Organization.ID.String()
	settings := &pb.FactoryCustomAutomation_Settings{
		FleetId: "shared-builds", StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL,
		Agent: &pb.FactoryAppTemplateAgent{Component: models.SuperPlaneRunnerComponent},
		Steps: []*pb.FactoryCustomAutomation_Step{{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "echo ok"}},
	}
	create := &pb.CreateFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), ColumnKey: "implement", Name: "Fleet check", Settings: settings}
	created, err := CreateFactoryCustomAutomation(ctx, deps, orgID, create)
	require.NoError(t, err)
	id := created.GetCustomAutomation().GetAutomation().GetId()
	update := &pb.UpdateFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: id, Name: "Fleet check", Settings: settings}
	original, err := models.FindLiveCanvasVersionInTransaction(db, uuid.MustParse(id))
	require.NoError(t, err)
	for _, fleet := range []string{"misspelled", "disabled-builds", "foreign-builds", "own-builds"} {
		t.Run(fleet, func(t *testing.T) {
			settings.FleetId = fleet
			_, err := CreateFactoryCustomAutomation(ctx, deps, orgID, create)
			requireStatusCode(t, err, codes.InvalidArgument)
			_, err = UpdateFactoryCustomAutomation(ctx, deps, orgID, update)
			requireStatusCode(t, err, codes.InvalidArgument)
			saved, err := models.FindLiveCanvasVersionInTransaction(db, uuid.MustParse(id))
			require.NoError(t, err)
			require.Equal(t, original.ID, saved.ID)
		})
	}
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationRunners))
	settings.FleetId = "own-builds"
	updated, err := UpdateFactoryCustomAutomation(ctx, deps, orgID, update)
	require.NoError(t, err)
	require.Equal(t, "own-builds", updated.GetCustomAutomation().GetSettings().GetFleetId())
	// Older clients omit the field when editing an existing automation.
	settings.FleetId = ""
	updated, err = UpdateFactoryCustomAutomation(ctx, deps, orgID, update)
	require.NoError(t, err)
	require.Equal(t, "own-builds", updated.GetCustomAutomation().GetSettings().GetFleetId())
}

func setupAutomationFleetAccess(t *testing.T) (*support.ResourceRegistry, *models.Factory) {
	t.Helper()
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	vcsID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryAsCode))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	upsertHostedOnboardingProvider(t, db)
	other, err := models.CreateOrganization("Other fleet owner", "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(other.ID, features.FeatureOrganizationRunners))
	for _, fleet := range []models.RunnerFleet{
		{Slug: "shared-builds", ScopeType: models.RunnerFleetScopeInstallation, Enabled: true},
		{Slug: "disabled-builds", ScopeType: models.RunnerFleetScopeInstallation},
		{Slug: "own-builds", ScopeType: models.RunnerFleetScopeOrganization, ScopeID: &r.Organization.ID, Enabled: true},
		{Slug: "foreign-builds", ScopeType: models.RunnerFleetScopeOrganization, ScopeID: &other.ID, Enabled: true},
	} {
		fleet.ID = uuid.New()
		fleet.RunnerVersion = "v0.0.1"
		fleet.Spec = datatypes.NewJSONType(models.RunnerFleetSpec{OperatingSystem: "linux", Architecture: "amd64"})
		require.NoError(t, fleet.Create(db))
	}
	return r, factory
}

func seedAutomationTestFleets(t *testing.T, slugs ...string) {
	t.Helper()
	for _, slug := range slugs {
		fleet := models.RunnerFleet{ID: uuid.New(), Slug: slug, ScopeType: models.RunnerFleetScopeInstallation,
			Enabled: true, RunnerVersion: "v0.0.1", Spec: datatypes.NewJSONType(models.RunnerFleetSpec{OperatingSystem: "linux", Architecture: "amd64"})}
		require.NoError(t, fleet.Create(database.DB(t.Context())))
	}
}

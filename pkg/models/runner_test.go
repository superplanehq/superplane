package models_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestInstallationRunnerFleetLifecycle(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())

	fleet := newTestRunnerFleet()
	require.NoError(t, fleet.Create(db))

	list, err := models.ListInstallationRunnerFleets(db)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, fleet.ID, list[0].ID)

	require.NoError(t, fleet.PinRunnerVersion(db, "0.2.0"))

	reloaded, err := models.FindInstallationRunnerFleet(db, fleet.Slug)
	require.NoError(t, err)
	assert.Equal(t, "0.2.0", reloaded.RunnerVersion)
}

func TestOrganizationRunnerFleetIsNotListedAsInstallationFleet(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	resource := support.Setup(t)
	db := database.DB(t.Context())

	fleet := newTestRunnerFleet()
	fleet.ScopeType = models.RunnerFleetScopeOrganization
	fleet.ScopeID = &resource.Organization.ID
	require.NoError(t, fleet.Create(db))

	list, err := models.ListInstallationRunnerFleets(db)
	require.NoError(t, err)
	assert.Empty(t, list)
}

func TestOrganizationRunnerFleetReservesInstallationPrefixes(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	organization, err := models.CreateOrganization("Fleet Prefix Organization", "")
	require.NoError(t, err)
	db := database.DB(t.Context())

	for _, slug := range []string{"e1-medium-amd64", "e99-custom", "g2-gpu", "a0-builds", "a01-builds", "v1-builds", " E1-builds "} {
		t.Run(slug, func(t *testing.T) {
			fleet := newOrganizationTestRunnerFleet(organization.ID, slug)
			require.ErrorIs(t, fleet.Create(db), models.ErrRunnerFleetIDReserved)
		})
	}

	for _, slug := range []string{"builds", "team1-builds", "ee1-builds", "builds-e1-amd64", "e1", "e1x-builds", "superplane-builds", "sp-builds", "K1-builds"} {
		t.Run(slug, func(t *testing.T) {
			fleet := newOrganizationTestRunnerFleet(organization.ID, slug)
			require.NoError(t, fleet.Create(db))
		})
	}
}

func TestEnabledRunnerFleetsForOrganization(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	firstOrganization, err := models.CreateOrganization("First Visible Fleet Organization", "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(firstOrganization.ID, features.FeatureOrganizationRunners))
	secondOrganization, err := models.CreateOrganization("Second Visible Fleet Organization", "")
	require.NoError(t, err)
	db := database.DB(t.Context())

	installationFleet := newTestRunnerFleet()
	installationFleet.Slug = "installation-amd64"
	require.NoError(t, installationFleet.Create(db))

	organizationFleet := newOrganizationTestRunnerFleet(firstOrganization.ID, "organization-amd64")
	require.NoError(t, organizationFleet.Create(db))

	foreignFleet := newOrganizationTestRunnerFleet(secondOrganization.ID, "foreign-amd64")
	require.NoError(t, foreignFleet.Create(db))

	disabledFleet := newOrganizationTestRunnerFleet(firstOrganization.ID, "disabled-amd64")
	disabledFleet.Enabled = false
	require.NoError(t, disabledFleet.Create(db))

	fleets, err := models.ListEnabledRunnerFleetsForOrganization(db, firstOrganization.ID)
	require.NoError(t, err)
	require.Len(t, fleets, 2)
	assert.Equal(t, "installation-amd64", fleets[0].Slug)
	assert.Equal(t, "organization-amd64", fleets[1].Slug)

	found, err := models.FindEnabledRunnerFleetForOrganization(
		db,
		firstOrganization.ID,
		organizationFleet.Slug,
	)
	require.NoError(t, err)
	assert.Equal(t, organizationFleet.ID, found.ID)

	_, err = models.FindEnabledRunnerFleetForOrganization(db, firstOrganization.ID, foreignFleet.Slug)
	assert.ErrorIs(t, err, models.ErrRunnerFleetNotFound)

	_, err = models.FindEnabledRunnerFleetForOrganization(db, firstOrganization.ID, disabledFleet.Slug)
	assert.ErrorIs(t, err, models.ErrRunnerFleetNotFound)
}

func TestOwnMachinePlanRestriction(t *testing.T) {
	r := support.Setup(t)
	t.Setenv(billing.BillingEnabledEnv, "yes")
	db := database.DB(t.Context())
	org := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureOrganizationRunners))
	_, err := billingmodels.ActivateOrganizationBillingPlan(db, org, "pay_as_you_go")
	require.NoError(t, err)
	shared := newTestRunnerFleet()
	owned := newOrganizationTestRunnerFleet(org, "own-machine")
	require.NoError(t, shared.Create(db))
	require.NoError(t, owned.Create(db))
	fleets, err := models.ListEnabledRunnerFleetsForOrganization(db, org)
	require.NoError(t, err)
	var slugs []string
	for _, fleet := range fleets {
		slugs = append(slugs, fleet.Slug)
	}
	require.Contains(t, slugs, shared.Slug)
	require.NotContains(t, slugs, owned.Slug)
	_, err = models.FindEnabledRunnerFleetForOrganization(db, org, owned.Slug)
	require.ErrorIs(t, err, models.ErrOrganizationRunnersDisabled)
	require.ErrorIs(t, owned.RequireAdmission(db), models.ErrOrganizationRunnersDisabled)
	require.NoError(t, shared.RequireAdmission(db))
	require.NoError(t, billingmodels.SetOrganizationFeatureGrant(db, billingmodels.OrganizationFeatureGrant{
		OrganizationID: org, FeatureKey: billing.FeatureOwnMachines, Enabled: true,
	}))
	require.NoError(t, owned.RequireAdmission(db))
}

func TestRunnerFleetIDCanBeReusedByDifferentOrganizations(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	firstOrganization, err := models.CreateOrganization("First Fleet Organization", "")
	require.NoError(t, err)
	secondOrganization, err := models.CreateOrganization("Second Fleet Organization", "")
	require.NoError(t, err)
	db := database.DB(t.Context())

	firstFleet := newOrganizationTestRunnerFleet(firstOrganization.ID, "shared-amd64")
	require.NoError(t, firstFleet.Create(db))
	secondFleet := newOrganizationTestRunnerFleet(secondOrganization.ID, "shared-amd64")
	require.NoError(t, secondFleet.Create(db))
	firstScope, err := firstFleet.MetricScope(db)
	require.NoError(t, err)
	secondScope, err := secondFleet.MetricScope(db)
	require.NoError(t, err)
	assert.Equal(t, "organization/"+firstOrganization.Slug, firstScope)
	assert.Equal(t, "organization/"+secondOrganization.Slug, secondScope)
}

func TestOrganizationRunnerFleetIDCannotConflictWithInstallationFleet(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	organization, err := models.CreateOrganization("Fleet Conflict Organization", "")
	require.NoError(t, err)
	db := database.DB(t.Context())

	installationFleet := newTestRunnerFleet()
	installationFleet.Slug = "shared-amd64"
	require.NoError(t, installationFleet.Create(db))

	organizationFleet := newOrganizationTestRunnerFleet(organization.ID, "shared-amd64")
	assert.ErrorIs(t, organizationFleet.Create(db), models.ErrRunnerFleetIDConflict)
}

func TestInstallationRunnerFleetIDCannotConflictWithOrganizationFleet(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	organization, err := models.CreateOrganization("Reverse Fleet Conflict Organization", "")
	require.NoError(t, err)
	db := database.DB(t.Context())

	organizationFleet := newOrganizationTestRunnerFleet(organization.ID, "shared-amd64")
	require.NoError(t, organizationFleet.Create(db))

	installationFleet := newTestRunnerFleet()
	installationFleet.Slug = "shared-amd64"
	assert.ErrorIs(t, installationFleet.Create(db), models.ErrRunnerFleetIDConflict)
}

func TestConcurrentRunnerFleetCreatesEnforceInstallationReservation(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	organization, err := models.CreateOrganization("Concurrent Fleet Organization", "")
	require.NoError(t, err)

	fleets := []*models.RunnerFleet{
		newTestRunnerFleet(),
		newOrganizationTestRunnerFleet(organization.ID, "linux-amd64"),
	}
	errs := make([]error, len(fleets))
	start := make(chan struct{})
	var group sync.WaitGroup
	for i := range fleets {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			<-start
			errs[index] = fleets[index].Create(database.DB(t.Context()))
		}(i)
	}
	close(start)
	group.Wait()

	successes := 0
	conflicts := 0
	for _, err := range errs {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, models.ErrRunnerFleetIDConflict):
			conflicts++
		default:
			require.NoError(t, err)
		}
	}
	assert.Equal(t, 1, successes)
	assert.Equal(t, 1, conflicts)
}

func TestRunnerTaskReservationAndRunnerTermination(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	resource := support.Setup(t)
	db := database.DB(t.Context())

	fleet := newTestRunnerFleet()
	require.NoError(t, fleet.Create(db))

	now := time.Now()
	idempotencyKey := "fleet-manager/linux-amd64/task/task-1"
	requestHash := "request-hash"
	runner := &models.Runner{
		ID:                     uuid.New(),
		FleetID:                fleet.ID,
		State:                  models.RunnerStatePending,
		RunnerVersion:          "0.1.0",
		CreationIdempotencyKey: &idempotencyKey,
		CreationRequestHash:    &requestHash,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	require.NoError(t, db.Create(runner).Error)

	task := &models.RunnerTask{
		ID:                uuid.New(),
		OrganizationID:    resource.Organization.ID,
		FleetID:           fleet.ID,
		Backend:           models.RunnerTaskBackendIntegrated,
		State:             models.RunnerTaskStateQueued,
		PayloadCiphertext: []byte("ciphertext"),
		QueuedAt:          now,
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, task.Reserve(db, runner.ID))

	assert.Equal(t, models.RunnerTaskStateReserved, task.State)
	require.NotNil(t, task.RunnerID)
	assert.Equal(t, runner.ID, *task.RunnerID)
	_, err := task.FindLifecycle(db)
	require.ErrorIs(t, err, models.ErrTaskLogLifecycleNotFound)

	require.NoError(t, db.Model(runner).Update("state", models.RunnerStateIdle).Error)
	runner.State = models.RunnerStateIdle
	require.Error(t, runner.MarkProviderDeleted(db, time.Now()))
	require.NoError(t, runner.Terminate(db, models.RunnerTerminationRequested))
	assert.Equal(t, models.RunnerStateTerminated, runner.State)
	require.NotNil(t, runner.TerminatedAt)
	assert.Nil(t, runner.CreationIdempotencyKey)
	assert.Nil(t, runner.CreationRequestHash)

	persisted, err := models.FindRunner(db, runner.ID)
	require.NoError(t, err)
	assert.Nil(t, persisted.CreationIdempotencyKey)
	assert.Nil(t, persisted.CreationRequestHash)

	deletedAt := time.Now()
	require.NoError(t, runner.MarkProviderDeleted(db, deletedAt))
	require.NoError(t, runner.MarkProviderDeleted(db, deletedAt.Add(time.Minute)))
	persisted, err = models.FindRunner(db, runner.ID)
	require.NoError(t, err)
	require.NotNil(t, persisted.ProviderDeletedAt)
	assert.WithinDuration(t, deletedAt, *persisted.ProviderDeletedAt, time.Millisecond)

	reloadedTask, err := models.FindRunnerTask(db, task.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerTaskStateQueued, reloadedTask.State)
	assert.Nil(t, reloadedTask.RunnerID)
}

func TestBusyRunnerCannotBeTerminated(t *testing.T) {
	runner := &models.Runner{ID: uuid.New(), State: models.RunnerStateBusy}
	err := runner.Terminate(database.DB(t.Context()), models.RunnerTerminationRequested)
	assert.ErrorIs(t, err, models.ErrRunnerBusy)
}

func TestListStaleRunnersIncludesFleetMetricLabels(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	firstOrganization, err := models.CreateOrganization("First Stale Runner Organization", "")
	require.NoError(t, err)
	secondOrganization, err := models.CreateOrganization("Second Stale Runner Organization", "")
	require.NoError(t, err)
	db := database.DB(t.Context())

	firstFleet := newOrganizationTestRunnerFleet(firstOrganization.ID, "shared-amd64")
	require.NoError(t, firstFleet.Create(db))
	secondFleet := newOrganizationTestRunnerFleet(secondOrganization.ID, "shared-amd64")
	require.NoError(t, secondFleet.Create(db))

	cutoff := time.Now().Add(-15 * time.Minute)
	firstRunner := &models.Runner{ID: uuid.New(), FleetID: firstFleet.ID, State: models.RunnerStateBusy, LastSeenAt: &cutoff}
	secondRunner := &models.Runner{ID: uuid.New(), FleetID: secondFleet.ID, State: models.RunnerStateIdle, LastSeenAt: &cutoff}
	require.NoError(t, db.Create(firstRunner).Error)
	require.NoError(t, db.Create(secondRunner).Error)

	stale, err := models.ListStaleRunners(db, cutoff, 10)
	require.NoError(t, err)
	require.ElementsMatch(t, []models.StaleRunner{
		{ID: firstRunner.ID, FleetSlug: firstFleet.Slug, FleetScope: "organization/" + firstOrganization.Slug},
		{ID: secondRunner.ID, FleetSlug: secondFleet.Slug, FleetScope: "organization/" + secondOrganization.Slug},
	}, stale)
}

func newTestRunnerFleet() *models.RunnerFleet {
	return &models.RunnerFleet{
		ID:        uuid.New(),
		ScopeType: models.RunnerFleetScopeInstallation,
		Slug:      "linux-amd64",
		Enabled:   true,
		Spec: datatypes.NewJSONType(models.RunnerFleetSpec{
			Architecture: "amd64",
			Capabilities: []string{"docker"},
		}),
		RunnerVersion: "0.1.0",
	}
}

func newOrganizationTestRunnerFleet(organizationID uuid.UUID, slug string) *models.RunnerFleet {
	fleet := newTestRunnerFleet()
	fleet.ID = uuid.New()
	fleet.ScopeType = models.RunnerFleetScopeOrganization
	fleet.ScopeID = &organizationID
	fleet.Slug = slug
	return fleet
}

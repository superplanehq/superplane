package models

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
)

func TestHostedUsageAlertsOnlyCountHostedResources(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	org, err := CreateOrganization("usage", "")
	require.NoError(t, err)
	other, err := CreateOrganization("other", "")
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Second)
	limits := HostedUsageRules{AISpendCents: 100, RunnerMinutes: 70}
	record := func(id uuid.UUID, source string, at time.Time) {
		t.Helper()
		e := WorkspaceUsageEvent{ID: uuid.New(), OrganizationID: id, UsageKind: UsageKindModel,
			FundingSource: source, TotalTokens: 123, CostMicros: 500000, OccurredAt: at, IdempotencyKey: uuid.NewString()}
		require.NoError(t, db.Create(&e).Error)
	}
	record(org.ID, UsageFundingSourceHosted, now.Add(-time.Minute))
	record(org.ID, UsageFundingSourceHosted, now.Add(-2*time.Hour))
	record(org.ID, UsageFundingSourceBYOK, now)
	record(org.ID, UsageFundingSourceSubscription, now)
	record(other.ID, UsageFundingSourceHosted, now)
	fleet := DefaultInstallationRunnerFleets("test")[0]
	require.NoError(t, db.Create(&fleet).Error)
	private := fleet
	private.ID, private.ScopeType, private.ScopeID, private.Slug = uuid.New(), RunnerFleetScopeOrganization, &org.ID, "private"
	require.NoError(t, db.Create(&private).Error)
	task := func(fleetID uuid.UUID, start *time.Time, end *time.Time, state string) {
		t.Helper()
		row := RunnerTask{ID: uuid.New(), OrganizationID: org.ID, FleetID: fleetID, State: state, StartedAt: start,
			FinishedAt: end, Backend: RunnerTaskBackendIntegrated, PayloadCiphertext: []byte("test")}
		require.NoError(t, db.Create(&row).Error)
	}
	start := now.Add(-2 * time.Hour)
	task(private.ID, &start, nil, RunnerTaskStateRunning)
	task(fleet.ID, nil, nil, RunnerTaskStatePending)
	task(fleet.ID, &start, nil, RunnerTaskStateRunning)
	require.NoError(t, limits.QueueAlerts(db, now))
	alert, err := ClaimHostedUsageAlert(db, now)
	require.NoError(t, err)
	require.Nil(t, alert)

	// Count only the part of each task that overlaps the last hour.
	end := now.Add(-50 * time.Minute)
	task(fleet.ID, &start, &end, RunnerTaskStateSucceeded)
	require.NoError(t, limits.QueueAlerts(db, now))
	alert, err = ClaimHostedUsageAlert(db, now)
	require.NoError(t, err)
	require.NotNil(t, alert)
	require.Equal(t, org.ID, alert.OrganizationID)
	require.EqualValues(t, 4200, alert.RunnerSeconds)
	require.EqualValues(t, 1, alert.RunningTasks)
	require.EqualValues(t, 500000, alert.ModelCostMicros)
	require.EqualValues(t, 123, alert.ModelTokens)
	require.NoError(t, alert.MarkDelivered(db))

	record(other.ID, UsageFundingSourceHosted, now)
	require.NoError(t, limits.QueueAlerts(db, now))
	alert, err = ClaimHostedUsageAlert(db, now)
	require.NoError(t, err)
	require.NotNil(t, alert)
	require.Equal(t, other.ID, alert.OrganizationID)
	require.EqualValues(t, 1000000, alert.ModelCostMicros)
	require.EqualValues(t, 0, alert.RunnerSeconds)
	// A second API replica cannot send another alert or overwrite the pending retry.
	require.NoError(t, limits.QueueAlerts(db, now))
	duplicate, err := ClaimHostedUsageAlert(db, now)
	require.NoError(t, err)
	require.Nil(t, duplicate)
	retry, err := ClaimHostedUsageAlert(db, now.Add(time.Minute))
	require.NoError(t, err)
	require.NotNil(t, retry)
	require.Equal(t, other.ID, retry.OrganizationID)
	require.NoError(t, retry.MarkDelivered(db))
	var incidents int64
	require.NoError(t, db.Model(&AccountAbuseEvent{}).Count(&incidents).Error)
	require.Zero(t, incidents)
}

package models

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestFactoryConfigurationSyncRetainsQueuedPushAcrossCompletion(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.DB(t.Context())
	now := time.Now().UTC().Truncate(time.Microsecond)
	claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.NoError(t, enqueueConfigurationPush(db, source.InstallationID, source.RepositoryID, source.Branch, now.Add(time.Second)))
	require.NoError(t, claim.Complete(db, "first", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(2*time.Second)))

	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Equal(t, FactoryConfigurationSyncStatusPending, stored.Status)
	assert.NotNil(t, stored.RunAt)
	assert.Equal(t, "first", configurationSourceAttempt(t, stored, stored.LastSuccessfulAttemptID).Commit)

	next, err := ClaimFactoryConfigurationSync(db, now.Add(3*time.Second), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, next)
	assert.Equal(t, FactoryConfigurationSyncTriggerPush, next.Attempt.Trigger)
	assert.NotEqual(t, claim.Attempt.ID, next.Attempt.ID)
	require.NoError(t, next.Complete(db, "latest", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(4*time.Second)))
	stored, err = FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Equal(t, FactoryConfigurationSyncStatusSuccessful, stored.Status)
	assert.Nil(t, stored.RunAt)
	assert.Equal(t, "latest", configurationSourceAttempt(t, stored, stored.LastSuccessfulAttemptID).Commit)
}

func TestFactoryConfigurationSyncReclaimsExpiredLeaseAndFencesOldWorker(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.DB(t.Context())
	now := time.Now().UTC().Truncate(time.Microsecond)
	first, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, first)
	second, err := ClaimFactoryConfigurationSync(db, now.Add(2*time.Minute), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, second)
	assert.NotEqual(t, first.Attempt.ID, second.Attempt.ID)
	assert.ErrorIs(t, first.Complete(db, "old", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(2*time.Minute)), ErrFactoryConfigurationClaimExpired)
	require.NoError(t, second.Complete(db, "current", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(2*time.Minute+time.Second)))

	var previous FactoryConfigurationSyncAttempt
	require.NoError(t, db.First(&previous, "id = ?", first.Attempt.ID).Error)
	assert.Equal(t, FactoryConfigurationSyncStatusFailed, previous.Outcome)
	assert.NotNil(t, previous.FinishedAt)
	assert.JSONEq(t, `[]`, string(previous.Changes))
	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Equal(t, "current", configurationSourceAttempt(t, stored, stored.LastSuccessfulAttemptID).Commit)
}

func TestFactoryConfigurationSyncCoalescingKeepsQueuePosition(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	first := configurationSourceFixture(t)
	second := configurationSourceFixture(t)
	db := database.DB(t.Context())
	now := time.Now().UTC().Truncate(time.Microsecond)
	// Separate repositories let pushes target each workspace independently.
	second.RepositoryID++
	require.NoError(t, second.SaveConfiguration(db, now.Add(time.Second)))
	require.NoError(t, enqueueConfigurationPush(db, first.InstallationID, first.RepositoryID, first.Branch, now.Add(2*time.Second)))
	require.NoError(t, enqueueConfigurationPush(db, first.InstallationID, first.RepositoryID, first.Branch, now.Add(3*time.Second)))

	claim, err := ClaimFactoryConfigurationSync(db, now.Add(4*time.Second), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	assert.Equal(t, first.FactoryID, claim.Source.FactoryID)
	require.NoError(t, claim.Complete(db, "first", nil, nil, now.Add(5*time.Second)))
	claim, err = ClaimFactoryConfigurationSync(db, now.Add(6*time.Second), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	assert.Equal(t, second.FactoryID, claim.Source.FactoryID)
}

// Push fan-out must use a bounded number of database round trips.
func TestFactoryConfigurationPushBatchesMatchingWorkspaces(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	now := time.Now().UTC().Truncate(time.Microsecond)
	var matching []*FactoryConfigurationSource
	for range 8 {
		matching = append(matching, configurationSourceFixture(t))
	}
	for _, change := range []string{"installation", "repository", "branch", "disabled"} {
		source := configurationSourceFixture(t)
		switch change {
		case "installation":
			source.InstallationID++
		case "repository":
			source.RepositoryID++
		case "branch":
			source.Branch = "other"
		}
		require.NoError(t, source.SaveConfiguration(db, now))
		if change == "disabled" {
			require.NoError(t, source.Disable(db, now))
		}
	}
	var before []FactoryConfigurationSource
	require.NoError(t, db.Order("factory_id").Find(&before).Error)
	queries := &configurationPushQueries{Interface: db.Logger}
	source := matching[0]
	rollback := errors.New("rollback push")
	err := db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, enqueueConfigurationPush(tx, source.InstallationID, source.RepositoryID, source.Branch, now))
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	var rolledBack []FactoryConfigurationSource
	require.NoError(t, db.Order("factory_id").Find(&rolledBack).Error)
	assert.Equal(t, before, rolledBack, "webhook rollback must roll back the entire fan-out")
	require.NoError(t, enqueueConfigurationPush(db.Session(&gorm.Session{Logger: queries}), source.InstallationID, source.RepositoryID, source.Branch, now))
	assert.LessOrEqual(t, queries.count, 4, "push query count must not grow with workspace count")
	for _, previous := range before {
		stored, err := FindFactoryConfigurationSource(db, previous.OrganizationID, previous.FactoryID)
		require.NoError(t, err)
		if !previous.Enabled || previous.InstallationID != source.InstallationID || previous.RepositoryID != source.RepositoryID || previous.Branch != source.Branch {
			assert.Equal(t, previous, *stored)
			continue
		}
		assert.NotNil(t, stored.RunAt)
		assert.Equal(t, previous.RunAt, stored.RunAt, "pushes preserve the oldest pending work")
		assert.Equal(t, FactoryConfigurationSyncTriggerPush, stored.Trigger)
		assert.Nil(t, stored.InitiatingUserID)
		assert.Equal(t, previous.OrganizationID, stored.OrganizationID)
	}
}

func TestFactoryConfigurationPushRechecksSourceAfterWorkspaceLock(t *testing.T) {
	for _, disable := range []bool{false, true} {
		t.Run(map[bool]string{false: "changed branch", true: "disabled"}[disable], func(t *testing.T) {
			require.NoError(t, database.TruncateTables())
			source := configurationSourceFixture(t)
			db := database.DB(t.Context())
			now := time.Now().UTC().Truncate(time.Microsecond)
			configure := db.Begin()
			require.NoError(t, configure.Error)
			defer configure.Rollback()
			factory := &Factory{ID: source.FactoryID, OrganizationID: source.OrganizationID}
			require.NoError(t, factory.LockForUpdate(configure))
			push := db.Begin()
			require.NoError(t, push.Error)
			defer push.Rollback()
			require.NoError(t, push.Exec("SET LOCAL lock_timeout = '5s'").Error)
			var pid int
			require.NoError(t, push.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
			done := make(chan error, 1)
			installationID, repositoryID, branch := source.InstallationID, source.RepositoryID, source.Branch
			go func() {
				done <- enqueueConfigurationPush(push, installationID, repositoryID, branch, now)
			}()
			require.Eventually(t, func() bool {
				var blocked bool
				err := db.Raw("SELECT cardinality(pg_blocking_pids(?)) > 0", pid).Scan(&blocked).Error
				return err == nil && blocked
			}, 3*time.Second, 10*time.Millisecond, "push must wait for the workspace before locking its source")
			if disable {
				require.NoError(t, source.Disable(configure, now))
			} else {
				// Keep the goroutine's input immutable while changing the stored selection.
				changed := *source
				changed.Branch = "other"
				require.NoError(t, changed.SaveConfiguration(configure, now))
			}
			require.NoError(t, configure.Commit().Error)
			require.NoError(t, <-done)
			require.NoError(t, push.Commit().Error)
			stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
			require.NoError(t, err)
			assert.NotEqual(t, FactoryConfigurationSyncTriggerPush, stored.Trigger)
			if disable {
				assert.Nil(t, stored.RunAt)
			} else {
				assert.Equal(t, "other", stored.Branch)
				require.NotNil(t, stored.RunAt)
				assert.WithinDuration(t, now, *stored.RunAt, time.Microsecond)
			}
		})
	}
}

type configurationPushQueries struct {
	logger.Interface
	count int
}

func (l *configurationPushQueries) Trace(ctx context.Context, begin time.Time, query func() (string, int64), err error) {
	l.count++
	l.Interface.Trace(ctx, begin, query, err)
}

func TestFactoryConfigurationSyncConcurrentWorkersClaimOnce(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.DB(t.Context())
	now := time.Now().UTC().Truncate(time.Microsecond)
	type result struct {
		claim *FactoryConfigurationSyncClaim
		err   error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
			results <- result{claim: claim, err: err}
		}()
	}
	close(start)
	claims := 0
	for range 2 {
		select {
		case outcome := <-results:
			require.NoError(t, outcome.err)
			if outcome.claim != nil {
				claims++
				assert.Equal(t, source.FactoryID, outcome.claim.Source.FactoryID)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("workers did not finish claiming configuration sync")
		}
	}
	assert.Equal(t, 1, claims)
	var attempts int64
	require.NoError(t, db.Model(&FactoryConfigurationSyncAttempt{}).Where("factory_id = ?", source.FactoryID).Count(&attempts).Error)
	assert.EqualValues(t, 1, attempts)
}

func TestFactoryConfigurationSyncSkipsWorkspaceBeingEnqueued(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	busy := configurationSourceFixture(t)
	available := configurationSourceFixture(t)
	db := database.DB(t.Context())
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, available.SaveConfiguration(db, now))

	enqueue := db.Begin()
	require.NoError(t, enqueue.Error)
	defer enqueue.Rollback()
	factory := &Factory{ID: busy.FactoryID, OrganizationID: busy.OrganizationID}
	require.NoError(t, factory.LockForUpdate(enqueue))

	worker := db.Begin()
	require.NoError(t, worker.Error)
	defer worker.Rollback()
	require.NoError(t, worker.Exec("SET LOCAL lock_timeout = '1s'").Error)
	type result struct {
		claim *FactoryConfigurationSyncClaim
		err   error
	}
	claimed := make(chan result, 1)
	go func() {
		claim, err := ClaimFactoryConfigurationSync(worker, now, time.Minute)
		claimed <- result{claim: claim, err: err}
	}()
	outcome := <-claimed
	require.NoError(t, outcome.err)
	require.NotNil(t, outcome.claim)
	assert.Equal(t, available.FactoryID, outcome.claim.Source.FactoryID)
	require.NoError(t, worker.Commit().Error)

	require.NoError(t, enqueueConfigurationPush(enqueue, busy.InstallationID, busy.RepositoryID, busy.Branch, now))
	require.NoError(t, enqueue.Commit().Error)
	next, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, next)
	assert.Equal(t, busy.FactoryID, next.Source.FactoryID)
	assert.Equal(t, FactoryConfigurationSyncTriggerPush, next.Attempt.Trigger)
}

func TestFactoryConfigurationServiceActorDoesNotIncreaseMemberCount(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	counts, err := CountActiveUsersByOrganizationIDs([]string{source.OrganizationID.String()})
	require.NoError(t, err)
	assert.EqualValues(t, 1, counts[source.OrganizationID.String()])
}

func TestFactoryConfigurationSourceRetainsSuccessfulSourceOnChange(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.DB(t.Context())
	now := time.Now().UTC().Truncate(time.Microsecond)
	claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.NoError(t, claim.Complete(db, "previous-source-commit", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(time.Second)))
	source.Repository = "acme/another-config"
	source.RepositoryID++
	require.NoError(t, source.SaveConfiguration(db, now.Add(2*time.Second)))
	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Equal(t, "previous-source-commit", configurationSourceAttempt(t, stored, stored.LastSuccessfulAttemptID).Commit)
	assert.JSONEq(t, string(claim.Attempt.SourceSnapshot), string(configurationSourceAttempt(t, stored, stored.LastSuccessfulAttemptID).SourceSnapshot))
	assert.Equal(t, "acme/another-config", stored.Repository)
}

func TestFactoryConfigurationSourceKeepsConfigurerWhenPushCoalesces(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.DB(t.Context())
	require.NotNil(t, source.ConfiguredByUserID)
	configurer := *source.ConfiguredByUserID
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, enqueueConfigurationPush(db, source.InstallationID, source.RepositoryID, source.Branch, now))
	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	require.NotNil(t, stored.ConfiguredByUserID)
	assert.Equal(t, configurer, *stored.ConfiguredByUserID)
	claim, err := ClaimFactoryConfigurationSync(db, now.Add(time.Second), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	assert.Nil(t, claim.Attempt.InitiatingUserID)
	assert.Equal(t, FactoryConfigurationSyncTriggerPush, claim.Attempt.Trigger)
	var snapshot map[string]any
	require.NoError(t, json.Unmarshal(claim.Attempt.SourceSnapshot, &snapshot))
	assert.Equal(t, configurer.String(), snapshot["configured_by_user_id"])
}

func TestFactoryConfigurationSyncInvalidationPreservesHistory(t *testing.T) {
	for _, action := range []string{"disable", "change source"} {
		t.Run(action, func(t *testing.T) {
			require.NoError(t, database.TruncateTables())
			source := configurationSourceFixture(t)
			db := database.DB(t.Context())
			now := time.Now().UTC().Truncate(time.Microsecond)
			claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
			require.NoError(t, err)
			require.NotNil(t, claim)
			originalSnapshot := string(claim.Attempt.SourceSnapshot)
			if action == "disable" {
				require.NoError(t, source.Disable(db, now.Add(time.Second)))
			} else {
				source.Repository = "acme/another-config"
				source.RepositoryID++
				require.NoError(t, source.SaveConfiguration(db, now.Add(time.Second)))
			}
			assert.ErrorIs(t, claim.Complete(db, "stale", datatypes.JSON(`[]`), datatypes.JSON(`[]`), now.Add(2*time.Second)), ErrFactoryConfigurationClaimExpired)
			var attempt FactoryConfigurationSyncAttempt
			require.NoError(t, db.First(&attempt, "id = ?", claim.Attempt.ID).Error)
			assert.JSONEq(t, originalSnapshot, string(attempt.SourceSnapshot))
			assert.Equal(t, FactoryConfigurationSyncStatusFailed, attempt.Outcome)
			assert.NotNil(t, attempt.FinishedAt)
		})
	}
}

func TestFactoryConfigurationSyncFailureAcceptsPushAheadOfRetry(t *testing.T) {
	for _, transient := range []bool{false, true} {
		t.Run(map[bool]string{false: "invalid configuration", true: "transient failure"}[transient], func(t *testing.T) {
			require.NoError(t, database.TruncateTables())
			source := configurationSourceFixture(t)
			db := database.DB(t.Context())
			now := time.Now().UTC().Truncate(time.Microsecond)
			claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
			require.NoError(t, err)
			require.NotNil(t, claim)
			var retryAt *time.Time
			if transient {
				retry := now.Add(time.Hour)
				retryAt = &retry
			}
			diagnostic := datatypes.JSON(`[{"path":".superplane/main.yml","message":"Cannot read configuration."}]`)
			require.NoError(t, claim.Fail(db, "bad", diagnostic, retryAt, now.Add(time.Second)))
			stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
			require.NoError(t, err)
			assert.True(t, stored.Enabled)
			assert.Equal(t, FactoryConfigurationSyncStatusFailed, stored.Status)
			assert.Equal(t, transient, stored.RunAt != nil)
			assert.JSONEq(t, string(diagnostic), string(configurationSourceAttempt(t, stored, stored.DiagnosticAttemptID).Diagnostics))
			next, err := ClaimFactoryConfigurationSync(db, now.Add(2*time.Second), time.Minute)
			require.NoError(t, err)
			assert.Nil(t, next)
			require.NoError(t, enqueueConfigurationPush(db, source.InstallationID, source.RepositoryID, source.Branch, now.Add(3*time.Second)))
			next, err = ClaimFactoryConfigurationSync(db, now.Add(4*time.Second), time.Minute)
			require.NoError(t, err)
			require.NotNil(t, next)
			assert.Equal(t, FactoryConfigurationSyncTriggerPush, next.Attempt.Trigger)
			stored, err = FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
			require.NoError(t, err)
			assert.JSONEq(t, string(diagnostic), string(configurationSourceAttempt(t, stored, stored.DiagnosticAttemptID).Diagnostics))
			require.NoError(t, next.Complete(db, "fixed", nil, nil, now.Add(5*time.Second)))
			stored, err = FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
			require.NoError(t, err)
			assert.Nil(t, stored.DiagnosticAttemptID)
		})
	}
}

func TestFactoryConfigurationSyncFailureRetainsPushQueuedDuringAttempt(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.DB(t.Context())
	now := time.Now().UTC().Truncate(time.Microsecond)
	claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.NoError(t, enqueueConfigurationPush(db, source.InstallationID, source.RepositoryID, source.Branch, now.Add(time.Second)))
	retryAt := now.Add(time.Hour)
	require.NoError(t, claim.Fail(db, "failed", datatypes.JSON(`[{"message":"Read failed."}]`), &retryAt, now.Add(2*time.Second)))

	next, err := ClaimFactoryConfigurationSync(db, now.Add(3*time.Second), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, next, "a queued push must remain claimable before the failed attempt's retry")
	assert.Equal(t, source.FactoryID, next.Source.FactoryID)
	assert.Equal(t, FactoryConfigurationSyncTriggerPush, next.Attempt.Trigger)
}

func TestFactoryConfigurationSyncRetryKeepsLastSuccessAndDiagnostic(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.DB(t.Context())
	now := time.Now().UTC().Truncate(time.Microsecond)
	claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.NoError(t, claim.Complete(db, "good", nil, nil, now.Add(time.Second)))
	require.NoError(t, source.Enqueue(db, FactoryConfigurationSyncTriggerManual, nil, now.Add(2*time.Second)))
	claim, err = ClaimFactoryConfigurationSync(db, now.Add(3*time.Second), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	diagnostic := datatypes.JSON(`[{"path":".superplane/main.yml","message":"Cannot read configuration."}]`)
	require.NoError(t, claim.Fail(db, "bad", diagnostic, nil, now.Add(4*time.Second)))

	for i, action := range []string{"manual retry", "change source"} {
		actionAt := now.Add(time.Duration(5+2*i) * time.Second)
		if action == "manual retry" {
			require.NoError(t, source.Enqueue(db, FactoryConfigurationSyncTriggerManual, nil, actionAt))
		} else {
			source.ManifestPath = ".superplane/fixed.yml"
			require.NoError(t, source.SaveConfiguration(db, actionAt))
		}
		stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
		require.NoError(t, err)
		assert.Equal(t, "good", configurationSourceAttempt(t, stored, stored.LastSuccessfulAttemptID).Commit)
		assert.JSONEq(t, string(diagnostic), string(configurationSourceAttempt(t, stored, stored.DiagnosticAttemptID).Diagnostics))
		claim, err = ClaimFactoryConfigurationSync(db, actionAt.Add(time.Second), time.Minute)
		require.NoError(t, err)
		require.NotNil(t, claim)
		stored, err = FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
		require.NoError(t, err)
		assert.Equal(t, "good", configurationSourceAttempt(t, stored, stored.LastSuccessfulAttemptID).Commit)
		assert.JSONEq(t, string(diagnostic), string(configurationSourceAttempt(t, stored, stored.DiagnosticAttemptID).Diagnostics))
	}
	// A later failure without diagnostics must clear the previous error context.
	require.NoError(t, claim.Fail(db, "no-details", datatypes.JSON(`[ ]`), nil, now.Add(9*time.Second)))
	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Equal(t, FactoryConfigurationSyncStatusFailed, stored.Status)
	assert.Equal(t, "good", configurationSourceAttempt(t, stored, stored.LastSuccessfulAttemptID).Commit)
	assert.Nil(t, stored.DiagnosticAttemptID)
	require.NoError(t, source.Enqueue(db, FactoryConfigurationSyncTriggerManual, nil, now.Add(10*time.Second)))
	claim, err = ClaimFactoryConfigurationSync(db, now.Add(11*time.Second), time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	require.NoError(t, claim.Complete(db, "repaired", nil, nil, now.Add(12*time.Second)))
	stored, err = FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Equal(t, "repaired", configurationSourceAttempt(t, stored, stored.LastSuccessfulAttemptID).Commit)
	assert.Nil(t, stored.DiagnosticAttemptID)
}

func TestFactoryConfigurationSyncSuccessRollsBackWithApplyTransaction(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.DB(t.Context())
	now := time.Now().UTC().Truncate(time.Microsecond)
	claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
	require.NoError(t, err)
	require.NotNil(t, claim)
	rollback := errors.New("apply failed")
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := claim.Complete(tx, "uncommitted", datatypes.JSON(`[{"type":"add"}]`), datatypes.JSON(`[]`), now.Add(time.Second)); err != nil {
			return err
		}
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
	require.NoError(t, err)
	assert.Nil(t, stored.LastSuccessfulAttemptID)
	assert.Equal(t, FactoryConfigurationSyncStatusSyncing, stored.Status)
	attempt, err := stored.LatestAttempt(db)
	require.NoError(t, err)
	require.NotNil(t, attempt)
	assert.Nil(t, attempt.FinishedAt)
	assert.JSONEq(t, `[]`, string(attempt.Changes))
	require.NoError(t, claim.Fail(db, "uncommitted", datatypes.JSON(`[{"message":"Apply failed."}]`), nil, now.Add(2*time.Second)))
	attempt, err = stored.LatestAttempt(db)
	require.NoError(t, err)
	assert.Equal(t, FactoryConfigurationSyncStatusFailed, attempt.Outcome)
	assert.JSONEq(t, `[]`, string(attempt.Changes))
}

func TestFactoryConfigurationSourceGrantsFollowEnabledUse(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceGrantFixture(t)
	db := database.DB(t.Context())
	grants, err := ListVCSProviderBindingRepositories(db, source.IntegrationID)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	assert.Equal(t, source.RepositoryID, grants[0].RepositoryID)
	count, err := CountFactoriesUsingVCSIntegration(db, source.OrganizationID, source.IntegrationID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return source.ValidateAccess(tx) }))

	require.NoError(t, db.Where("integration_id = ?", source.IntegrationID).Delete(&VCSProviderIntegrationRepository{}).Error)
	err = db.Transaction(func(tx *gorm.DB) error { return source.ValidateAccess(tx) })
	assert.ErrorIs(t, err, ErrFactoryConfigurationSourceUnavailable)
	require.NoError(t, SyncVCSProviderBindingRepositories(db, source.IntegrationID, ProviderGitHub))
	otherFactory, err := CreateFactory(db, source.OrganizationID, "Shared source "+uuid.NewString(), "", "")
	require.NoError(t, err)
	otherLine, err := otherFactory.CreateLine(db, "Main", nil)
	require.NoError(t, err)
	other := &FactoryConfigurationSource{OrganizationID: source.OrganizationID, FactoryID: otherFactory.ID, LineID: otherLine.ID, IntegrationID: source.IntegrationID, InstallationID: source.InstallationID, RepositoryID: source.RepositoryID, Repository: source.Repository, Branch: source.Branch, ManifestPath: source.ManifestPath}
	require.NoError(t, other.SaveConfiguration(db, time.Now()))
	require.NoError(t, source.Disable(db, time.Now()))
	require.NoError(t, SyncVCSProviderBindingRepositories(db, source.IntegrationID, ProviderGitHub))
	grants, err = ListVCSProviderBindingRepositories(db, source.IntegrationID)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	assert.Equal(t, source.RepositoryID, grants[0].RepositoryID)
	count, err = CountFactoriesUsingVCSIntegration(db, source.OrganizationID, source.IntegrationID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
	require.NoError(t, other.Disable(db, time.Now()))
	require.NoError(t, SyncVCSProviderBindingRepositories(db, source.IntegrationID, ProviderGitHub))
	grants, err = ListVCSProviderBindingRepositories(db, source.IntegrationID)
	require.NoError(t, err)
	assert.Empty(t, grants)
	count, err = CountFactoriesUsingVCSIntegration(db, source.OrganizationID, source.IntegrationID)
	require.NoError(t, err)
	assert.Zero(t, count)
}

func TestFactoryConfigurationSourceRetiresOnWorkspaceDeletion(t *testing.T) {
	for _, organizationDeletion := range []bool{false, true} {
		t.Run(map[bool]string{false: "one workspace", true: "organization workspaces"}[organizationDeletion], func(t *testing.T) {
			require.NoError(t, database.TruncateTables())
			source := configurationSourceGrantFixture(t)
			db := database.DB(t.Context())
			now := time.Now().UTC().Truncate(time.Microsecond)
			claim, err := ClaimFactoryConfigurationSync(db, now, time.Minute)
			require.NoError(t, err)
			require.NotNil(t, claim)
			if organizationDeletion {
				require.NoError(t, SoftDeleteOrganizationFactories(db, source.OrganizationID))
			} else {
				factory, err := FindFactory(db, source.OrganizationID, source.FactoryID)
				require.NoError(t, err)
				require.NoError(t, factory.SoftDelete(db))
			}
			stored, err := FindFactoryConfigurationSource(db, source.OrganizationID, source.FactoryID)
			require.NoError(t, err)
			assert.False(t, stored.Enabled)
			assert.Equal(t, FactoryConfigurationSyncStatusDisabled, stored.Status)
			assert.Greater(t, stored.Generation, source.Generation)
			assert.ErrorIs(t, claim.Complete(db, "deleted", datatypes.JSON(`[]`), datatypes.JSON(`[]`), time.Now()), ErrFactoryConfigurationClaimExpired)
			attempt, err := stored.LatestAttempt(db)
			require.NoError(t, err)
			require.NotNil(t, attempt)
			assert.Equal(t, FactoryConfigurationSyncStatusFailed, attempt.Outcome)
			assert.NotNil(t, attempt.FinishedAt)
			var actor User
			require.NoError(t, db.Unscoped().First(&actor, "id = ?", source.ServiceActorID).Error)
			assert.True(t, actor.DeletedAt.Valid)
			grants, err := ListVCSProviderBindingRepositories(db, source.IntegrationID)
			require.NoError(t, err)
			assert.Empty(t, grants)
		})
	}
}

func TestFactoryConfigurationServiceActorCannotReceiveCredentials(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	source := configurationSourceFixture(t)
	db := database.DB(t.Context())
	actor, err := FindActiveUserByIDAnyOrg(db, source.ServiceActorID)
	require.NoError(t, err)
	assert.True(t, actor.IsManagedService())
	assert.Nil(t, actor.AccountID)
	assert.Empty(t, actor.TokenHash)
	assert.False(t, actor.IsOwner)
	assert.ErrorIs(t, actor.UpdateTokenHash(db, "ordinary-token"), ErrManagedServiceCredentials)
	assert.ErrorIs(t, CreateUserAPIToken(db, NewUserAPIToken(actor.ID, "impersonate", "personal-token")), ErrManagedServiceCredentials)
	_, err = FindActiveUserByTokenHashInTransaction(db, "")
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	before := source.ServiceActorID
	require.NoError(t, source.Disable(db, time.Now()))
	require.NoError(t, source.SaveConfiguration(db, time.Now()))
	assert.Equal(t, before, source.ServiceActorID)
}

func configurationSourceAttempt(t *testing.T, source *FactoryConfigurationSource, attemptID *uuid.UUID) *FactoryConfigurationSyncAttempt {
	t.Helper()
	require.NotNil(t, attemptID)
	attempts, err := ListFactoryConfigurationSyncAttempts(database.DB(t.Context()), source.OrganizationID, []uuid.UUID{*attemptID})
	require.NoError(t, err)
	require.Len(t, attempts, 1)
	return &attempts[0]
}

func configurationSourceFixture(t *testing.T) *FactoryConfigurationSource {
	t.Helper()
	db := database.DB(t.Context())
	org, err := CreateOrganizationInTransaction(db, "configuration-source-"+uuid.NewString(), "")
	require.NoError(t, err)
	account, err := CreateAccountInTransaction(db, "Configuration editor", uuid.NewString()+"@example.com")
	require.NoError(t, err)
	user, err := CreateUserInTransaction(db, org.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	factory, err := CreateFactory(db, org.ID, "Configuration workspace", "", "")
	require.NoError(t, err)
	line, err := factory.CreateLine(database.DB(t.Context()), "Main", nil)
	require.NoError(t, err)
	source := &FactoryConfigurationSource{OrganizationID: org.ID, FactoryID: factory.ID, LineID: line.ID, IntegrationID: uuid.New(), InstallationID: 101, RepositoryID: 201, Repository: "acme/config", Branch: "main", ManifestPath: ".superplane/main.yml", InitiatingUserID: &user.ID}
	require.NoError(t, source.SaveConfiguration(database.DB(t.Context()), time.Now().Add(-time.Second)))
	return source
}

func configurationSourceGrantFixture(t *testing.T) *FactoryConfigurationSource {
	t.Helper()
	source := configurationSourceFixture(t)
	db := database.DB(t.Context())
	require.NoError(t, UpsertVCSProviderInstallation(db, &VCSProviderInstallation{Provider: ProviderGitHub, InstallationID: source.InstallationID, AccountLogin: "acme"}))
	require.NoError(t, ReplaceVCSProviderRepositories(db, ProviderGitHub, source.InstallationID, []VCSProviderRepository{{RepositoryID: source.RepositoryID, FullName: source.Repository}}))
	integration, err := FindOrCreateVCSProviderBinding(db, source.OrganizationID, ProviderGitHub, source.InstallationID, "acme")
	require.NoError(t, err)
	source.IntegrationID = integration.ID
	require.NoError(t, source.SaveConfiguration(db, time.Now()))
	require.NoError(t, SyncVCSProviderBindingRepositories(db, source.IntegrationID, ProviderGitHub))
	return source
}

// Existing queue regressions exercise the shared batching and locking behavior.
func enqueueConfigurationPush(tx *gorm.DB, installationID, repositoryID int64, branch string, now time.Time) error {
	selection := tx.Model(&FactoryConfigurationSource{}).Where("enabled = TRUE AND installation_id = ? AND repository_id = ? AND branch = ?", installationID, repositoryID, branch)
	_, err := enqueueFactoryConfigurationSources(tx, selection, FactoryConfigurationSyncTriggerPush, now, nil)
	return err
}

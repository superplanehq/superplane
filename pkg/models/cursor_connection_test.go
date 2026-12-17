package models_test

import (
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestCursorStartsShareOneDurableAttempt(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	now := time.Now()
	var connections [2]*models.CursorConnection
	var started [2]bool
	var errs [2]error
	var wg sync.WaitGroup
	for i := range connections {
		wg.Add(1)
		go func() {
			defer wg.Done()
			connections[i], started[i], errs[i] = models.BeginCursorLogin(db, r.Organization.ID, r.User, now)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	require.NotEqual(t, started[0], started[1])
	require.Equal(t, connections[0].AttemptID, connections[1].AttemptID)
	require.WithinDuration(t, now.Add(2*time.Minute), *connections[0].AttemptExpiresAt, time.Millisecond)
	require.NoError(t, connections[0].RecordLoginURL(db, "https://cursor.com/login?fixture=1", now))
	// A fresh DB lookup represents another replica with no process-local state.
	status, err := models.FindCursorConnection(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.Equal(t, "pending", status.Status(now))
	require.NotEmpty(t, status.LoginURL)
	require.NoError(t, connections[0].CompleteLogin(db, []byte("encrypted"), now.Add(time.Hour), now))
	again, created, err := models.BeginCursorLogin(db, r.Organization.ID, r.User, now)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, "ready", again.Status(now))
	require.ErrorIs(t, connections[0].EndLogin(db, now), models.ErrCursorAttemptStale)
	require.ErrorIs(t, connections[0].CompleteLogin(db, []byte("late"), now.Add(time.Hour), now), models.ErrCursorAttemptStale)
	require.Equal(t, "reconnect_required", again.Status(now.Add(2*time.Hour)))
}

func TestCursorStartReplacesAnAttemptOnlyAfterItsHeartbeatExpires(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
	now := time.Now()
	old, started, err := models.BeginCursorLogin(db, r.Organization.ID, r.User, now)
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, old.RecordLoginURL(db, "https://cursor.com/login", now))
	require.NoError(t, old.RenewLogin(db, now.Add(9*time.Second)))

	watched, started, err := models.BeginCursorLogin(db, r.Organization.ID, r.User, now.Add(11*time.Second))
	require.NoError(t, err)
	require.False(t, started)
	require.Equal(t, old.AttemptID, watched.AttemptID)

	afterCrash := now.Add(20 * time.Second)
	require.False(t, watched.Pending(afterCrash))
	require.ErrorIs(t, old.RenewLogin(db, afterCrash), models.ErrCursorAttemptStale)
	require.ErrorIs(t, old.CompleteLogin(db, []byte("late credential"), now.Add(time.Hour), afterCrash), models.ErrCursorAttemptStale)
	next, started, err := models.BeginCursorLogin(db, r.Organization.ID, r.User, afterCrash)
	require.NoError(t, err)
	require.True(t, started)
	require.NotEqual(t, old.AttemptID, next.AttemptID)
	require.Empty(t, next.LoginURL)
	require.ErrorIs(t, old.EndLogin(db, afterCrash), models.ErrCursorAttemptStale)
}

func TestCursorInvalidationRejectsLateResults(t *testing.T) {
	for _, reason := range []string{"cancel", "disconnect", "timeout", "flag disabled", "removed", "blocked", "deleted account"} {
		t.Run(reason, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
			now := time.Now()
			old, started, err := models.BeginCursorLogin(db, r.Organization.ID, r.User, now)
			require.NoError(t, err)
			require.True(t, started)
			switch reason {
			case "cancel":
				require.NoError(t, old.CancelLogin(db, now))
			case "disconnect":
				require.NoError(t, old.Disconnect(db, now))
			case "timeout":
				now = now.Add(6 * time.Minute)
			case "flag disabled":
				support.SetHostedDefaultModel(t, "hosted-model")
				require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
			case "removed":
				require.NoError(t, r.UserModel.SoftDelete(db, now, ""))
			case "blocked":
				require.NoError(t, r.Account.Block(db, now))
			case "deleted account":
				require.NoError(t, db.Delete(r.Account).Error)
			}
			require.Error(t, old.RecordLoginURL(db, "https://cursor.com/login", now))
			require.Error(t, old.CompleteLogin(db, []byte("late credential"), now.Add(time.Hour), now))
			if reason == "removed" {
				require.NoError(t, r.UserModel.RestoreInTransaction(db))
			}
			if reason == "blocked" {
				require.NoError(t, r.Account.Unblock(db))
			}
			if reason == "deleted account" {
				require.NoError(t, db.Unscoped().Model(r.Account).Update("deleted_at", nil).Error)
			}
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursor))
			// Expired or invalidated work cannot interfere with the next attempt.
			now = now.Add(6 * time.Minute)
			next, created, err := models.BeginCursorLogin(db, r.Organization.ID, r.User, now)
			require.NoError(t, err)
			require.True(t, created)
			require.NotEqual(t, old.AttemptID, next.AttemptID)
			require.NoError(t, next.CompleteLogin(db, []byte("new ciphertext"), now.Add(time.Hour), now))
			require.ErrorIs(t, old.EndLogin(db, now), models.ErrCursorAttemptStale)
			require.ErrorIs(t, old.CompleteLogin(db, []byte("stale success"), now.Add(time.Hour), now), models.ErrCursorAttemptStale)
			saved, err := models.FindCursorConnection(db, r.Organization.ID, r.User)
			require.NoError(t, err)
			require.Equal(t, []byte("new ciphertext"), saved.CredentialCiphertext)
			require.NoError(t, saved.CancelLogin(db, now))
			reloaded, err := models.FindCursorConnection(db, r.Organization.ID, r.User)
			require.NoError(t, err)
			require.Equal(t, "ready", reloaded.Status(now))
			require.NoError(t, saved.Disconnect(db, now))
			require.NoError(t, saved.Disconnect(db, now))
			reloaded, err = models.FindCursorConnection(db, r.Organization.ID, r.User)
			require.NoError(t, err)
			require.Empty(t, reloaded.CredentialCiphertext)
		})
	}
}

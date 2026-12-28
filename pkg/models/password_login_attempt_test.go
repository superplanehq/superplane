package models_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
)

func TestPasswordLoginAttemptReleaseDoesNotChangeReplacementWindow(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	const id = "fixture-identifier"
	reserve := func() *models.PasswordLoginAttempt {
		attempt, _, err := models.ReservePasswordLoginAttempt(db, id)
		require.NoError(t, err)
		require.NotNil(t, attempt)
		return attempt
	}
	old := reserve()
	require.NoError(t, db.Model(old).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	current := reserve()
	require.NoError(t, old.Release(db))
	for range 4 {
		reserve()
	}
	blocked, _, err := models.ReservePasswordLoginAttempt(db, id)
	require.NoError(t, err)
	require.Nil(t, blocked)

	require.NoError(t, current.Release(db))
	reserve()
	blocked, _, err = models.ReservePasswordLoginAttempt(db, id)
	require.NoError(t, err)
	require.Nil(t, blocked)
}

func TestDeleteExpiredPasswordLoginAttemptsIsBounded(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	const liveID = "live"
	for i := range 25 {
		id := fmt.Sprintf("expired-%d", i)
		attempt, _, err := models.ReservePasswordLoginAttempt(db, id)
		require.NoError(t, err)
		require.NoError(t, db.Model(attempt).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	}
	_, _, err := models.ReservePasswordLoginAttempt(db, liveID)
	require.NoError(t, err)
	require.NoError(t, models.DeleteExpiredPasswordLoginAttempts(db))

	var remaining int64
	require.NoError(t, db.Model(&models.PasswordLoginAttempt{}).Where("id <> ?", liveID).Count(&remaining).Error)
	require.Positive(t, remaining)
	require.Less(t, remaining, int64(25))
	require.NoError(t, db.First(&models.PasswordLoginAttempt{}, "id = ?", liveID).Error)
}

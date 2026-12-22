package models

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
)

func TestAbuseWindowAndReviews(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	account, err := CreateAccount("Review", "review@example.com")
	require.NoError(t, err)
	rules, err := ParseAccountAbuseRules("{}")
	require.NoError(t, err)
	now := time.Now()
	record := func(at time.Time) {
		_, err := rules.Record(db, account.ID, AbuseObservation{Internal: true}, at)
		require.NoError(t, err)
	}
	record(now.Add(-time.Minute))
	record(now)
	record(now)
	active, err := FindActiveAccount(db, account.ID)
	require.NoError(t, err)
	require.False(t, active.IsBlocked())
	admin := uuid.New()
	for i := range 2 {
		if i > 0 {
			record(now)
			record(now)
		}
		record(now)
		current, err := FindActiveAccount(db, account.ID)
		require.NoError(t, err)
		require.True(t, current.IsBlocked())
		require.NotNil(t, current.SuspendedUntil)
		require.WithinDuration(t, now.Add(time.Hour), *current.SuspendedUntil, time.Second)
		var event AccountAbuseEvent
		require.NoError(t, db.Where("account_id = ? AND action = ? AND confirmed_at IS NULL", account.ID, "temporary suspension").First(&event).Error)
		require.NoError(t, rules.Review(db, account.ID, admin, event.ID))
		current, err = FindActiveAccount(db, account.ID)
		require.NoError(t, err)
		if i == 0 {
			require.ErrorIs(t, rules.Review(db, account.ID, admin, event.ID), ErrInvalidAbuseEvent)
			require.NoError(t, current.Unblock(db))
			now = time.Now()
			continue
		}
		require.ErrorIs(t, current.Unblock(db), ErrAccountBanned)
		require.True(t, current.IsBlocked())
	}
}

func TestAccountAbuseRulesRejectInvalidLimits(t *testing.T) {
	for _, raw := range []string{`{"requests":0}`, `{"confirmedIncidents":1}`, `{"signals":5}`, `{"typo":true}`, "null", "{} {}"} {
		_, err := ParseAccountAbuseRules(raw)
		require.Error(t, err, raw)
	}
}

func TestAbuseLegacyThrottleDoesNotBlockOrEscalate(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	account, err := CreateAccount("Review", "review@example.com")
	require.NoError(t, err)
	rules, err := ParseAccountAbuseRules(`{"adminAttempts":1}`)
	require.NoError(t, err)
	now := time.Now()
	state := accountAbuseState{AccountID: account.ID, Activity: abuseActivity{
		LimitedUntil: now.Add(time.Minute),
		Signals:      map[string]int64{"request volume": now.UnixMilli()},
	}}
	require.NoError(t, db.Create(&state).Error)
	until, err := rules.Record(db, account.ID, AbuseObservation{Request: true}, now)
	require.NoError(t, err)
	require.False(t, until.After(now))
	_, err = rules.Record(db, account.ID, AbuseObservation{Admin: true}, now)
	require.NoError(t, err)
	current, err := FindActiveAccount(db, account.ID)
	require.NoError(t, err)
	require.False(t, current.IsBlocked())
}

func TestAbuseWriteRetriesDoNotExtendThrottle(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	account, err := CreateAccount("Writer", "writer@example.com")
	require.NoError(t, err)
	rules, err := ParseAccountAbuseRules(`{"requests":1,"throttleSeconds":30}`)
	require.NoError(t, err)
	now := time.Now().Truncate(time.Millisecond)
	write := func(offset time.Duration) time.Time {
		until, err := rules.Record(db, account.ID, AbuseObservation{Request: true, WriteKey: "hash"}, now.Add(offset))
		require.NoError(t, err)
		return until
	}
	require.True(t, write(-time.Minute).IsZero())
	require.True(t, write(0).IsZero())
	require.True(t, write(time.Second).Equal(now.Add(31*time.Second)))
	require.True(t, write(30*time.Second).Equal(now.Add(31*time.Second)))
	require.True(t, write(31*time.Second).IsZero())
}

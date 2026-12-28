package models

import (
	"encoding/json"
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
	previousReview := now.Add(-time.Hour)
	legacy := AccountAbuseEvent{AccountID: account.ID, Action: "throttle", CreatedAt: previousReview.Add(-time.Minute), ConfirmedAt: &previousReview, ConfirmedBy: &admin}
	require.NoError(t, db.Create(&legacy).Error)
	legacyScan := AccountAbuseEvent{
		AccountID: account.ID, Action: "restriction", CreatedAt: previousReview.Add(-time.Minute), ConfirmedAt: &previousReview, ConfirmedBy: &admin,
		Evidence: "distinct failures in 60s. Requests 50, distinct failures 50, denied admin attempts 0, blocked destinations 0. Signals in 86400s: distinct failures",
	}
	require.NoError(t, db.Create(&legacyScan).Error)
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
			legacyScan.ID = uuid.Nil
			legacyScan.ConfirmedAt, legacyScan.ConfirmedBy = nil, nil
			legacyScan.CreatedAt = time.Now()
			require.NoError(t, db.Create(&legacyScan).Error)
			require.ErrorIs(t, rules.Review(db, account.ID, admin, legacyScan.ID), ErrInvalidAbuseEvent)
			now = time.Now()
			continue
		}
		require.ErrorIs(t, current.Unblock(db), ErrAccountBanned)
		require.True(t, current.IsBlocked())
	}
}

func TestAccountAbuseRulesRejectInvalidLimits(t *testing.T) {
	for _, raw := range []string{`{"hostedUsage":{"aiSpendCents":-1,"runnerMinutes":1}}`, `{"hostedUsage":{}}`, `{"confirmedIncidents":1}`, `{"signals":5}`, `{"typo":true}`, "null", "{} {}"} {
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

func TestAbuseUpgradeDiscardsLegacyScanEvidence(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	db := database.DB(t.Context())
	account, err := CreateAccount("Review", "review@example.com")
	require.NoError(t, err)
	rules, err := ParseAccountAbuseRules(`{"failedEndpoints":2,"adminAttempts":1}`)
	require.NoError(t, err)

	now := time.Now().UTC()
	expires := now.Add(time.Second)
	legacy, err := json.Marshal(map[string]any{
		"Failures":     map[string]int64{"missing-resource": now.UnixMilli()},
		"Signals":      map[string]int64{"distinct failures": expires.Add(-time.Hour).UnixMilli()},
		"LimitedUntil": expires,
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&accountAbuseState{}).Create(map[string]any{
		"account_id": account.ID, "activity": string(legacy),
	}).Error)

	until, err := rules.Record(db, account.ID, AbuseObservation{Request: true}, now)
	require.NoError(t, err)
	require.WithinDuration(t, expires, until, time.Millisecond)

	afterExpiry := expires.Add(time.Second)
	until, err = rules.Record(db, account.ID, AbuseObservation{FailedEndpoint: "unknown-path-one"}, afterExpiry)
	require.NoError(t, err)
	require.False(t, until.After(afterExpiry), "one unknown path must not restart the restriction")

	_, err = rules.Record(db, account.ID, AbuseObservation{Admin: true}, afterExpiry)
	require.NoError(t, err)
	current, err := FindActiveAccount(db, account.ID)
	require.NoError(t, err)
	require.False(t, current.IsBlocked(), "legacy failures must not combine with an admin signal")

	_, err = rules.Record(db, account.ID, AbuseObservation{FailedEndpoint: "unknown-path-two"}, afterExpiry)
	require.NoError(t, err)
	current, err = FindActiveAccount(db, account.ID)
	require.NoError(t, err)
	require.True(t, current.IsBlocked(), "new scan and admin signals can still combine")
}

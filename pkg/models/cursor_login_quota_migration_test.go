package models_test

import (
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/test/support"
)

func TestCursorLoginQuotaMigrationReapply(t *testing.T) {
	r := support.Setup(t)
	migration, err := os.ReadFile("../../db/migrations/20261217222609_unify-legacy-cursor-login-quota.up.sql")
	require.NoError(t, err)
	// The down step leaves the schema intact. Run the up migration inside a
	// rollback-only transaction so the test does not change the shared schema.
	sql := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(string(migration)), "BEGIN;"), "COMMIT;")
	tx := database.DB(t.Context()).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()

	legacyID := uuid.New()
	require.NoError(t, tx.Exec("ALTER TABLE cursor_legacy_login_attempt_ids DISABLE TRIGGER share_legacy_cursor_login_quota").Error)
	require.NoError(t, tx.Exec(`INSERT INTO cursor_legacy_login_attempt_ids (organization_id, owner_user_id, attempt_id, reserved_at)
		VALUES (?, ?, ?, clock_timestamp())`, r.Organization.ID, r.User, legacyID).Error)
	require.NoError(t, tx.Exec("ALTER TABLE cursor_legacy_login_attempt_ids ENABLE TRIGGER share_legacy_cursor_login_quota").Error)
	for range 2 {
		require.NoError(t, tx.Exec(sql).Error)
	}

	newID := uuid.New()
	require.NoError(t, tx.Exec(`INSERT INTO cursor_legacy_login_attempt_ids (organization_id, owner_user_id, attempt_id, reserved_at)
		VALUES (?, ?, ?, clock_timestamp())`, r.Organization.ID, r.User, newID).Error)
	var live []uuid.UUID
	require.NoError(t, tx.Table("cursor_login_attempt_ids").Where("organization_id = ? AND owner_user_id = ? AND expires_at > clock_timestamp()", r.Organization.ID, r.User).Pluck("attempt_id", &live).Error)
	require.ElementsMatch(t, []uuid.UUID{legacyID, newID}, live)
	var history int64
	require.NoError(t, tx.Table("cursor_legacy_login_attempt_ids").Where("organization_id = ? AND owner_user_id = ? AND reserved_at IS NULL", r.Organization.ID, r.User).Count(&history).Error)
	require.EqualValues(t, 2, history)
}

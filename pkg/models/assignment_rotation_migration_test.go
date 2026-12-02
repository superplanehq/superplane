package models_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

func TestAssignmentRotationMigrationPreservesSavedTurnsAndRunOwners(t *testing.T) {
	migration, err := os.ReadFile("../../db/migrations/20261202171023_assignment-rotations.up.sql")
	require.NoError(t, err)
	// The test owns the transaction so its historical schema cannot escape.
	sql := strings.ReplaceAll(strings.ReplaceAll(string(migration), "BEGIN;", ""), "COMMIT;", "")
	for _, scenario := range []struct {
		name          string
		mode          string
		cursor        int64
		firstTaskUsed bool
	}{
		{name: "active rotation", mode: "round_robin", cursor: 1},
		{name: "disabled rotation", cursor: 2, firstTaskUsed: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			tx := database.DB(t.Context()).Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			schema := "assignment_migration_" + uuid.NewString()[:8]
			require.NoError(t, tx.Exec("CREATE SCHEMA "+schema).Error)
			require.NoError(t, tx.Exec("SET LOCAL search_path TO "+schema).Error)
			require.NoError(t, tx.Exec(`
CREATE TABLE factories (id uuid PRIMARY KEY, onboarding_config jsonb, codex_assignment_cursor bigint);
CREATE TABLE workflows (id uuid PRIMARY KEY, factory_id uuid);
CREATE TABLE workflow_runs (
 id uuid PRIMARY KEY, workflow_id uuid, codex_owner_user_id uuid,
 codex_owner_first_task_used boolean NOT NULL DEFAULT false
);`).Error)
			factoryID, workflowID, runID, unpinnedID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
			members := []uuid.UUID{uuid.New(), uuid.New(), uuid.New()}
			config, err := json.Marshal(map[string]any{
				"codex_assignment_mode": scenario.mode, "codex_assignment_member_ids": members,
			})
			require.NoError(t, err)
			require.NoError(t, tx.Exec("INSERT INTO factories VALUES (?, ?::jsonb, ?)", factoryID, string(config), scenario.cursor).Error)
			require.NoError(t, tx.Exec("INSERT INTO workflows VALUES (?, ?)", workflowID, factoryID).Error)
			require.NoError(t, tx.Exec(`INSERT INTO workflow_runs VALUES
 (?, ?, ?, ?), (?, ?, NULL, false)`, runID, workflowID, members[0], scenario.firstTaskUsed, unpinnedID, workflowID).Error)
			require.NoError(t, tx.Exec(sql).Error)

			rotation, err := models.FindFactoryAssignmentRotation(tx, factoryID, models.AssignmentPurposeCodexSubscription)
			require.NoError(t, err)
			assert.Equal(t, members, []uuid.UUID(rotation.MemberIDs))
			owner, err := rotation.NextAssignee(tx, func(uuid.UUID) (bool, error) { return true, nil })
			require.NoError(t, err)
			assert.Equal(t, members[scenario.cursor], owner)
			assignment, err := models.FindFactoryRunAssignment(tx, runID, models.AssignmentPurposeCodexSubscription)
			require.NoError(t, err)
			assert.Equal(t, factoryID, assignment.FactoryID)
			assert.Equal(t, members[0], assignment.OwnerUserID)
			assert.Equal(t, scenario.firstTaskUsed, assignment.FirstTaskUsed)
			_, err = models.FindFactoryRunAssignment(tx, unpinnedID, models.AssignmentPurposeCodexSubscription)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

			// Factory deletion removes operational state while retaining no stale pins.
			require.NoError(t, tx.Exec("DELETE FROM factories WHERE id = ?", factoryID).Error)
			_, err = models.FindFactoryAssignmentRotation(tx, factoryID, models.AssignmentPurposeCodexSubscription)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			_, err = models.FindFactoryRunAssignment(tx, runID, models.AssignmentPurposeCodexSubscription)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		})
	}
}

package models_test

import (
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"gorm.io/gorm"
)

func TestWorkspacePublicIDsMigrationNormalizesExistingMappings(t *testing.T) {
	tx := workspacePublicIDsMigrationDatabase(t)
	organizationID, factoryID, otherFactoryID := uuid.New(), uuid.New(), uuid.New()
	firstLine := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	secondLine := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	otherLine := uuid.New()
	first, second, reserved, deleted, unmapped, other := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	now := time.Now()
	require.NoError(t, tx.Exec("INSERT INTO factories VALUES (?, ?, 'Workspace'), (?, ?, 'Other')", factoryID, organizationID, otherFactoryID, organizationID).Error)
	require.NoError(t, tx.Exec("INSERT INTO factory_lines VALUES (?, ?, ?), (?, ?, '[]'), (?, ?, '[]')",
		firstLine, factoryID, `[{"configuration_id":"verify"}]`, secondLine, factoryID, otherLine, otherFactoryID).Error)
	require.NoError(t, tx.Exec(`INSERT INTO workflows VALUES
		(?, ?, 'First', NULL), (?, ?, 'Second', NULL), (?, ?, 'Reserved', NULL),
		(?, ?, 'Deleted', ?), (?, ?, 'Unmapped', NULL), (?, ?, 'Other', NULL)`,
		first, factoryID, second, factoryID, reserved, factoryID, deleted, factoryID, now, unmapped, factoryID, other, otherFactoryID).Error)
	require.NoError(t, tx.Exec(`INSERT INTO factory_configuration_automations VALUES
		(?, ?, ?, 'audit', 'review', ?, '{"integration_id":"first"}'),
		(?, ?, ?, 'verify', 'legacy-review', ?, '{"integration_id":"first","resource_id":"acme/app"}'),
		(?, ?, ?, 'another', 'shared-review', ?, '{}'),
		(?, ?, ?, 'verify', 'review', ?, '{"integration_id":"second"}'),
		(?, ?, ?, 'verify', 'review-2', ?, '{}'),
		(?, ?, ?, 'verify', 'review-3', ?, '{}'),
		(?, ?, ?, 'verify', 'review', ?, '{}')`,
		organizationID, factoryID, firstLine, first,
		organizationID, factoryID, firstLine, first,
		organizationID, factoryID, secondLine, first,
		organizationID, factoryID, firstLine, second,
		organizationID, factoryID, firstLine, reserved,
		organizationID, factoryID, firstLine, deleted,
		organizationID, otherFactoryID, otherLine, other).Error)

	require.NoError(t, tx.Exec(workspacePublicIDsMigration(t)).Error)
	var mappings []struct {
		FactoryID  uuid.UUID
		CanvasID   uuid.UUID
		LineID     uuid.UUID
		StageKey   string
		ManifestID string
		Binding    string
	}
	require.NoError(t, tx.Raw(`SELECT factory_id, canvas_id, line_id, stage_key, manifest_id, binding::text
		FROM factory_configuration_automations`).Scan(&mappings).Error)
	require.Len(t, mappings, 4)
	byCanvas := make(map[uuid.UUID]string)
	for _, mapping := range mappings {
		byCanvas[mapping.CanvasID] = mapping.ManifestID
		if mapping.CanvasID == first {
			require.Equal(t, firstLine, mapping.LineID)
			require.Equal(t, "audit", mapping.StageKey)
			require.JSONEq(t, `{"integration_id":"first","resource_id":"acme/app"}`, mapping.Binding)
		}
	}
	require.Equal(t, map[uuid.UUID]string{first: "review", second: "review-3", reserved: "review-2", other: "review"}, byCanvas)
	var workflowCount int64
	require.NoError(t, tx.Table("workflows").Count(&workflowCount).Error)
	require.EqualValues(t, 6, workflowCount, "normalization must not replace or remove workflows")
	var stages string
	require.NoError(t, tx.Raw("SELECT stages::text FROM factory_lines WHERE id = ?", firstLine).Scan(&stages).Error)
	require.JSONEq(t, `[{"configuration_id":"verify"}]`, stages)
	require.NoError(t, tx.Exec("INSERT INTO factories VALUES (?, ?, 'Workspace')", uuid.New(), organizationID).Error)
}

func TestWorkspacePublicIDsMigrationRejectsConflictingBindingsAtomically(t *testing.T) {
	tx := workspacePublicIDsMigrationDatabase(t)
	organizationID, factoryID, lineID, canvasID, deletedID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	require.NoError(t, tx.Exec("INSERT INTO factories VALUES (?, ?, 'Workspace')", factoryID, organizationID).Error)
	require.NoError(t, tx.Exec("INSERT INTO factory_lines VALUES (?, ?, '[]')", lineID, factoryID).Error)
	require.NoError(t, tx.Exec("INSERT INTO workflows VALUES (?, ?, 'Review', NULL), (?, ?, 'Deleted', ?)", canvasID, factoryID, deletedID, factoryID, time.Now()).Error)
	require.NoError(t, tx.Exec(`INSERT INTO factory_configuration_automations VALUES
		(?, ?, ?, 'first', 'review', ?, '{"resource_id":"acme/first"}'),
		(?, ?, ?, 'second', 'review-old', ?, '{"resource_id":"acme/second"}'),
		(?, ?, ?, 'deleted', 'deleted', ?, '{}')`,
		organizationID, factoryID, lineID, canvasID, organizationID, factoryID, lineID, canvasID,
		organizationID, factoryID, lineID, deletedID).Error)
	require.NoError(t, tx.SavePoint("before_normalization").Error)
	err := tx.Exec(workspacePublicIDsMigration(t)).Error
	require.ErrorContains(t, err, "resource_id")
	require.ErrorContains(t, err, factoryID.String())
	require.ErrorContains(t, err, canvasID.String())
	require.NoError(t, tx.RollbackTo("before_normalization").Error)
	var mappingCount int64
	require.NoError(t, tx.Table("factory_configuration_automations").Count(&mappingCount).Error)
	require.EqualValues(t, 3, mappingCount)
	require.Error(t, tx.Exec("INSERT INTO factories VALUES (?, ?, 'Workspace')", uuid.New(), organizationID).Error,
		"a failed normalization must preserve the previous schema")
}

func workspacePublicIDsMigration(t *testing.T) string {
	t.Helper()
	migration, err := os.ReadFile("../../db/migrations/20261130171100_normalize-workspace-automation-mappings.up.sql")
	require.NoError(t, err)
	return string(migration)
}

func workspacePublicIDsMigrationDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	tx := database.DB(t.Context()).Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	schema := "workspace_ids_" + uuid.New().String()[:8]
	require.NoError(t, tx.Exec("CREATE SCHEMA "+schema).Error)
	require.NoError(t, tx.Exec("SET LOCAL search_path TO "+schema).Error)
	require.NoError(t, tx.Exec(`
		CREATE TABLE factories (
		  id uuid PRIMARY KEY, organization_id uuid, name text,
		  CONSTRAINT factories_organization_id_name_key UNIQUE (organization_id, name)
		);
		CREATE TABLE workflows (
		  id uuid PRIMARY KEY, factory_id uuid REFERENCES factories(id), name text, deleted_at timestamptz
		);
		CREATE TABLE factory_lines (
		  id uuid PRIMARY KEY, factory_id uuid REFERENCES factories(id), stages jsonb NOT NULL DEFAULT '[]'
		);
		CREATE TABLE factory_configuration_automations (
		  organization_id uuid NOT NULL, factory_id uuid NOT NULL REFERENCES factories(id),
		  line_id uuid NOT NULL REFERENCES factory_lines(id), stage_key text NOT NULL, manifest_id text NOT NULL,
		  canvas_id uuid NOT NULL REFERENCES workflows(id), binding jsonb NOT NULL DEFAULT '{}',
		  PRIMARY KEY (factory_id, line_id, stage_key, manifest_id)
		);
		CREATE INDEX factory_configuration_automations_canvas_id ON factory_configuration_automations(canvas_id);
	`).Error)
	return tx
}

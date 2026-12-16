package models_test

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestCursorLeaseReservationRollsBackAndRetainsLostRunnerEvidence(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureCursor))
	now := time.Now()
	connection, _, err := models.BeginCursorLogin(db, org, r.User, now)
	require.NoError(t, err)
	fingerprint := sha256.Sum256([]byte("encrypted credential fixture"))
	lease := models.FactoryCursorRunLease{
		ConnectionID: connection.ID, OwnerUserID: r.User, AssignedAt: now,
		ExecutionID: uuid.New(), WorkOrderID: uuid.New(), FactoryID: uuid.New(),
		CredentialVersion: fingerprint[:], Model: "native-model",
	}
	fleet := &models.RunnerFleet{ID: uuid.New(), ScopeType: models.RunnerFleetScopeInstallation, Slug: support.RandomName("lease"), RunnerVersion: "dev"}
	require.NoError(t, db.Create(fleet).Error)
	runner := &models.Runner{ID: uuid.New(), FleetID: fleet.ID, RunnerVersion: fleet.RunnerVersion, State: models.RunnerStateTerminated, TerminatedAt: &now, Ephemeral: true}
	require.NoError(t, db.Create(runner).Error)
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: org, Backend: models.RunnerTaskBackendIntegrated, FleetID: fleet.ID,
		RunnerID: &runner.ID, State: models.RunnerTaskStateLost, QueuedAt: now,
	}
	reserve := func(tx *gorm.DB) error {
		if err := models.ReserveCursorRunLease(tx, lease, task.ID, fleet.RunnerVersion); err != nil {
			return err
		}
		return tx.Create(task).Error
	}
	rollback := errors.New("execution association failed")
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		if err := reserve(tx); err != nil {
			return err
		}
		return rollback
	}), rollback)
	_, err = models.FindRunnerTask(db, task.ID)
	require.ErrorIs(t, err, models.ErrRunnerTaskNotFound)
	stored, err := models.FindCursorRunLease(db, task.ID)
	require.NoError(t, err)
	require.Nil(t, stored)

	require.NoError(t, db.Transaction(reserve))
	require.Error(t, models.ReserveCursorRunLease(db, lease, task.ID, fleet.RunnerVersion))
	require.NoError(t, models.ReleaseFinishedCursorRunLeases(db, 1))
	stored, err = models.FindCursorRunLease(db, task.ID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Equal(t, fingerprint[:], stored.CredentialVersion)
	other := *task
	other.ID = uuid.New()
	other.RunnerID = nil
	other.State = models.RunnerTaskStateSucceeded
	require.NoError(t, db.Create(&other).Error)
	require.NoError(t, models.ReserveCursorRunLease(db, lease, other.ID, fleet.RunnerVersion))
	require.NoError(t, db.Model(runner).Update("provider_deleted_at", now).Error)
	require.NoError(t, models.ReleaseFinishedCursorRunLeases(db, 1))
	var count int64
	require.NoError(t, db.Model(&models.FactoryCursorRunLease{}).Where("connection_id = ?", connection.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.NoError(t, models.ReleaseFinishedCursorRunLeases(db, 1))
	require.NoError(t, db.Model(&models.FactoryCursorRunLease{}).Where("connection_id = ?", connection.ID).Count(&count).Error)
	require.Zero(t, count)
}

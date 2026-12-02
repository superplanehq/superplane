package models_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestCursorCredentialFollowsOnlyTheAssignedTaskOwner(t *testing.T) {
	r := support.Setup(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursorAgent))
	db := database.DB(t.Context())
	f, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("cursor"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, f.OrganizationID, r.User, []models.CanvasNode{{NodeID: "trigger", Type: models.NodeTypeTrigger}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", f.ID).Error)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "trigger", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	other := models.User{OrganizationID: f.OrganizationID, Type: models.UserTypeHuman, Name: "Another member"}
	require.NoError(t, db.Create(&other).Error)
	connect := func(userID uuid.UUID, key string) {
		t.Helper()
		pending, started, err := models.BeginCursorLogin(db, f.OrganizationID, userID)
		require.NoError(t, err)
		require.True(t, started)
		require.NoError(t, pending.Complete(db, r.Encryptor, key, time.Now().Add(time.Hour)))
	}
	connect(r.User, "creator-key")
	lookup := func() (string, error) {
		return models.CursorAPIKeyForRun(db, r.Encryptor, f.OrganizationID, &f.ID, run.ID)
	}
	owner := r.User.String()
	require.NoError(t, f.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexDefaultOwnerID: &owner}))
	_, err = lookup()
	require.ErrorIs(t, err, models.ErrCursorOwnerRequired)
	order, err := f.CreateWorkOrder(db, "Owned task", "", &r.User, []uuid.UUID{other.ID}, &run.ID)
	require.NoError(t, err)
	_, err = lookup()
	require.ErrorIs(t, err, models.ErrCursorOwnerDisconnected)
	connect(other.ID, "owner-key")
	key, err := lookup()
	require.NoError(t, err)
	require.Equal(t, "owner-key", key)
	require.NoError(t, order.ReplaceAssignees(db, nil))
	_, err = lookup()
	require.ErrorIs(t, err, models.ErrCursorOwnerRequired)
}

func TestCursorDisconnectInvalidatesPendingLogin(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	pending, started, err := models.BeginCursorLogin(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.True(t, started)
	retry, started, err := models.BeginCursorLogin(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.False(t, started)
	require.Equal(t, pending.AttemptID, retry.AttemptID)
	require.NoError(t, models.DisconnectCursor(db, r.User))
	newLogin, started, err := models.BeginCursorLogin(db, r.Organization.ID, r.User)
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, pending.Complete(db, r.Encryptor, "old-key", time.Now().Add(time.Hour)))
	stored, err := models.FindCursorConnection(db, r.User)
	require.NoError(t, err)
	require.Equal(t, "pending", stored.Status())
	require.NoError(t, newLogin.Complete(db, r.Encryptor, "new-key", time.Now().Add(time.Hour)))
	stored, err = models.FindCursorConnection(db, r.User)
	require.NoError(t, err)
	require.Equal(t, "connected", stored.Status())
}

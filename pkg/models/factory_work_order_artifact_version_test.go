package models_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestCheckArtifactBaseVersionRejectsAStaleBase(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Spec version", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = order.CreateArtifact(db, models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeMarkdown,
		Key:  "spec:refunds",
		Data: map[string]any{"body": "First plan"},
	})
	require.NoError(t, err)

	stale := int64(0)
	_, _, err = order.CheckArtifactBaseVersion(db, "spec:refunds", &stale)
	assert.ErrorIs(t, err, models.ErrArtifactVersionConflict)

	current := int64(1)
	_, version, err := order.CheckArtifactBaseVersion(db, "spec:refunds", &current)
	require.NoError(t, err)
	assert.Equal(t, int64(1), version)

	_, _, err = order.CheckArtifactBaseVersion(db, "spec:refunds", nil)
	assert.ErrorIs(t, err, models.ErrArtifactBaseVersionNeeded)

	_, _, err = order.CheckArtifactBaseVersion(db, "spec:new", &current)
	assert.ErrorIs(t, err, models.ErrArtifactVersionConflict)
	_, version, err = order.CheckArtifactBaseVersion(db, "spec:new", nil)
	require.NoError(t, err)
	assert.Zero(t, version)
}

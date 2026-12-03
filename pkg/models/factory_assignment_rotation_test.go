package models_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestFactoryAssignmentRotationsKeepIndependentConsumerTurns(t *testing.T) {
	r := support.Setup(t)
	t.Cleanup(r.Close)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("rotation"), "", "")
	require.NoError(t, err)
	other, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("rotation"), "", "")
	require.NoError(t, err)
	members := []uuid.UUID{r.User, support.CreateUser(t, r, r.Organization.ID).ID, support.CreateUser(t, r, r.Organization.ID).ID}
	scopes := []struct {
		factoryID uuid.UUID
		purpose   string
	}{
		{factory.ID, "review_assignment"},
		{factory.ID, "deployment_assignment"},
		{other.ID, "review_assignment"},
	}
	for _, scope := range scopes {
		require.NoError(t, models.SaveFactoryAssignmentRotation(db, scope.factoryID, scope.purpose, members))
	}
	rotation, err := models.FindFactoryAssignmentRotation(db, factory.ID, "review_assignment")
	require.NoError(t, err)
	// This consumer has its own availability rule and needs no Codex connection.
	available := func(id uuid.UUID) (bool, error) { return id != members[0], nil }
	owner, err := rotation.NextAssignee(db, available)
	require.NoError(t, err)
	assert.Equal(t, members[1], owner)
	for _, scope := range scopes[1:] {
		independent, err := models.FindFactoryAssignmentRotation(db, scope.factoryID, scope.purpose)
		require.NoError(t, err)
		owner, err := independent.NextAssignee(db, func(uuid.UUID) (bool, error) { return true, nil })
		require.NoError(t, err)
		assert.Equal(t, members[0], owner)
	}
}

func TestFactoryAssignmentRotationMemberUpdatesKeepTheNextTurn(t *testing.T) {
	r := support.Setup(t)
	t.Cleanup(r.Close)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("rotation"), "", "")
	require.NoError(t, err)
	members := []uuid.UUID{r.User, support.CreateUser(t, r, r.Organization.ID).ID, support.CreateUser(t, r, r.Organization.ID).ID}
	const purpose = "review_assignment"
	require.NoError(t, models.SaveFactoryAssignmentRotation(db, factory.ID, purpose, members))
	rotation, err := models.FindFactoryAssignmentRotation(db, factory.ID, purpose)
	require.NoError(t, err)
	available := func(uuid.UUID) (bool, error) { return true, nil }
	owner, err := rotation.NextAssignee(db, available)
	require.NoError(t, err)
	assert.Equal(t, members[0], owner)
	require.NoError(t, models.SaveFactoryAssignmentRotation(db, factory.ID, purpose, []uuid.UUID{members[2], members[0], members[1]}))
	// Selection must use the saved list and cursor even from an earlier snapshot.
	owner, err = rotation.NextAssignee(db, available)
	require.NoError(t, err)
	assert.Equal(t, members[0], owner)
}

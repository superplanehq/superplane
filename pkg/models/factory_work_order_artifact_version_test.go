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

	_, version, err = order.CheckArtifactBaseVersion(db, "spec:refunds", nil)
	require.NoError(t, err)
	assert.Equal(t, int64(1), version)

	_, _, err = order.CheckArtifactBaseVersion(db, "spec:new", &current)
	assert.ErrorIs(t, err, models.ErrArtifactVersionConflict)
	_, version, err = order.CheckArtifactBaseVersion(db, "spec:new", nil)
	require.NoError(t, err)
	assert.Zero(t, version)
}

func TestChatRevisionRequiresArtifactBase(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Revise", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	request, _, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "rev-1", PayloadHash: "hash", Revision: []byte(`{"pull_request":"https://github.com/acme/app/pull/4","branch":"fix"}`),
	})
	require.NoError(t, err)
	runID := uuid.New()
	require.NoError(t, db.Model(request).Update("run_id", runID).Error)

	required, err := models.ChatRevisionRequiresArtifactBase(db, runID)
	require.NoError(t, err)
	assert.True(t, required)
	required, err = models.ChatRevisionRequiresArtifactBase(db, uuid.New())
	require.NoError(t, err)
	assert.False(t, required)
}

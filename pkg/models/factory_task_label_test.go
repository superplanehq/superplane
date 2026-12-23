package models

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
)

func TestTaskLabelsConcurrentEdits(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	_, user, workspace := setupFactoryWithUser(t, "task-labels")
	require.NoError(t, EnableExperimentalFeature(workspace.OrganizationID, features.FeatureFactoryTaskLabels))
	db := database.DB(t.Context())
	order, err := workspace.CreateWorkOrder(db, "Classify", "", &user, nil, nil)
	require.NoError(t, err)
	actor := TaskLabelActor{UserID: user}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, names := range [][]string{{"security", "Caf\u00e9"}, {"dependency", "CAFE\u0301"}} {
		copyOfOrder := *order
		go func() {
			<-start
			_, err := copyOfOrder.UpdateLabels(db, names, nil, actor)
			results <- err
		}()
	}
	close(start)
	for range 2 {
		require.NoError(t, <-results)
	}
	order, err = workspace.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.Len(t, order.Labels, 3)
	require.EqualValues(t, 2, order.LabelsRevision)
	_, err = order.UpdateLabels(db, []string{"cafe\u0301"}, nil, actor)
	require.NoError(t, err)
	require.EqualValues(t, 2, order.LabelsRevision)
	labels, total, err := workspace.ListTaskLabels(db, "CAFÉ", 100, 0)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Equal(t, order.Labels[0].ID, labels[0].ID)
	names := make([]string, 18)
	for i := range names {
		names[i] = fmt.Sprintf("group %d", i)
	}
	_, err = order.UpdateLabels(db, names, nil, actor)
	require.ErrorIs(t, err, ErrInvalidTaskLabel)
	_, total, err = workspace.ListTaskLabels(db, "", 100, 0)
	require.NoError(t, err)
	require.EqualValues(t, 3, total)
	_, err = order.UpdateLabels(db, names, []string{"security"}, actor)
	require.NoError(t, err)
	require.Len(t, order.Labels, 20)
}

func TestTaskLabelsDoneAndWorkspaceIsolation(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	_, user, f := setupFactoryWithUser(t, "task-done")
	require.NoError(t, EnableExperimentalFeature(f.OrganizationID, features.FeatureFactoryTaskLabels))
	_, otherUser, other := setupFactoryWithUser(t, "another-workspace")
	require.NoError(t, EnableExperimentalFeature(other.OrganizationID, features.FeatureFactoryTaskLabels))
	db := database.DB(t.Context())
	order, err := f.CreateWorkOrder(db, "Completed", "", &user, nil, nil)
	require.NoError(t, err)
	_, err = order.UpdateStatus(db, FactoryWorkOrderStatusUpdate{ToState: FactoryWorkOrderStateOpen, Actor: &user})
	require.NoError(t, err)
	_, err = order.Close(db, FactoryWorkOrderResultCompleted, &user)
	require.NoError(t, err)
	done, err := f.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	_, err = done.UpdateLabels(db, []string{"security"}, nil, TaskLabelActor{UserID: user})
	require.NoError(t, err)
	refreshed, err := f.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.True(t, refreshed.IsClosed())
	require.Equal(t, done.UpdatedAt, refreshed.UpdatedAt)
	require.Len(t, refreshed.Labels, 1)
	task, err := other.CreateWorkOrder(db, "Another", "", &otherUser, nil, nil)
	require.NoError(t, err)
	_, err = task.UpdateLabels(db, []string{"security"}, nil, TaskLabelActor{UserID: otherUser})
	require.NoError(t, err)
	require.NotEqual(t, task.Labels[0].ID, refreshed.Labels[0].ID)
	err = db.Create(&factoryWorkOrderLabel{FactoryID: f.ID, WorkOrderID: refreshed.ID, LabelID: task.Labels[0].ID}).Error
	require.Error(t, err)
}

func TestTaskLabelsRespectLatestTaskFieldsAndVisibility(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	_, user, f := setupFactoryWithUser(t, "label-visibility")
	require.NoError(t, EnableExperimentalFeature(f.OrganizationID, features.FeatureFactoryTaskLabels))
	db := database.DB(t.Context())
	order, err := f.CreateWorkOrder(db, "Initial", "", &user, nil, nil)
	require.NoError(t, err)
	other := *order
	title := "Edited first"
	require.NoError(t, other.UpdateContent(db, &title, nil))
	_, err = order.UpdateLabels(db, []string{"review"}, nil, TaskLabelActor{UserID: user})
	require.NoError(t, err)
	require.Equal(t, title, order.Title)

	require.NoError(t, DisableExperimentalFeature(f.OrganizationID, features.FeatureFactoryTaskLabels))
	order, err = f.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.NoError(t, order.LockForUpdate(db))
	require.Nil(t, order.Labels)
	require.Zero(t, order.LabelsRevision)
}

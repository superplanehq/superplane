package models

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

func TestTaskLabelsDeleteFromWorkspace(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	_, user, f := setupFactoryWithUser(t, "delete-label")
	require.NoError(t, EnableExperimentalFeature(f.OrganizationID, features.FeatureFactoryTaskLabels))
	db := database.DB(t.Context())
	other, err := CreateFactory(db, f.OrganizationID, "Other workspace", "", "")
	require.NoError(t, err)
	first, err := f.CreateWorkOrder(db, "One", "", &user, nil, nil)
	require.NoError(t, err)
	second, err := f.CreateWorkOrder(db, "Two", "", &user, nil, nil)
	require.NoError(t, err)
	actor := TaskLabelActor{UserID: user}
	_, err = first.UpdateLabels(db, []string{"Security", "Tests"}, nil, actor)
	require.NoError(t, err)
	_, err = second.UpdateLabels(db, []string{"security"}, nil, actor)
	require.NoError(t, err)
	security := second.Labels[0]
	remover := TaskLabelActor{UserID: createOrgUser(t, f.OrganizationID, "remover").ID}

	require.ErrorIs(t, other.DeleteTaskLabel(db, security.ID, remover), gorm.ErrRecordNotFound)
	require.NoError(t, f.DeleteTaskLabel(db, security.ID, remover))
	require.ErrorIs(t, f.DeleteTaskLabel(db, security.ID, remover), gorm.ErrRecordNotFound)
	for _, task := range []*FactoryWorkOrder{first, second} {
		updated, err := f.FindWorkOrder(db, task.ID)
		require.NoError(t, err)
		require.Equal(t, task.LabelsRevision+1, updated.LabelsRevision)
		require.Equal(t, task.UpdatedAt, updated.UpdatedAt)
		require.Equal(t, task.Labels[1:], updated.Labels)
		events, err := updated.ListEvents(db, 1, nil)
		require.NoError(t, err)
		require.Len(t, events, 1)
		require.Equal(t, factory.EventTypeOrderLabelsUpdated, events[0].Type)
		var event factory.WorkOrderLabelsUpdated
		require.NoError(t, json.Unmarshal(events[0].Data, &event))
		require.Equal(t, &factory.WorkOrderRef{ID: task.ID, Title: task.Title}, event.Order)
		require.Equal(t, &factory.UserRef{ID: remover.UserID}, event.User)
		require.Equal(t, []factory.TaskLabelRef{{ID: security.ID, Name: "Security"}}, event.Removed)
		require.Empty(t, event.Added)
	}
	catalog, total, err := f.ListTaskLabels(db, "", 100, 0)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Equal(t, first.Labels[1:], catalog)

	// Removing the last assignment leaves an unused label that can still be deleted.
	_, err = first.UpdateLabels(db, nil, []string{"Tests"}, actor)
	require.NoError(t, err)
	require.NoError(t, f.DeleteTaskLabel(db, catalog[0].ID, remover))
	_, total, err = f.ListTaskLabels(db, "", 100, 0)
	require.NoError(t, err)
	require.Zero(t, total)
	updated, err := f.FindWorkOrder(db, first.ID)
	require.NoError(t, err)
	require.Equal(t, first.LabelsRevision, updated.LabelsRevision)
}

func TestTaskLabelsConcurrentDeleteAndAdd(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	_, user, f := setupFactoryWithUser(t, "label-race")
	require.NoError(t, EnableExperimentalFeature(f.OrganizationID, features.FeatureFactoryTaskLabels))
	db := database.DB(t.Context())
	actor := TaskLabelActor{UserID: user}
	seed, err := f.CreateWorkOrder(db, "Existing", "", &user, nil, nil)
	require.NoError(t, err)
	_, err = seed.UpdateLabels(db, []string{"security"}, nil, actor)
	require.NoError(t, err)
	label := seed.Labels[0]
	tasks := make([]*FactoryWorkOrder, 4)
	for i := range tasks {
		tasks[i], err = f.CreateWorkOrder(db, "Classify", "", &user, nil, nil)
		require.NoError(t, err)
	}

	start := make(chan struct{})
	results := make(chan error, len(tasks)+1)
	go func() {
		<-start
		results <- f.DeleteTaskLabel(db, label.ID, actor)
	}()
	for _, task := range tasks {
		go func() {
			<-start
			_, err := task.UpdateLabels(db, []string{"security", "tests"}, nil, actor)
			results <- err
		}()
	}
	close(start)
	for range len(tasks) + 1 {
		require.NoError(t, <-results)
	}

	for _, task := range tasks {
		updated, err := f.FindWorkOrder(db, task.ID)
		require.NoError(t, err)
		// Either deletion removed the assignment, or the add recreated the label.
		if len(updated.Labels) == 1 {
			require.Equal(t, "tests", updated.Labels[0].Name)
			require.EqualValues(t, 2, updated.LabelsRevision)
			continue
		}
		require.Len(t, updated.Labels, 2)
		require.Equal(t, "security", updated.Labels[0].Name)
		require.NotEqual(t, label.ID, updated.Labels[0].ID)
		require.EqualValues(t, 1, updated.LabelsRevision)
	}
}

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

	require.NoError(t, f.DeleteTaskLabel(db, refreshed.Labels[0].ID, TaskLabelActor{UserID: user}))
	afterDelete, err := f.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.Empty(t, afterDelete.Labels)
	require.True(t, afterDelete.IsClosed())
	require.Equal(t, done.UpdatedAt, afterDelete.UpdatedAt)
	otherTask, err := other.FindWorkOrder(db, task.ID)
	require.NoError(t, err)
	require.Equal(t, task.Labels, otherTask.Labels)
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
	require.ErrorIs(t, f.DeleteTaskLabel(db, order.Labels[0].ID, TaskLabelActor{UserID: user}), ErrTaskLabelsDisabled)
	order, err = f.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	require.NoError(t, order.LockForUpdate(db))
	require.Nil(t, order.Labels)
	require.Zero(t, order.LabelsRevision)
}

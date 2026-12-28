package models_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestRoundRobinConcurrentIntakesAssignEveryTurnOnce(t *testing.T) {
	db, factory, members, canvas := roundRobinIntake(t)
	const count = 12
	runs := make([]uuid.UUID, count)
	for i := range runs {
		run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "create-task", models.CanvasRunStateStarted, "")
		require.NoError(t, err)
		runs[i] = run.ID
	}
	results := make(chan error, count)
	var workers sync.WaitGroup
	for i, runID := range runs {
		workers.Add(1)
		go func() {
			defer workers.Done()
			var err error
			for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
				err = db.Transaction(func(tx *gorm.DB) error {
					// Every delivery reloads the workspace, as a separate worker does.
					current, err := models.FindFactory(tx, factory.OrganizationID, factory.ID)
					if err != nil {
						return err
					}
					_, err = current.CreateIntakeWorkOrder(tx, fmt.Sprintf("Intake %d", i), "", runID, nil)
					return err
				})
				var busy *models.CodexConnectionBusyError
				if !errors.As(err, &busy) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			results <- err
		}()
	}
	workers.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	orders, err := models.ListWorkOrdersBySourceRunIDs(db, factory.ID, runs)
	require.NoError(t, err)
	require.Len(t, orders, count)
	counts := map[uuid.UUID]int{}
	for _, order := range orders {
		assignees, err := order.ListAssignees(db)
		require.NoError(t, err)
		require.Len(t, assignees, 1)
		counts[assignees[0].UserID]++
	}
	for _, member := range members {
		assert.Equal(t, 4, counts[member.OwnerUserID])
	}
}

func TestRoundRobinSkipsUnavailableMembersAndRetriesEmptyPool(t *testing.T) {
	db, factory, members, canvas := roundRobinIntake(t)
	require.NoError(t, db.Model(members[0]).Update("status", models.CodexConnectionStatusDisconnected).Error)
	require.NoError(t, db.Delete(&models.User{}, "id = ?", members[1].OwnerUserID).Error)
	create := func(title string) (*models.FactoryWorkOrder, error) {
		run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "create-task", models.CanvasRunStateStarted, "")
		require.NoError(t, err)
		var order *models.FactoryWorkOrder
		err = db.Transaction(func(tx *gorm.DB) error {
			var err error
			order, err = factory.CreateIntakeWorkOrder(tx, title, "", run.ID, nil)
			return err
		})
		return order, err
	}
	order, err := create("Only Chen is available")
	require.NoError(t, err)
	require.Len(t, order.Assignees, 1)
	assert.Equal(t, members[2].OwnerUserID, order.Assignees[0].UserID)
	require.NoError(t, db.Model(members[2]).Update("revocation_pending_at", time.Now()).Error)
	_, err = create("Nobody is available")
	require.ErrorIs(t, err, models.ErrSubscriptionOwnerInvalid)
	// A retry after reconnection still starts from the same place.
	require.NoError(t, db.Model(members[0]).Update("status", models.CodexConnectionStatusReady).Error)
	order, err = create("Ana reconnected")
	require.NoError(t, err)
	require.Len(t, order.Assignees, 1)
	assert.Equal(t, members[0].OwnerUserID, order.Assignees[0].UserID)
}

func TestRoundRobinKeepsManualAssignmentsAndRollsBackFailedTaskCreation(t *testing.T) {
	db, factory, members, canvas := roundRobinIntake(t)
	manual, err := factory.CreateWorkOrder(db, "Manual Ben", "", &members[1].OwnerUserID, []uuid.UUID{members[1].OwnerUserID}, nil)
	require.NoError(t, err)
	assert.Equal(t, members[1].OwnerUserID, manual.Assignees[0].UserID)
	unassigned, err := factory.CreateWorkOrder(db, "Manual unassigned", "", &members[1].OwnerUserID, nil, nil)
	require.NoError(t, err)
	assert.Empty(t, unassigned.Assignees)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "create-task", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	rollback := errors.New("later task preparation failed")
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := factory.CreateIntakeWorkOrder(tx, "Rolled back intake", "", run.ID, nil)
		if err != nil {
			return err
		}
		return rollback
	}), rollback)
	var order *models.FactoryWorkOrder
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		order, err = factory.CreateIntakeWorkOrder(tx, "Retried intake", "", run.ID, nil)
		return err
	}))
	require.Len(t, order.Assignees, 1)
	assert.Equal(t, members[0].OwnerUserID, order.Assignees[0].UserID)
	// Disabling restores the saved intake owner, which was never rewritten.
	disabled := ""
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexAssignmentMode: &disabled}))
	run, err = models.CreateCanvasRunInTransaction(db, canvas.ID, "create-task", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	order, err = factory.CreateIntakeWorkOrder(db, "Saved owner restored", "", run.ID, nil)
	require.NoError(t, err)
	require.Len(t, order.Assignees, 1)
	assert.Equal(t, members[2].OwnerUserID, order.Assignees[0].UserID)
}

func TestRoundRobinSettingsSurviveAnotherUpdateFromAnEarlierSnapshot(t *testing.T) {
	db, factory, members, _ := roundRobinIntake(t)
	disabled := ""
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexAssignmentMode: &disabled}))
	stale, err := models.FindFactory(db, factory.OrganizationID, factory.ID)
	require.NoError(t, err)
	mode := models.FactoryCodexAssignmentModeRoundRobin
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexAssignmentMode: &mode}))
	// Another settings request can have loaded its workspace before enable.
	branch := "release"
	require.NoError(t, stale.UpdateOnboarding(db, models.FactoryOnboardingPatch{DefaultBranch: &branch}))
	saved, err := models.FindFactory(db, factory.OrganizationID, factory.ID)
	require.NoError(t, err)
	assert.True(t, saved.UsesSubscriptionRoundRobin())
	assert.Equal(t, []string{members[0].OwnerUserID.String(), members[1].OwnerUserID.String(), members[2].OwnerUserID.String()}, saved.OnboardingConfigValue().CodexAssignmentMemberIDs)
	assert.Equal(t, branch, saved.OnboardingConfigValue().DefaultBranch)
}

func roundRobinIntake(t *testing.T) (*gorm.DB, *models.Factory, []*models.FactoryCodexConnection, *models.Canvas) {
	t.Helper()
	r := support.Setup(t)
	t.Cleanup(r.Close)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("rotation"), "", "")
	require.NoError(t, err)
	var members []*models.FactoryCodexConnection
	var memberIDs []string
	for _, name := range []string{"Ana", "Ben", "Chen"} {
		member := &models.User{ID: uuid.New(), OrganizationID: r.Organization.ID, Type: models.UserTypeHuman, Name: name}
		require.NoError(t, db.Create(member).Error)
		connection, err := models.CreateCodexConnection(db, r.Organization.ID, member.ID, time.Now())
		require.NoError(t, err)
		require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
		members = append(members, connection)
		memberIDs = append(memberIDs, member.ID.String())
	}
	subscription := true
	mode := models.FactoryCodexAssignmentModeRoundRobin
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription, CodexAssignmentMode: &mode, CodexAssignmentMemberIDs: &memberIDs}))
	canvas, _ := support.CreateCanvas(t, factory.OrganizationID, r.User, []models.CanvasNode{{
		NodeID: "create-task", Type: models.NodeTypeComponent,
		Ref:           datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "createWorkOrder"}}),
		Configuration: datatypes.NewJSONType(map[string]any{"defaultOwnerId": members[2].OwnerUserID.String()}),
	}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	_, err = factory.CreateIntake(db, canvas.ID, models.FactoryIntakeSourceGitHubIssues)
	require.NoError(t, err)
	return db, factory, members, canvas
}

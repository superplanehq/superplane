package models_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// This exercises reservation and continuation after task creation: creator links
// previously redirected credentials or became ambiguous after the second task.
func TestRoundRobinTasklessRunKeepsSubscriptionAfterCreatingTasks(t *testing.T) {
	db, factory, connections, runnerTask := roundRobinRunFixture(t)
	run := createRoundRobinAutomationRun(t, db, factory, connections[0].OwnerUserID, runnerTask.ID)
	owner, err := models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, connections[0].OwnerUserID, owner)
	for _, connection := range connections {
		var order *models.FactoryWorkOrder
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			var err error
			order, err = factory.CreateIntakeWorkOrder(tx, "Created by automation", "", run.ID, nil)
			return err
		}))
		owners, err := order.ListAssignees(db)
		require.NoError(t, err)
		require.Len(t, owners, 1)
		assert.Equal(t, connection.OwnerUserID, owners[0].UserID)
	}
	for range 2 {
		reserved, err := models.ReserveFactoryCodexConnection(db, factory.OrganizationID, factory.ID, run.ID, uuid.New(), time.Now(), crypto.NewNoOpEncryptor())
		require.NoError(t, err)
		assert.Equal(t, connections[0].ID, reserved.ID)
	}
	reserved, err := models.ReserveFactoryCodexConnection(db, factory.OrganizationID, factory.ID, run.ID, runnerTask.ID, time.Now(), crypto.NewNoOpEncryptor())
	require.NoError(t, err)
	assert.Equal(t, connections[0].ID, reserved.ID)
	require.NoError(t, runnerTask.RequireSubscriptionLeaseAdmission(db))
	require.NoError(t, runnerTask.RequireSubscriptionLeaseContinuation(db))

	mode := ""
	defaultOwner := connections[1].OwnerUserID.String()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexAssignmentMode: &mode, CodexDefaultOwnerID: &defaultOwner}))
	require.NoError(t, runnerTask.RequireSubscriptionLeaseContinuation(db))
	owner, err = models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, connections[0].OwnerUserID, owner)
}

func TestRoundRobinTaskCreationRejectsRemovedReservedOwner(t *testing.T) {
	db, factory, connections, task := roundRobinRunFixture(t)
	run := createRoundRobinAutomationRun(t, db, factory, connections[0].OwnerUserID, task.ID)
	owner, err := models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, run.ID)
	require.NoError(t, err)
	require.Equal(t, connections[0].OwnerUserID, owner)
	member, err := models.FindActiveUserByIDInTransaction(db, factory.OrganizationID.String(), owner.String())
	require.NoError(t, err)
	require.NoError(t, member.SoftDelete(db, time.Now(), ""))

	_, err = factory.CreateIntakeWorkOrder(db, "Created after owner removal", "", run.ID, nil)
	require.ErrorIs(t, err, models.ErrSubscriptionOwnerInvalid)
	orders, err := models.ListWorkOrdersBySourceRunIDs(db, factory.ID, []uuid.UUID{run.ID})
	require.NoError(t, err)
	assert.Empty(t, orders)
	assignment, err := models.FindFactoryRunAssignment(db, run.ID, models.AssignmentPurposeCodexSubscription)
	require.NoError(t, err)
	assert.False(t, assignment.FirstTaskUsed)
	assert.Equal(t, owner, assignment.OwnerUserID)
}

func TestCursorRoundRobinRejectsUnrelatedRunWithPriorAssignment(t *testing.T) {
	db, factory, members, task := roundRobinRunFixture(t)
	orgID := factory.OrganizationID
	run := createRoundRobinAutomationRun(t, db, factory, members[0].OwnerUserID, task.ID)
	owner, err := models.RequireSubscriptionRunOwner(db, orgID, factory.ID, run.ID)
	require.NoError(t, err)

	// The same member connects Cursor, but the earlier run has no Cursor
	// workspace trigger, linked task or intake.
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureCursor))
	now := time.Now()
	login, started, err := models.BeginCursorLogin(db, orgID, owner, now)
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, login.CompleteLogin(db, []byte("fixture"), now.Add(time.Hour), now))
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		MemberSubscriptionProvider: new("cursor"), CodexDefaultOwnerID: new(owner.String()),
	}))
	_, err = models.RequireSubscriptionRunOwnerFor(db, models.SubscriptionProviderCursor, orgID, factory.ID, run.ID)
	require.ErrorIs(t, err, models.ErrSubscriptionTaskAssociation)
}

func TestRoundRobinRunSkipsRevokedClaudeLeaseWhenChoosingOwner(t *testing.T) {
	db, factory, members, task := roundRobinRunFixture(t)
	provider := string(models.SubscriptionProviderClaude)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{MemberSubscriptionProvider: &provider}))
	seat := claudeFixture{db: db, organization: factory.OrganizationID, factory: factory.ID, owner: members[0].OwnerUserID}
	first := seat.connect(t)
	seat.owner = members[1].OwnerUserID
	next := seat.connect(t)

	run := createRoundRobinAutomationRun(t, db, factory, first.OwnerUserID, task.ID)
	// The original run acquired its lease before the workspace enabled rotation.
	require.NoError(t, db.Create(&models.FactoryClaudeRunLease{
		TaskID: task.ID, ConnectionID: first.ID, FactoryID: factory.ID, CredentialVersion: first.CredentialVersion,
	}).Error)
	member := models.User{ID: first.OwnerUserID, OrganizationID: factory.OrganizationID}
	require.NoError(t, member.SoftDelete(db, time.Now(), ""))

	owner, err := models.RequireSubscriptionRunOwnerFor(db, models.SubscriptionProviderClaude, factory.OrganizationID, factory.ID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, next.OwnerUserID, owner)
}

func TestRoundRobinScheduledRunWithoutTasksKeepsTurnAfterModelFailure(t *testing.T) {
	db, factory, connections, _ := roundRobinRunFixture(t)
	canvas, _ := support.CreateCanvas(t, factory.OrganizationID, connections[0].OwnerUserID, scheduledSubscriptionNodes(connections[2].OwnerUserID), nil)
	require.NoError(t, db.Model(canvas).Updates(map[string]any{"factory_id": factory.ID, "column_key": models.CanvasColumnKeyBacklog}).Error)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "schedule", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	_, err = models.ReserveFactoryCodexConnection(db, factory.OrganizationID, factory.ID, run.ID, uuid.New(), time.Now(), crypto.NewNoOpEncryptor(), "missing-model")
	require.ErrorIs(t, err, models.ErrSubscriptionModelUnavailable)
	owner, err := models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, connections[0].OwnerUserID, owner)
	// A second scheduled run uses Ben even though the first never made a task.
	next, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "schedule", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	owner, err = models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, next.ID)
	require.NoError(t, err)
	assert.Equal(t, connections[1].OwnerUserID, owner)
	child, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "schedule", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(child).Update("parent_run_id", run.ID).Error)
	lookupQueries := func(runID uuid.UUID) int {
		queries := &subscriptionQueryCount{Interface: db.Logger}
		owner, err := models.RequireSubscriptionRunOwner(db.Session(&gorm.Session{Logger: queries}), factory.OrganizationID, factory.ID, runID)
		require.NoError(t, err)
		assert.Equal(t, connections[0].OwnerUserID, owner)
		return queries.count
	}
	assert.Equal(t, lookupQueries(run.ID), lookupQueries(child.ID), "nested runs must not issue more database queries")

	otherFactory, err := models.CreateFactory(db, factory.OrganizationID, support.RandomName("other"), "", "")
	require.NoError(t, err)
	foreignParent := createRoundRobinAutomationRun(t, db, otherFactory, connections[0].OwnerUserID, uuid.New())
	require.NoError(t, db.Model(foreignParent).Update("parent_run_id", run.ID).Error)
	require.NoError(t, db.Model(child).Update("parent_run_id", foreignParent.ID).Error)
	_, err = models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, child.ID)
	require.ErrorIs(t, err, models.ErrSubscriptionTaskAssociation)
}

type subscriptionQueryCount struct {
	logger.Interface
	count int
}

func (q *subscriptionQueryCount) Trace(ctx context.Context, begin time.Time, query func() (string, int64), err error) {
	q.count++
	q.Interface.Trace(ctx, begin, query, err)
}

func TestRoundRobinExecutionUsesSavedTaskOwnerAndRejectsAmbiguousLinks(t *testing.T) {
	db, factory, connections, task := roundRobinRunFixture(t)
	run := createRoundRobinAutomationRun(t, db, factory, connections[0].OwnerUserID, task.ID)
	order, err := factory.CreateWorkOrder(db, "Existing task", "", nil, []uuid.UUID{connections[1].OwnerUserID}, nil)
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.FactoryPlanningSession{
		ID: uuid.New(), OrganizationID: factory.OrganizationID, FactoryID: factory.ID,
		Kind: models.PlanningSessionKindWorkOrderAnalysis, State: models.PlanningSessionStateRunning,
		CanvasID: &run.WorkflowID, CanvasRunID: &run.ID, DraftWorkOrderID: &order.ID,
	}).Error)
	owner, err := models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, connections[1].OwnerUserID, owner)
	reserved, err := models.ReserveFactoryCodexConnection(db, factory.OrganizationID, factory.ID, run.ID, task.ID, time.Now(), crypto.NewNoOpEncryptor())
	require.NoError(t, err)
	assert.Equal(t, connections[1].ID, reserved.ID)
	created, err := factory.CreateIntakeWorkOrder(db, "Created while executing another task", "", run.ID, nil)
	require.NoError(t, err)
	assignees, err := created.ListAssignees(db)
	require.NoError(t, err)
	require.Len(t, assignees, 1)
	assert.Equal(t, connections[0].OwnerUserID, assignees[0].UserID, "an existing-task run has no reserved turn to share")
	require.NoError(t, task.RequireSubscriptionLeaseContinuation(db))
	owner, err = models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, connections[1].OwnerUserID, owner)
	next := createRoundRobinAutomationRun(t, db, factory, connections[0].OwnerUserID, uuid.New())
	owner, err = models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, next.ID)
	require.NoError(t, err)
	assert.Equal(t, connections[1].OwnerUserID, owner, "only the new task consumes a turn")
	child, err := models.CreateCanvasRunInTransaction(db, run.WorkflowID, "trigger", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(child).Update("parent_run_id", run.ID).Error)
	other, err := factory.CreateWorkOrder(db, "Conflicting task", "", nil, []uuid.UUID{connections[2].OwnerUserID}, nil)
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.FactoryPlanningSession{
		ID: uuid.New(), OrganizationID: factory.OrganizationID, FactoryID: factory.ID,
		Kind: models.PlanningSessionKindWorkOrderAnalysis, State: models.PlanningSessionStateRunning,
		CanvasID: &child.WorkflowID, CanvasRunID: &child.ID, DraftWorkOrderID: &other.ID,
	}).Error)
	_, err = models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, child.ID)
	require.ErrorIs(t, err, models.ErrSubscriptionTaskAssociation)
	otherFactory, err := models.CreateFactory(db, factory.OrganizationID, support.RandomName("other"), "", "")
	require.NoError(t, err)
	_, err = otherFactory.CreateWorkOrder(db, "Invalid creator scope", "", nil, nil, &next.ID)
	require.NoError(t, err)
	_, err = models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, next.ID)
	require.ErrorIs(t, err, models.ErrSubscriptionTaskAssociation)
}

func roundRobinRunFixture(t *testing.T) (*gorm.DB, *models.Factory, []*models.FactoryCodexConnection, *models.RunnerTask) {
	t.Helper()
	db, first, task, _ := newReadyCodexConnection(t)
	factory, err := models.FindFactory(db, first.OrganizationID, support.CodexWorkspaceID(t, db, first.OrganizationID))
	require.NoError(t, err)
	connections := []*models.FactoryCodexConnection{first}
	for _, name := range []string{"Ben", "Chen"} {
		user := &models.User{ID: uuid.New(), OrganizationID: first.OrganizationID, Type: models.UserTypeHuman, Name: name}
		require.NoError(t, db.Create(user).Error)
		connection, err := models.CreateCodexConnection(db, first.OrganizationID, user.ID, time.Now())
		require.NoError(t, err)
		require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte(name)}).Error)
		connections = append(connections, connection)
	}
	ids := []string{connections[0].OwnerUserID.String(), connections[1].OwnerUserID.String(), connections[2].OwnerUserID.String()}
	mode, enabled := "round_robin", true
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &enabled, CodexAssignmentMode: &mode, CodexAssignmentMemberIDs: &ids}))
	return db, factory, connections, task
}

func createRoundRobinAutomationRun(t *testing.T, db *gorm.DB, factory *models.Factory, userID, runnerTaskID uuid.UUID) *models.CanvasRun {
	t.Helper()
	canvas, _ := support.CreateCanvas(t, factory.OrganizationID, userID, []models.CanvasNode{{NodeID: "trigger", Type: models.NodeTypeTrigger}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "trigger", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, "trigger", event.ID, event.ID)
	require.NoError(t, db.Model(execution).Updates(map[string]any{"run_id": run.ID, "configuration": datatypes.NewJSONType(map[string]any{"credentials": map[string]any{"source": "subscription"}})}).Error)
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, canvas.ID, "trigger", execution.ID, "task_id", runnerTaskID.String()))
	return run
}

func TestRoundRobinWorkersRetryLockedWorkspaceWithoutConsumingTurn(t *testing.T) {
	for _, operation := range []string{"create intake", "reserve taskless run"} {
		t.Run(operation, func(t *testing.T) {
			db, factory, connections, task := roundRobinRunFixture(t)
			run := createRoundRobinAutomationRun(t, db, factory, connections[0].OwnerUserID, task.ID)
			locked := db.Begin()
			require.NoError(t, locked.Error)
			defer locked.Rollback()
			require.NoError(t, factory.LockForUpdate(locked))
			attempt := func(tx *gorm.DB) error {
				if operation == "create intake" {
					_, err := factory.CreateIntakeWorkOrder(tx, "Created task", "", run.ID, nil)
					return err
				}
				_, err := models.ReserveFactoryCodexConnection(tx, factory.OrganizationID, factory.ID, run.ID, task.ID, time.Now(), crypto.NewNoOpEncryptor())
				return err
			}
			err := db.Transaction(func(tx *gorm.DB) error {
				// A blocking lock fails with a database timeout instead of a retryable busy error.
				if err := tx.Exec("SET LOCAL lock_timeout = '100ms'").Error; err != nil {
					return err
				}
				return attempt(tx)
			})
			var busy *models.CodexConnectionBusyError
			require.ErrorAs(t, err, &busy)
			require.NoError(t, locked.Rollback().Error)
			require.NoError(t, db.Transaction(attempt))
			if operation == "create intake" {
				orders, err := models.ListWorkOrdersBySourceRunIDs(db, factory.ID, []uuid.UUID{run.ID})
				require.NoError(t, err)
				require.Len(t, orders, 1)
				order := orders[run.ID]
				owners, err := order.ListAssignees(db)
				require.NoError(t, err)
				require.Len(t, owners, 1)
				assert.Equal(t, connections[0].OwnerUserID, owners[0].UserID)
				return
			}
			owner, err := models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, run.ID)
			require.NoError(t, err)
			assert.Equal(t, connections[0].OwnerUserID, owner)
		})
	}
}

func TestAssistantRunUsesTheTaskOwnerSubscription(t *testing.T) {
	db, factory, connections, task := roundRobinRunFixture(t)
	bind := func(run *models.CanvasRun, owners []uuid.UUID) {
		order, err := factory.CreateWorkOrder(db, "Chat about it", "", nil, owners, nil)
		require.NoError(t, err)
		chat, err := models.EnsureTaskChat(db, order)
		require.NoError(t, err)
		require.NoError(t, db.Model(chat).Update("canvas_run_id", run.ID).Error)
	}
	run := createRoundRobinAutomationRun(t, db, factory, connections[0].OwnerUserID, task.ID)
	bind(run, []uuid.UUID{connections[2].OwnerUserID})
	owner, err := models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, run.ID)
	require.NoError(t, err)
	assert.Equal(t, connections[2].OwnerUserID, owner)

	unassigned := createRoundRobinAutomationRun(t, db, factory, connections[0].OwnerUserID, uuid.New())
	bind(unassigned, []uuid.UUID{})
	owner, err = models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, unassigned.ID)
	require.NoError(t, err)
	assert.Equal(t, connections[0].OwnerUserID, owner, "the assigned task did not use a turn")

	off := false
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &off}))
	legacy := createRoundRobinAutomationRun(t, db, factory, connections[0].OwnerUserID, uuid.New())
	bind(legacy, []uuid.UUID{connections[1].OwnerUserID})
	owner, err = models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, legacy.ID)
	require.NoError(t, err)
	assert.Equal(t, connections[1].OwnerUserID, owner)
}

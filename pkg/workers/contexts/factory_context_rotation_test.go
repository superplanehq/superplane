package contexts

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestFactoryContextRoundRobinDuplicateDeliveriesConsumeOneTurn(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("rotation"), "", "")
	require.NoError(t, err)
	members := make([]string, 0, 3)
	for _, name := range []string{"Ana", "Ben", "Chen"} {
		user := &models.User{ID: uuid.New(), OrganizationID: factory.OrganizationID, Type: models.UserTypeHuman, Name: name}
		require.NoError(t, db.Create(user).Error)
		connection, err := models.CreateCodexConnection(db, factory.OrganizationID, user.ID, time.Now())
		require.NoError(t, err)
		require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
		members = append(members, user.ID.String())
	}
	subscription := true
	mode := models.FactoryCodexAssignmentModeRoundRobin
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription, CodexAssignmentMode: &mode, CodexAssignmentMemberIDs: &members}))
	prepare := func(number int) (*models.Canvas, *models.CanvasNodeExecution) {
		t.Helper()
		canvas, execution, run := setupFactoryAppExecutionWithPayload(t, r, factory.ID, map[string]any{
			"type": "github.issue",
			"data": map[string]any{"action": "opened", "issue": map[string]any{
				"html_url": fmt.Sprintf("https://github.com/acme/app/issues/%d", number),
				"title":    "An automatic task",
			}},
		})
		version, err := models.FindCanvasVersionInTransaction(db, canvas.ID, run.VersionID)
		require.NoError(t, err)
		version.Nodes = datatypes.JSONSlice[models.Node]{{
			ID: "create-work-order", Type: models.NodeTypeComponent,
			Ref:           models.NodeRef{Component: &models.ComponentRef{Name: "createWorkOrder"}},
			Configuration: map[string]any{"defaultOwnerId": members[2]},
		}}
		require.NoError(t, models.SaveCanvasVersionInTransaction(db, version))
		_, err = factory.CreateIntake(db, canvas.ID, models.FactoryIntakeSourceGitHubIssues)
		require.NoError(t, err)
		return canvas, execution
	}
	canvases := make([]*models.Canvas, 4)
	executions := make([]*models.CanvasNodeExecution, 4)
	for i := range canvases {
		canvases[i], executions[i] = prepare(11)
	}
	var workers sync.WaitGroup
	errors := make([]error, len(canvases))
	start := make(chan struct{})
	for i := range canvases {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			errors[i] = db.Transaction(func(tx *gorm.DB) error {
				_, _, err := NewFactoryContext(tx, canvases[i], executions[i]).CreateWorkOrder(core.WorkOrderParams{Title: "Concurrent issue"})
				return err
			})
		}()
	}
	close(start)
	workers.Wait()
	for _, err := range errors {
		require.NoError(t, err)
	}
	orders, err := factory.ListWorkOrders(db, models.ListFactoryWorkOrdersFilters{Limit: 100})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	require.Len(t, orders[0].Assignees, 1)
	assert.Equal(t, members[0], orders[0].Assignees[0].UserID.String())
	canvas, execution := prepare(12)
	var second *core.WorkOrder
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		second, _, err = NewFactoryContext(tx, canvas, execution).CreateWorkOrder(core.WorkOrderParams{Title: "Next issue"})
		return err
	}))
	stored, err := factory.FindWorkOrder(db, uuid.MustParse(second.ID))
	require.NoError(t, err)
	require.Len(t, stored.Assignees, 1)
	assert.Equal(t, members[1], stored.Assignees[0].UserID.String())
}

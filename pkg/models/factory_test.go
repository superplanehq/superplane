package models

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
)

func TestFactory_ListWorkOrders_UserID(t *testing.T) {
	require.NoError(t, database.TruncateTables())

	org, callerID, factoryModel := setupFactoryWithUser(t, "user-filter")
	otherUser := createOrgUser(t, org.ID, "user-filter-other")
	unassignedTrue := true
	db := database.Conn()

	assigneeOnly, err := factoryModel.CreateWorkOrder(db, "Assignee only", "", &otherUser.ID, []uuid.UUID{callerID}, nil)
	require.NoError(t, err)

	creatorOnly, err := factoryModel.CreateWorkOrder(db, "Creator only", "", &callerID, nil, nil)
	require.NoError(t, err)

	both, err := factoryModel.CreateWorkOrder(db, "Creator and assignee", "", &callerID, []uuid.UUID{callerID}, nil)
	require.NoError(t, err)

	_, err = factoryModel.CreateWorkOrder(db, "Other user only", "", &otherUser.ID, []uuid.UUID{otherUser.ID}, nil)
	require.NoError(t, err)

	otherUnassigned, err := factoryModel.CreateWorkOrder(db, "Other unassigned", "", &otherUser.ID, nil, nil)
	require.NoError(t, err)

	orders, err := factoryModel.ListWorkOrders(db, ListFactoryWorkOrdersFilters{UserID: &callerID, Limit: 10})
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{assigneeOnly.ID, creatorOnly.ID, both.ID}, workOrderIDs(orders))

	t.Run("assignee only before pagination", func(t *testing.T) {
		filters := ListFactoryWorkOrdersFilters{AssigneeID: &callerID, Limit: 1}
		page, err := factoryModel.ListWorkOrders(db, filters)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{both.ID}, workOrderIDs(page))
		filters.BeforeID = &both.ID
		page, err = factoryModel.ListWorkOrders(db, filters)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{assigneeOnly.ID}, workOrderIDs(page))
		count, err := factoryModel.CountWorkOrders(db, filters)
		require.NoError(t, err)
		assert.EqualValues(t, 2, count)
	})

	nobody, err := factoryModel.ListWorkOrders(db, ListFactoryWorkOrdersFilters{
		Unassigned: &unassignedTrue,
		Limit:      10,
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{creatorOnly.ID, otherUnassigned.ID}, workOrderIDs(nobody))

	userOrNobody, err := factoryModel.ListWorkOrders(db, ListFactoryWorkOrdersFilters{
		UserID:     &callerID,
		Unassigned: &unassignedTrue,
		Limit:      10,
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{assigneeOnly.ID, creatorOnly.ID, both.ID, otherUnassigned.ID}, workOrderIDs(userOrNobody))
}

func workOrderIDs(orders []FactoryWorkOrder) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(orders))
	for _, order := range orders {
		ids = append(ids, order.ID)
	}
	return ids
}

func TestFactory_ListWorkOrders_PagesByUpdatedAt(t *testing.T) {
	require.NoError(t, database.TruncateTables())

	_, callerID, factoryModel := setupFactoryWithUser(t, "page-orders")
	db := database.Conn()

	first, err := factoryModel.CreateWorkOrder(db, "Oldest update", "", &callerID, nil, nil)
	require.NoError(t, err)
	second, err := factoryModel.CreateWorkOrder(db, "Middle update", "", &callerID, nil, nil)
	require.NoError(t, err)
	third, err := factoryModel.CreateWorkOrder(db, "Newest update", "", &callerID, nil, nil)
	require.NoError(t, err)

	base := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Millisecond)
	require.NoError(t, db.Model(&FactoryWorkOrder{}).Where("id = ?", first.ID).UpdateColumn("updated_at", base).Error)
	require.NoError(t, db.Model(&FactoryWorkOrder{}).Where("id = ?", second.ID).UpdateColumn("updated_at", base.Add(time.Hour)).Error)
	require.NoError(t, db.Model(&FactoryWorkOrder{}).Where("id = ?", third.ID).UpdateColumn("updated_at", base.Add(2*time.Hour)).Error)

	page, err := factoryModel.ListWorkOrders(db, ListFactoryWorkOrdersFilters{Limit: 2})
	require.NoError(t, err)
	require.Len(t, page, 2)
	assert.Equal(t, []uuid.UUID{third.ID, second.ID}, []uuid.UUID{page[0].ID, page[1].ID})

	next, err := factoryModel.ListWorkOrders(db, ListFactoryWorkOrdersFilters{
		Limit:    2,
		BeforeID: &second.ID,
	})
	require.NoError(t, err)
	require.Len(t, next, 1)
	assert.Equal(t, first.ID, next[0].ID)
}

func TestFactory_ListWorkOrderSummaries_BoundsThePage(t *testing.T) {
	require.NoError(t, database.TruncateTables())

	_, callerID, factoryModel := setupFactoryWithUser(t, "summary-page")
	db := database.Conn()
	secret := strings.Repeat("secret-description ", 20)
	marked, err := factoryModel.CreateWorkOrder(db, "Marked", secret, &callerID, nil, nil)
	require.NoError(t, err)
	for i := 0; i < DefaultFactoryWorkOrderListLimit; i++ {
		_, err := factoryModel.CreateWorkOrder(db, "Extra", "", &callerID, nil, nil)
		require.NoError(t, err)
	}
	require.NoError(t, db.Model(&FactoryWorkOrder{}).Where("id = ?", marked.ID).UpdateColumn("updated_at", time.Now().UTC().Add(time.Hour)).Error)

	orders, err := factoryModel.ListWorkOrderSummaries(db, ListFactoryWorkOrdersFilters{Limit: 10000})
	require.NoError(t, err)
	require.Len(t, orders, DefaultFactoryWorkOrderListLimit)
	assert.Equal(t, marked.ID, orders[0].ID)
	assert.Equal(t, "Marked", orders[0].Title)
	assert.Empty(t, orders[0].Description)

	stored, err := factoryModel.FindWorkOrder(db, marked.ID)
	require.NoError(t, err)
	assert.Equal(t, secret, stored.Description)
}

func TestFactory_ListWorkOrders_UsesDefaultLimit(t *testing.T) {
	require.NoError(t, database.TruncateTables())

	_, callerID, factoryModel := setupFactoryWithUser(t, "default-limit")
	db := database.Conn()
	created, err := factoryModel.CreateWorkOrder(db, "Default page", "", &callerID, nil, nil)
	require.NoError(t, err)

	orders, err := factoryModel.ListWorkOrders(db, ListFactoryWorkOrdersFilters{})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, created.ID, orders[0].ID)
}

func TestFactory_CountWorkOrders(t *testing.T) {
	require.NoError(t, database.TruncateTables())

	org, callerID, factoryModel := setupFactoryWithUser(t, "count-orders")
	otherUser := createOrgUser(t, org.ID, "count-orders-other")
	db := database.Conn()

	_, err := factoryModel.CreateWorkOrder(db, "Order 1", "", &callerID, nil, nil)
	require.NoError(t, err)
	order2, err := factoryModel.CreateWorkOrder(db, "Order 2", "", &otherUser.ID, nil, nil)
	require.NoError(t, err)
	_, err = order2.UpdateStatus(db, FactoryWorkOrderStatusUpdate{ToState: FactoryWorkOrderStateOpen})
	require.NoError(t, err)

	total, err := factoryModel.CountWorkOrders(db, ListFactoryWorkOrdersFilters{})
	require.NoError(t, err)
	assert.Equal(t, int64(2), total)

	drafts, err := factoryModel.CountWorkOrders(db, ListFactoryWorkOrdersFilters{States: []string{FactoryWorkOrderStateDraft}})
	require.NoError(t, err)
	assert.Equal(t, int64(1), drafts)

	mine, err := factoryModel.CountWorkOrders(db, ListFactoryWorkOrdersFilters{UserID: &callerID})
	require.NoError(t, err)
	assert.Equal(t, int64(1), mine)
}

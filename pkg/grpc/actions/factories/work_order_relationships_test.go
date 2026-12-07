package factories

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
)

func TestWorkOrderRelationships(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	org := r.Organization.ID.String()
	f, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("workspace"), "", "")
	require.NoError(t, err)
	create := func(title, parent string) *pb.WorkOrder {
		t.Helper()
		createTask := CreateWorkOrder
		if parent != "" {
			createTask = CreateWorkOrderSubtask
		}
		got, err := createTask(ctx, org, &pb.CreateWorkOrderRequest{FactoryId: f.ID.String(), Title: title, ParentOrderId: parent})
		require.NoError(t, err)
		return got.Order
	}
	parent := create("Deployment status", "")
	api := create("API endpoint", parent.Key)
	ui := create("Frontend", "")
	edit := func(task, relation, other string, remove bool) (*pb.UpdateWorkOrderRelationshipResponse, error) {
		return UpdateWorkOrderRelationship(ctx, org, &pb.UpdateWorkOrderRelationshipRequest{
			FactoryId: f.ID.String(), OrderId: task, Relationship: relation, RelatedOrderId: other, Remove: remove,
		})
	}

	for range 2 {
		got, err := edit(parent.Id, "child", ui.Id, false)
		require.NoError(t, err)
		require.Len(t, got.Relationships.Children, 2)
	}
	got, err := edit(api.Id, "blocking", ui.Id, false)
	require.NoError(t, err)
	require.Equal(t, ui.Id, got.Relationships.Blocking[0].Id)
	read, err := DescribeWorkOrder(ctx, org, &pb.DescribeWorkOrderRequest{FactoryId: f.ID.String(), OrderId: ui.Key})
	require.NoError(t, err)
	require.Equal(t, parent.Id, read.Order.Relationships.Parent.Id)
	require.Equal(t, api.Id, read.Order.Relationships.BlockedBy[0].Id)
	require.EqualValues(t, 1, read.Order.GetRelationshipSummary().GetOpenBlockerCount())

	record, err := f.FindWorkOrderByRef(db, api.Key)
	require.NoError(t, err)
	_, err = record.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)
	_, err = record.Close(db, models.FactoryWorkOrderResultCompleted, &r.User)
	require.NoError(t, err)
	board, err := ListWorkOrders(ctx, org, &pb.ListWorkOrdersRequest{FactoryId: f.ID.String()})
	require.NoError(t, err)
	for _, item := range board.Orders {
		switch item.Id {
		case parent.Id:
			require.EqualValues(t, 2, item.GetRelationshipSummary().GetSubtaskCount())
			require.EqualValues(t, 1, item.GetRelationshipSummary().GetCompletedSubtaskCount())
		case ui.Id:
			require.Zero(t, item.GetRelationshipSummary().GetOpenBlockerCount())
		}
	}

	// A failed attach cannot silently replace the user's current parent.
	_, err = edit(ui.Id, "parent", api.Id, false)
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	_, err = edit(parent.Id, "parent", ui.Id, false)
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))

	foreign, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("other"), "", "")
	require.NoError(t, err)
	other, err := foreign.CreateWorkOrder(db, "Elsewhere", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = edit(ui.Id, "blocked_by", other.ID.String(), false)
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))
	for range 2 {
		got, err = edit(ui.Id, "blocked_by", api.Id, true)
		require.NoError(t, err)
		require.Empty(t, got.Relationships.BlockedBy)
		require.Equal(t, parent.Id, got.Relationships.Parent.Id)
	}

	// Two users can independently add edges which together would form a cycle.
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 2)
	for _, edge := range [][2]string{{ui.Id, api.Id}, {api.Id, ui.Id}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := edit(edge[0], "blocked_by", edge[1], false)
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	var outcomes []codes.Code
	for err := range errs {
		outcomes = append(outcomes, grpcerrors.Code(err))
	}
	require.ElementsMatch(t, []codes.Code{codes.OK, codes.InvalidArgument}, outcomes)

	// Legacy archives store "rejected". A related task must reflect that
	// its detail is unavailable, while the link can still be removed.
	parentRecord, err := f.FindWorkOrderByRef(db, parent.Key)
	require.NoError(t, err)
	_, err = parentRecord.Close(db, models.FactoryWorkOrderResultRejected, &r.User)
	require.NoError(t, err)
	read, err = DescribeWorkOrder(ctx, org, &pb.DescribeWorkOrderRequest{FactoryId: f.ID.String(), OrderId: ui.Key})
	require.NoError(t, err)
	require.Equal(t, pb.WorkOrder_RESULT_ARCHIVED, read.Order.Relationships.Parent.Result)
	got, err = edit(ui.Id, "parent", parent.Id, true)
	require.NoError(t, err)
	require.Nil(t, got.Relationships.Parent)
}

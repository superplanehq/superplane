package factories

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
)

func TestTaskLabels(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(ctx)
	org := r.Organization.ID.String()
	f, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	id := f.ID.String()
	create := func(names ...string) *pb.WorkOrder {
		resp, err := CreateWorkOrder(ctx, org, &pb.CreateWorkOrderRequest{FactoryId: id, Title: "Update dependencies", Labels: names})
		require.NoError(t, err)
		return resp.Order
	}
	first := create("  Security ", "SECURITY", "dependency    update")
	require.Len(t, first.Labels, 2)
	require.Equal(t, "dependency update", first.Labels[0].Name)
	require.Equal(t, "Security", first.Labels[1].Name)
	second := create("security")
	require.Equal(t, first.Labels[1].Id, second.Labels[0].Id)
	create()
	page, err := ListWorkOrders(ctx, org, &pb.ListWorkOrdersRequest{FactoryId: id, LabelIds: []string{first.Labels[0].Id, first.Labels[1].Id}, Limit: 1})
	require.NoError(t, err)
	require.EqualValues(t, 2, page.TotalCount)
	require.True(t, page.HasNextPage)
	require.Equal(t, second.Id, page.Orders[0].Id)
	require.Equal(t, "Security", page.Orders[0].Labels[0].Name)
	page, err = ListWorkOrders(ctx, org, &pb.ListWorkOrdersRequest{FactoryId: id, LabelNames: []string{"SECURITY", "unknown"}, BeforeId: second.Id})
	require.NoError(t, err)
	require.Len(t, page.Orders, 1)
	require.Equal(t, first.Id, page.Orders[0].Id)
	edit := func(add, remove []string) (*pb.UpdateWorkOrderLabelsResponse, error) {
		return UpdateWorkOrderLabels(ctx, org, &pb.UpdateWorkOrderLabelsRequest{FactoryId: id, OrderId: first.Key, Add: add, Remove: remove})
	}
	for _, names := range [][]string{nil, {"  "}, {"new", "bad\nname"}, {strings.Repeat("a", 65)}} {
		_, err = edit(names, nil)
		require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	}
	_, err = edit([]string{"new"}, []string{"NEW"})
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	updated, err := edit([]string{"SECURITY"}, []string{"unknown"})
	require.NoError(t, err)
	require.Empty(t, updated.Added)
	require.Empty(t, updated.Removed)
	require.EqualValues(t, 1, updated.Order.LabelsRevision)
	updated, err = edit(nil, []string{"security", "dependency update"})
	require.NoError(t, err)
	require.Len(t, updated.Removed, 2)
	require.Empty(t, updated.Order.Labels)
	require.EqualValues(t, 2, updated.Order.LabelsRevision)
	require.True(t, first.UpdatedAt.AsTime().Equal(updated.Order.UpdatedAt.AsTime()))
	catalog, err := ListTaskLabels(ctx, org, &pb.ListTaskLabelsRequest{FactoryId: id, Limit: 1})
	require.NoError(t, err)
	require.EqualValues(t, 2, catalog.TotalCount)
	require.Len(t, catalog.Labels, 1)
	lookup := &pb.ListTaskLabelsRequest{FactoryId: id, LabelId: first.Labels[1].Id}
	catalog, err = ListTaskLabels(ctx, org, lookup)
	require.NoError(t, err)
	require.EqualValues(t, 1, catalog.TotalCount)
	require.Len(t, catalog.Labels, 1)
	require.Equal(t, lookup.LabelId, catalog.Labels[0].Id)
	other, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	lookup.FactoryId = other.ID.String()
	catalog, err = ListTaskLabels(ctx, org, lookup)
	require.NoError(t, err)
	require.Empty(t, catalog.Labels)
	_, err = UpdateWorkOrderLabels(ctx, org, &pb.UpdateWorkOrderLabelsRequest{
		FactoryId: other.ID.String(), OrderId: second.Id, Remove: []string{"security"},
	})
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))
	order, err := f.FindWorkOrderByRef(db, first.Id)
	require.NoError(t, err)
	events, err := order.ListEvents(db, 0, nil)
	require.NoError(t, err)
	changes := 0
	for _, event := range events {
		if event.Type != factory.EventTypeOrderLabelsUpdated {
			continue
		}
		changes++
		var change factory.WorkOrderLabelsUpdated
		require.NoError(t, json.Unmarshal(event.Data, &change))
		require.Equal(t, r.User, change.User.ID)
		require.Equal(t, 2, len(change.Added)+len(change.Removed))
	}
	require.Equal(t, 2, changes)
}

func TestDeleteTaskLabel(t *testing.T) {
	r := support.Setup(t)
	org := r.Organization.ID
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	f, err := models.CreateFactory(database.DB(ctx), org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	created, err := CreateWorkOrder(ctx, org.String(), &pb.CreateWorkOrderRequest{
		FactoryId: f.ID.String(), Title: "Investigate", Labels: []string{"Security"},
	})
	require.NoError(t, err)

	req := &pb.DeleteTaskLabelRequest{FactoryId: f.ID.String(), LabelId: "Security"}
	_, err = DeleteTaskLabel(ctx, org.String(), req)
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	req.LabelId = created.Order.Labels[0].Id
	_, err = DeleteTaskLabel(t.Context(), org.String(), req)
	require.Equal(t, codes.Unauthenticated, grpcerrors.Code(err))

	_, err = DeleteTaskLabel(ctx, org.String(), req)
	require.NoError(t, err)
	catalog, err := ListTaskLabels(ctx, org.String(), &pb.ListTaskLabelsRequest{FactoryId: req.FactoryId})
	require.NoError(t, err)
	require.Empty(t, catalog.Labels)
	task, err := DescribeWorkOrder(ctx, org.String(), &pb.DescribeWorkOrderRequest{FactoryId: req.FactoryId, OrderId: created.Order.Id})
	require.NoError(t, err)
	require.Empty(t, task.Order.Labels)
	_, err = DeleteTaskLabel(ctx, org.String(), req)
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))
}

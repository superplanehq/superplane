package grpc

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/actions"
	"github.com/superplanehq/superplane/test/support"
)

func TestListActionsScopesCursorToEnabledOrganizations(t *testing.T) {
	r := support.Setup(t)
	service := NewActionService(r.Registry)
	listsCursor := func(ctx context.Context) bool {
		t.Helper()
		response, err := service.ListActions(ctx, &pb.ListActionsRequest{})
		require.NoError(t, err)
		return slices.ContainsFunc(response.Actions, func(action *pb.Action) bool { return action.Name == models.CursorRunnerComponent })
	}
	ctx := organizationContext(r.Organization.ID.String(), r.User.String())
	require.False(t, listsCursor(ctx))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureCursorAgent))
	require.True(t, listsCursor(ctx))
	require.False(t, listsCursor(t.Context()))
}

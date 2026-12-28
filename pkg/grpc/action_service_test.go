package grpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/components/runner/claude"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/actions"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/metadata"
)

func TestActionCatalogShowsClaudeSubscriptionsInOrganizationScope(t *testing.T) {
	r := support.Setup(t)
	support.SetHostedDefaultModel(t, "sonnet")
	service := NewActionService(r.Registry)
	check := func(ctx context.Context, want []string) {
		t.Helper()
		detail, err := service.DescribeAction(ctx, &pb.DescribeActionRequest{Name: claude.ComponentName})
		require.NoError(t, err)
		assert.ElementsMatch(t, want, credentialSources(detail.Action))
		list, err := service.ListActions(ctx, &pb.ListActionsRequest{})
		require.NoError(t, err)
		for _, action := range list.Actions {
			if action.Name == claude.ComponentName {
				assert.ElementsMatch(t, want, credentialSources(action))
				return
			}
		}
		t.Fatal("Run Claude Code is missing from the action catalog")
	}
	check(t.Context(), []string{"secret", "integration"})
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-organization-id", r.Organization.ID.String()))
	check(ctx, []string{"secret", "integration", "subscription"})
}

func credentialSources(action *pb.Action) []string {
	var values []string
	for _, field := range action.Configuration {
		if field.Name != "credentials" {
			continue
		}
		for _, child := range field.GetTypeOptions().GetObject().GetSchema() {
			if child.Name == "source" {
				for _, option := range child.GetTypeOptions().GetSelect().GetOptions() {
					values = append(values, option.Value)
				}
			}
		}
	}
	return values
}

func TestActionCatalogTaskLabels(t *testing.T) {
	r := support.Setup(t)
	service := NewActionService(r.Registry)
	hasLabels := func(ctx context.Context) bool {
		t.Helper()
		detail, err := service.DescribeAction(ctx, &pb.DescribeActionRequest{Name: factory.ComponentName})
		require.NoError(t, err)
		for _, field := range detail.Action.Configuration {
			if field.Name == "labels" {
				return true
			}
		}
		return false
	}
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-organization-id", r.Organization.ID.String()))
	assert.False(t, hasLabels(ctx))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryTaskLabels))
	assert.True(t, hasLabels(ctx))
	assert.False(t, hasLabels(t.Context()))
}

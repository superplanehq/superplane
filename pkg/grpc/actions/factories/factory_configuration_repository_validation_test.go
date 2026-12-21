package factories

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"gopkg.in/yaml.v3"
)

func TestFactoryConfigurationRejectsCurrentSelectionsBeforeWrites(t *testing.T) {
	f := newConfigurationFixture(t)
	db := database.DB(t.Context())
	config := f.factory.OnboardingConfigValue()
	created, err := CreateFactoryPRFeedbackHandler(f.ctx, testIntakeDependencies(f.r), f.factory.OrganizationID.String(), &pb.CreateFactoryPRFeedbackHandlerRequest{
		FactoryId: f.factory.ID.String(), Name: "Selected checks", Source: pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS,
		Settings: &pb.FactoryPRFeedbackHandler_Settings{Checks: &pb.FactoryPRFeedbackHandler_CheckSettings{
			Names: []string{"lint"}, RunnerIntegrationIds: []string{config.VCSIntegrationID},
		}},
	})
	require.NoError(t, err)
	original := f.export(t)
	unchanged := f.plan(t, original)
	require.Empty(t, unchanged.Diagnostics)
	require.Empty(t, unchanged.Changes)
	before := configurationResourceCounts(t)
	integration := integrationName(t, f.factory.OrganizationID, config.VCSIntegrationID)
	repositories := map[string]any{
		"binding":            map[string]string{"integration_name": integration},
		"primary":            map[string]string{"repository": config.AppRepository, "ref": config.DefaultBranch},
		"backlog_repository": config.BacklogRepository,
	}
	for _, tc := range []struct {
		field    string
		value    any
		settings string
	}{
		{"repositories", repositories, "workspace settings"},
		{"binding.integration_name", integration, "workspace settings"},
		{"binding.integration_id", config.VCSIntegrationID, "workspace settings"},
		{"binding.resource_id", created.Handler.GetSettings().GetSubject().GetRepository(), "settings"},
		{"with.pr_feedback.runner_integration_ids", created.Handler.GetSettings().GetChecks().GetRunnerIntegrationIds(), "PR checks settings"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			bundle := proto.Clone(original).(*pb.FactoryConfigurationBundle)
			var manifest map[string]any
			require.NoError(t, yaml.Unmarshal([]byte(bundle.Files[0].Content), &manifest))
			manifest["name"] = "Must not apply"
			expected := tc.field
			if tc.field == "repositories" {
				manifest[tc.field] = tc.value
			} else {
				for i, stage := range manifest["stages"].([]any) {
					for j, entry := range stage.(map[string]any)["automations"].([]any) {
						automation := entry.(map[string]any)
						if automation["uses"] != "@superplane/pr-checks" {
							continue
						}
						if tc.field == "with.pr_feedback.runner_integration_ids" {
							automation["with"] = map[string]any{"pr_feedback": map[string]any{"runner_integration_ids": tc.value}}
						} else {
							automation["binding"] = map[string]any{tc.field[len("binding."):]: tc.value}
						}
						expected = fmt.Sprintf("stages[%d].automations[%d].%s", i, j, tc.field)
					}
				}
			}
			data, err := yaml.Marshal(manifest)
			require.NoError(t, err)
			bundle.Files[0].Content = string(data)
			plan := f.plan(t, bundle)
			require.Len(t, plan.Diagnostics, 1)
			require.Equal(t, expected, plan.Diagnostics[0].Field)
			require.Contains(t, plan.Diagnostics[0].Message, tc.settings)
			require.Empty(t, plan.BaseStateToken)
			_, err = f.apply(bundle, unchanged.BaseStateToken)
			require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
			require.Equal(t, before, configurationResourceCounts(t))
			factory, err := models.FindFactory(db, f.factory.OrganizationID, f.factory.ID)
			require.NoError(t, err)
			require.Equal(t, f.factory.Name, factory.Name)
		})
	}
}

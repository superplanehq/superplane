package factories

import (
	"slices"
	"testing"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestCustomAutomationLaunchSelectsTheConnectedContext(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contexts []string
		schedule bool
	}{
		{"task", []string{"task"}, false},
		{"workspace", []string{"workspace"}, false},
		{"dual", []string{"workspace", "task"}, false},
		{"task and schedule", []string{"task"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			factory := seedHandOffFactory(t, r, db)
			integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
			agentID := createReadyOnboardingIntegration(t, r.Organization.ID, "claude")
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID, AgentIntegrationID: &agentID}))
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureOrganizationBYOK))
			_, err := models.UpsertOrganizationBYOKModelAllowlist(db, r.Organization.ID, models.UsageProviderAnthropic, []string{"claude-opus-5-5"})
			require.NoError(t, err)
			ctx, deps := onboardingContext(r), onboardingDeps(r)
			triggers := []*pb.FactoryCustomAutomation_StartTrigger{{StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL, RunContext: tc.contexts}}
			if tc.schedule {
				triggers = append(triggers, &pb.FactoryCustomAutomation_StartTrigger{
					StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED,
					Schedule:  &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *"}, RunContext: []string{"workspace"},
				})
			}
			created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), Name: "Launch contexts", ColumnKey: models.CanvasColumnKeyBacklog,
				Settings: &pb.FactoryCustomAutomation_Settings{
					Triggers: triggers, Agent: &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
					Steps: []*pb.FactoryCustomAutomation_Step{{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "true"}},
				},
			})
			require.NoError(t, err)
			canvasID := uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId())
			canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, canvasID)
			require.NoError(t, err)
			version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
			require.NoError(t, err)
			// A saved canvas can retain an old entry that no longer reaches its runner.
			deadEntries := []models.Node{
				{ID: "old-task-entry", Type: models.NodeTypeTrigger, Ref: models.NodeRef{Trigger: &models.TriggerRef{Name: "onWorkOrder"}}, Metadata: map[string]any{models.FactoryAppTemplateMetadataKey: map[string]any{"id": models.FactoryAppTemplateCustomAutomationID, "startMode": "manual"}}},
				{ID: "dead-end", Type: models.NodeTypeComponent, Ref: models.NodeRef{Component: &models.ComponentRef{Name: "noop"}}},
			}
			for _, node := range deadEntries {
				require.NoError(t, db.Create(&models.CanvasNode{
					WorkflowID: canvasID, NodeID: node.ID, Type: node.Type, State: models.CanvasNodeStateReady,
					Ref: datatypes.NewJSONType(node.Ref), Metadata: datatypes.NewJSONType(node.Metadata),
				}).Error)
			}
			version.Nodes = append(deadEntries, version.Nodes...)
			version.Edges = append(version.Edges, models.Edge{SourceID: "old-task-entry", TargetID: "dead-end", Channel: "default"})
			require.NoError(t, db.Save(version).Error)
			order, err := factory.CreateWorkOrder(db, "Run this task", "", &r.User, nil, nil)
			require.NoError(t, err)
			order.Repository, order.DefaultBranch = github.Ptr("acme/task-repo"), github.Ptr("task-branch")
			require.NoError(t, db.Save(order).Error)
			for _, reversed := range []bool{false, true} {
				if reversed {
					slices.Reverse(version.Nodes)
					require.NoError(t, db.Save(version).Error)
				}
				for _, taskLaunch := range []bool{true, false} {
					request := &pb.RunFactoryCustomAutomationRequest{FactoryId: factory.ID.String(), AutomationId: canvasID.String()}
					if taskLaunch {
						request.WorkOrderId = order.ID.String()
					}
					started, err := RunFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), request)
					allowed := slices.Contains(tc.contexts, "workspace") || tc.schedule
					if taskLaunch {
						allowed = slices.Contains(tc.contexts, "task")
					}
					if !allowed {
						require.Error(t, err)
						continue
					}
					require.NoError(t, err)
					event, err := models.FindCanvasEventForCanvas(db, canvasID, uuid.MustParse(started.EventId))
					require.NoError(t, err)
					payload := models.RootEventSourcePayload(event.Data.Data()).(map[string]any)
					if taskLaunch {
						require.Equal(t, order.ID.String(), payload["workOrder"].(map[string]any)["id"])
						require.Equal(t, customAutomationTaskTriggerID, event.NodeID)
					} else {
						require.NotContains(t, payload, "workOrder")
						if slices.Contains(tc.contexts, "workspace") {
							require.Equal(t, columnStartTriggerID(version), event.NodeID)
						} else {
							require.Equal(t, scheduledCustomAutomationTriggerID(version), event.NodeID)
						}
					}
					runner := customAutomationAgentForRunner(version.Nodes, customAutomationRunnerID)
					require.NotNil(t, runner)
					action, err := r.Registry.GetAction(runner.ComponentName())
					require.NoError(t, err)
					configuration, err := contexts.NewNodeConfigurationBuilder(db, canvasID).
						WithRunID(uuid.MustParse(started.RunId)).WithNodeID(runner.ID).
						WithRootEvent(&event.ID).WithIncomingEventID(&event.ID).
						WithConfigurationFields(action.Configuration()).Build(runner.Configuration)
					require.NoError(t, err)
					env := environmentVars(t, configuration["environment"])
					if taskLaunch {
						require.Equal(t, "acme/task-repo", env["REPO"])
						require.Equal(t, "task-branch", env["BASE"])
					} else {
						require.Equal(t, "acme/app", env["REPO"])
						require.Equal(t, "main", env["BASE"])
					}
				}
			}
			runs, err := order.ListRuns(db)
			require.NoError(t, err)
			if slices.Contains(tc.contexts, "task") {
				require.Len(t, runs, 2, "each task click starts one associated run")
			} else {
				require.Empty(t, runs)
			}
		})
	}
}

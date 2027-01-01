package factories

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases/changesets"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

func UpdateFactoryPRFeedbackHandler(
	ctx context.Context,
	deps PRFeedbackDependencies,
	organizationID string,
	req *pb.UpdateFactoryPRFeedbackHandlerRequest,
) (*pb.UpdateFactoryPRFeedbackHandlerResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory PR feedback handler")
	}

	handlerID, err := parsePRFeedbackHandlerID(req.GetHandlerId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory PR feedback handler")
	}

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory PR feedback handler")
	}

	handler, err := factory.FindPRFeedbackHandler(db, handlerID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory PR feedback handler")
	}

	canvas, err := models.FindCanvasInTransaction(db, orgID, handler.CanvasID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory PR feedback handler")
	}

	if req.Settings != nil {
		if err := applyPRFeedbackSettings(ctx, deps, db, handler, canvas, req.GetSettings()); err != nil {
			return nil, err
		}
	}

	if req.Name != nil {
		name := strings.TrimSpace(req.GetName())
		if name == "" {
			return nil, factoryErrorToStatus(invalidArgument("handler name cannot be empty"), "failed to update factory PR feedback handler")
		}
		if _, err := canvases.UpdateCanvas(ctx, db, canvas, &name, nil, deps.Registry); err != nil {
			return nil, err
		}
	}

	handler, err = factory.FindPRFeedbackHandler(db, handlerID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory PR feedback handler")
	}

	specs, err := models.FindLiveCanvasSpecsByCanvasIDs(db, []uuid.UUID{handler.CanvasID})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory PR feedback handler")
	}

	return &pb.UpdateFactoryPRFeedbackHandlerResponse{
		Handler: serializeFactoryPRFeedbackHandler(db, orgID, handler, specs[handler.CanvasID]),
	}, nil
}

func applyPRFeedbackSettings(
	ctx context.Context,
	deps PRFeedbackDependencies,
	db *gorm.DB,
	handler *models.FactoryPRFeedbackHandler,
	canvas *models.Canvas,
	settings *pb.FactoryPRFeedbackHandler_Settings,
) error {
	userID, ok := authentication.GetUserIdFromMetadata(ctx)
	if !ok {
		return grpcerrors.Unauthenticated(nil, "user not authenticated")
	}

	err := db.Transaction(func(tx *gorm.DB) error {
		liveVersion, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
		if err != nil {
			return err
		}

		spec := models.LiveCanvasSpec{Nodes: liveVersion.Nodes, Edges: liveVersion.Edges}
		graph := resolvePRFeedbackGraph(spec)
		if strings.TrimSpace(settings.GetSubject().GetRepository()) == "" {
			return invalidArgument("repository cannot be empty")
		}
		updated := parsePRFeedbackSettings(prFeedbackSettingsFromGraph(graph, spec), settings)
		if handler.MaximumAttempts != nil {
			updated.MaximumAttempts = *handler.MaximumAttempts
			if settings.GetChecks() != nil && settings.GetChecks().MaximumAttempts != nil {
				updated.MaximumAttempts = int(settings.GetChecks().GetMaximumAttempts())
			}
		}
		if err := validatePRFeedbackSettingsForSource(tx, canvas.OrganizationID, handler.Source, updated, settings); err != nil {
			return err
		}
		if err := resolveRunnerIntegrationNames(tx, canvas.OrganizationID, &updated); err != nil {
			return err
		}

		triggerIDs := map[string]bool{}
		for _, nodeID := range graph.triggerNodeIDs() {
			if nodeID != "" {
				triggerIDs[nodeID] = true
			}
		}
		if len(triggerIDs) == 0 {
			return invalidArgument("PR feedback automation has no GitHub triggers to update")
		}

		runnerIDs := map[string]bool{graph.RunnerNodeID: true}
		if !graph.isChecks() {
			runnerIDs = graph.discussionRunnerNodeIDs(spec)
		}
		factory, err := models.FindFactory(tx, canvas.OrganizationID, handler.FactoryID)
		if err != nil {
			return err
		}
		savedBinding, err := factoryConfigurationSavedBinding(tx, canvas)
		if err != nil {
			return err
		}
		binding, err := resolveInstalledPRFeedbackBinding(tx, factory, updated.Repository, savedBinding)
		if err != nil {
			return err
		}
		runnerEnvironmentFrom := prFeedbackEnvironmentFrom(binding, updated.RunnerIntegrationNames)
		independentDiscussionFlows := graph.hasIndependentDiscussionFlows(spec)
		reviewFlow, _ := resolvePRFeedbackDiscussionFlow(spec, graph.ReviewTriggerNodeID)
		provider := ""
		if factory != nil {
			provider = factory.OnboardingConfigValue().EffectiveVCSProvider()
		}

		nodes := slices.Clone(liveVersion.Nodes)
		for i := range nodes {
			if triggerIDs[nodes[i].ID] {
				configuration := maps.Clone(nodes[i].Configuration)
				if configuration == nil {
					configuration = map[string]any{}
				}
				if !prFeedbackWorkspaceScope(configuration) {
					configuration["repository"] = updated.Repository
				}
				if !graph.isChecks() {
					configuration["contentFilter"] = updated.Mention
					configuration["ignoreBots"] = updated.IgnoreBots
					configuration["allowedBots"] = allowedBotsNodeValue(updated.AllowedBots)
					configuration["addressAllBots"] = updated.AddressAllBots
					if nodes[i].ID == graph.ReviewTriggerNodeID && graph.ReplyTriggerNodeID != "" {
						configuration["commentScope"] = prFeedbackCommentScopeTopLevel
					}
				}
				nodes[i].Configuration = configuration
				continue
			}
			if nodes[i].ID == graph.WaitChecksNodeID {
				configuration := maps.Clone(nodes[i].Configuration)
				if configuration == nil {
					configuration = map[string]any{}
				}
				if !prFeedbackWorkspaceScope(configuration) {
					configuration["repository"] = updated.Repository
				}
				// ponytail: wait nodes name required builds per provider
				delete(configuration, "checkNames")
				delete(configuration, "buildKeys")
				configuration[prFeedbackWaitNamesKey(factory)] = checkNamesNodeValue(updated.CheckNames)
				nodes[i].Configuration = configuration
				continue
			}
			if runnerIDs[nodes[i].ID] {
				configuration := maps.Clone(nodes[i].Configuration)
				if configuration == nil {
					configuration = map[string]any{}
				}
				configuration["environmentFrom"] = runnerEnvironmentFrom
				if !graph.isChecks() {
					refreshDiscussionRunnerPrompt(configuration, prFeedbackBuildRequest{
						PublishCheck:         updated.PublishCheck,
						Mention:              updated.Mention,
						AddressAllBots:       updated.AddressAllBots,
						FixSuperPlaneReviews: updated.FixSuperPlaneReviews && nodes[i].ID == reviewFlow.RunnerNodeID,
						VCSProvider:          provider,
					})
				}
				if provider == models.ProviderBitbucket {
					refreshBitbucketRunnerSteps(configuration, graph.isChecks())
				}
				nodes[i].Configuration = configuration
				continue
			}
			if nodes[i].ID == graph.PauseFixesNodeID {
				configuration := maps.Clone(nodes[i].Configuration)
				if configuration == nil {
					configuration = map[string]any{}
				}
				configuration["title"] = prFeedbackChecksLimitDescriptionExpression(updated.MaximumAttempts)
				delete(configuration, "description")
				nodes[i].Configuration = configuration
				continue
			}
			if graph.isChecks() {
				if title, description, ok := prFeedbackChecksActivityExpressionsFor(nodes[i].ID, provider); ok {
					configuration := maps.Clone(nodes[i].Configuration)
					if configuration == nil {
						configuration = map[string]any{}
					}
					configuration["title"] = title
					if description == "" {
						delete(configuration, "description")
					} else {
						configuration["description"] = description
					}
					nodes[i].Configuration = configuration
					continue
				}
			}
			if nodes[i].ID != graph.ActivityNodeID && nodes[i].ComponentName() != prFeedbackActivityComponent {
				continue
			}
			configuration := maps.Clone(nodes[i].Configuration)
			if configuration == nil {
				configuration = map[string]any{}
			}
			if !graph.isChecks() && independentDiscussionFlows {
				title, description, ok := prFeedbackDiscussionActivityExpressions(nodes[i].ID, provider)
				if !ok {
					nodes[i].Configuration = configuration
					continue
				}
				configuration["title"] = title
				configuration["description"] = description
			}
			nodes[i].Configuration = configuration
		}

		if handler.Source == models.FactoryPRFeedbackHandlerSourcePullRequestChecks {
			if err := handler.SetMaximumAttempts(tx, updated.MaximumAttempts); err != nil {
				return err
			}
		}

		nodes = ensurePRFeedbackConcurrency(nodes)

		if err := canvases.PublishGeneratedCanvasNodes(
			ctx,
			tx,
			canvas,
			uuid.MustParse(userID),
			"Update PR feedback settings",
			nodes,
			slices.Clone(liveVersion.Edges),
			changesets.CanvasPublisherOptions{
				Registry:       deps.automationRegistry(),
				OrgID:          canvas.OrganizationID,
				Encryptor:      deps.Encryptor,
				AuthService:    deps.AuthService,
				WebhookBaseURL: deps.WebhookBaseURL,
			},
		); err != nil {
			return err
		}

		return handler.Touch(tx)
	})
	if err != nil {
		if _, _, ok := grpcerrors.HandlerStatus(err); ok {
			return err
		}
		return factoryErrorToStatus(err, "failed to update factory PR feedback handler")
	}

	return nil
}

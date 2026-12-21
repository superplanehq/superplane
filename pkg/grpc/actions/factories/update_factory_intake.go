package factories

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases/changesets"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

func UpdateFactoryIntake(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.UpdateFactoryIntakeRequest,
) (*pb.UpdateFactoryIntakeResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory intake")
	}

	intakeID, err := parseIntakeID(req.GetIntakeId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory intake")
	}

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory intake")
	}

	intake, err := factory.FindIntake(db, intakeID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory intake")
	}

	canvas, err := models.FindCanvasInTransaction(db, orgID, intake.CanvasID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory intake")
	}

	name, err := parseUpdatedIntakeName(req.Name)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory intake")
	}
	if err := validateIntakePause(intake.Source, req.Paused); err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory intake")
	}

	binding, err := resolveUpdatedIntakeBinding(db, factory, intake, req)
	if err != nil {
		return nil, err
	}

	if err := applyIntakeUpdate(ctx, deps, db, intake, canvas, req.Settings, binding, name, req.Paused); err != nil {
		return nil, err
	}

	intake, err = factory.FindIntake(db, intakeID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory intake")
	}

	specs, err := models.FindLiveCanvasSpecsByCanvasIDs(db, []uuid.UUID{intake.CanvasID})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory intake")
	}

	states, err := intakeIntegrationStates(db, orgID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory intake")
	}

	return &pb.UpdateFactoryIntakeResponse{
		Intake: serializeFactoryIntake(db, intake, specs[intake.CanvasID], states),
	}, nil
}

func parseUpdatedIntakeName(name *string) (*string, error) {
	if name == nil {
		return nil, nil
	}

	trimmed := strings.TrimSpace(*name)
	if trimmed == "" {
		return nil, invalidArgument("intake name cannot be empty")
	}
	return &trimmed, nil
}

func validateIntakePause(source string, paused *bool) error {
	if paused == nil {
		return nil
	}
	if !intakeSourceSupportsPause(source) {
		return invalidArgument("pause is not supported for this intake")
	}
	return nil
}

func intakeSourceSupportsPause(source string) bool {
	return source == models.FactoryIntakeSourceGitHubIssues ||
		source == models.FactoryIntakeSourceSentryExceptions ||
		source == models.FactoryIntakeSourceJiraIssues ||
		source == models.FactoryIntakeSourceDependabotAlerts ||
		source == models.FactoryIntakeSourceLinearIssues || source == models.FactoryIntakeSourceSlackMentions
}

func resolveUpdatedIntakeBinding(
	db *gorm.DB,
	factory *models.Factory,
	intake *models.FactoryIntake,
	req *pb.UpdateFactoryIntakeRequest,
) (*intakeBinding, error) {
	if req.IntegrationId == nil && req.ResourceId == nil {
		return nil, nil
	}
	if intake.Source == models.FactoryIntakeSourceWebhook {
		binding, err := resolveWebhookIntakeBinding(db, factory, req.GetResourceId())
		if err != nil {
			return nil, factoryErrorToStatus(err, "failed to update factory intake")
		}
		return binding, nil
	}
	if req.IntegrationId == nil || req.ResourceId == nil {
		return nil, factoryErrorToStatus(
			invalidArgument("intake integration and project are required"),
			"failed to update factory intake",
		)
	}
	if intake.Source == models.FactoryIntakeSourceGitHubIssues || intake.Source == models.FactoryIntakeSourceDependabotAlerts {
		return nil, factoryErrorToStatus(
			invalidArgument("GitHub intake connection follows workspace setup"),
			"failed to update factory intake",
		)
	}
	if !intakeSourceAllowsRebind(intake.Source) {
		return nil, factoryErrorToStatus(
			invalidArgument("this intake cannot change its connection"),
			"failed to update factory intake",
		)
	}

	binding, err := resolveIntakeBinding(
		db,
		factory,
		intake.Source,
		req.GetIntegrationId(),
		req.GetResourceId(),
		updatedLinearTeamID(db, intake, req),
	)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to update factory intake")
	}
	if binding == nil || binding.integrationRef() == nil {
		return nil, factoryErrorToStatus(
			invalidArgument("intake integration and project are required"),
			"failed to update factory intake",
		)
	}

	return binding, nil
}

// updatedLinearTeamID is the team a Linear intake has after the update. The
// request wins. Otherwise the saved team stays, so a new connection does not
// turn a team intake back into a project intake.
func updatedLinearTeamID(db *gorm.DB, intake *models.FactoryIntake, req *pb.UpdateFactoryIntakeRequest) string {
	if intake.Source != models.FactoryIntakeSourceLinearIssues {
		return ""
	}
	if teamID := strings.TrimSpace(req.GetSettings().GetLinearTeamId()); teamID != "" {
		return teamID
	}
	return liveIntakeSettings(db, intake.Source, intake.CanvasID, defaultLinearIntakeSettings()).LinearTeamID
}

// applyIntakeUpdate writes every requested change in one transaction. Settings
// and a new connection share one canvas publish so a failed save cannot leave
// only part of the request live.
func applyIntakeUpdate(
	ctx context.Context,
	deps IntakeDependencies,
	db *gorm.DB,
	intake *models.FactoryIntake,
	canvas *models.Canvas,
	settings *pb.FactoryIntake_Settings,
	binding *intakeBinding,
	name *string,
	paused *bool,
) error {
	if settings == nil && binding == nil && name == nil && paused == nil {
		return nil
	}

	var userID uuid.UUID
	if settings != nil || binding != nil {
		rawID, ok := authentication.GetUserIdFromMetadata(ctx)
		if !ok {
			return grpcerrors.Unauthenticated(nil, "user not authenticated")
		}
		userID = uuid.MustParse(rawID)
	}

	replay := false
	err := db.Transaction(func(tx *gorm.DB) error {
		if settings != nil || binding != nil {
			if settings != nil && intake.Source == models.FactoryIntakeSourceGitHubIssues {
				version, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
				if err != nil {
					return err
				}
				spec := models.LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}
				current := intakeSettingsFromGraph(intake.Source, resolveIntakeGraph(intake.Source, spec), spec)
				updated := parseIntakeSettings(current, settings)
				replay = current.AuthorsWithAccess && !updated.AuthorsWithAccess && !intakeSettingsOnlyDefaultOwner(settings)
			}
			if err := applyIntakeGraphUpdate(ctx, deps, tx, intake, canvas, userID, settings, binding); err != nil {
				return err
			}
		}
		if name != nil {
			if err := canvases.UpdateCanvasInTransaction(tx, canvas, name, nil); err != nil {
				return err
			}
		}
		if paused != nil {
			if err := intake.SetPaused(tx, *paused); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if _, _, ok := grpcerrors.HandlerStatus(err); ok {
			return err
		}
		return factoryErrorToStatus(err, "failed to update factory intake")
	}

	if name != nil {
		canvases.PublishCanvasUpdated(canvas)
	}
	if replay && !intake.Paused() {
		// Recovery owns its context and connection after the settings commit.
		recoveryIntake := *intake
		go func() {
			ctx := context.WithoutCancel(ctx)
			if err := replaySkippedGitHubIssues(ctx, deps, database.DB(ctx), &recoveryIntake); err != nil {
				log.WithError(err).WithField("intake_id", recoveryIntake.ID).WithField("factory_id", recoveryIntake.FactoryID).
					Warn("failed to replay skipped GitHub issues after saving intake settings")
			}
		}()
	}

	return nil
}

func applyIntakeGraphUpdate(
	ctx context.Context,
	deps IntakeDependencies,
	tx *gorm.DB,
	intake *models.FactoryIntake,
	canvas *models.Canvas,
	userID uuid.UUID,
	settings *pb.FactoryIntake_Settings,
	binding *intakeBinding,
) error {
	liveVersion, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
	if err != nil {
		return err
	}

	spec := models.LiveCanvasSpec{Nodes: liveVersion.Nodes, Edges: liveVersion.Edges}
	graph := resolveIntakeGraph(intake.Source, spec)
	nodes := slices.Clone(liveVersion.Nodes)
	edges := slices.Clone(liveVersion.Edges)

	if settings != nil {
		currentOwner := ""
		if intakeSourceSupportsDefaultOwner(intake.Source) {
			currentOwner = intakeSettingsFromGraph(intake.Source, graph, spec).DefaultOwnerID
		}
		factory, err := models.FindFactory(tx, canvas.OrganizationID, intake.FactoryID)
		if err != nil {
			return err
		}
		if err := validateIntakeDefaultOwner(tx, factory, intake.Source, currentOwner, settings); err != nil {
			return err
		}
		nodes, edges, err = applyIntakeSettingsToGraph(intake.Source, graph, spec, settings, nodes, edges)
		if err != nil {
			return err
		}
	}
	if binding != nil {
		nodes, err = applyIntakeBindingToGraph(graph, binding, nodes)
		if err != nil {
			return err
		}
		if intake.Source == models.FactoryIntakeSourceSlackMentions && graph.TriggerIntegrationID(spec) != binding.integrationRef().ID {
			trigger := findIntakeNode(nodes, graph.TriggerNodeID)
			// Slack must create a subscription and validate the channel on the new connection.
			trigger.Metadata = maps.Clone(trigger.Metadata)
			delete(trigger.Metadata, "appSubscriptionID")
			delete(trigger.Metadata, "channel")
			nodes, edges, err = replaceIntakeTrigger(tx, canvas.ID, graph.TriggerNodeID, nodes, edges)
			if err != nil {
				return err
			}
		}
	}

	if err := canvases.PublishGeneratedCanvasNodes(
		ctx,
		tx,
		canvas,
		userID,
		intakeGraphUpdateMessage(settings, binding),
		nodes,
		edges,
		intakePublisherOptions(deps, canvas.OrganizationID),
	); err != nil {
		return err
	}

	if binding != nil && intake.Source == models.FactoryIntakeSourceSlackMentions {
		return validateSlackIntakeSetup(tx, canvas.ID)
	}

	// A save with the same settings does not set the trigger up again.
	// Reset a failed webhook so the user can try after they free a GitHub hook.
	if settings != nil {
		return retryFailedIntakeWebhook(tx, intake.CanvasID, graph.TriggerNodeID)
	}
	return nil
}

func retryFailedIntakeWebhook(tx *gorm.DB, canvasID uuid.UUID, triggerNodeID string) error {
	webhook := intakeTriggerWebhook(tx, canvasID, triggerNodeID)
	if webhook == nil || webhook.State != models.WebhookStateFailed {
		return nil
	}

	return webhook.RetrySetup(tx)
}

func applyIntakeSettingsToGraph(
	source string,
	graph intakeGraph,
	spec models.LiveCanvasSpec,
	settings *pb.FactoryIntake_Settings,
	nodes []models.Node,
	edges []models.Edge,
) ([]models.Node, []models.Edge, error) {
	return writeIntakeSettingsToGraph(source, graph, spec, settings, nodes, edges, true)
}

func writeIntakeSettingsToGraph(
	source string,
	graph intakeGraph,
	spec models.LiveCanvasSpec,
	settings *pb.FactoryIntake_Settings,
	nodes []models.Node,
	edges []models.Edge,
	requireScope bool,
) ([]models.Node, []models.Edge, error) {
	if settings.DefaultOwnerId != nil {
		if !intakeSourceSupportsDefaultOwner(source) {
			return nil, nil, invalidArgument("default task owner is not supported for this intake")
		}
		create := findIntakeNode(nodes, graph.CreateNodeID)
		if create == nil {
			return nil, nil, invalidArgument("intake automation has no task creation node to update")
		}
		for i := range nodes {
			if nodes[i].ID != graph.CreateNodeID {
				continue
			}
			configuration := maps.Clone(nodes[i].Configuration)
			if configuration == nil {
				configuration = map[string]any{}
			}
			configuration["defaultOwnerId"] = settings.GetDefaultOwnerId()
			nodes[i].Configuration = configuration
		}
		if intakeSettingsOnlyDefaultOwner(settings) {
			return nodes, edges, nil
		}
	}
	current := intakeSettingsFromGraph(source, graph, spec)
	updated := parseIntakeSettings(current, settings)
	if source == models.FactoryIntakeSourceGitHubIssues {
		updated = deriveGitHubIssueListening(updated)
	}
	if source == models.FactoryIntakeSourceWebhook {
		var err error
		nodes, err = applyWebhookIntakeSettingsToGraph(graph, updated, nodes)
		if err != nil {
			return nil, nil, err
		}
	}
	if requireScope && source == models.FactoryIntakeSourceLinearIssues && !linearIntakeHasScope(updated) {
		return nil, nil, invalidArgument("a Linear team is required")
	}
	if requireScope && source == models.FactoryIntakeSourceSentryExceptions && len(updated.SentryProjectIDs) == 0 {
		return nil, nil, invalidArgument("at least one Sentry project is required")
	}
	if intakeSourceHasFilterNode(source) &&
		intakeSettingsChangeTrigger(source, current, updated) &&
		graph.TriggerNodeID == "" {
		return nil, nil, invalidArgument("intake automation has no trigger to update")
	}
	expression := intakeFilterExpressionFor(source, updated)
	if graph.FilterNodeID == "" &&
		intakeSourceHasFilterNode(source) &&
		(intakeSettingsChangeFilters(current, updated) || expression != "true") {
		var err error
		nodes, edges, graph, err = ensureIntakeFilterNode(nodes, edges, graph)
		if err != nil {
			return nil, nil, invalidArgument(err.Error())
		}
	}
	for i := range nodes {
		switch nodes[i].ID {
		case graph.TriggerNodeID:
			nodes[i].Metadata = maps.Clone(nodes[i].Metadata)
			if nodes[i].Metadata == nil {
				nodes[i].Metadata = map[string]any{}
			}
			nodes[i].Metadata["intakeConfidencePct"] = updated.ConfidencePct
			if source == models.FactoryIntakeSourceGitHubIssues && !updated.listeningConfigured {
				delete(nodes[i].Metadata, "intakeExplicitIssueEvents")
			}
			configuration := maps.Clone(nodes[i].Configuration)
			if configuration == nil {
				configuration = map[string]any{}
			}
			switch source {
			case models.FactoryIntakeSourceGitHubIssues:
				configuration["actions"] = intakeTriggerActionsFor(updated)
				nodes[i].Configuration = configuration
			case models.FactoryIntakeSourceSentryExceptions:
				configuration["actions"] = intakeSentryActionsFor(updated)
				if requireScope || len(updated.SentryProjectIDs) > 0 {
					applySentryProjectConfiguration(configuration, updated.SentryProjectIDs)
				}
				nodes[i].Configuration = configuration
			case models.FactoryIntakeSourceJiraIssues:
				configuration["events"] = intakeTriggerEventsFor(updated)
				nodes[i].Configuration = configuration
				nodes[i].Metadata = mergeJiraCompletionMetadata(nodes[i].Metadata, updated)
			case models.FactoryIntakeSourceDatadog:
				configuration["alertTransitions"] = intakeDatadogAlertTransitions(updated)
				nodes[i].Configuration = configuration
			case models.FactoryIntakeSourceLinearIssues:
				applyLinearTriggerConfiguration(configuration, updated)
				nodes[i].Configuration = configuration
			default:
				continue
			}
		case graph.FilterNodeID:
			configuration := maps.Clone(nodes[i].Configuration)
			if configuration == nil {
				configuration = map[string]any{}
			}
			configuration["expression"] = expression
			nodes[i].Configuration = configuration
		}
	}

	if source == models.FactoryIntakeSourceGitHubIssues {
		var err error
		nodes, edges, err = configureIntakeAuthorAccess(nodes, edges, graph, updated.AuthorsWithAccess)
		if err != nil {
			return nil, nil, invalidArgument(err.Error())
		}
	}

	return nodes, edges, nil
}

func applyIntakeBindingToGraph(
	graph intakeGraph,
	binding *intakeBinding,
	nodes []models.Node,
) ([]models.Node, error) {
	if graph.TriggerNodeID == "" {
		return nil, invalidArgument("intake automation has no trigger to update")
	}

	if binding.integrationRef() == nil {
		for i := range nodes {
			if nodes[i].ID != graph.TriggerNodeID {
				continue
			}
			configuration := maps.Clone(nodes[i].Configuration)
			if configuration == nil {
				configuration = map[string]any{}
			}
			maps.Copy(configuration, binding.configuration())
			nodes[i].Configuration = configuration
		}
		return nodes, nil
	}

	boundID := binding.integrationRef().ID
	for i := range nodes {
		if nodes[i].ID != graph.TriggerNodeID && nodes[i].ID != graph.PrepareSlackMentionNodeID && nodes[i].ID != graph.EnrichIssueNodeID &&
			nodes[i].ID != graph.SentryIssueRequestNodeID && nodes[i].ID != graph.SentryEventRequestNodeID && nodes[i].ID != graph.SentryRecommendedEventRequestNodeID {
			continue
		}
		if nodes[i].ID == graph.SentryIssueRequestNodeID || nodes[i].ID == graph.SentryEventRequestNodeID || nodes[i].ID == graph.SentryRecommendedEventRequestNodeID {
			configuration := maps.Clone(nodes[i].Configuration)
			if configuration == nil {
				configuration = map[string]any{}
			}
			configuration["authorization"] = sentryRequestAuthorization(binding)
			nodes[i].Configuration = configuration
			continue
		}
		if nodes[i].ID == graph.EnrichIssueNodeID {
			nodes[i].IntegrationID = &boundID
			continue
		}
		configuration := maps.Clone(nodes[i].Configuration)
		if configuration == nil {
			configuration = map[string]any{}
		}
		if graph.PrepareSlackMentionNodeID != "" {
			delete(configuration, "channel")
			delete(configuration, "channels")
			delete(configuration, "allChannels")
		}
		for name, value := range binding.configuration() {
			configuration[name] = value
		}
		nodes[i].Configuration = configuration
		nodes[i].IntegrationID = &boundID
	}

	return nodes, nil
}

func intakeGraphUpdateMessage(settings *pb.FactoryIntake_Settings, binding *intakeBinding) string {
	if binding != nil && settings == nil {
		return "Update intake connection"
	}
	if binding != nil {
		return "Update intake"
	}
	return "Update intake settings"
}

func intakePublisherOptions(deps IntakeDependencies, orgID uuid.UUID) changesets.CanvasPublisherOptions {
	return changesets.CanvasPublisherOptions{
		Registry:       deps.automationRegistry(),
		OrgID:          orgID,
		Encryptor:      deps.Encryptor,
		AuthService:    deps.AuthService,
		WebhookBaseURL: deps.WebhookBaseURL,
	}
}

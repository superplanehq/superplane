package contexts

import (
	"context"
	"strings"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/storedfiles"
	"gorm.io/gorm"
)

// EmitWorkOrderCreated fans a new work order out to every On Work Order
// trigger in the factory. When Planning is off, the Backlog canvas is
// skipped so no planning or analysis run starts. Failures are logged:
// the work order already exists, and a missed score can be retried by
// creating the item again.
// Call this outside a transaction. Workers collect events for publication
// after their transaction commits.
func EmitWorkOrderCreated(db *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder) {
	if factoryModel == nil || order == nil {
		return
	}

	events, err := emitWorkOrderCreated(db, factoryModel, order, uuid.Nil, nil, false)
	if err != nil {
		log.WithError(err).Warnf("failed to emit onWorkOrder for work order %s", order.ID)
		return
	}
	publishWorkOrderCreatedEvents(factoryModel.OrganizationID, events)
}

// CreateWorkOrderEventsOnCanvas persists events for publication after commit.
func CreateWorkOrderEventsOnCanvas(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder, canvasID uuid.UUID) ([]models.CanvasEvent, error) {
	if factoryModel == nil || order == nil || canvasID == uuid.Nil {
		return nil, nil
	}
	refinementEnabled := true
	return emitWorkOrderCreated(tx, factoryModel, order, canvasID, &refinementEnabled, false)
}

// EmitBacklogCustomAutomations delivers a return without repeating refinement.
// The caller publishes the events after its transaction commits.
func EmitBacklogCustomAutomations(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder) []models.CanvasEvent {
	events, err := emitWorkOrderCreated(tx, factoryModel, order, uuid.Nil, nil, true)
	if err != nil {
		log.WithError(err).Warnf("failed to emit Backlog automation for task %s", order.ID)
		return nil
	}
	return events
}

// PublishWorkOrderCreatedEvents notifies workers after the creating transaction commits.
func PublishWorkOrderCreatedEvents(organizationID uuid.UUID, events []models.CanvasEvent) {
	publishWorkOrderCreatedEvents(organizationID, events)
}

func emitWorkOrderCreated(
	tx *gorm.DB,
	factoryModel *models.Factory,
	order *models.FactoryWorkOrder,
	onlyCanvas uuid.UUID,
	refinementEnabledOverride *bool,
	customOnly bool,
) ([]models.CanvasEvent, error) {
	isCursorAssistant := factoryModel.AssistantCanvasID != nil && onlyCanvas == *factoryModel.AssistantCanvasID && factoryModel.SubscriptionProvider() == models.SubscriptionProviderCursor
	if !isCursorAssistant && factoryModel.OnboardingConfigValue().CodexSubscription {
		owners, err := order.ListAssignees(tx)
		if err != nil {
			return nil, err
		}
		if len(owners) != 1 {
			return nil, nil
		}
		eligible, err := models.SubscriptionOwnerEligible(tx, order.OrganizationID, order.FactoryID, owners[0].UserID)
		if err != nil || !eligible {
			return nil, err
		}
	}
	canvases, err := factoryModel.ListCanvases(tx)
	if err != nil {
		return nil, err
	}

	live := make([]models.Canvas, 0, len(canvases))
	ids := make([]uuid.UUID, 0, len(canvases))
	for i := range canvases {
		if canvases[i].LiveVersionID == nil {
			continue
		}
		live = append(live, canvases[i])
		ids = append(ids, canvases[i].ID)
	}
	if len(live) == 0 {
		return nil, nil
	}

	specs, err := models.FindLiveCanvasSpecsByCanvasIDs(tx, ids)
	if err != nil {
		return nil, err
	}

	refinementEnabled := refinementEnabledOverride != nil && *refinementEnabledOverride
	if refinementEnabledOverride == nil {
		refinementEnabled = workOrderRefinementEnabled(tx, order)
	}
	payload := workOrderCreatedPayloadWithRefinement(tx, order, &refinementEnabled)
	emitted := []models.CanvasEvent{}

	for i := range live {
		if onlyCanvas != uuid.Nil && live[i].ID != onlyCanvas {
			continue
		}
		// A new task does not start the assistant. A chat message starts it
		// by naming this canvas.
		if factoryModel.AssistantCanvasID != nil && live[i].ID == *factoryModel.AssistantCanvasID && live[i].ID != onlyCanvas {
			continue
		}
		spec, ok := specs[live[i].ID]
		if !ok {
			continue
		}
		isCustom := models.FactoryAppTemplateID(spec.Nodes) == models.FactoryAppTemplateCustomAutomationID
		if customOnly && !isCustom {
			continue
		}
		if isCustom {
			if live[i].ColumnKey == nil || *live[i].ColumnKey != models.CanvasColumnKeyBacklog || order.State != models.FactoryWorkOrderStateDraft {
				continue
			}
			automatic := false
			for _, node := range spec.Nodes {
				template, _ := node.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
				automatic = automatic || template["startMode"] == "automatic"
			}
			if !automatic {
				continue
			}
			event, err := StartBacklogCustomAutomation(tx, factoryModel, &live[i], order, true)
			if err != nil {
				log.WithError(err).Warnf("failed to start Backlog custom automation %s for work order %s", live[i].ID, order.ID)
				continue
			}
			if event != nil {
				emitted = append(emitted, *event)
			}
			continue
		}
		if !refinementEnabled && models.IsBacklogFactoryApp(spec.Nodes, spec.Edges) {
			continue
		}
		nodeID := onWorkOrderNodeID(spec)
		if nodeID == "" {
			continue
		}

		node, err := models.FindCanvasNode(tx, live[i].ID, nodeID)
		if err != nil {
			return nil, err
		}

		events := NewEventContext(tx, node, nil, func(created []models.CanvasEvent) {
			emitted = append(emitted, created...)
		})
		if err := events.Emit(factory.OnWorkOrderPayloadType, payload); err != nil {
			return nil, err
		}
	}

	return emitted, nil
}

func publishWorkOrderCreatedEvents(organizationID uuid.UUID, events []models.CanvasEvent) {
	for i := range events {
		if err := messages.NewCanvasEventCreatedMessage(events[i].WorkflowID.String(), organizationID.String(), &events[i]).Publish(); err != nil {
			log.Warnf("failed to publish onWorkOrder event %s: %v", events[i].ID, err)
		}
	}
}

func workOrderCreatedPayload(tx *gorm.DB, order *models.FactoryWorkOrder) map[string]any {
	return workOrderCreatedPayloadWithRefinement(tx, order, nil)
}

func workOrderCreatedPayloadWithRefinement(
	tx *gorm.DB,
	order *models.FactoryWorkOrder,
	refinementEnabledOverride *bool,
) map[string]any {
	description := order.Description
	filePayloads := []any{}
	_, files, err := storedfiles.DescriptionForDispatch(
		context.Background(),
		tx,
		blob.Current(),
		order.OrganizationID,
		order.FactoryID,
		order.ID,
		order.Description,
		blob.DispatchDownloadTTL(0),
	)
	if err != nil {
		log.WithError(err).Warnf("failed to mint file URLs for work order %s", order.ID)
	} else {
		// Local runner containers cannot fetch localhost file URLs. A remote
		// broker skips this rewrite; public hosts stay unchanged.
		_, files = runner.RewriteLoopbackTaskFileURLs("", files)
		for _, file := range files {
			filePayloads = append(filePayloads, file.Map())
		}
	}

	workOrder := map[string]any{
		"id":          order.ID.String(),
		"title":       order.Title,
		"description": description,
		"number":      order.Number,
		"state":       order.State,
		"files":       filePayloads,
	}
	order.AddLabelsToPayload(workOrder)
	if repository, repositoryURL, defaultBranch := workOrderCreatedRepository(tx, order); repository != "" {
		workOrder["repository"] = repository
		workOrder["repository_url"] = repositoryURL
		workOrder["default_branch"] = defaultBranch
	}
	if order.OriginURL != nil && *order.OriginURL != "" {
		origin := map[string]any{"url": *order.OriginURL}
		if order.OriginLabel != nil && *order.OriginLabel != "" {
			origin["label"] = *order.OriginLabel
		}
		workOrder["origin"] = origin
	}

	refinementEnabled := refinementEnabledOverride != nil && *refinementEnabledOverride
	if refinementEnabledOverride == nil {
		refinementEnabled = workOrderRefinementEnabled(tx, order)
	}
	return map[string]any{
		"workOrder": workOrder,
		models.WorkOrderCreatedRefinementEnabledDataKey: refinementEnabled,
	}
}

func workOrderRefinementEnabled(tx *gorm.DB, order *models.FactoryWorkOrder) bool {
	factoryModel, err := models.FindFactory(tx, order.OrganizationID, order.FactoryID)
	if err != nil {
		log.WithError(err).Warnf("failed to snapshot Planning settings for work order %s", order.ID)
		return false
	}
	return factoryModel.PlanningEnabled
}

func workOrderCreatedRepository(tx *gorm.DB, order *models.FactoryWorkOrder) (string, string, string) {
	repository := strings.TrimSpace(stringValue(order.Repository))
	defaultBranch := strings.TrimSpace(stringValue(order.DefaultBranch))
	repositoryFromOrder := repository != ""
	config := models.FactoryOnboardingConfig{}
	if factoryModel, err := models.FindFactory(tx, order.OrganizationID, order.FactoryID); err == nil {
		config = factoryModel.OnboardingConfigValue()
	}
	if repository == "" {
		repository = strings.TrimSpace(config.AppRepository)
	}
	if defaultBranch == "" {
		defaultBranch = strings.TrimSpace(config.DefaultBranch)
	}
	if repository == "" {
		return "", "", ""
	}
	provider := config.EffectiveVCSProvider()
	if repositoryFromOrder {
		provider = orderRepositoryProvider(order)
	}
	return repository, models.VCSRepositoryCloneURL(provider, repository, githubServerURL(tx, order.OrganizationID, config)), defaultBranch
}

func githubServerURL(tx *gorm.DB, organizationID uuid.UUID, config models.FactoryOnboardingConfig) string {
	if strings.EqualFold(strings.TrimSpace(config.EffectiveVCSProvider()), models.ProviderBitbucket) {
		return ""
	}
	id := strings.TrimSpace(config.VCSIntegrationID)
	if id == "" {
		return ""
	}
	parsed, err := uuid.Parse(id)
	if err != nil {
		return ""
	}
	integration, err := models.FindIntegrationInTransaction(tx, organizationID, parsed)
	if err != nil {
		return ""
	}
	return githubcommon.HostFromModel(integration).WebURL()
}

// orderRepositoryProvider returns the Git host saved with the work order.
// A row created before that host was stored stays on GitHub.
func orderRepositoryProvider(order *models.FactoryWorkOrder) string {
	if order != nil && order.VCSProvider != nil {
		if provider := strings.TrimSpace(*order.VCSProvider); provider != "" {
			return provider
		}
	}
	return models.ProviderGitHub
}

func onWorkOrderNodeID(spec models.LiveCanvasSpec) string {
	for i := range spec.Nodes {
		if spec.Nodes[i].Type != models.NodeTypeTrigger {
			continue
		}
		if spec.Nodes[i].ComponentName() == factory.OnWorkOrderTriggerName {
			return spec.Nodes[i].ID
		}
	}
	return ""
}

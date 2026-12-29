package contexts

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type EventContext struct {
	tx             *gorm.DB
	node           *models.CanvasNode
	run            *models.CanvasRun
	maxPayloadSize int
	onNewEvents    func([]models.CanvasEvent)
	sourceRunID    *uuid.UUID
	accessCheck    PullRequestAccessCheck
}

func (s *EventContext) WithPullRequestAccessCheck(check PullRequestAccessCheck) *EventContext {
	s.accessCheck = check
	return s
}

// WithSourceRun records trusted broadcast provenance outside the message payload.
func (s *EventContext) WithSourceRun(id *uuid.UUID) *EventContext {
	s.sourceRunID = id
	return s
}

func NewEventContext(tx *gorm.DB, node *models.CanvasNode, run *models.CanvasRun, onNewEvents func([]models.CanvasEvent)) *EventContext {
	return &EventContext{tx: tx, node: node, run: run, maxPayloadSize: config.MaxPayloadSize(), onNewEvents: onNewEvents}
}

func (s *EventContext) Emit(payloadType string, payload any) error {
	return s.emit(payloadType, payload, "")
}

func (s *EventContext) EmitDeduplicated(payloadType string, payload any, dedupKey string) error {
	return s.emit(payloadType, payload, dedupKey)
}

func (s *EventContext) emit(payloadType string, payload any, dedupKey string) error {
	if dedupKey == "" || s.isPullRequestOpened(payloadType) {
		var suppress bool
		var err error
		var policyKey string
		payload, policyKey, suppress, err = customAutomationWebhookPolicy(s.tx, s.node, payloadType, payload, s.accessCheck)
		if err != nil || suppress {
			return err
		}
		if policyKey != "" {
			dedupKey = policyKey
		}
	}
	event, err := s.buildEvent(payloadType, payload)
	if err != nil {
		return err
	}
	created := true
	if dedupKey != "" && s.run == nil {
		created, err = createTriggerEvent(s.tx, s.node, event, dedupKey)
	} else {
		err = s.tx.Create(event).Error
	}
	if err != nil {
		if s.run == nil && errors.Is(err, gorm.ErrRecordNotFound) {
			canvas, findErr := models.FindUnscopedCanvasInTransaction(s.tx, s.node.WorkflowID)
			if findErr != nil {
				canvas = nil
			}
			logging.WithCanvasWorkspace(logging.ForNode(*s.node), canvas).
				Warnf("skipping event %s: canvas %s cannot start a run", payloadType, s.node.WorkflowID)
			return nil
		}

		return err
	}

	if !created {
		return nil
	}

	if s.onNewEvents != nil {
		s.onNewEvents([]models.CanvasEvent{*event})
	}

	return nil
}

const reviewEventPrefix = "code-review|"

// A task startup snapshot and a push can describe the same comparison.
// Only the latest event matters. A force-push can restore an earlier head.
func createTriggerEvent(tx *gorm.DB, node *models.CanvasNode, event *models.CanvasEvent, key string) (bool, error) {
	if !strings.HasPrefix(key, reviewEventPrefix) {
		return node.CreateDeduplicatedRootEvent(tx, event, key)
	}
	pr, _, _ := strings.Cut(strings.TrimPrefix(key, reviewEventPrefix), "|")
	scope := models.RootEventScope{KeyPrefix: reviewEventPrefix + pr + "|"}
	return node.CreateRootEventUnlessLatestInScope(tx, event, scope, key, func(latest models.CanvasEvent) bool {
		// Ready, reopen and base-change events append their action and timestamp.
		return latest.DedupKey != nil && (*latest.DedupKey == key || strings.HasPrefix(*latest.DedupKey, key+"|"))
	})
}

func (s *EventContext) isPullRequestOpened(payloadType string) bool {
	if s.node == nil || (payloadType != "github.pullRequest" && payloadType != "bitbucket.pullRequest") {
		return false
	}
	template, _ := s.node.Metadata.Data()[models.FactoryAppTemplateMetadataKey].(map[string]any)
	return template["id"] == models.FactoryAppTemplateCustomAutomationID && template["startMode"] == models.FactoryCustomAutomationPROpenedMode
}

func customAutomationWebhookPolicy(tx *gorm.DB, node *models.CanvasNode, payloadType string, payload any, accessCheck PullRequestAccessCheck) (any, string, bool, error) {
	if payloadType == "github.prReview" {
		// The trigger adds this key only for a verified SuperPlane App review.
		data, _ := payload.(map[string]any)
		if batch, _ := data["superplane_review_batch"].(string); batch != "" {
			return payload, "superplane-review:" + batch, false, nil
		}
	}
	if payloadType == "github.pullRequestActivity" {
		key, suppress := githubPullRequestActivityPolicy(tx, node, payload)
		return payload, key, suppress, nil
	}
	if node == nil || node.Type != models.NodeTypeTrigger ||
		(payloadType != "github.pullRequest" && payloadType != "bitbucket.pullRequest") {
		return payload, "", false, nil
	}

	template, _ := node.Metadata.Data()[models.FactoryAppTemplateMetadataKey].(map[string]any)
	templateID, _ := template["id"].(string)
	startMode, _ := template["startMode"].(string)
	if templateID != models.FactoryAppTemplateCustomAutomationID {
		return payload, "", false, nil
	}
	if startMode == models.FactoryCustomAutomationPROpenedMode {
		includeDrafts, _ := template["includeDrafts"].(bool)
		// Retain the saved key for existing automations; the filter now checks repository access.
		onlyOrgMembers, _ := template["onlyOrgMembers"].(bool)
		return admitPullRequestOpened(tx, node, payloadType, payload, includeDrafts, onlyOrgMembers, accessCheck)
	}
	if startMode != "automatic" && startMode != models.FactoryCustomAutomationPRUpdatedMode {
		return nil, "", true, nil
	}
	review, _ := template["publishReviewCheck"].(bool)
	key, suppress := customAutomationPullRequestUpdate(tx, node, payloadType, payload, startMode, review)
	return payload, key, suppress, nil
}

func customAutomationPullRequestUpdate(tx *gorm.DB, node *models.CanvasNode, payloadType string, payload any, startMode string, review bool) (string, bool) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", true
	}
	var identity struct {
		Action  string `json:"action"`
		Changes struct {
			Base json.RawMessage `json:"base"`
		} `json:"changes"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		PullRequest struct {
			ID string `json:"id"`
		} `json:"pullRequest"`
		WorkOrder struct {
			ID string `json:"id"`
		} `json:"workOrder"`
		GitHub struct {
			UpdatedAt string `json:"updated_at"`
			Base      struct {
				SHA string `json:"sha"`
			} `json:"base"`
			Head struct {
				SHA string `json:"sha"`
			} `json:"head"`
		} `json:"pull_request"`
		Bitbucket struct {
			Source struct {
				Commit struct {
					Hash string `json:"hash"`
				} `json:"commit"`
			} `json:"source"`
		} `json:"pullrequest"`
	}
	if err := json.Unmarshal(raw, &identity); err != nil {
		return "", true
	}
	pullRequestID := strings.TrimSpace(identity.PullRequest.ID)
	revision := strings.TrimSpace(identity.GitHub.Head.SHA)
	if revision == "" {
		revision = strings.TrimSpace(identity.Bitbucket.Source.Commit.Hash)
	}
	if pullRequestID == "" || revision == "" {
		return "", true
	}
	workOrderID, err := uuid.Parse(strings.TrimSpace(identity.WorkOrder.ID))
	if err != nil {
		return "", true
	}
	canvas, err := models.FindUnscopedCanvasInTransaction(tx, node.WorkflowID)
	if err != nil || canvas.FactoryID == nil || canvas.ColumnKey == nil || !models.ValidCanvasColumnKey(*canvas.ColumnKey) {
		return "", true
	}
	stage := *canvas.ColumnKey
	if startMode == "automatic" && stage != models.CanvasColumnKeyVerify {
		return "", true
	}
	if startMode == models.FactoryCustomAutomationPRUpdatedMode {
		provider := strings.TrimSuffix(payloadType, ".pullRequest")
		if allowed, err := workspacePullRequestAllowed(tx, canvas, node, provider, identity.Repository.FullName); err != nil || !allowed {
			return "", true
		}
	}
	order, err := models.FindUnscopedWorkOrder(tx, workOrderID)
	if err != nil || order.FactoryID != *canvas.FactoryID || !pullRequestUpdateTaskInStage(tx, order, stage) {
		return "", true
	}
	// A new base or draft transition can require a review of the same head.
	if review {
		revision += "|" + identity.GitHub.Base.SHA
		if identity.Action == "edited" && len(identity.Changes.Base) == 0 {
			return "", true
		}
		switch identity.Action {
		case "ready_for_review", "edited", "reopened":
			revision += "|" + identity.Action + "|" + identity.GitHub.UpdatedAt
		}
		return reviewEventPrefix + pullRequestID + "|" + revision, false
	}
	return pullRequestID + "|" + revision, false
}

func pullRequestUpdateTaskInStage(tx *gorm.DB, order *models.FactoryWorkOrder, stage string) bool {
	if stage == models.CanvasColumnKeyVerify {
		waiting, err := order.IsWaitingAfterPassedStage(tx)
		return err == nil && waiting
	}
	if order.IsOpen() {
		dispatch, err := order.LatestLineDispatch(tx)
		if err != nil && !errors.Is(err, models.ErrFactoryWorkOrderLineDispatchNotFound) {
			return false
		}
		if dispatch != nil && dispatch.CurrentStageKey != "" {
			return dispatch.CurrentStageKey == stage ||
				(stage == models.CanvasColumnKeyImplement && dispatch.CurrentStageKey == "phase-0")
		}
	}
	column, err := models.WorkOrderBoardColumn(tx, order)
	return err == nil && column == stage
}

func githubPullRequestActivityPolicy(tx *gorm.DB, node *models.CanvasNode, payload any) (string, bool) {
	if node == nil || node.Type != models.NodeTypeTrigger || node.ComponentName() != "github.onPullRequest" || node.AppInstallationID == nil {
		return "", true
	}
	config := node.Configuration.Data()
	template, _ := node.Metadata.Data()[models.FactoryAppTemplateMetadataKey].(map[string]any)
	if config["workspaceActivity"] != true || template["id"] != models.FactoryAppTemplateCustomAutomationID {
		return "", true
	}
	canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(tx, node.WorkflowID)
	if err != nil || canvas.FactoryID == nil {
		return "", true
	}
	factory, err := models.FindFactory(tx, canvas.OrganizationID, *canvas.FactoryID)
	if err != nil {
		return "", true
	}
	setup := factory.OnboardingConfigValue()
	if setup.EffectiveVCSProvider() != models.ProviderGitHub || !strings.EqualFold(setup.VCSIntegrationID, node.AppInstallationID.String()) {
		return "", true
	}
	integration, err := models.FindIntegrationInTransaction(tx, canvas.OrganizationID, *node.AppInstallationID)
	if err != nil || integration.AppName != models.ProviderGitHub || integration.State != models.IntegrationStateReady {
		return "", true
	}
	envelope, _ := payload.(map[string]any)
	body, _ := envelope["body"].(map[string]any)
	repo, _ := body["repository"].(map[string]any)
	repository, _ := repo["full_name"].(string)
	action, _ := body["action"].(string)
	actions, _ := config["actions"].([]any)
	if repository == "" || !strings.EqualFold(repository, fmt.Sprint(config["repository"])) || !slices.Contains(actions, any(action)) {
		return "", true
	}
	if allowed, err := factory.IsWorkspaceRepository(tx, repository); err != nil || !allowed {
		return "", true
	}
	pullRequest, _ := body["pull_request"].(map[string]any)
	number, ok := pullRequest["number"].(float64)
	if !ok || number <= 0 || number != float64(int64(number)) {
		return "", true
	}
	delivery, _ := envelope["delivery"].(string)
	if delivery == "" {
		raw, err := json.Marshal(body)
		if err != nil {
			return "", true
		}
		delivery = fmt.Sprintf("%x", sha256.Sum256(raw))
	}
	return fmt.Sprintf("github-pr-activity:%s:%x", action, sha256.Sum256([]byte(delivery))), false
}

func (s *EventContext) resolveCustomName(payload any, rootPayload any) (*string, error) {
	config := s.node.Configuration.Data()
	if config == nil {
		return nil, nil
	}

	rawTemplate, ok := config["customName"]
	if !ok || rawTemplate == nil {
		return nil, nil
	}

	template, ok := rawTemplate.(string)
	if !ok {
		return nil, nil
	}

	template = strings.TrimSpace(template)
	if template == "" {
		return nil, nil
	}

	builder := NewNodeConfigurationBuilder(s.tx, s.node.WorkflowID).
		WithNodeID(s.node.NodeID).
		WithInput(map[string]any{s.node.NodeID: payload}).
		WithRootPayload(rootPayload)
	resolved, err := builder.ResolveTemplateExpressions(template)
	if err != nil {
		return nil, err
	}

	resolvedName := strings.TrimSpace(fmt.Sprintf("%v", resolved))
	if resolvedName == "" {
		return nil, nil
	}

	return &resolvedName, nil
}

func (s *EventContext) buildEvent(payloadType string, payload any) (*models.CanvasEvent, error) {
	structuredPayload := map[string]any{
		"type":      payloadType,
		"timestamp": time.Now(),
		"data":      payload,
	}

	data, err := json.Marshal(structuredPayload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal event payload: %w", err)
	}

	if len(data) > s.maxPayloadSize {
		return nil, fmt.Errorf("%w: %d bytes (max %d)", core.ErrEventPayloadTooLarge, len(data), s.maxPayloadSize)
	}

	now := time.Now()

	//
	// We use RawMessage here to avoid a second marshal when GORM persists the JSON value.
	//
	event := models.CanvasEvent{
		SourceRunID: s.sourceRunID,
		WorkflowID:  s.node.WorkflowID,
		NodeID:      s.node.NodeID,
		Channel:     "default",
		Data:        models.NewJSONValue(json.RawMessage(data)),
		State:       models.CanvasEventStatePending,
		CreatedAt:   &now,
	}

	if s.run != nil {
		event.RunID = s.run.ID
	}

	wrappedPayload := map[string]any{"data": payload}
	customName, err := s.resolveCustomName(wrappedPayload, structuredPayload)
	if err != nil {
		failed := fmt.Sprintf("Failed to resolve run title: %s", err.Error())
		event.CustomName = &failed
	} else if customName != nil {
		event.CustomName = customName
	}

	return &event, nil
}

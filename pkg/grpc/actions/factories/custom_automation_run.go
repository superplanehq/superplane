package factories

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/automationspec"
	factorycomponent "github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

func RunFactoryCustomAutomation(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.RunFactoryCustomAutomationRequest,
) (*pb.RunFactoryCustomAutomationResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to run custom automation")
	}
	db := database.DB(ctx)
	if userID, ok := authentication.GetUserIdFromMetadata(ctx); ok {
		users, err := models.FindUsersByIDsInOrganization(db, organizationID, []string{userID})
		if err != nil {
			return nil, factoryErrorToStatus(err, "failed to record run initiator")
		}
		if len(users) == 1 {
			db = db.WithContext(models.WithFactoryRunInitiator(db.Statement.Context, users[0]))
		}
	}

	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to run custom automation")
	}
	canvas, err := findCustomAutomationCanvas(db, factory, req.GetAutomationId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to run custom automation")
	}
	orderID := strings.TrimSpace(req.GetWorkOrderId())
	var target uuid.UUID
	if req.GetReviewRunId() != "" {
		if orderID != "" {
			return nil, factoryErrorToStatus(invalidArgument("select a review run or a task"), "failed to run custom automation")
		}
		pr, err := reviewRunPullRequest(db, factory, canvas, req.GetReviewRunId())
		if err != nil {
			return nil, factoryErrorToStatus(err, "failed to retrigger review")
		}
		orderID, target = pr.WorkOrderID.String(), pr.ID
	}
	if orderID == "" {
		return startColumnCustomAutomation(db, canvas)
	}
	order, err := findWorkOrder(db, factory, orderID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to run custom automation")
	}
	if canvas.ColumnKey != nil && strings.HasPrefix(*canvas.ColumnKey, "custom-") {
		return startCustomStageAutomation(db, factory, canvas, order)
	}
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to run custom automation")
	}
	if target != uuid.Nil && findIntakeNode(version.Nodes, reviewCheckNodeID) == nil {
		return nil, factoryErrorToStatus(invalidArgument("automation no longer publishes a review check"), "failed to retrigger review")
	}
	if !customAutomationAllowsManualStart(version) {
		return nil, factoryErrorToStatus(invalidArgument("automation does not use manual start"), "failed to run custom automation")
	}

	events, err := startCustomAutomation(ctx, db, deps, factory, canvas, order, false, target)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to run custom automation")
	}
	if len(events) == 0 {
		return nil, factoryErrorToStatus(errors.New("custom automation did not create a run"), "failed to run custom automation")
	}
	runIDs := make([]string, 0, len(events))
	for _, event := range events {
		runIDs = append(runIDs, event.RunID.String())
		if err := messages.PublishCanvasEventCreatedMessage(event); err != nil {
			log.WithError(err).Warnf("custom automation: failed to publish event %s", event.ID)
		}
	}
	return &pb.RunFactoryCustomAutomationResponse{
		RunId:   runIDs[0],
		EventId: events[0].ID.String(),
		RunIds:  runIDs,
	}, nil
}

// Resolve the target from the stored run. A task can have multiple pull requests.
func reviewRunPullRequest(db *gorm.DB, factory *models.Factory, canvas *models.Canvas, id string) (*models.FactoryPullRequest, error) {
	runID, err := uuid.Parse(id)
	if err != nil || canvas.ColumnKey == nil || *canvas.ColumnKey != models.CanvasColumnKeyVerify {
		return nil, invalidArgument("select a Verify review run")
	}
	run, err := models.FindCanvasRunInTransaction(db, canvas.ID, runID)
	if err != nil {
		return nil, err
	}
	prID, err := automationRunPullRequestID(db, factory, run)
	if err != nil {
		return nil, err
	}
	if prID == uuid.Nil {
		return nil, invalidArgument("the review run has no linked pull request")
	}
	return factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: prID})
}

// StartAutomaticCustomAutomations starts all automatic Verify automations
// for the current pull request head. Webhook starts use the same dedup identity.
func StartAutomaticCustomAutomations(
	ctx context.Context,
	deps IntakeDependencies,
	factory *models.Factory,
	order *models.FactoryWorkOrder,
) error {
	if factory == nil || order == nil {
		return nil
	}
	db := database.DB(ctx)
	if err := requireWorkOrderInVerify(db, order); err != nil {
		if code, _, ok := grpcerrors.HandlerStatus(err); ok && code == codes.FailedPrecondition {
			return nil
		}
		return err
	}
	canvases, err := factory.ListCanvases(db)
	if err != nil {
		return err
	}
	for i := range canvases {
		canvas := &canvases[i]
		if canvas.LiveVersionID == nil || canvas.ColumnKey == nil || *canvas.ColumnKey != models.CanvasColumnKeyVerify {
			continue
		}
		version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
		if err != nil || models.FactoryAppTemplateID(version.Nodes) != models.FactoryAppTemplateCustomAutomationID {
			continue
		}
		if taskCustomAutomationEntryID(version, "automatic") == "" {
			continue
		}
		events, err := startCustomAutomation(ctx, db, deps, factory, canvas, order, true, uuid.Nil)
		if err != nil {
			return err
		}
		for _, event := range events {
			if err := messages.PublishCanvasEventCreatedMessage(event); err != nil {
				log.WithError(err).Warnf("custom automation: failed to publish event %s", event.ID)
			}
		}
	}
	return nil
}

// StartAutomaticTaskColumnCustomAutomations starts automatic Implement or Done
// automations after the task is already in that column.
func StartAutomaticTaskColumnCustomAutomations(
	db *gorm.DB,
	factory *models.Factory,
	order *models.FactoryWorkOrder,
	column string,
) error {
	events, err := contexts.EmitAutomaticTaskColumnCustomAutomations(db, factory, order, column)
	if err != nil {
		return err
	}
	for i := range events {
		if err := messages.PublishCanvasEventCreatedMessage(&events[i]); err != nil {
			log.WithError(err).Warnf("custom automation: failed to publish event %s", events[i].ID)
		}
	}
	return nil
}

// StartColumnLeaveCustomAutomations starts leave automations for the column a task just left.
// token identifies this departure. The same token does not start the automation again.
func StartColumnLeaveCustomAutomations(
	db *gorm.DB,
	factory *models.Factory,
	order *models.FactoryWorkOrder,
	column string,
	token string,
) error {
	if factory == nil || order == nil || column == "" {
		return nil
	}
	if token == "" {
		token = order.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	events, err := contexts.EmitColumnLeaveCustomAutomations(db, factory, order, column, contexts.ColumnLeaveDedupKey(order.ID, column, token))
	if err != nil {
		return err
	}
	for i := range events {
		if err := messages.PublishCanvasEventCreatedMessage(&events[i]); err != nil {
			log.WithError(err).Warnf("custom automation: failed to publish event %s", events[i].ID)
		}
	}
	return nil
}

// startColumnCustomAutomation runs a no-task manual trigger or a Backlog schedule.
func startColumnCustomAutomation(db *gorm.DB, canvas *models.Canvas) (*pb.RunFactoryCustomAutomationResponse, error) {
	if canvas.ColumnKey == nil || !automationspec.Stage(*canvas.ColumnKey).SupportsBoardManual() {
		return nil, factoryErrorToStatus(invalidArgument("This automation starts from a task."), "failed to run custom automation")
	}
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to run custom automation")
	}
	if startID := columnStartTriggerID(version); startID != "" {
		return emitColumnCustomAutomation(db, canvas, startID)
	}
	scheduleID := scheduledCustomAutomationTriggerID(version)
	if *canvas.ColumnKey != models.CanvasColumnKeyBacklog || scheduleID == "" {
		return nil, factoryErrorToStatus(invalidArgument("This automation starts from a task."), "failed to run custom automation")
	}
	trigger, err := models.FindCanvasNode(db, canvas.ID, scheduleID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to run custom automation")
	}

	var created []models.CanvasEvent
	events := contexts.NewEventContext(db, trigger, nil, func(newEvents []models.CanvasEvent) {
		created = append(created, newEvents...)
	})
	if err := events.Emit("scheduler.tick", map[string]any{}); err != nil {
		return nil, factoryErrorToStatus(err, "failed to run custom automation")
	}
	if len(created) == 0 {
		return nil, factoryErrorToStatus(errors.New("custom automation did not create a run"), "failed to run custom automation")
	}
	event := &created[0]
	if err := messages.PublishCanvasEventCreatedMessage(event); err != nil {
		log.WithError(err).Warnf("custom automation: failed to publish event %s", event.ID)
	}
	return &pb.RunFactoryCustomAutomationResponse{
		RunId:   event.RunID.String(),
		EventId: event.ID.String(),
		RunIds:  []string{event.RunID.String()},
	}, nil
}

func columnStartTriggerID(version *models.CanvasVersion) string {
	if version == nil {
		return ""
	}
	for _, node := range version.Nodes {
		if node.Type != models.NodeTypeTrigger || node.ComponentName() != "start" || node.ErrorMessage != nil {
			continue
		}
		template, _ := node.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
		if !triggerMetadataHasMode(template, "manual") {
			continue
		}
		if models.CanvasTriggerReachesAgentRunner(version.Nodes, version.Edges, node.ID) {
			return node.ID
		}
	}
	return ""
}

func emitColumnCustomAutomation(db *gorm.DB, canvas *models.Canvas, triggerID string) (*pb.RunFactoryCustomAutomationResponse, error) {
	trigger, err := models.FindCanvasNode(db, canvas.ID, triggerID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to run custom automation")
	}
	if trigger.State != models.CanvasNodeStateReady {
		return nil, grpcerrors.FailedPrecondition(nil, "The board trigger is not ready to start a run.")
	}
	var created []models.CanvasEvent
	events := contexts.NewEventContext(db, trigger, nil, func(newEvents []models.CanvasEvent) {
		created = append(created, newEvents...)
	})
	if err := events.Emit("manual.run", map[string]any{}); err != nil {
		return nil, factoryErrorToStatus(err, "failed to run custom automation")
	}
	if len(created) == 0 {
		return nil, factoryErrorToStatus(errors.New("custom automation did not create a run"), "failed to run custom automation")
	}
	event := &created[0]
	if err := messages.PublishCanvasEventCreatedMessage(event); err != nil {
		log.WithError(err).Warnf("custom automation: failed to publish event %s", event.ID)
	}
	return &pb.RunFactoryCustomAutomationResponse{
		RunId:   event.RunID.String(),
		EventId: event.ID.String(),
		RunIds:  []string{event.RunID.String()},
	}, nil
}

func taskCustomAutomationEntryID(version *models.CanvasVersion, mode string) string {
	if version == nil {
		return ""
	}
	for _, node := range version.Nodes {
		if node.Type != models.NodeTypeTrigger || (node.ComponentName() != "github.onPullRequest" && node.ComponentName() != "bitbucket.onPullRequest") {
			continue
		}
		template, _ := node.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
		if mode != "" && !triggerMetadataHasMode(template, mode) {
			continue
		}
		if models.CanvasTriggerReachesAgentRunner(version.Nodes, version.Edges, node.ID) {
			return node.ID
		}
	}
	return ""
}

func scheduledCustomAutomationTriggerID(version *models.CanvasVersion) string {
	if version == nil {
		return ""
	}
	for _, node := range version.Nodes {
		if node.Type == models.NodeTypeTrigger && node.ComponentName() == "schedule" && models.CanvasTriggerReachesAgentRunner(version.Nodes, version.Edges, node.ID) {
			return node.ID
		}
	}
	return ""
}

func startCustomAutomation(
	ctx context.Context,
	db *gorm.DB,
	deps IntakeDependencies,
	factory *models.Factory,
	canvas *models.Canvas,
	order *models.FactoryWorkOrder,
	automatic bool,
	target uuid.UUID,
) ([]*models.CanvasEvent, error) {
	column := ""
	if canvas.ColumnKey != nil {
		column = *canvas.ColumnKey
	}
	if strings.HasPrefix(column, "custom-") {
		return nil, grpcFailedPrecondition("Start this automation through the task stage action.")
	}
	if column == models.CanvasColumnKeyBacklog {
		event, err := contexts.StartBacklogCustomAutomation(db, factory, canvas, order, automatic)
		if err != nil || event == nil {
			return nil, err
		}
		return []*models.CanvasEvent{event}, nil
	}
	if column == models.CanvasColumnKeyImplement || column == models.CanvasColumnKeyDone {
		event, err := contexts.StartTaskColumnCustomAutomation(db, factory, canvas, order, automatic)
		if err != nil || event == nil {
			return nil, err
		}
		return []*models.CanvasEvent{event}, nil
	}
	if err := requireWorkOrderInVerify(db, order); err != nil {
		return nil, err
	}
	pullRequests, err := trackedPullRequests(db, order.ID)
	if err != nil {
		return nil, err
	}
	if len(pullRequests) == 0 {
		return nil, grpcFailedPrecondition("The task has no pull request.")
	}
	openPullRequests := slices.DeleteFunc(slices.Clone(pullRequests), func(pullRequest models.FactoryPullRequest) bool {
		return pullRequest.State != models.FactoryPullRequestStateOpen || (target != uuid.Nil && pullRequest.ID != target)
	})
	if len(openPullRequests) == 0 {
		return nil, grpcFailedPrecondition("The pull request is not open.")
	}
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
	if err != nil {
		return nil, err
	}
	mode := "manual"
	if automatic {
		mode = "automatic"
	}
	triggerID := taskCustomAutomationEntryID(version, mode)
	if triggerID == "" {
		return nil, grpcFailedPrecondition("The automation has no matching task trigger.")
	}
	trigger, err := models.FindCanvasNode(db, canvas.ID, triggerID)
	if err != nil {
		return nil, err
	}

	openPullRequests = slices.DeleteFunc(openPullRequests, func(pullRequest models.FactoryPullRequest) bool {
		return !customAutomationCoversRepository(trigger, pullRequest.Repository)
	})
	if len(openPullRequests) == 0 {
		if automatic {
			return nil, nil
		}
		return nil, grpcFailedPrecondition("The task has no open pull request in a repository of this automation.")
	}

	// A task can have one pull request in each workspace repository. Each
	// pull request gets its own run, like merge confidence. Load every pull
	// request before the first event is saved, so a failed GitHub request
	// does not leave runs that a retry starts again.
	starts := make([]customAutomationStart, 0, len(openPullRequests))
	for i := range openPullRequests {
		payload, revision, payloadType, err := customAutomationPullRequestPayload(ctx, db, deps, factory, order, &openPullRequests[i])
		if err != nil {
			return nil, err
		}
		key := openPullRequests[i].ID.String() + "|" + revision
		if findIntakeNode(version.Nodes, reviewCheckNodeID) != nil {
			if checksStartupExcludesDraft(trigger, openPullRequests[i].Provider, payload) {
				continue
			}
			// Use the webhook policy so startup and delivery share the same comparison key.
			key = ""
		}
		starts = append(starts, customAutomationStart{dedupKey: key, payloadType: payloadType, payload: payload})
	}
	if len(starts) == 0 && !automatic {
		return nil, grpcFailedPrecondition("All matching pull requests are drafts.")
	}
	events := make([]*models.CanvasEvent, 0, len(starts))
	err = db.Transaction(func(tx *gorm.DB) error {
		for _, start := range starts {
			event, err := emitCustomAutomationStart(tx, canvas, trigger, start, automatic)
			if err != nil {
				return err
			}
			if event != nil {
				events = append(events, event)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return events, nil
}

func startCustomStageAutomation(db *gorm.DB, factory *models.Factory, canvas *models.Canvas, order *models.FactoryWorkOrder) (*pb.RunFactoryCustomAutomationResponse, error) {
	var result *models.FactoryLineStepResult
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := models.LockFactoryWorkOrder(tx, order.ID); err != nil {
			return err
		}
		current, err := factory.FindWorkOrder(tx, order.ID)
		if err != nil {
			return err
		}
		result, err = current.StartCustomStageAutomation(tx, canvas.ID, *canvas.ColumnKey)
		return err
	})
	if err != nil {
		return nil, factoryErrorToStatus(grpcFailedPrecondition(err.Error()), "failed to run custom automation")
	}
	publishDispatchedWorkOrder(log.WithField("order_id", order.ID), factory.OrganizationID, factory.ID, order, nil, order.State, []*models.FactoryLineStepResult{result})
	response := &pb.RunFactoryCustomAutomationResponse{}
	if result != nil && result.Run != nil {
		response.RunId = result.Run.ID.String()
		response.RunIds = []string{response.RunId}
	}
	if result != nil && result.QueueItem != nil {
		response.QueueItemId = result.QueueItem.ID.String()
	}
	return response, nil
}

type customAutomationStart struct {
	dedupKey    string
	payloadType string
	payload     map[string]any
}

// customAutomationCoversRepository reports whether the automation checks out
// the repository. An automation saved before workspace scope checks out its
// configured repository only.
func customAutomationCoversRepository(trigger *models.CanvasNode, repository string) bool {
	configured, _ := trigger.Configuration.Data()["repository"].(string)
	return models.IsWorkspaceRepositoriesExpression(configured) || strings.EqualFold(strings.TrimSpace(configured), strings.TrimSpace(repository))
}

func emitCustomAutomationStart(
	db *gorm.DB,
	canvas *models.Canvas,
	trigger *models.CanvasNode,
	start customAutomationStart,
	automatic bool,
) (*models.CanvasEvent, error) {
	var created []models.CanvasEvent
	events := contexts.NewEventContext(db, trigger, nil, func(events []models.CanvasEvent) {
		created = append(created, events...)
	})
	var err error
	if automatic {
		err = events.EmitDeduplicated(start.payloadType, start.payload, start.dedupKey)
	} else {
		err = events.Emit("factory.customAutomation", start.payload)
	}
	if err != nil {
		return nil, err
	}
	if len(created) == 0 {
		if automatic {
			return nil, nil
		}
		return nil, grpcFailedPrecondition("SuperPlane could not start the automation.")
	}
	event := &created[0]
	run, err := models.FindCanvasRunInTransaction(db, canvas.ID, event.RunID)
	if err != nil {
		return nil, err
	}
	if err := models.MaybeLinkCustomAutomationRun(db, canvas, event, run); err != nil {
		return nil, err
	}
	return event, nil
}

func customAutomationPullRequestPayload(
	ctx context.Context,
	db *gorm.DB,
	deps IntakeDependencies,
	factory *models.Factory,
	order *models.FactoryWorkOrder,
	pullRequest *models.FactoryPullRequest,
) (map[string]any, string, string, error) {
	if pullRequest.Provider == models.FactoryPullRequestProviderBitbucket {
		client, err := newFactoryBitbucketAPI(db, deps, factory)
		if err != nil {
			return nil, "", "", err
		}
		current, err := client.GetPullRequest(pullRequest.Repository, pullRequest.Number)
		if err != nil {
			return nil, "", "", fmt.Errorf("get current Bitbucket pull request: %w", err)
		}
		if current == nil {
			return nil, "", "", errFactoryPullRequestMissing
		}
		revision := strings.TrimSpace(current.SourceHash)
		if revision == "" {
			return nil, "", "", grpcFailedPrecondition("The pull request has no head revision.")
		}
		return bitbucketCustomAutomationEventData(pullRequest, order, current.SourceBr, revision), revision, "bitbucket.pullRequest", nil
	}

	client, err := newFactoryGitHubAPI(db, deps, factory)
	if err != nil {
		return nil, "", "", err
	}
	current, _, err := client.GetPullRequest(ctx, pullRequest.Repository, int(pullRequest.Number))
	if err != nil {
		return nil, "", "", fmt.Errorf("get current GitHub pull request: %w", err)
	}
	if current == nil {
		return nil, "", "", errFactoryPullRequestMissing
	}
	revision := strings.TrimSpace(current.GetHead().GetSHA())
	if revision == "" {
		return nil, "", "", grpcFailedPrecondition("The pull request has no head revision.")
	}
	payload, err := pullRequestChecksEventData(pullRequest, order, current)
	return payload, revision, "github.pullRequest", err
}

func bitbucketCustomAutomationEventData(
	pullRequest *models.FactoryPullRequest,
	order *models.FactoryWorkOrder,
	headBranch, revision string,
) map[string]any {
	return map[string]any{
		"action": "updated",
		"repository": map[string]any{
			"full_name": pullRequest.Repository,
		},
		"pullrequest": map[string]any{
			"id":    pullRequest.Number,
			"title": pullRequest.Title,
			"links": map[string]any{"html": map[string]any{"href": pullRequest.URL}},
			"source": map[string]any{
				"branch": map[string]any{"name": headBranch},
				"commit": map[string]any{"hash": revision},
			},
		},
		"pullRequest": map[string]any{
			"id":          pullRequest.ID.String(),
			"workOrderId": pullRequest.WorkOrderID.String(),
			"provider":    pullRequest.Provider,
			"repository":  pullRequest.Repository,
			"number":      pullRequest.Number,
			"url":         pullRequest.URL,
			"title":       pullRequest.Title,
			"state":       pullRequest.State,
		},
		"workOrder": verifyTaskPayload(order),
	}
}

func requireWorkOrderInVerify(tx *gorm.DB, order *models.FactoryWorkOrder) error {
	if order == nil {
		return grpcFailedPrecondition("The task is not in Verify.")
	}
	inVerify, err := order.IsWaitingAfterPassedStage(tx)
	if err != nil {
		return err
	}
	if !inVerify {
		return grpcFailedPrecondition("The task is not in Verify.")
	}
	return nil
}

func customAutomationCanvasMode(tx *gorm.DB, canvas *models.Canvas) (pb.FactoryCustomAutomation_StartMode, error) {
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
	if err != nil {
		return pb.FactoryCustomAutomation_START_MODE_UNSPECIFIED, err
	}
	return customAutomationCanvasModeFromVersion(version)
}

func customAutomationCanvasModeFromVersion(version *models.CanvasVersion) (pb.FactoryCustomAutomation_StartMode, error) {
	found := pb.FactoryCustomAutomation_START_MODE_UNSPECIFIED
	sawTrigger := false
	for i := range version.Nodes {
		node := version.Nodes[i]
		if node.Type != models.NodeTypeTrigger {
			continue
		}
		sawTrigger = true
		template, _ := node.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
		if triggerMetadataHasMode(template, "automatic") {
			return pb.FactoryCustomAutomation_START_MODE_AUTOMATIC, nil
		}
		if triggerMetadataHasMode(template, "leave") {
			if found != pb.FactoryCustomAutomation_START_MODE_MANUAL {
				found = pb.FactoryCustomAutomation_START_MODE_ON_LEAVE
			}
			continue
		}
		if triggerMetadataHasMode(template, "manual") {
			found = pb.FactoryCustomAutomation_START_MODE_MANUAL
			continue
		}
		if triggerMetadataHasMode(template, "webhook") {
			if found == pb.FactoryCustomAutomation_START_MODE_UNSPECIFIED {
				found = pb.FactoryCustomAutomation_START_MODE_WEBHOOK
			}
			continue
		}
		if found != pb.FactoryCustomAutomation_START_MODE_MANUAL && found != pb.FactoryCustomAutomation_START_MODE_ON_LEAVE {
			found = pb.FactoryCustomAutomation_START_MODE_SCHEDULED
		}
	}
	if !sawTrigger || found == pb.FactoryCustomAutomation_START_MODE_UNSPECIFIED {
		return pb.FactoryCustomAutomation_START_MODE_UNSPECIFIED, errors.New("custom automation trigger is missing")
	}
	return found, nil
}

func customAutomationAllowsManualStart(version *models.CanvasVersion) bool {
	if version == nil {
		return false
	}
	for i := range version.Nodes {
		node := version.Nodes[i]
		if node.Type != models.NodeTypeTrigger || node.ComponentName() == "start" || node.ComponentName() == "schedule" || node.ComponentName() == factorycomponent.OnWebhookTriggerName {
			continue
		}
		template, _ := node.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
		if !triggerMetadataHasMode(template, "manual") {
			continue
		}
		if models.CanvasTriggerReachesAgentRunner(version.Nodes, version.Edges, node.ID) {
			return true
		}
	}
	return false
}

func triggerMetadataHasMode(template map[string]any, mode string) bool {
	if template["startMode"] == mode {
		return true
	}
	for _, kind := range metadataStrings(template, "triggerKinds") {
		if kind == mode {
			return true
		}
	}
	return mode == "manual" && template["manualStart"] == true
}

func grpcFailedPrecondition(message string) error {
	return grpcerrors.FailedPrecondition(errors.New(message), message)
}

func verifyTaskPayload(order *models.FactoryWorkOrder) map[string]any {
	task := map[string]any{"id": order.ID.String(), "title": order.Title, "description": order.Description}
	order.AddLabelsToPayload(task)
	return task
}

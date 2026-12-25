package factories

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/go-github/v84/github"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

func ResumeHandOffWorkOrder(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.ResumeHandOffWorkOrderRequest) (*pb.ResumeHandOffWorkOrderResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, err
	}
	actor, err := codexCallerID(ctx)
	if err != nil {
		return nil, err
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load workspace")
	}
	order, err := findWorkOrder(db, factory, req.GetOrderId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load task")
	}
	if order.PendingHandOff == nil {
		return nil, grpcFailedPrecondition("This task has no pending handoff.")
	}
	intent := order.PendingHandOff.Data()
	lineName := strings.TrimSpace(req.GetLineName())
	var pullRequests []*handOffPullRequest
	if intent.Column == HandOffColumnVerify {
		// Reject the wrong line before contacting the pull request provider.
		if lineName != "" {
			if _, err := resolveSavedHandOffLine(db, factory, intent, lineName); err != nil {
				return nil, factoryErrorToStatus(err, "failed to resume handoff")
			}
		}
		pullRequests, err = loadOpenPendingHandOffPullRequests(ctx, db, deps, factory, intent)
		if err != nil {
			return nil, factoryErrorToStatus(err, "failed to load pull request")
		}
		if len(pullRequests) == 0 {
			return discardStaleHandOff(ctx, factory, order, intent, lineName)
		}
	}
	var dispatched *workOrderLineDispatchResult
	var startIndex int
	var implementIndex int
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := order.LockForUpdate(tx); err != nil {
			return err
		}
		if order.PendingHandOff == nil || !order.IsDispatchable() || !order.PendingHandOff.Data().Equal(intent) {
			return grpcFailedPrecondition("This handoff changed. Reload the task and try again.")
		}
		line, err := resolveSavedHandOffLine(tx, factory, intent, lineName)
		if err != nil {
			return err
		}
		if err := assignWorkOrderStarter(tx, factory, order, &actor); err != nil {
			return err
		}
		if err := order.RequireExecutionOwner(tx, false); err != nil {
			return err
		}
		stages, err := classifyHandOffStages(tx, factory, line)
		if err != nil {
			return err
		}
		switch intent.Column {
		case HandOffColumnImplement:
			steps, planErr := line.ExecutionPlan(tx)
			if planErr != nil {
				return planErr
			}
			implementIndex, startIndex, err = resolveImplementationStart(line, stages, steps)
		case HandOffColumnVerify:
			startIndex, err = resolveVerifyStageIndex(stages)
		default:
			return invalidArgument("The pending handoff stage is invalid.")
		}
		if err != nil {
			return err
		}
		if err := order.SetPendingHandOff(tx, nil); err != nil {
			return err
		}
		if intent.Column == HandOffColumnImplement {
			dispatched, err = dispatchWorkOrderOnLineTx(tx, factory, order.ID, line, &actor, startIndex, false, models.FactoryLineStartOptions{Model: req.GetModel(), ThinkingLevel: req.GetThinkingLevel(), CursorVariant: req.GetCursorVariant()})
			if err == nil {
				order = dispatched.order
			}
			return err
		}
		if err := validateVerifyHandOffModel(tx, factory, order, line, req.GetModel()); err != nil {
			return err
		}
		// Verify records a passed stage without running any line steps.
		normalizedThinking, err := runner.NormalizeDispatchThinkingLevel(req.GetThinkingLevel())
		if err != nil {
			return invalidArgument(err.Error())
		}
		return recordVerifyHandOff(tx, factory, order, line, &actor, pullRequests, startIndex, models.FactoryLineStartOptions{Model: req.GetModel(), ThinkingLevel: normalizedThinking})
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to resume handoff")
	}
	if dispatched != nil {
		publishDispatchedWorkOrder(dispatched.logger, orgID, factory.ID, order, &actor, dispatched.fromState, dispatched.startedSteps)
		startColumnLeaveAfterDispatch(db, dispatched)
		startImplementColumnAutomations(db, dispatched.logger, dispatched.factory, dispatched.order, implementIndex)
	} else {
		if _, err := publishVerificationHandOff(ctx, deps, db, factory, order); err != nil {
			return nil, factoryErrorToStatus(err, "failed to refresh pull request")
		}
		if err := StartColumnLeaveCustomAutomations(db, factory, order, models.CanvasColumnKeyBacklog, ""); err != nil {
			log.WithError(err).Warnf("Failed to start Backlog leave automation for order %s", order.ID)
		}
	}
	serialized, err := loadAndSerializeWorkOrder(ctx, factory, order)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load task")
	}
	return &pb.ResumeHandOffWorkOrderResponse{Order: serialized, Column: intent.Column}, nil
}

func resolveSavedHandOffLine(tx *gorm.DB, factory *models.Factory, intent models.PendingHandOff, lineName string) (*models.FactoryLine, error) {
	line, err := factory.FindLine(tx, intent.LineID)
	if err != nil {
		return nil, err
	}
	if lineName != "" && line.Name != lineName {
		return nil, invalidArgument(fmt.Sprintf("The pending handoff uses line %q.", line.Name))
	}
	return line, nil
}

// loadOpenPendingHandOffPullRequests loads the saved pull requests and keeps
// the open ones. A pull request that was deleted or closed after the handoff
// was saved is skipped.
func loadOpenPendingHandOffPullRequests(
	ctx context.Context,
	db *gorm.DB,
	deps IntakeDependencies,
	factory *models.Factory,
	intent models.PendingHandOff,
) ([]*handOffPullRequest, error) {
	open := []*handOffPullRequest{}
	for _, rawURL := range intent.URLs() {
		pullRequest, err := loadHandOffPullRequest(ctx, db, deps, factory, rawURL)
		if isHandOffPullRequestGone(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(strings.TrimSpace(pullRequest.State), models.FactoryPullRequestStateOpen) {
			continue
		}
		open = append(open, pullRequest)
	}
	return open, nil
}

// isHandOffPullRequestGone reports whether the provider confirmed that the
// saved pull request no longer exists. Other load errors, such as timeouts or
// rate limits, are temporary and must keep the saved handoff.
func isHandOffPullRequestGone(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errFactoryPullRequestMissing) {
		return true
	}
	var githubErr *github.ErrorResponse
	if errors.As(err, &githubErr) && githubErr.Response != nil {
		return isGoneStatus(githubErr.Response.StatusCode)
	}
	var bitbucketErr *bitbucket.APIError
	if errors.As(err, &bitbucketErr) {
		return isGoneStatus(bitbucketErr.StatusCode)
	}
	return false
}

func isGoneStatus(status int) bool {
	return status == http.StatusNotFound || status == http.StatusGone
}

// discardStaleHandOff clears a saved verify handoff whose pull request is no
// longer open. The task stays in the backlog with its plan, so a member can
// start it on any line.
func discardStaleHandOff(ctx context.Context, factory *models.Factory, order *models.FactoryWorkOrder, intent models.PendingHandOff, lineName string) (*pb.ResumeHandOffWorkOrderResponse, error) {
	err := database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := order.LockForUpdate(tx); err != nil {
			return err
		}
		if order.PendingHandOff == nil || !order.IsDispatchable() || !order.PendingHandOff.Data().Equal(intent) {
			return grpcFailedPrecondition("This handoff changed. Reload the task and try again.")
		}
		if lineName != "" {
			if _, err := resolveSavedHandOffLine(tx, factory, intent, lineName); err != nil {
				return err
			}
		}
		return order.SetPendingHandOff(tx, nil)
	})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to discard handoff")
	}
	if err := messages.PublishFactoryWorkOrderUpdated(factory.ID.String(), order.ID.String(), factoryevents.EventTypeOrderUpdated); err != nil {
		log.WithError(err).Warn("Failed to publish discarded handoff")
	}
	serialized, err := loadAndSerializeWorkOrder(ctx, factory, order)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load task")
	}
	return &pb.ResumeHandOffWorkOrderResponse{Order: serialized, Column: "backlog"}, nil
}

func validateVerifyHandOffModel(tx *gorm.DB, factory *models.Factory, order *models.FactoryWorkOrder, line *models.FactoryLine, model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil
	}
	ownerID := subscriptionOrderOwnerID(tx, order)
	catalog, err := loadVerifyHandOffModelCatalog(tx, factory, line, lineRunnerModelOwners{subscription: ownerID, cursor: ownerID})
	if err != nil {
		return err
	}
	if _, ok := catalog.names[model]; !ok {
		return invalidArgument("The selected model is unavailable for this task owner.")
	}
	return nil
}

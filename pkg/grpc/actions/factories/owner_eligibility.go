package factories

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

func requireSubscriptionConnection(tx *gorm.DB, factory *models.Factory, provider models.SubscriptionProvider, callerID uuid.UUID) error {
	if provider == models.SubscriptionProviderCursor {
		if err := models.RequireCursorAdmission(tx, factory.OrganizationID); err != nil {
			return err
		}
	} else if _, err := models.ActiveCodexMember(tx, factory.OrganizationID, callerID); err != nil {
		return err
	}
	eligible, err := models.SubscriptionOwnerEligibleFor(tx, provider, factory.OrganizationID, factory.ID, callerID)
	if err != nil {
		return err
	}
	if !eligible {
		return subscriptionConnectionRequired(provider)
	}
	return nil
}

// requireCallerSubscriptionConnection checks the caller's connection for the
// subscription provider of the workspace.
func requireCallerSubscriptionConnection(tx *gorm.DB, factory *models.Factory, callerID uuid.UUID) error {
	provider := factory.SubscriptionProvider()
	if provider == "" {
		return nil
	}
	return requireSubscriptionConnection(tx, factory, provider, callerID)
}

// Check ownership restrictions before offering connection setup. A reconnect
// must never allow a member to take a task from an active runner.
func updateInteractiveWorkOrderAssignees(tx *gorm.DB, factory *models.Factory, order *models.FactoryWorkOrder, ids []uuid.UUID, callerID uuid.UUID) error {
	err := order.UpdateAssignees(tx, ids, callerID)
	if err != nil && !errors.Is(err, models.ErrSubscriptionOwnerInvalid) {
		return err
	}
	if slices.Contains(ids, callerID) {
		if connectionErr := requireCallerSubscriptionConnection(tx, factory, callerID); connectionErr != nil {
			return connectionErr
		}
	}
	return err
}

// assignWorkOrderStarter fills missing ownership in subscription workspaces.
// For Cursor, only the saved owner needs a connection. Other providers also
// require the caller's connection.
func assignWorkOrderStarter(tx *gorm.DB, factory *models.Factory, order *models.FactoryWorkOrder, actor *uuid.UUID) error {
	if actor == nil || !factory.OnboardingConfigValue().CodexSubscription {
		return nil
	}
	owners, err := order.ListAssignees(tx)
	if err != nil {
		return err
	}
	if len(owners) == 1 && owners[0].UserID == *actor {
		return requireCallerSubscriptionConnection(tx, factory, *actor)
	}
	if len(owners) > 0 {
		blocked, err := order.SubscriptionOwnershipBlockedForStart(tx)
		if err != nil {
			return err
		}
		if blocked {
			return models.ErrSubscriptionOwnerBusy
		}
		if factory.SubscriptionProvider() == models.SubscriptionProviderCursor {
			// The dispatch path checks the saved owner under the task lock.
			return models.CheckCursorMemberForRead(tx, factory.OrganizationID, *actor)
		}
		return requireCallerSubscriptionConnection(tx, factory, *actor)
	}
	err = order.AssignStarter(tx, *actor)
	if err != nil && !errors.Is(err, models.ErrSubscriptionOwnerInvalid) {
		return err
	}
	if connectionErr := requireCallerSubscriptionConnection(tx, factory, *actor); connectionErr != nil {
		return connectionErr
	}
	return err
}

func resolveModelCatalogOwner(ctx context.Context, tx *gorm.DB, f *models.Factory, orderRef string) (uuid.UUID, error) {
	if !f.OnboardingConfigValue().CodexSubscription {
		return uuid.Nil, nil
	}
	callerID, err := codexCallerID(ctx)
	if err != nil {
		return uuid.Nil, err
	}
	return f.ResolveSubscriptionCatalogOwner(tx, callerID, orderRef)
}

func subscriptionOrderOwnerID(tx *gorm.DB, order *models.FactoryWorkOrder) uuid.UUID {
	owners, err := order.ListAssignees(tx)
	if err != nil || len(owners) != 1 {
		return uuid.Nil
	}
	return owners[0].UserID
}

func ListFactoryOwnerEligibility(ctx context.Context, organizationID string, req *pb.ListFactoryOwnerEligibilityRequest) (*pb.ListFactoryOwnerEligibilityResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, err
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load owner eligibility")
	}
	provider := factory.SubscriptionProvider()
	if req.GetProspectiveSubscription() {
		provider = prospectiveSubscriptionProvider(req.GetProspectiveSubscriptionProvider())
	}
	if provider == models.SubscriptionProviderClaude {
		if err := models.CheckClaudeSubscriptionAccess(db, orgID); err != nil {
			return nil, factoryErrorToStatus(err, "failed to load owner eligibility")
		}
	}
	response := &pb.ListFactoryOwnerEligibilityResponse{Subscription: provider != "", OwnershipChangeAllowed: true}
	if provider == models.SubscriptionProviderCursor {
		enabled, err := models.OrganizationHasExperimentalFeatures(db, orgID, features.FeatureCursor)
		if err != nil {
			return nil, factoryErrorToStatus(err, "failed to load owner eligibility")
		}
		if !enabled {
			return nil, factoryErrorToStatus(models.ErrCursorFeatureDisabled, "failed to load owner eligibility")
		}
		if req.GetProspectiveSubscription() {
			response.AffectedAutomations, err = cursorAffectedAutomations(db, factory)
			if err != nil {
				return nil, factoryErrorToStatus(err, "failed to preview Grok Build automations")
			}
		}
	}
	if req.GetOrderId() != "" && response.Subscription {
		order, err := findWorkOrder(db, factory, req.GetOrderId())
		if err != nil {
			return nil, factoryErrorToStatus(err, "failed to load task")
		}
		blocked, err := order.SubscriptionOwnershipBlocked(db)
		if err != nil {
			return nil, factoryErrorToStatus(err, "failed to load task ownership restrictions")
		}
		response.OwnershipChangeAllowed = !blocked
		if blocked {
			response.RestrictionReason = models.ErrSubscriptionOwnerBusy.Error()
		}
	}
	users, err := models.ListHumanUsersInOrganization(db, orgID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load workspace members")
	}
	for _, user := range users {
		member := &pb.FactoryOwnerEligibility{UserId: user.ID.String(), Eligible: true}
		if response.Subscription {
			member.Eligible, err = models.SubscriptionOwnerEligibleFor(db, provider, orgID, factory.ID, user.ID)
			if err != nil {
				return nil, factoryErrorToStatus(err, "failed to load owner eligibility")
			}
			if !member.Eligible {
				member.Reason = subscriptionOwnerReason(provider)
			}
		}
		response.Members = append(response.Members, member)
	}
	return response, nil
}

func requireWorkspaceSubscriptionAccess(tx *gorm.DB, orgID uuid.UUID, provider models.SubscriptionProvider) error {
	if provider == models.SubscriptionProviderCursor {
		return models.RequireCursorAdmission(tx, orgID)
	}
	if provider == models.SubscriptionProviderClaude {
		return models.RequireClaudeSubscriptionAccess(tx, orgID)
	}
	return nil
}

// prospectiveSubscriptionProvider reads the provider of a planned switch.
// An empty value keeps the ChatGPT behavior of older clients.
func prospectiveSubscriptionProvider(value string) models.SubscriptionProvider {
	if strings.TrimSpace(value) == string(models.SubscriptionProviderCursor) {
		return models.SubscriptionProviderCursor
	}
	if strings.TrimSpace(value) == string(models.SubscriptionProviderClaude) {
		return models.SubscriptionProviderClaude
	}
	return models.SubscriptionProviderCodex
}

func subscriptionOwnerReason(provider models.SubscriptionProvider) string {
	if provider == models.SubscriptionProviderCursor {
		return "Connect Grok Build and refresh your models in this organization."
	}
	if provider == models.SubscriptionProviderClaude {
		return "Connect Claude in this organization."
	}
	return "Connect Codex in this organization."
}

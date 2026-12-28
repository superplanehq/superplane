package factories

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/productanalytics"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

// Search uses the workspace connection, never credentials supplied by the caller.
func SearchFactoryPullRequestImportItems(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.SearchFactoryPullRequestImportItemsRequest) (*pb.SearchFactoryPullRequestImportItemsResponse, error) {
	db := database.DB(ctx)
	factory, err := pullRequestImportFactory(db, organizationID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to search pull requests")
	}
	query := strings.TrimSpace(req.GetQuery())
	limit := int(req.GetLimit())
	if limit <= 0 {
		limit = 5
	}
	limit = min(limit, 50)
	items, err := searchPullRequestImportItems(ctx, db, deps, factory, query, limit)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to search pull requests")
	}
	if err := attachExistingPullRequestImportTasks(ctx, factory, items); err != nil {
		return nil, factoryErrorToStatus(err, "failed to load imported tasks")
	}
	return &pb.SearchFactoryPullRequestImportItemsResponse{Items: items}, nil
}

func ImportFactoryPullRequest(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.ImportFactoryPullRequestRequest) (*pb.ImportFactoryPullRequestResponse, error) {
	db := database.DB(ctx)
	factory, err := pullRequestImportFactory(db, organizationID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to import pull request")
	}
	existing, err := existingPullRequestImport(db, factory, req.GetPullRequestUrl())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to find imported task")
	}
	if existing != nil {
		return serializePullRequestImport(ctx, factory, existing, false)
	}
	userID, ok := authentication.GetUserIdFromMetadata(ctx)
	if !ok {
		return nil, grpcerrors.Unauthenticated(nil, "user not authenticated")
	}
	actor, err := uuid.Parse(userID)
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("invalid user id"), "failed to import pull request")
	}
	lineID, err := uuid.Parse(req.GetLineId())
	if err != nil {
		return nil, factoryErrorToStatus(invalidArgument("invalid line id"), "failed to import pull request")
	}
	order, created, err := importPullRequest(ctx, deps, factory, req.GetPullRequestUrl(), lineID, pullRequestImportCreator{actor: &actor})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to import pull request")
	}
	return serializePullRequestImport(ctx, factory, order, created)
}

// ImportPullRequestFromRun uses the workspace and source run from the authenticated runner scope.
func ImportPullRequestFromRun(ctx context.Context, deps IntakeDependencies, factory *models.Factory, rawURL string, lineID, sourceRunID uuid.UUID, ownerFromPR bool) (*models.FactoryWorkOrder, bool, error) {
	db := database.DB(ctx)
	if _, err := factory.FindLine(db, lineID); err != nil {
		return nil, false, factoryErrorToStatus(err, "failed to find the workspace line")
	}
	parsed, err := validateImportPullRequestURL(db, factory, rawURL)
	if err != nil {
		return nil, false, factoryErrorToStatus(err, "failed to validate pull request")
	}
	if parsed.Provider == models.FactoryPullRequestProviderGitHub {
		host, err := githubcommon.HostFromFactoryOnboarding(db, factory.OrganizationID, factory.OnboardingConfigValue())
		if err != nil {
			return nil, false, factoryErrorToStatus(err, "failed to validate pull request host")
		}
		if !host.IsWebHostname(parsed.Host.WebHostname()) {
			return nil, false, invalidArgument(handOffPullRequestHostMismatch)
		}
	}
	order, created, err := importPullRequest(ctx, deps, factory, rawURL, lineID, pullRequestImportCreator{sourceRun: &sourceRunID, ownerFromPR: ownerFromPR})
	if err != nil {
		return nil, false, factoryErrorToStatus(err, "failed to import pull request")
	}
	return order, created, nil
}

type pullRequestImportCreator struct {
	actor       *uuid.UUID
	sourceRun   *uuid.UUID
	ownerFromPR bool
}

func (creator pullRequestImportCreator) creationAssignees(tx *gorm.DB, factory *models.Factory, pr *handOffPullRequest) ([]uuid.UUID, error) {
	// PR participants cannot opt a member into funding a Cursor automation.
	if creator.sourceRun != nil && factory.SubscriptionProvider() == models.SubscriptionProviderCursor {
		return creator.assignees(tx, factory)
	}
	if creator.ownerFromPR && len(pr.GitHubDotComParticipantIDs) > 0 {
		owner, err := findPullRequestParticipantOwner(tx, factory, pr.GitHubDotComParticipantIDs)
		if err != nil {
			return nil, err
		}
		if owner != uuid.Nil {
			return []uuid.UUID{owner}, nil
		}
	}
	return creator.assignees(tx, factory)
}

func findPullRequestParticipantOwner(tx *gorm.DB, factory *models.Factory, ids []string) (uuid.UUID, error) {
	candidates, err := models.ListTaskOwnerCandidates(tx, factory.OrganizationID, factory.ID)
	if err != nil {
		return uuid.Nil, err
	}
	subscription := factory.OnboardingConfigValue().CodexSubscription
	for _, id := range ids {
		for _, candidate := range candidates {
			if !candidate.HasGitHubID(id) {
				continue
			}
			if subscription {
				eligible, err := models.SubscriptionOwnerEligible(tx, factory.OrganizationID, factory.ID, candidate.UserID)
				if err != nil {
					return uuid.Nil, err
				}
				if !eligible {
					continue
				}
			}
			return candidate.UserID, nil
		}
	}
	return uuid.Nil, nil
}

func (creator pullRequestImportCreator) assignees(tx *gorm.DB, factory *models.Factory) ([]uuid.UUID, error) {
	if creator.sourceRun != nil {
		return factory.TasklessCreationAssignees(tx, *creator.sourceRun)
	}
	if err := requireCallerSubscriptionConnection(tx, factory, *creator.actor); err != nil {
		return nil, err
	}
	assignees, err := factory.DefaultSubscriptionAssignees(tx, creator.actor)
	if provider := factory.SubscriptionProvider(); err == nil && provider != "" && len(assignees) == 0 {
		return nil, subscriptionConnectionRequired(provider)
	}
	return assignees, err
}

func importPullRequest(ctx context.Context, deps IntakeDependencies, factory *models.Factory, rawURL string, lineID uuid.UUID, creator pullRequestImportCreator) (*models.FactoryWorkOrder, bool, error) {
	db := database.DB(ctx)
	// An existing task, including an archived task, keeps ownership of the PR.
	existing, err := existingPullRequestImport(db, factory, rawURL)
	if err != nil || existing != nil {
		return existing, false, err
	}
	// Fetch again at selection time so task content and eligibility use current metadata.
	pr, err := loadHandOffPullRequest(ctx, db, deps, factory, rawURL)
	if err != nil {
		return nil, false, err
	}
	var order *models.FactoryWorkOrder
	err = db.Transaction(func(tx *gorm.DB) error {
		assignees, err := creator.creationAssignees(tx, factory, pr)
		if err != nil {
			return err
		}
		if _, err := validateImportPullRequestURL(tx, factory, rawURL); err != nil {
			return err
		}
		line, err := factory.FindLine(tx, lineID)
		if err != nil {
			return err
		}
		stages, err := classifyHandOffStages(tx, factory, line)
		if err != nil {
			return err
		}
		verifyIndex, err := resolveVerifyStageIndex(stages)
		if err != nil {
			return err
		}
		origin := models.OriginFromImportedIntakeItem(pr.URL, pr.Title)
		order, err = factory.CreateWorkOrderWithOrigin(tx, pr.Title, pr.Description, creator.actor, assignees, creator.sourceRun, origin)
		if err != nil {
			return err
		}
		return recordVerifyHandOff(tx, factory, order, line, creator.actor, []*handOffPullRequest{pr}, verifyIndex, models.FactoryLineStartOptions{})
	})
	if errors.Is(err, models.ErrFactoryPullRequestAlreadyExists) {
		// The losing transaction rolled back the task and sequence allocation.
		existing, lookupErr := existingPullRequestImport(db, factory, rawURL)
		if lookupErr != nil || existing != nil {
			return existing, false, lookupErr
		}
	}
	if err != nil {
		return nil, false, err
	}
	captureFactoryProductEvent(ctx, db, factory, order.ID,
		productanalytics.EventFactoryTaskCreated,
		productanalytics.StableEventID(productanalytics.EventFactoryTaskCreated, order.ID.String()),
		productanalytics.Properties{"creation_source": "pull_request_import"},
	)
	if _, err := publishVerificationHandOff(ctx, deps, db, factory, order); err != nil {
		return nil, false, err
	}
	return order, true, nil
}

func serializePullRequestImport(ctx context.Context, factory *models.Factory, order *models.FactoryWorkOrder, created bool) (*pb.ImportFactoryPullRequestResponse, error) {
	serialized, err := loadAndSerializeWorkOrder(ctx, factory, order)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load imported task")
	}
	return &pb.ImportFactoryPullRequestResponse{Order: serialized, Created: created}, nil
}

func pullRequestImportFactory(db *gorm.DB, organizationID, factoryID string) (*models.Factory, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, err
	}
	factory, err := findFactory(db, orgID, factoryID)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(factory.OnboardingConfigValue().AppRepository) == "" {
		return nil, invalidArgument("This workspace has no repository.")
	}
	return factory, nil
}

func validateImportPullRequestURL(db *gorm.DB, factory *models.Factory, rawURL string) (parsedHandOffPullRequestURL, error) {
	parsed, err := validateHandOffPullRequestURL(factory, rawURL)
	if err != nil {
		return parsed, err
	}
	inWorkspace, err := factory.IsWorkspaceRepository(db, parsed.Repository)
	if err != nil {
		return parsed, err
	}
	if !inWorkspace {
		return parsed, invalidArgument(errPullRequestRepositoryNotInWorkspace)
	}
	return parsed, nil
}

func existingPullRequestImport(db *gorm.DB, factory *models.Factory, rawURL string) (*models.FactoryWorkOrder, error) {
	parsed, err := validateImportPullRequestURL(db, factory, rawURL)
	if err != nil {
		return nil, err
	}
	// Match the provider identity so URL suffixes and repository casing do not matter.
	pr, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{Provider: parsed.Provider, Repository: parsed.Repository, Number: int64(parsed.Number)})
	if errors.Is(err, models.ErrFactoryPullRequestNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	order, err := factory.FindWorkOrder(db, pr.WorkOrderID)
	if err != nil {
		return nil, err
	}
	return order, nil
}

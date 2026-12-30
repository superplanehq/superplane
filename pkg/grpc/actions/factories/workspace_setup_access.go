package factories

import (
	"context"
	"errors"
	"strconv"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/githubapp"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
)

type workspaceSetupCaller struct {
	organization *models.Organization
	user         *models.User
}

// CheckWorkspaceSetup uses the CLI model catalog, including during browser handoffs.
func CheckWorkspaceSetup(ctx context.Context, db *gorm.DB, deps IntakeDependencies, organizationID, repository, host string) (*pb.CheckWorkspaceSetupResponse, error) {
	caller, err := loadWorkspaceSetupCaller(ctx, db, organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not load the workspace setup.")
	}
	if err := caller.requireCreate(ctx, db, deps); err != nil {
		return nil, factoryErrorToStatus(err, "Could not check workspace permissions.")
	}
	host, valid := workspaceconfig.WorkspaceRepositoryHost(host)
	if !valid {
		return nil, grpcerrors.InvalidArgument(nil, "Select a supported Git provider.")
	}

	result := &pb.CheckWorkspaceSetupResponse{}
	if repository != "" {
		if !workspaceconfig.ValidWorkspaceRepository(host, repository) {
			return nil, grpcerrors.InvalidArgument(nil, "Provide a repository in owner/name format.")
		}
		grant, err := caller.resolveRepository(ctx, db, deps, host, repository)
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			result.RepositoryAccessRequired = true
		case err != nil:
			return nil, factoryErrorToStatus(err, "Could not check repository access.")
		default:
			result.Repository = grant.name
		}
	} else {
		list, err := caller.listRepositories(ctx, db, deps, &pb.ListWorkspaceSetupRepositoriesRequest{Limit: 1, RepositoryHost: host})
		if err != nil {
			return nil, factoryErrorToStatus(err, "Could not check repository access.")
		}
		// A continuation lets the terminal check more connections.
		result.RepositoryAccessRequired = len(list.Repositories) == 0 && list.NextCursor == ""
	}
	err = checkWorkspaceSetupBilling(db, caller.organization)
	if grpcerrors.Code(err) == codes.FailedPrecondition {
		result.BillingRequired = true
		return result, nil
	}
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not check billing.")
	}
	if result.Repository != "" {
		sources, err := caller.modelSources(ctx, db, deps, workspaceModelOptions{})
		if err != nil {
			return nil, factoryErrorToStatus(err, "Could not check model sources.")
		}
		result.ModelSources = sources.view
	}
	return result, nil
}

func ListWorkspaceSetupRepositories(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.ListWorkspaceSetupRepositoriesRequest) (*pb.ListWorkspaceSetupRepositoriesResponse, error) {
	db := database.DB(ctx)
	caller, err := loadWorkspaceSetupCaller(ctx, db, organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not load the workspace setup.")
	}
	result, err := caller.listRepositories(ctx, db, deps, req)
	return result, factoryErrorToStatus(err, "Could not list connected repositories.")
}

func loadWorkspaceSetupCaller(ctx context.Context, db *gorm.DB, organizationID string) (*workspaceSetupCaller, error) {
	if organizationID == "" {
		return nil, grpcerrors.Unauthenticated(nil, "Select an organization with superplane context <organization> before you create a workspace.")
	}
	organization, err := models.FindOrganizationByIDInTransaction(db, organizationID)
	if err != nil {
		return nil, err
	}
	user, err := models.FindActiveUserByIDInTransaction(db, organizationID, versionOwnerID(ctx).String())
	if err != nil {
		return nil, err
	}
	return &workspaceSetupCaller{organization: organization, user: user}, nil
}

func (c *workspaceSetupCaller) requireCreate(ctx context.Context, db *gorm.DB, deps IntakeDependencies) error {
	org := c.organization.ID
	if c.organization.IsSuspended() {
		return grpcerrors.FailedPrecondition(nil, "The organization is suspended.")
	}
	actor, err := requireFactoryConfigurationEditor(ctx, db, deps, &models.Factory{OrganizationID: org})
	if err != nil {
		return err
	}
	if err := requireWorkspaceCreationPermission(ctx, deps, actor, org); err != nil {
		return err
	}
	return requireFactoryConfigurationAccess(db, org)
}

func requireWorkspaceCreationPermission(ctx context.Context, deps IntakeDependencies, actor, org uuid.UUID) error {
	allowed, err := deps.AuthService.CheckOrganizationPermission(ctx, actor.String(), org.String(), "factories", "create")
	if err != nil {
		return err
	}
	if !allowed {
		return grpcerrors.PermissionDenied(nil, "Workspace creation permission is required.")
	}
	return nil
}

// RecheckWorkspaceSetupPermissions checks the current permissions before a
// browser request saves a selection that it verified outside the transaction.
func RecheckWorkspaceSetupPermissions(ctx context.Context, db *gorm.DB, deps IntakeDependencies, organizationID, host string) error {
	caller, err := loadWorkspaceSetupCaller(ctx, db, organizationID)
	if err != nil {
		return err
	}
	if err := caller.requireCreate(ctx, db, deps); err != nil {
		return err
	}
	return caller.requireEnterpriseRepositoryAccess(ctx, deps, host)
}

func (c *workspaceSetupCaller) requireEnterpriseRepositoryAccess(ctx context.Context, deps IntakeDependencies, host string) error {
	if host == workspaceconfig.GitHubRepositoryHost || host == workspaceconfig.BitbucketRepositoryHost {
		return nil
	}
	allowed, err := deps.AuthService.CheckOrganizationPermission(ctx, c.user.ID.String(), c.organization.ID.String(), "integrations", "read")
	if err != nil {
		return err
	}
	if !allowed {
		return grpcerrors.PermissionDenied(nil, "Integration read permission is required for GitHub Enterprise repositories.")
	}
	return nil
}

const (
	defaultWorkspaceSetupRepositoryLimit = 50
	maxWorkspaceSetupRepositoryLimit     = 100
)

func (c *workspaceSetupCaller) listRepositories(ctx context.Context, db *gorm.DB, deps IntakeDependencies, req *pb.ListWorkspaceSetupRepositoriesRequest) (*pb.ListWorkspaceSetupRepositoriesResponse, error) {
	host, valid := workspaceconfig.WorkspaceRepositoryHost(req.GetRepositoryHost())
	if !valid {
		return nil, grpcerrors.InvalidArgument(nil, "Select a supported Git provider.")
	}
	if host != workspaceconfig.GitHubRepositoryHost {
		return c.listExternalRepositories(ctx, db, deps, host, req)
	}
	query := models.SetupRepositoryQuery{
		OrganizationID: c.organization.ID,
		Provider:       models.ProviderGitHub,
		Search:         req.GetSearch(),
		Cursor:         req.GetCursor(),
		Limit:          int(req.GetLimit()),
	}
	if query.Limit <= 0 {
		query.Limit = defaultWorkspaceSetupRepositoryLimit
	}
	query.Limit = min(query.Limit, maxWorkspaceSetupRepositoryLimit)
	if c.user.IsHuman() {
		var err error
		query.Catalog, query.ProviderUserID, err = workspaceSetupCatalog(ctx, db, c.user)
		if err != nil {
			return nil, err
		}
	}
	names, nextCursor, err := models.ListSetupRepositoryNames(db, query)
	if err != nil {
		return nil, err
	}
	return &pb.ListWorkspaceSetupRepositoriesResponse{Repositories: names, NextCursor: nextCursor}, nil
}

func workspaceSetupCatalog(ctx context.Context, db *gorm.DB, actor *models.User) (models.SetupRepositoryCatalog, int64, error) {
	id, err := linkedWorkspaceSetupGitHubIdentity(db, actor)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if !githubapp.AccountConnectionRequired(ctx) {
			return models.SetupRepositoryCatalogInstalled, 0, nil
		}
		return models.SetupRepositoryCatalogNone, 0, nil
	}
	if err != nil {
		return models.SetupRepositoryCatalogNone, 0, err
	}
	return models.SetupRepositoryCatalogAccessible, id, nil
}

func linkedWorkspaceSetupGitHubIdentity(db *gorm.DB, actor *models.User) (int64, error) {
	if actor.AccountID == nil || *actor.AccountID == uuid.Nil {
		return 0, gorm.ErrRecordNotFound
	}
	identity, err := models.FindAccountLinkedAccount(db, *actor.AccountID, models.ProviderGitHub)
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseInt(identity.ProviderID, 10, 64)
	if err != nil || id <= 0 {
		return 0, grpcerrors.FailedPrecondition(err, "Reconnect the active GitHub account.")
	}
	return id, nil
}

func findWorkspaceSetupRepository(ctx context.Context, db *gorm.DB, org uuid.UUID, id int64, name string) (*models.GrantedVCSProviderRepository, error) {
	var grant *models.GrantedVCSProviderRepository
	var err error
	if id == 0 {
		grant, err = models.FindOrganizationTaskRepositoryByName(db, org, models.ProviderGitHub, name)
	} else {
		grant, err = models.FindOrganizationTaskRepository(db, org, models.ProviderGitHub, id)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return grant, err
	}
	actor, err := models.FindActiveUserByIDInTransaction(db, org.String(), versionOwnerID(ctx).String())
	if err != nil {
		return nil, err
	}
	if !actor.IsHuman() {
		return nil, grpcerrors.PermissionDenied(nil, "Grant this SuperPlane organization access to the GitHub repository before you create a workspace.")
	}

	providerUserID, err := linkedWorkspaceSetupGitHubIdentity(db, actor)
	var repository *models.AccessibleVCSProviderRepository
	switch {
	case err == nil && id == 0:
		repository, err = models.FindAccessibleVCSProviderRepositoryByName(db, models.ProviderGitHub, providerUserID, name)
	case err == nil:
		repository, err = models.FindAccessibleVCSProviderRepository(db, models.ProviderGitHub, providerUserID, id)
	case errors.Is(err, gorm.ErrRecordNotFound) && !githubapp.AccountConnectionRequired(ctx) && id == 0:
		repository, err = models.FindInstalledVCSProviderRepositoryByName(db, models.ProviderGitHub, name)
	case errors.Is(err, gorm.ErrRecordNotFound) && !githubapp.AccountConnectionRequired(ctx):
		repository, err = models.FindInstalledVCSProviderRepository(db, models.ProviderGitHub, id)
	}
	if err != nil {
		return nil, err
	}
	return &models.GrantedVCSProviderRepository{AccessibleVCSProviderRepository: *repository}, nil
}

func workspaceSetupRepositoryError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return grpcerrors.PermissionDenied(err, "You need access to this repository. Check repository access in SuperPlane and try again.")
	}
	return err
}

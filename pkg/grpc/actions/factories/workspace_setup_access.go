package factories

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/githubapp"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

type workspaceSetupCaller struct {
	organization *models.Organization
	user         *models.User
}

func ListWorkspaceSetupRepositories(ctx context.Context, organizationID string) (*pb.ListWorkspaceSetupRepositoriesResponse, error) {
	db := database.DB(ctx)
	caller, err := loadWorkspaceSetupCaller(ctx, db, organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "Could not load the workspace setup.")
	}
	result, err := caller.listRepositories(ctx, db)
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
	allowed, err := deps.AuthService.CheckOrganizationPermission(ctx, actor.String(), org.String(), "factories", "create")
	if err != nil {
		return err
	}
	if !allowed {
		return grpcerrors.PermissionDenied(nil, "Workspace creation permission is required.")
	}
	return requireFactoryConfigurationAccess(db, org)
}

func (c *workspaceSetupCaller) listRepositories(ctx context.Context, db *gorm.DB) (*pb.ListWorkspaceSetupRepositoriesResponse, error) {
	grants, err := models.ListOrganizationTaskRepositoryNames(db, c.organization.ID, models.ProviderGitHub)
	if err != nil {
		return nil, err
	}
	repositories := make(map[string]string, len(grants))
	for _, name := range grants {
		repositories[strings.ToLower(name)] = name
	}
	if c.user.IsHuman() {
		candidates, err := workspaceSetupCatalogRepositories(ctx, db, c.user)
		if err != nil {
			return nil, err
		}
		for _, repo := range candidates {
			repositories[strings.ToLower(repo.FullName)] = repo.FullName
		}
	}
	keys := make([]string, 0, len(repositories))
	for key := range repositories {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	response := &pb.ListWorkspaceSetupRepositoriesResponse{}
	for _, key := range keys {
		response.Repositories = append(response.Repositories, repositories[key])
	}
	return response, nil
}

func workspaceSetupCatalogRepositories(ctx context.Context, db *gorm.DB, actor *models.User) ([]models.AccessibleVCSProviderRepository, error) {
	id, err := linkedWorkspaceSetupGitHubIdentity(db, actor)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if !githubapp.AccountConnectionRequired(ctx) {
			return models.ListInstalledVCSProviderRepositories(db, models.ProviderGitHub)
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return models.ListAccessibleVCSProviderRepositories(db, models.ProviderGitHub, id)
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
		return grpcerrors.PermissionDenied(err, "You need access to this GitHub repository. Check repository access in SuperPlane and try again.")
	}
	return err
}

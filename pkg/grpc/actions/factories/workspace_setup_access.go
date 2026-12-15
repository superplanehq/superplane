package factories

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/githubapp"
	"github.com/superplanehq/superplane/pkg/grpc/actions/me"
	"github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	meproto "github.com/superplanehq/superplane/pkg/protos/me"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"google.golang.org/grpc/metadata"
	"gorm.io/gorm"
)

type workspaceSetupCaller struct {
	organization *models.Organization
	user         *models.User
	accountID    uuid.UUID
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

func SelectWorkspaceSetupRepository(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.SelectWorkspaceSetupRepositoryRequest) (*pb.SelectWorkspaceSetupRepositoryResponse, error) {
	result, err := selectWorkspaceSetupRepository(ctx, deps, organizationID, req)
	return result, factoryErrorToStatus(err, "Could not select the workspace repository.")
}

func selectWorkspaceSetupRepository(ctx context.Context, deps IntakeDependencies, organizationID string, req *pb.SelectWorkspaceSetupRepositoryRequest) (*pb.SelectWorkspaceSetupRepositoryResponse, error) {
	if !workspaceconfig.ValidCatalogRepository(req.GetRepository()) {
		return nil, grpcerrors.InvalidArgument(nil, "Provide a GitHub repository in owner/name format.")
	}
	db := database.DB(ctx)
	caller, err := loadWorkspaceSetupCaller(ctx, db, organizationID)
	if err != nil {
		return nil, err
	}
	ctx = caller.withActor(ctx)
	repository, err := caller.findRepository(ctx, db, req.GetRepository())
	if err != nil {
		return nil, configurationSourceRepositoryError(err)
	}
	if caller.organization == nil {
		if _, err := workspaceSetupDefaultBranch(ctx, db, deps, &repository.AccessibleVCSProviderRepository); err != nil {
			return nil, err
		}
		if err := caller.createFirstOrganization(ctx, deps, repository); err != nil {
			return nil, err
		}
	}
	result := &pb.SelectWorkspaceSetupRepositoryResponse{
		OrganizationId: caller.organization.ID.String(), OrganizationName: caller.organization.Name,
	}
	if organizationID == "" && authentication.IsWorkspaceInitSession(ctx) {
		ctx = caller.withActor(ctx)
		if err := caller.requireCreate(ctx, db, deps); err != nil {
			return nil, err
		}
		token, err := me.CreateToken(ctx, &meproto.CreateTokenRequest{Name: "SuperPlane CLI"})
		if err != nil {
			return nil, err
		}
		result.CliToken = token.Plaintext
	}
	return result, nil
}

func loadWorkspaceSetupCaller(ctx context.Context, db *gorm.DB, organizationID string) (*workspaceSetupCaller, error) {
	if organizationID != "" {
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
	raw, _ := authentication.GetAccountIDFromMetadata(ctx)
	account, err := uuid.Parse(raw)
	if err != nil || account == uuid.Nil {
		return nil, grpcerrors.Unauthenticated(nil, "Sign in to SuperPlane before workspace setup.")
	}
	return loadWorkspaceSetupAccount(db, account)
}

func loadWorkspaceSetupAccount(db *gorm.DB, account uuid.UUID) (*workspaceSetupCaller, error) {
	caller := &workspaceSetupCaller{accountID: account}
	users, err := models.ListActiveHumanUsersForAccount(db, account)
	if err != nil || len(users) == 0 {
		return caller, err
	}
	for i := range users {
		user := &users[i]
		organization, err := models.FindOrganizationByIDInTransaction(db, user.OrganizationID.String())
		if err != nil {
			return nil, err
		}
		if organization.WorkspaceSetupBootstrapped && organization.CreatedByAccountID != nil && *organization.CreatedByAccountID == account {
			caller.organization = organization
			caller.user = user
			return caller, nil
		}
	}
	return nil, grpcerrors.FailedPrecondition(nil, "Connect the CLI to your organization before workspace setup.")
}

func (c *workspaceSetupCaller) withActor(ctx context.Context) context.Context {
	if c.user == nil {
		return ctx
	}
	md, _ := metadata.FromIncomingContext(ctx)
	if md == nil {
		md = metadata.MD{}
	}
	md.Set("x-user-id", c.user.ID.String())
	md.Set("x-organization-id", c.organization.ID.String())
	return metadata.NewIncomingContext(ctx, md)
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

func (c *workspaceSetupCaller) createFirstOrganization(ctx context.Context, deps IntakeDependencies, repository *models.GrantedVCSProviderRepository) error {
	if c.accountID == uuid.Nil || deps.AuthService == nil || strings.TrimSpace(repository.AccountLogin) == "" {
		return grpcerrors.PermissionDenied(nil, "A verified GitHub repository owner is required to create the organization.")
	}
	tx, err := organizations.AcquireCreationLock(ctx, c.accountID)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	account, err := models.LockAccount(tx, c.accountID)
	if err != nil {
		return err
	}
	if account.IsBlocked() {
		return grpcerrors.PermissionDenied(nil, models.AccountBlockedMessage)
	}
	latest, err := loadWorkspaceSetupAccount(tx, c.accountID)
	if err != nil {
		return err
	}
	if latest.organization != nil {
		*c = *latest
		return nil
	}
	rechecked, err := c.findRepository(ctx, tx, repository.FullName)
	if err != nil {
		return configurationSourceRepositoryError(err)
	}
	if rechecked.RepositoryID != repository.RepositoryID || rechecked.InstallationID != repository.InstallationID {
		return grpcerrors.FailedPrecondition(nil, "The GitHub repository installation changed. Select the repository again.")
	}
	organization, err := models.CreateOrganizationInTransaction(tx, rechecked.AccountLogin, "")
	if err != nil {
		return err
	}
	if err := organization.MarkWorkspaceSetupBootstrap(tx, account.ID); err != nil {
		return err
	}
	user, err := models.CreateUserInTransaction(tx, organization.ID, account.ID, account.Email, account.Name)
	if err != nil {
		return err
	}
	if err := deps.AuthService.SetupOrganization(tx, organization.ID.String(), user.ID.String()); err != nil {
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return err
	}
	c.organization, c.user = organization, user
	return nil
}

func (c *workspaceSetupCaller) listRepositories(ctx context.Context, db *gorm.DB) (*pb.ListWorkspaceSetupRepositoriesResponse, error) {
	response := &pb.ListWorkspaceSetupRepositoriesResponse{BootstrapOrganization: c.organization == nil}
	repositories := map[string]string{}
	if c.organization != nil {
		response.OrganizationName = c.organization.Name
		grants, err := models.ListOrganizationTaskRepositoryNames(db, c.organization.ID, models.ProviderGitHub)
		if err != nil {
			return nil, err
		}
		for _, fullName := range grants {
			repositories[strings.ToLower(fullName)] = fullName
		}
	}
	if c.user == nil || c.user.IsHuman() {
		response.ConnectUrl = blob.PublicBaseURL() + "/github/workspace-init"
		if c.organization != nil {
			response.ConnectUrl += "?organizationId=" + url.QueryEscape(c.organization.ID.String())
		}
		candidates, emptyReason, err := c.catalogRepositories(ctx, db)
		if err != nil {
			return nil, err
		}
		for _, repo := range candidates {
			repositories[strings.ToLower(repo.FullName)] = repo.FullName
		}
		response.EmptyReason = emptyReason
	} else {
		response.EmptyReason = "This API key can use the repositories connected to its organization."
	}
	keys := make([]string, 0, len(repositories))
	for key := range repositories {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		response.Repositories = append(response.Repositories, repositories[key])
	}
	if len(response.Repositories) != 0 {
		response.EmptyReason = ""
	}
	return response, nil
}

func (c *workspaceSetupCaller) catalogRepositories(ctx context.Context, db *gorm.DB) ([]models.AccessibleVCSProviderRepository, string, error) {
	const noRepositories = "No eligible repositories are available. Check the GitHub App installation and repository access."
	id, err := c.linkedGitHubIdentity(db)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if c.organization != nil && !githubapp.AccountConnectionRequired(ctx) {
			repositories, err := models.ListInstalledVCSProviderRepositories(db, models.ProviderGitHub)
			return repositories, noRepositories, err
		}
		return nil, "Connect your GitHub account to list its repositories.", nil
	}
	if err != nil {
		return nil, "", err
	}
	repositories, err := models.ListAccessibleVCSProviderRepositories(db, models.ProviderGitHub, id)
	if err != nil || len(repositories) != 0 {
		return repositories, "", err
	}
	requests, err := models.ListVCSProviderInstallRequests(db, models.ProviderGitHub, id)
	if len(requests) != 0 {
		return nil, "A GitHub App installation request is waiting for approval.", err
	}
	return nil, noRepositories, err
}

func (c *workspaceSetupCaller) linkedGitHubIdentity(db *gorm.DB) (int64, error) {
	account := c.accountID
	if c.user != nil && c.user.AccountID != nil {
		account = *c.user.AccountID
	}
	if account == uuid.Nil {
		return 0, gorm.ErrRecordNotFound
	}
	identity, err := models.FindAccountLinkedAccount(db, account, models.ProviderGitHub)
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseInt(identity.ProviderID, 10, 64)
	if err != nil || id <= 0 {
		return 0, grpcerrors.FailedPrecondition(err, "Reconnect the active GitHub account.")
	}
	return id, nil
}

func (c *workspaceSetupCaller) findRepository(ctx context.Context, db *gorm.DB, name string) (*models.GrantedVCSProviderRepository, error) {
	if c.organization != nil {
		return findWorkspaceSetupRepository(ctx, db, c.organization.ID, 0, name)
	}
	id, err := c.linkedGitHubIdentity(db)
	if err != nil {
		return nil, err
	}
	repository, err := models.FindAccessibleVCSProviderRepositoryByName(db, models.ProviderGitHub, id, name)
	if err != nil {
		return nil, err
	}
	return &models.GrantedVCSProviderRepository{AccessibleVCSProviderRepository: *repository}, nil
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
		return nil, grpcerrors.PermissionDenied(nil, "Connect the repository to this SuperPlane organization before workspace setup.")
	}

	caller := &workspaceSetupCaller{user: actor}
	providerUserID, err := caller.linkedGitHubIdentity(db)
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

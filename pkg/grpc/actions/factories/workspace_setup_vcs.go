package factories

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/bitbucketapp"
	"github.com/superplanehq/superplane/pkg/config"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	github "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"gorm.io/gorm"
)

type workspaceSetupRepository struct {
	name                   string
	branch                 string
	github                 *models.GrantedVCSProviderRepository
	bitbucket              *configurationSourceRepositorySelection
	enterprise             *models.Integration
	enterpriseRepositoryID int64
	enterpriseSecrets      []models.IntegrationSecret
}

func (c *workspaceSetupCaller) resolveRepository(ctx context.Context, db *gorm.DB, deps IntakeDependencies, host, name string) (*workspaceSetupRepository, error) {
	switch host {
	case workspaceconfig.GitHubRepositoryHost:
		grant, err := findWorkspaceSetupRepository(ctx, db, c.organization.ID, 0, name)
		if err != nil {
			return nil, err
		}
		return &workspaceSetupRepository{name: grant.FullName, github: grant}, nil
	case workspaceconfig.BitbucketRepositoryHost:
		account, err := c.bitbucketAccount(db)
		if err != nil {
			return nil, err
		}
		repo, err := findVisibleBitbucketRepository(ctx, db, account, name)
		if err != nil {
			return nil, err
		}
		if repo == nil {
			return nil, gorm.ErrRecordNotFound
		}
		return &workspaceSetupRepository{name: repo.FullName, branch: repo.DefaultBranch, bitbucket: &configurationSourceRepositorySelection{
			source: models.FactoryConfigurationSource{
				Provider: models.ProviderBitbucket, Repository: repo.FullName,
				RepositoryExternalID: repo.UUID, InstallationExternalID: repo.InstallationID,
			},
			bitbucketRepository: repo, bitbucketAccount: account,
		}}, nil
	default:
		return c.resolveEnterpriseRepository(ctx, db, deps, host, name)
	}
}

func (c *workspaceSetupCaller) bitbucketAccount(db *gorm.DB) (string, error) {
	if !config.LoadBitbucketForgeAppConfig().Enabled() || c.user.AccountID == nil {
		return "", gorm.ErrRecordNotFound
	}
	identity, err := models.FindAccountLinkedAccount(db, *c.user.AccountID, models.ProviderBitbucket)
	if err != nil {
		return "", err
	}
	return bitbucket.NormalizeAccountID(identity.ProviderID)
}

func (c *workspaceSetupCaller) resolveEnterpriseRepository(ctx context.Context, db *gorm.DB, deps IntakeDependencies, host, name string) (*workspaceSetupRepository, error) {
	connections, err := c.enterpriseConnections(db, host)
	if err != nil {
		return nil, err
	}
	var lookupErr error
	for _, integration := range connections {
		client, err := newIntakeGitHubClient(deps, db, &integration)
		if err != nil {
			lookupErr = errors.Join(lookupErr, err)
			continue
		}
		repositories, err := client.ListRepositoriesContext(ctx)
		if err != nil {
			lookupErr = errors.Join(lookupErr, err)
			continue
		}
		for _, repository := range repositories {
			if strings.EqualFold(name, repository.GetFullName()) {
				return &workspaceSetupRepository{
					name: repository.GetFullName(), branch: repository.GetDefaultBranch(),
					enterprise: &integration, enterpriseRepositoryID: repository.GetID(),
				}, nil
			}
		}
	}
	if lookupErr != nil {
		return nil, lookupErr
	}
	return nil, gorm.ErrRecordNotFound
}

func (c *workspaceSetupCaller) enterpriseConnections(db *gorm.DB, host string) ([]models.Integration, error) {
	connections, err := models.ListIntegrations(db, c.organization.ID)
	if err != nil {
		return nil, err
	}
	connections = slices.DeleteFunc(connections, func(connection models.Integration) bool {
		return connection.AppName != models.ProviderGitHub || connection.State != models.IntegrationStateReady || github.HostFromModel(&connection).WebHostname() != host
	})
	slices.SortFunc(connections, func(a, b models.Integration) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	return connections, nil
}

func (c *workspaceSetupCaller) listExternalRepositories(ctx context.Context, db *gorm.DB, deps IntakeDependencies, host string, req *pb.ListWorkspaceSetupRepositoriesRequest) (*pb.ListWorkspaceSetupRepositoriesResponse, error) {
	names, err := c.externalRepositoryNames(ctx, db, deps, host)
	if err != nil {
		return nil, err
	}
	search, cursor := strings.ToLower(strings.TrimSpace(req.GetSearch())), strings.ToLower(req.GetCursor())
	slices.SortFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })
	names = slices.CompactFunc(names, strings.EqualFold)
	names = slices.DeleteFunc(names, func(name string) bool {
		name = strings.ToLower(name)
		return name <= cursor || !strings.Contains(name, search)
	})
	limit := int(min(req.GetLimit(), maxWorkspaceSetupRepositoryLimit))
	if limit == 0 {
		limit = defaultWorkspaceSetupRepositoryLimit
	}
	result := &pb.ListWorkspaceSetupRepositoriesResponse{Repositories: names}
	if len(names) > limit {
		result.Repositories = names[:limit]
		result.NextCursor = names[limit-1]
	}
	return result, nil
}

func (c *workspaceSetupCaller) externalRepositoryNames(ctx context.Context, db *gorm.DB, deps IntakeDependencies, host string) ([]string, error) {
	if host == workspaceconfig.BitbucketRepositoryHost {
		account, err := c.bitbucketAccount(db)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		installations, err := models.ListActiveBitbucketForgeInstallations(db)
		if err != nil {
			return nil, err
		}
		refs := make([]bitbucket.InstallationRef, 0, len(installations))
		for _, installation := range installations {
			refs = append(refs, bitbucket.InstallationRef{ID: installation.InstallationID, WorkspaceUUID: installation.WorkspaceUUID, WorkspaceSlug: installation.WorkspaceSlug})
		}
		catalog, err := bitbucket.CurrentDirectory().CatalogVisibleTo(ctx, account, refs, func(id string) (string, error) {
			token, _, err := bitbucketapp.CurrentSystemToken(id)
			return token, err
		})
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(catalog.Repositories))
		for _, repository := range catalog.Repositories {
			if workspaceconfig.ValidWorkspaceRepository(host, repository.FullName) {
				names = append(names, repository.FullName)
			}
		}
		return names, nil
	}
	connections, err := c.enterpriseConnections(db, host)
	if err != nil {
		return nil, err
	}
	return enterpriseRepositoryNames(ctx, connections, func(integration *models.Integration) (*github.Client, error) {
		return newIntakeGitHubClient(deps, db, integration)
	})
}

func enterpriseRepositoryNames(ctx context.Context, connections []models.Integration, clientFor func(*models.Integration) (*github.Client, error)) ([]string, error) {
	var names []string
	var lookupErr error
	listed := false
	for _, integration := range connections {
		client, err := clientFor(&integration)
		if err != nil {
			lookupErr = errors.Join(lookupErr, err)
			continue
		}
		repositories, err := client.ListRepositoriesContext(ctx)
		if err != nil {
			lookupErr = errors.Join(lookupErr, err)
			continue
		}
		// A working connection can have no repositories yet.
		listed = true
		for _, repository := range repositories {
			if name := repository.GetFullName(); workspaceconfig.ValidCatalogRepository(name) {
				names = append(names, name)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !listed {
		return nil, lookupErr
	}
	return names, nil
}

func (r *workspaceSetupRepository) defaultBranch(ctx context.Context, db *gorm.DB, deps IntakeDependencies) (string, error) {
	if r.github != nil {
		return workspaceSetupDefaultBranch(ctx, db, deps, &r.github.AccessibleVCSProviderRepository)
	}
	if r.branch == "" {
		return "", grpcerrors.FailedPrecondition(nil, "Set a default branch in the repository before you create a workspace.")
	}
	return r.branch, nil
}

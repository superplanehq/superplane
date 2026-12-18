package factories

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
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
	if host != workspaceconfig.BitbucketRepositoryHost {
		connections, err := c.enterpriseConnections(db, host)
		if err != nil {
			return nil, err
		}
		return listEnterpriseRepositoryPage(ctx, connections, req, func(integration *models.Integration) (*github.Client, error) {
			return newIntakeGitHubClient(deps, db, integration)
		})
	}
	names, err := c.bitbucketRepositoryNames(ctx, db)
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
	limit := externalRepositoryPageLimit(req)
	result := &pb.ListWorkspaceSetupRepositoriesResponse{Repositories: names}
	if len(names) > limit {
		result.Repositories = names[:limit]
		result.NextCursor = names[limit-1]
	}
	return result, nil
}

func externalRepositoryPageLimit(req *pb.ListWorkspaceSetupRepositoriesRequest) int {
	if req.GetLimit() == 0 {
		return defaultWorkspaceSetupRepositoryLimit
	}
	return int(min(req.GetLimit(), maxWorkspaceSetupRepositoryLimit))
}

func (c *workspaceSetupCaller) bitbucketRepositoryNames(ctx context.Context, db *gorm.DB) ([]string, error) {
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
		if workspaceconfig.ValidWorkspaceRepository(workspaceconfig.BitbucketRepositoryHost, repository.FullName) {
			names = append(names, repository.FullName)
		}
	}
	return names, nil
}

const maxEnterpriseRepositoryPagesPerRequest = 5

func enterpriseRepositoryCursor(id uuid.UUID, page, offset int) string {
	return id.String() + ":" + strconv.Itoa(page) + ":" + strconv.Itoa(offset)
}

func parseEnterpriseRepositoryCursor(cursor string, connections []models.Integration) (int, int, int, error) {
	if cursor == "" {
		return 0, 1, 0, nil
	}
	parts := strings.SplitN(cursor, ":", 3)
	if len(parts) == 3 {
		id, idErr := uuid.Parse(parts[0])
		page, pageErr := strconv.Atoi(parts[1])
		offset, offsetErr := strconv.Atoi(parts[2])
		if idErr == nil && pageErr == nil && offsetErr == nil && page > 0 && offset >= 0 {
			if index := slices.IndexFunc(connections, func(connection models.Integration) bool { return connection.ID == id }); index >= 0 {
				return index, page, offset, nil
			}
		}
	}
	return 0, 0, 0, grpcerrors.InvalidArgument(nil, "Use a cursor from the previous repository page.")
}

// GitHub App installations do not provide a sorted repository list. Resume
// in provider order so a bounded scan can find matches on later pages.
func listEnterpriseRepositoryPage(ctx context.Context, connections []models.Integration, req *pb.ListWorkspaceSetupRepositoriesRequest, clientFor func(*models.Integration) (*github.Client, error)) (*pb.ListWorkspaceSetupRepositoriesResponse, error) {
	start, page, offset, err := parseEnterpriseRepositoryCursor(req.GetCursor(), connections)
	if err != nil {
		return nil, err
	}
	result := &pb.ListWorkspaceSetupRepositoriesResponse{}
	search := strings.ToLower(strings.TrimSpace(req.GetSearch()))
	limit := externalRepositoryPageLimit(req)
	seen := make(map[string]bool, limit)
	pages := 0
	var lookupErr error
	readPage := false
	for i := start; i < len(connections); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		integration := &connections[i]
		if i != start {
			page, offset = 1, 0
		}
		if pages == maxEnterpriseRepositoryPagesPerRequest || len(result.Repositories) == limit {
			if !readPage {
				break
			}
			result.NextCursor = enterpriseRepositoryCursor(integration.ID, page, offset)
			return result, nil
		}
		client, err := clientFor(integration)
		if err != nil {
			lookupErr = errors.Join(lookupErr, err)
			continue
		}
		for {
			pages++
			repositories, next, err := client.ListRepositoriesPage(ctx, page)
			if err != nil {
				lookupErr = errors.Join(lookupErr, err)
				break
			}
			readPage = true
			for j, repository := range repositories {
				name := repository.GetFullName()
				key := strings.ToLower(name)
				if j < offset || seen[key] || !strings.Contains(key, search) || !workspaceconfig.ValidCatalogRepository(name) {
					continue
				}
				if len(result.Repositories) == limit {
					result.NextCursor = enterpriseRepositoryCursor(integration.ID, page, j)
					return result, nil
				}
				seen[key] = true
				result.Repositories = append(result.Repositories, name)
			}
			if next <= page {
				break
			}
			if pages == maxEnterpriseRepositoryPagesPerRequest || len(result.Repositories) == limit {
				result.NextCursor = enterpriseRepositoryCursor(integration.ID, next, 0)
				return result, nil
			}
			page, offset = next, 0
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// A successful page in this request can still be used if another connection fails.
	if !readPage && lookupErr != nil {
		return nil, lookupErr
	}
	return result, nil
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

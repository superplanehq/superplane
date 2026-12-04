package github

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	githubauth "github.com/google/go-github/v84/github"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
)

const (
	integrationSecretGitHubToken        = "GITHUB_TOKEN"
	integrationSecretGitHubContextToken = "SUPERPLANE_GITHUB_CONTEXT_TOKEN"
	githubSetupName                     = "Set up GitHub"
)

func githubSecretUsage(host common.Host) string {
	return host.SecretUsage()
}

func githubSetupScript(host common.Host) string {
	return host.SetupGitScript()
}

type httpContextTransport struct {
	http core.HTTPContext
}

func (t *httpContextTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.http.Do(req)
}

func resolveAccessToken(httpCtx core.HTTPContext, integrationCtx core.IntegrationContext) (string, error) {
	if integrationCtx.LegacySetup() {
		return legacyAccessToken(httpCtx, integrationCtx)
	}

	authMethod, err := integrationCtx.Properties().GetString(common.PropertyAuthMethod)
	if err != nil {
		return "", fmt.Errorf("failed to get authentication method: %v", err)
	}

	switch authMethod {
	case common.AuthMethodPAT:
		pat, err := integrationCtx.Secrets().Get(common.SecretPAT)
		if err != nil {
			return "", fmt.Errorf("failed to get PAT: %v", err)
		}

		pat = strings.TrimSpace(pat)
		if pat == "" {
			return "", fmt.Errorf("PAT is required")
		}

		return pat, nil

	case common.AuthMethodApp:
		return appInstallationAccessToken(httpCtx, integrationCtx.Properties(), integrationCtx.Secrets())

	default:
		return "", fmt.Errorf("invalid authentication method: %s", authMethod)
	}
}

// ResolvePublicationToken resolves only the credential for an authorized target.
// The caller must enforce task, workspace, host, and write access first.
func ResolvePublicationToken(httpCtx core.HTTPContext, integrationCtx core.IntegrationContext, repository string) (string, error) {
	parts := strings.Split(repository, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", fmt.Errorf("publication repository is required")
	}
	if integrationCtx.LegacySetup() {
		return legacyAccessToken(httpCtx, integrationCtx, repository)
	}
	authMethod, err := integrationCtx.Properties().GetString(common.PropertyAuthMethod)
	if err != nil {
		return "", err
	}
	if authMethod == common.AuthMethodPAT {
		return resolveAccessToken(httpCtx, integrationCtx)
	}
	if authMethod != common.AuthMethodApp {
		return "", fmt.Errorf("invalid authentication method")
	}
	owner, err := integrationCtx.Properties().GetString(common.PropertyOwner)
	if err != nil || !strings.EqualFold(owner, parts[0]) {
		return "", fmt.Errorf("publication repository owner does not match the installation")
	}
	return appInstallationAccessToken(httpCtx, integrationCtx.Properties(), integrationCtx.Secrets(), parts[1])
}

func legacyAccessToken(httpCtx core.HTTPContext, integrationCtx core.IntegrationContext, repository ...string) (string, error) {
	var metadata common.Metadata
	if err := mapstructure.Decode(integrationCtx.GetMetadata(), &metadata); err != nil {
		return "", fmt.Errorf("failed to decode metadata: %v", err)
	}

	installationID := 0
	appID := metadata.GitHubApp.ID
	pem := ""
	var repositoryIDs []int64
	if metadata.HostedApp {
		hosted, err := common.ResolveHostedAppTaskBinding(integrationCtx)
		if err != nil {
			return "", err
		}
		installationID = int(hosted.ID)
		appID = hosted.App.ID
		pem = hosted.App.PrivateKey
		repositoryIDs = hosted.RepositoryIDs
		if len(repository) > 0 {
			ids, missing, err := models.MatchVCSProviderRepositoryIDs(database.Conn(), models.ProviderGitHub, hosted.ID, repository)
			if err != nil || len(missing) != 0 || len(ids) != 1 || !slices.Contains(repositoryIDs, ids[0]) {
				return "", fmt.Errorf("publication repository is not granted to the installation")
			}
			repositoryIDs = ids
		}
	} else {
		if len(repository) > 0 && !strings.EqualFold(metadata.Owner, strings.Split(repository[0], "/")[0]) {
			return "", fmt.Errorf("publication repository owner does not match the installation")
		}
		var err error
		installationID, err = strconv.Atoi(metadata.InstallationID)
		if err != nil {
			return "", fmt.Errorf("failed to parse installation ID: %v", err)
		}
		pem, err = common.LegacyAppPrivateKey(integrationCtx, metadata)
		if err != nil {
			return "", fmt.Errorf("failed to find PEM: %v", err)
		}
	}

	itr, err := ghinstallation.New(
		&httpContextTransport{http: httpCtx},
		appID,
		int64(installationID),
		[]byte(pem),
	)
	if err != nil {
		return "", fmt.Errorf("failed to create apps transport: %v", err)
	}
	common.ApplyHostToInstallationTransport(itr, common.HostFromIntegration(integrationCtx))
	if metadata.HostedApp {
		if err := common.RestrictHostedAppTransport(itr, repositoryIDs); err != nil {
			return "", err
		}
	} else if len(repository) > 0 {
		itr.InstallationTokenOptions = &githubauth.InstallationTokenOptions{Repositories: []string{strings.Split(repository[0], "/")[1]}}
	}

	token, err := itr.Token(context.Background())
	if err != nil {
		return "", fmt.Errorf("failed to create installation access token: %v", err)
	}

	return token, nil
}

// resolveContextAccessToken mints a contents:read installation token for
// enabled read-access GitHub context repositories on workspaces that use this
// integration. Write-access context repositories use the write token.
// Names the catalog does not know yet schedule a full installation refresh.
func resolveContextAccessToken(httpCtx core.HTTPContext, integrationCtx core.IntegrationContext) (string, error) {
	if !integrationCtx.LegacySetup() {
		return "", nil
	}
	var metadata common.Metadata
	if err := mapstructure.Decode(integrationCtx.GetMetadata(), &metadata); err != nil || !metadata.HostedApp {
		return "", nil
	}
	hosted, err := common.ResolveHostedAppBinding(integrationCtx)
	if err != nil {
		return "", err
	}
	names, err := models.ListEnabledGitHubContextRepositoryNames(database.Conn(), integrationCtx.ID(), models.FactoryContextRepoAccessRead)
	if err != nil {
		return "", fmt.Errorf("failed to list context repositories: %w", err)
	}
	if len(names) == 0 {
		return "", nil
	}
	repositoryIDs, missing, err := models.MatchVCSProviderRepositoryIDs(
		database.Conn(),
		models.ProviderGitHub,
		hosted.ID,
		names,
	)
	if err != nil {
		return "", fmt.Errorf("failed to match context repositories: %w", err)
	}
	if len(missing) > 0 {
		binding, bindErr := models.FindVCSProviderIntegrationBinding(database.Conn(), integrationCtx.ID())
		if bindErr != nil {
			return "", fmt.Errorf("failed to find GitHub App binding: %w", bindErr)
		}
		enqueueErr := models.EnqueueVCSProviderInstallationReconciliation(
			database.Conn(),
			models.ProviderGitHub,
			hosted.ID,
			binding.OrganizationID,
			time.Now(),
		)
		if enqueueErr != nil && len(repositoryIDs) == 0 {
			return "", fmt.Errorf("failed to refresh GitHub repositories: %w", enqueueErr)
		}
	}
	if len(repositoryIDs) == 0 {
		return "", nil
	}
	slices.Sort(repositoryIDs)
	return mintReadOnlyInstallationToken(httpCtx, hosted.App.ID, hosted.ID, hosted.App.PrivateKey, repositoryIDs)
}

func mintReadOnlyInstallationToken(
	httpCtx core.HTTPContext,
	appID, installationID int64,
	pem string,
	repositoryIDs []int64,
) (string, error) {
	transport, err := ghinstallation.New(
		&httpContextTransport{http: httpCtx},
		appID,
		installationID,
		[]byte(pem),
	)
	if err != nil {
		return "", fmt.Errorf("failed to create apps transport: %v", err)
	}
	common.ApplyHostToInstallationTransport(transport, common.DotCom())
	read := "read"
	transport.InstallationTokenOptions = &githubauth.InstallationTokenOptions{
		RepositoryIDs: repositoryIDs,
		Permissions: &githubauth.InstallationPermissions{
			Contents: &read,
			Metadata: &read,
		},
	}
	token, err := transport.Token(context.Background())
	if err != nil {
		return "", fmt.Errorf("failed to create read-only installation access token: %v", err)
	}
	return token, nil
}

func appInstallationAccessToken(
	httpCtx core.HTTPContext,
	properties core.IntegrationPropertyStorageReader,
	secrets core.IntegrationSecretStorageReader,
	repositories ...string,
) (string, error) {
	appID, err := properties.GetString(common.PropertyAppID)
	if err != nil {
		return "", fmt.Errorf("failed to get GitHub app ID: %v", err)
	}

	appNumber, err := strconv.ParseInt(appID, 10, 64)
	if err != nil {
		return "", fmt.Errorf("failed to parse GitHub app ID: %v", err)
	}

	installationID, err := properties.GetString(common.PropertyAppInstallationID)
	if err != nil {
		return "", fmt.Errorf("failed to get installation ID: %v", err)
	}

	installationNumber, err := strconv.ParseInt(installationID, 10, 64)
	if err != nil {
		return "", fmt.Errorf("failed to parse installation ID: %v", err)
	}

	pem, err := secrets.Get(common.SecretAppPEM)
	if err != nil {
		return "", fmt.Errorf("failed to get PEM: %v", err)
	}

	itr, err := ghinstallation.New(
		&httpContextTransport{http: httpCtx},
		appNumber,
		installationNumber,
		[]byte(pem),
	)
	if err != nil {
		return "", fmt.Errorf("failed to create apps transport: %v", err)
	}
	common.ApplyHostToInstallationTransport(itr, common.HostFromProperties(properties))
	if len(repositories) > 0 {
		itr.InstallationTokenOptions = &githubauth.InstallationTokenOptions{Repositories: repositories}
	}

	token, err := itr.Token(context.Background())
	if err != nil {
		return "", fmt.Errorf("failed to create installation access token: %v", err)
	}

	return token, nil
}

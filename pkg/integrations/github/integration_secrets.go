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

func resolveAccessToken(ctx core.IntegrationSecretContext) (string, error) {
	integrationCtx := ctx.Integration
	if integrationCtx.LegacySetup() {
		return legacyAccessToken(ctx.HTTP, integrationCtx, ctx.ReadOnlyRepositoryAccess)
	}

	authMethod, err := integrationCtx.Properties().GetString(common.PropertyAuthMethod)
	if err != nil {
		return "", fmt.Errorf("failed to get authentication method: %v", err)
	}

	switch authMethod {
	case common.AuthMethodPAT:
		if ctx.ReadOnlyRepositoryAccess {
			return "", fmt.Errorf("refinement requires a GitHub App connection for read-only repository access")
		}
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
		return appInstallationAccessToken(ctx.HTTP, integrationCtx.Properties(), integrationCtx.Secrets(), ctx.ReadOnlyRepositoryAccess)

	default:
		return "", fmt.Errorf("invalid authentication method: %s", authMethod)
	}
}

func legacyAccessToken(httpCtx core.HTTPContext, integrationCtx core.IntegrationContext, readOnly bool) (string, error) {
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
	} else {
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
		read, write := "read", "write"
		// Factory tasks push branches and update pull requests and backlog issues.
		// They inspect CI results, but do not administer CI or repository hooks.
		itr.InstallationTokenOptions.Permissions = &githubauth.InstallationPermissions{
			Actions: &read, Checks: &read, Statuses: &read, Metadata: &read,
			Contents: &write, PullRequests: &write, Issues: &write,
		}
	}
	if readOnly {
		restrictToRepositoryRead(itr)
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
	transport.InstallationTokenOptions = &githubauth.InstallationTokenOptions{
		RepositoryIDs: repositoryIDs,
	}
	restrictToRepositoryRead(transport)
	token, err := transport.Token(context.Background())
	if err != nil {
		return "", fmt.Errorf("failed to create read-only installation access token: %v", err)
	}
	return token, nil
}

func restrictToRepositoryRead(transport *ghinstallation.Transport) {
	if transport.InstallationTokenOptions == nil {
		transport.InstallationTokenOptions = &githubauth.InstallationTokenOptions{}
	}
	read := "read"
	transport.InstallationTokenOptions.Permissions = &githubauth.InstallationPermissions{Contents: &read, Metadata: &read}
}

func appInstallationAccessToken(
	httpCtx core.HTTPContext,
	properties core.IntegrationPropertyStorageReader,
	secrets core.IntegrationSecretStorageReader,
	readOnly bool,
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
	if readOnly {
		restrictToRepositoryRead(itr)
	}

	token, err := itr.Token(context.Background())
	if err != nil {
		return "", fmt.Errorf("failed to create installation access token: %v", err)
	}

	return token, nil
}

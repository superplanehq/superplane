package factories

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

const setupTestManifest = `apiVersion: v2
kind: Factory
name: Dependency review
stages:
  - id: backlog
    name: Backlog
    automations:
      - {id: backlog, name: Backlog, uses: '@superplane/task-analysis'}
      - {id: scan, name: Scan dependencies, uses: automations/scan.yml}
  - id: implement
    name: Implement
    run: implement
    automations:
      - {id: implement, name: Implement, uses: '@superplane/implement'}
  - id: verify
    name: Verify
    automations:
      - {id: feedback, name: Feedback, uses: '@superplane/pr-discussion'}
      - {id: checks, name: Checks, uses: '@superplane/pr-checks'}
      - {id: confidence, name: Merge confidence, uses: '@superplane/merge-confidence'}
  - id: done
    name: Done
    automations:
      - {id: closure, name: PR closure, uses: '@superplane/pr-closure'}
`

const setupTestAutomation = `apiVersion: v2
kind: Automation
name: Scan dependencies
triggers:
  - uses: manual
    run_context: [workspace]
steps:
  - name: Check dependencies
    bash: echo clean
`

func TestWorkspaceSetupCreatesAnEmptyWorkspaceAnd(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	org := r.Organization.ID.String()
	db := database.DB(ctx)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	template := seedWorkspaceSetupCatalog(t)
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(r.Account.ID, models.ProviderGitHub, "606", "contributor", "", "")))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, []models.VCSProviderRepositoryCollaborator{{ProviderUserID: 606, ProviderLogin: "contributor"}}))
	list, err := ListWorkspaceSetupRepositories(ctx, org)
	require.NoError(t, err)
	require.Equal(t, []string{"config/workspaces"}, list.Repositories)
	deps := testIntakeDependencies(r)
	request := &pb.WorkspaceSetupRequest{Template: template.Handle, Repository: "config/workspaces"}
	preview, err := PreviewWorkspaceSetup(ctx, deps, org, request)
	require.NoError(t, err)
	require.Equal(t, "trunk", preview.Branch)
	require.Equal(t, template.SHA, preview.SourceSha)
	require.Empty(t, preview.FactoryId)
	require.Equal(t, ".superplane/main.yml", preview.ManifestPath)
	require.Len(t, preview.Files, 2)
	require.Equal(t, ".superplane/template-files/shared/scan.yml", preview.Files[1].Path)
	require.Contains(t, preview.Files[0].Content, "uses: template-files/shared/scan.yml")
	factories, err := models.ListFactories(db, r.Organization.ID)
	require.NoError(t, err)
	require.Empty(t, factories)

	request.SourceSha = preview.SourceSha
	request.WorkspaceName = preview.WorkspaceName
	result, err := CreateWorkspaceSetup(ctx, deps, org, request)
	require.NoError(t, err)
	require.NotEmpty(t, result.WorkspaceKey)
	require.Contains(t, result.WorkspaceUrl, "/workspaces/")
	factory, err := models.FindFactory(db, r.Organization.ID, uuid.MustParse(result.FactoryId))
	require.NoError(t, err)
	require.True(t, factory.IsAwaitingFirstApply())
	require.False(t, factory.IsOnboardingComplete())
	require.Equal(t, "config/workspaces", factory.OnboardingConfigValue().AppRepository)
	require.Equal(t, "trunk", factory.OnboardingConfigValue().DefaultBranch)
	lines, err := factory.ListLines(db)
	require.NoError(t, err)
	require.Empty(t, lines)
	_, err = models.FindCanvasByName(db, r.Organization.ID, &factory.ID, "Scan dependencies")
	require.Error(t, err)
	_, err = models.FindFactoryConfigurationSource(db, r.Organization.ID, factory.ID)
	require.Error(t, err)

	other, err := PreviewWorkspaceSetup(ctx, deps, org, &pb.WorkspaceSetupRequest{
		Template: template.Handle, Repository: request.Repository,
	})
	require.NoError(t, err)
	require.Equal(t, result.WorkspaceName+" 2", other.WorkspaceName)
	require.Contains(t, other.Files[0].Content, "name: "+other.WorkspaceName)

}

const setupEditableManifest = `apiVersion: v2
kind: Factory
name: Dependency review
stages:
  - id: backlog
    name: Backlog
    automations:
      - {id: scan, name: Scan dependencies, uses: automations/scan.yml}
  - id: done
    name: Done
    automations: []
`

func TestWorkspaceSetupFirstApplyUsesFilesEditedAfterDownload(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	org := r.Organization.ID.String()
	db := database.DB(ctx)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	seedAutomationTestFleets(t, "e1-large-amd64")
	template := seedWorkspaceSetupCatalog(t)
	template.ManifestPath = "scan.yml"
	template.Files = map[string]string{"scan.yml": setupEditableManifest, "automations/scan.yml": setupTestAutomation}
	require.NoError(t, models.ReplaceWorkspaceTemplateRepository(db, template.Repository, []models.WorkspaceTemplate{template}))
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(r.Account.ID, models.ProviderGitHub, "606", "contributor", "", "")))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, []models.VCSProviderRepositoryCollaborator{{ProviderUserID: 606, ProviderLogin: "contributor"}}))

	deps := testIntakeDependencies(r)
	request := &pb.WorkspaceSetupRequest{Template: template.Handle, Repository: "config/workspaces"}
	preview, err := PreviewWorkspaceSetup(ctx, deps, org, request)
	require.NoError(t, err)
	request.SourceSha, request.WorkspaceName = preview.SourceSha, preview.WorkspaceName
	created, err := CreateWorkspaceSetup(ctx, deps, org, request)
	require.NoError(t, err)
	factory, err := models.FindFactory(db, r.Organization.ID, uuid.MustParse(created.FactoryId))
	require.NoError(t, err)
	require.True(t, factory.IsAwaitingFirstApply())

	// The user edits one downloaded file before the first apply.
	bundle := &pb.FactoryConfigurationBundle{ManifestPath: created.ManifestPath}
	for _, file := range created.Files {
		content := file.Content
		if strings.HasSuffix(file.Path, "scan.yml") && !strings.HasSuffix(file.Path, "main.yml") {
			require.Contains(t, content, "echo clean")
			content = strings.Replace(content, "echo clean", "echo edited locally", 1)
		}
		bundle.Files = append(bundle.Files, &pb.FactoryConfigurationFile{Path: file.Path, Content: content})
	}
	plan, err := PlanFactoryConfiguration(ctx, deps, org, &pb.PlanFactoryConfigurationRequest{FactoryId: created.WorkspaceKey, Bundle: bundle})
	require.NoError(t, err)
	require.Empty(t, plan.Diagnostics)
	_, err = models.FindCanvasByName(db, r.Organization.ID, &factory.ID, "Scan dependencies")
	require.Error(t, err)
	_, err = ApplyFactoryConfiguration(ctx, deps, org, &pb.ApplyFactoryConfigurationRequest{FactoryId: created.WorkspaceKey, Bundle: bundle, BaseStateToken: plan.BaseStateToken})
	require.NoError(t, err)

	saved, err := models.FindFactory(db, r.Organization.ID, factory.ID)
	require.NoError(t, err)
	require.False(t, saved.IsAwaitingFirstApply())
	require.True(t, saved.IsOnboardingComplete())
	canvas, err := models.FindCanvasByName(db, r.Organization.ID, &factory.ID, "Scan dependencies")
	require.NoError(t, err)
	live, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	var scriptFound bool
	for _, node := range live.Nodes {
		if models.IsScriptOnlyRunner(node.ComponentName(), node.Configuration) {
			require.Contains(t, fmt.Sprint(node.Configuration), "echo edited locally")
			require.NotContains(t, fmt.Sprint(node.Configuration), "echo clean")
			scriptFound = true
		}
	}
	require.True(t, scriptFound)
}

func TestWorkspaceSetupCreatesFirstOrganizationAtSelectionAndKeepsItWhenBillingBlocksSetup(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("GITHUB_CLIENT_ID", "test-client")
	t.Setenv("GITHUB_CLIENT_SECRET", "test-secret")
	t.Setenv(billing.BillingEnabledEnv, "yes")
	t.Setenv("BASE_URL", "https://superplane.example")
	template := seedWorkspaceSetupCatalog(t)
	db := database.DB(t.Context())
	account, err := models.CreateAccountInTransaction(db, "New account", support.RandomName("setup")+"@example.com")
	require.NoError(t, err)
	ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-account-id", account.ID.String(), authentication.WorkspaceInitSessionMetadataKey, "true"))
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(account.ID, models.ProviderGitHub, "606", "contributor", "", "")))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 404, []models.VCSProviderRepositoryCollaborator{{ProviderUserID: 606, ProviderLogin: "contributor"}}))

	repositories, err := ListWorkspaceSetupRepositories(ctx, "")
	require.NoError(t, err)
	require.True(t, repositories.BootstrapOrganization)
	require.Equal(t, []string{"config/workspaces"}, repositories.Repositories)
	require.Equal(t, "https://superplane.example/github/workspace-init", repositories.ConnectUrl)
	userRows, err := models.ListActiveHumanUsersForAccount(db, account.ID)
	require.NoError(t, err)
	require.Empty(t, userRows)

	deps := testIntakeDependencies(r)
	selection, err := SelectWorkspaceSetupRepository(ctx, deps, "", &pb.SelectWorkspaceSetupRepositoryRequest{Repository: "config/workspaces"})
	require.NoError(t, err)
	require.Equal(t, "config", selection.OrganizationName)
	require.NotEmpty(t, selection.CliToken)
	again, err := SelectWorkspaceSetupRepository(ctx, deps, "", &pb.SelectWorkspaceSetupRepositoryRequest{Repository: "config/workspaces"})
	require.NoError(t, err)
	require.Equal(t, selection.OrganizationId, again.OrganizationId)
	org := uuid.MustParse(selection.OrganizationId)
	factories, err := models.ListFactories(db, org)
	require.NoError(t, err)
	require.Empty(t, factories)

	_, err = CreateWorkspaceSetup(ctx, deps, "", &pb.WorkspaceSetupRequest{
		Template: template.Handle, Repository: "config/workspaces",
	})
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	organization, findErr := models.FindOrganizationByIDInTransaction(db, selection.OrganizationId)
	require.NoError(t, findErr)
	require.Contains(t, grpcerrors.StatusMessage(err), "https://superplane.example/"+organization.Slug+"/organization/billing")
	factories, err = models.ListFactories(db, org)
	require.NoError(t, err)
	require.Empty(t, factories)
}

func seedWorkspaceSetupCatalog(t *testing.T) models.WorkspaceTemplate {
	t.Helper()
	saveInstallationGitHubApp(t)
	db := database.DB(t.Context())
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 303, AccountLogin: "config"}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{
		{RepositoryID: 404, FullName: "config/workspaces", DefaultBranch: "old"},
		{RepositoryID: 405, FullName: "config/restricted", DefaultBranch: "trunk"},
	}))
	template := models.WorkspaceTemplate{
		Handle: "@config/scan", Repository: "config/templates", SHA: strings.Repeat("b", 40), ManifestPath: "templates/scan.yml",
		Files: map[string]string{
			"templates/scan.yml": strings.ReplaceAll(setupTestManifest, "automations/scan.yml", "../shared/scan.yml"),
			"shared/scan.yml":    setupTestAutomation,
		},
	}
	require.NoError(t, models.ReplaceWorkspaceTemplateRepository(db, template.Repository, []models.WorkspaceTemplate{template}))
	previous := http.DefaultTransport
	http.DefaultTransport = setupGitHub{}
	t.Cleanup(func() { http.DefaultTransport = previous })
	return template
}

func TestWorkspaceSetupUsesRepositoryGrantsForOrganizationAPIKey(t *testing.T) {
	r := support.Setup(t)
	saveInstallationGitHubApp(t)
	t.Setenv("GITHUB_CLIENT_ID", "test-client")
	t.Setenv("GITHUB_CLIENT_SECRET", "test-secret")
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	support.AssignOpenSystemTrial(t, orgID)
	key, err := models.CreateAPIKey(db, orgID, "Workspace setup", nil, r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, r.AuthService.AssignRole(key.ID.String(), models.RoleOrgMaintainer, orgID.String(), models.DomainTypeOrganization))
	ctx := authentication.SetUserIdInMetadata(t.Context(), key.ID.String())

	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider: models.ProviderGitHub, InstallationID: 303, AccountLogin: "config",
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{
		{RepositoryID: 404, FullName: "config/workspaces"},
		{RepositoryID: 405, FullName: "config/other"},
	}))
	integration, err := models.FindOrCreateVCSProviderBinding(db, orgID, models.ProviderGitHub, 303, "config")
	require.NoError(t, err)
	require.NoError(t, models.GrantVCSProviderBindingRepository(db, integration.ID, models.ProviderGitHub, 404))
	otherOrg, err := models.CreateOrganization("Other organization", "")
	require.NoError(t, err)
	otherIntegration, err := models.FindOrCreateVCSProviderBinding(db, otherOrg.ID, models.ProviderGitHub, 303, "config")
	require.NoError(t, err)
	require.NoError(t, models.GrantVCSProviderBindingRepository(db, otherIntegration.ID, models.ProviderGitHub, 405))

	repositories, err := ListWorkspaceSetupRepositories(ctx, orgID.String())
	require.NoError(t, err)
	require.Equal(t, []string{"config/workspaces"}, repositories.GetRepositories())

	template := models.WorkspaceTemplate{
		Handle: "@config/scan", Repository: "config/templates", SHA: strings.Repeat("b", 40), ManifestPath: "scan.yml",
		Files: map[string]string{"scan.yml": setupTestManifest, "automations/scan.yml": setupTestAutomation},
	}
	require.NoError(t, models.ReplaceWorkspaceTemplateRepository(db, template.Repository, []models.WorkspaceTemplate{template}))
	previous := http.DefaultTransport
	http.DefaultTransport = setupGitHub{}
	t.Cleanup(func() { http.DefaultTransport = previous })

	deps := testIntakeDependencies(r)
	request := &pb.WorkspaceSetupRequest{
		Template: template.Handle, Repository: "config/workspaces",
	}
	preview, err := PreviewWorkspaceSetup(ctx, deps, orgID.String(), request)
	require.NoError(t, err)
	require.Equal(t, "config/workspaces", preview.Repository)
	setup, err := CreateWorkspaceSetup(ctx, deps, orgID.String(), request)
	require.NoError(t, err)
	factory, err := models.FindFactory(db, orgID, uuid.MustParse(setup.FactoryId))
	require.NoError(t, err)
	require.Equal(t, integration.ID.String(), factory.OnboardingConfigValue().VCSIntegrationID)

	request.Repository = "config/other"
	_, err = PreviewWorkspaceSetup(ctx, deps, orgID.String(), request)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
}

type setupGitHub struct{}

func (setupGitHub) RoundTrip(request *http.Request) (*http.Response, error) {
	var status int
	var body string
	switch {
	case request.Method == http.MethodPost && request.URL.Path == "/app/installations/303/access_tokens":
		status = http.StatusCreated
		body = fmt.Sprintf(`{"token":"setup-token","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	case request.Method == http.MethodGet && request.URL.Path == "/repositories/404":
		status = http.StatusOK
		body = `{"id":404,"full_name":"config/workspaces","default_branch":"trunk"}`
	default:
		return nil, fmt.Errorf("unexpected GitHub request %s %s", request.Method, request.URL)
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
}

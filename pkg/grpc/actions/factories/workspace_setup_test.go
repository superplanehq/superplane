package factories

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	gh "github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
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

func TestWorkspaceSetupInstallsPinnedBundleAndRecoversPR(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	org := r.Organization.ID.String()
	db := database.DB(ctx)
	const coAuthorName = "Test Maintainer"
	const coAuthorEmail = "maintainer@example.com"
	require.NoError(t, db.Model(r.UserModel).Updates(map[string]any{"name": coAuthorName, "email": coAuthorEmail}).Error)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	require.NoError(t, db.Where("organization_id = ?", r.Organization.ID).Delete(&billingmodels.OrganizationLLMCreditGrant{}).Error)
	require.ErrorIs(t, billingmodels.AssertHostedCreditAvailable(db, r.Organization.ID), billingmodels.ErrHostedCreditEmpty)
	_, err := models.UpdateInstallationLLMSettings(db, models.InstallationLLMSettings{})
	require.NoError(t, err)
	saveInstallationGitHubApp(t)
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 303, AccountLogin: "config"}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, 303, []models.VCSProviderRepository{{RepositoryID: 404, FullName: "config/workspaces", DefaultBranch: "old"}}))
	template := models.WorkspaceTemplate{Handle: "@config/scan", Repository: "config/templates", SHA: strings.Repeat("b", 40), ManifestPath: "scan.yml", Files: map[string]string{"scan.yml": setupTestManifest, "automations/scan.yml": setupTestAutomation}}
	require.NoError(t, models.ReplaceWorkspaceTemplateRepository(db, template.Repository, []models.WorkspaceTemplate{template}))
	previous := http.DefaultTransport
	fake := &setupGitHub{pulls: map[string]string{}, interrupt: true}
	http.DefaultTransport = fake
	t.Cleanup(func() { http.DefaultTransport = previous })
	deps := testIntakeDependencies(r)
	_, err = PreviewWorkspaceSetup(ctx, deps, org, &pb.WorkspaceSetupRequest{IdempotencyKey: uuid.NewString()})
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))
	usedPaths := map[string]bool{}
	keys := map[string]bool{}
	var first *pb.WorkspaceSetupResult
	for _, choice := range [][2]bool{{true, true}, {false, true}, {true, false}, {false, false}} {
		req := &pb.WorkspaceSetupRequest{IdempotencyKey: uuid.NewString(), Template: template.Handle, Repository: "config/workspaces", Pr: proto.Bool(choice[0]), Sync: proto.Bool(choice[1])}
		preview, err := PreviewWorkspaceSetup(ctx, deps, org, req)
		require.NoError(t, err)
		require.Equal(t, "trunk", preview.Branch)
		require.Equal(t, template.SHA, preview.SourceSha)
		require.Empty(t, preview.FactoryId)
		for _, file := range preview.Files {
			require.False(t, usedPaths[file.Path])
			usedPaths[file.Path] = true
		}
		result, err := CreateWorkspaceSetup(ctx, deps, org, req)
		if first == nil {
			require.Error(t, err, "lose the first response after GitHub creates the PR")
			require.Len(t, fake.pulls, 1, "setup error: %+v (cause: %v)", err, errors.Unwrap(err))
			// A new key cannot take files from an already open PR. A retry
			// of the original key finds both the installed workspace and PR.
			result, err = CreateWorkspaceSetup(ctx, deps, org, &pb.WorkspaceSetupRequest{IdempotencyKey: req.IdempotencyKey})
			require.NoError(t, err)
			first = result
		}
		require.NoError(t, err)
		require.NotEmpty(t, result.FactoryId)
		require.False(t, keys[result.WorkspaceKey])
		keys[result.WorkspaceKey] = true
		require.Equal(t, choice[0], result.PullRequestUrl != "")
		require.Equal(t, choice[1], result.SyncState != "disabled")
		factory, err := models.FindFactory(db, r.Organization.ID, uuid.MustParse(result.FactoryId))
		require.NoError(t, err)
		require.True(t, factory.IsOnboardingComplete())
		require.Empty(t, factory.OnboardingConfigValue().AgentIntegrationID)
		_, err = models.FindCanvasByName(db, r.Organization.ID, &factory.ID, "Scan dependencies")
		require.NoError(t, err)
		if choice[1] {
			require.Contains(t, result.SyncError, result.ManifestPath)
			source, err := models.FindFactoryConfigurationSource(db, r.Organization.ID, factory.ID)
			require.NoError(t, err)
			require.Equal(t, result.ManifestPath, source.ManifestPath)
			require.Equal(t, "trunk", source.Branch)
		}
	}
	require.Len(t, fake.pulls, 2)
	require.Len(t, fake.commitMessages, 2)
	for _, message := range fake.commitMessages {
		require.Contains(t, message, "\n\nCo-authored-by: "+coAuthorName+" <"+coAuthorEmail+">")
	}
	pending := &pb.WorkspaceSetupRequest{IdempotencyKey: uuid.NewString(), Template: template.Handle, Repository: "config/workspaces", Pr: proto.Bool(false), Sync: proto.Bool(false)}
	_, err = PreviewWorkspaceSetup(ctx, deps, org, pending)
	require.NoError(t, err)
	require.NoError(t, models.ReplaceWorkspaceTemplateRepository(db, template.Repository, nil))
	_, err = CreateWorkspaceSetup(ctx, deps, org, pending)
	require.Error(t, err)
	recovered, err := CreateWorkspaceSetup(ctx, deps, org, &pb.WorkspaceSetupRequest{IdempotencyKey: first.Id})
	require.NoError(t, err)
	require.Equal(t, first.FactoryId, recovered.FactoryId)
	require.Equal(t, first.PullRequestUrl, recovered.PullRequestUrl)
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
	fake := &setupGitHub{pulls: map[string]string{}}
	http.DefaultTransport = fake
	t.Cleanup(func() { http.DefaultTransport = previous })

	deps := testIntakeDependencies(r)
	request := &pb.WorkspaceSetupRequest{
		IdempotencyKey: uuid.NewString(), Template: template.Handle, Repository: "config/workspaces",
		Pr: proto.Bool(true), Sync: proto.Bool(false),
	}
	preview, err := PreviewWorkspaceSetup(ctx, deps, orgID.String(), request)
	require.NoError(t, err)
	require.Equal(t, "config/workspaces", preview.Repository)
	setup, err := CreateWorkspaceSetup(ctx, deps, orgID.String(), request)
	require.NoError(t, err)
	require.NotEmpty(t, setup.PullRequestUrl)
	require.Len(t, fake.commitMessages, 1)
	require.NotContains(t, fake.commitMessages[0], "Co-authored-by:")
	factory, err := models.FindFactory(db, orgID, uuid.MustParse(setup.FactoryId))
	require.NoError(t, err)
	require.Equal(t, integration.ID.String(), factory.OnboardingConfigValue().VCSIntegrationID)

	request.IdempotencyKey = uuid.NewString()
	request.Repository = "config/other"
	_, err = PreviewWorkspaceSetup(ctx, deps, orgID.String(), request)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
}

type setupGitHub struct {
	pulls          map[string]string
	commitMessages []string
	interrupt      bool
}

func (g *setupGitHub) RoundTrip(request *http.Request) (*http.Response, error) {
	p := strings.TrimPrefix(request.URL.Path, "/repos/config/workspaces")
	status := http.StatusOK
	body := "{}"
	switch {
	case p == "/app/installations/303/access_tokens":
		status = http.StatusCreated
		body = fmt.Sprintf(`{"token":"setup-token","expires_at":%q}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	case p == "/repositories/404":
		body = `{"id":404,"full_name":"config/workspaces","default_branch":"trunk"}`
	case p == "/git/ref/heads/trunk":
		body = `{"object":{"type":"commit","sha":"head"}}`
	case p == "/git/commits/head":
		body = `{"sha":"head","tree":{"sha":"base-tree"}}`
	case p == "/git/trees/base-tree":
		body = `{"tree":[]}`
	case p == "/git/trees":
		body = `{"sha":"updated-tree"}`
	case p == "/git/commits":
		var commit struct {
			Message   string
			Author    *gh.CommitAuthor
			Committer *gh.CommitAuthor
		}
		if err := json.NewDecoder(request.Body).Decode(&commit); err != nil {
			return nil, err
		}
		if commit.Author != nil || commit.Committer != nil {
			return nil, errors.New("expected the GitHub App to author the setup commit")
		}
		g.commitMessages = append(g.commitMessages, commit.Message)
		body = `{"sha":"new-commit"}`
	case strings.HasPrefix(p, "/git/ref/heads/superplane/workspace-"):
		status = http.StatusNotFound
	case p == "/git/refs":
		status = http.StatusCreated
	case p == "/pulls" && request.Method == "GET":
		locator := strings.TrimPrefix(request.URL.Query().Get("head"), "config:")
		body = "[]"
		if url, exists := g.pulls[locator]; exists {
			body = fmt.Sprintf(`[{"html_url":%q}]`, url)
		}
	case p == "/pulls" && request.Method == "POST":
		var data struct{ Head string }
		if err := json.NewDecoder(request.Body).Decode(&data); err != nil {
			return nil, err
		}
		url := fmt.Sprintf("https://github.com/config/workspaces/pull/%d", len(g.pulls)+1)
		g.pulls[data.Head] = url
		if g.interrupt {
			g.interrupt = false
			return nil, errors.New("connection lost")
		}
		body = fmt.Sprintf(`{"html_url":%q}`, url)
	default:
		return nil, fmt.Errorf("unexpected GitHub request %s %s", request.Method, request.URL)
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: request}, nil
}

// The Git blob ID below is the standard empty-blob SHA. A present regular file
// with those bytes must not cause a branch, commit, or PR.
func TestWorkspaceSetupSkipsPullRequestWhenFilesMatch(t *testing.T) {
	responses := map[string]string{
		"/repos/org/repo/pulls":              "[]",
		"/repos/org/repo/git/ref/heads/main": `{"object":{"type":"commit","sha":"head"}}`,
		"/repos/org/repo/git/commits/head":   `{"sha":"head","tree":{"sha":"tree"}}`,
		"/repos/org/repo/git/trees/tree":     `{"tree":[{"path":"workspace.yml","type":"blob","mode":"100644","sha":"e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"}]}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected write %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, found := responses[r.URL.Path]
		if !found {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	defer server.Close()
	client := gh.NewClient(server.Client())
	var err error
	client.BaseURL, err = url.Parse(server.URL + "/")
	require.NoError(t, err)
	repository := setupRepository{client: client, owner: "org", name: "repo"}
	result, err := repository.pullRequest(t.Context(), &pb.WorkspaceSetupResult{Id: uuid.NewString(), Branch: "main", Files: []*pb.WorkspaceSetupFile{{Path: "workspace.yml", After: "", Exists: true}}}, "Add SuperPlane workspace configuration")
	require.NoError(t, err)
	require.Empty(t, result)
}

package grpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	gh "github.com/google/go-github/v84/github"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	admin "github.com/superplanehq/superplane/pkg/protos/admin/workspace_templates"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestWorkspaceTemplateRegistrationValidatesTheRevisionBeforeReplacement(t *testing.T) {
	support.Setup(t)
	ctx := t.Context()
	sha := strings.Repeat("a", 40)
	broken := strings.Repeat("b", 40)
	const repository = "example/templates"
	const handle = "@example/audit"
	const manifest = "apiVersion: v2\nkind: Factory\nname: Audit\nstages:\n- id: backlog\n  name: Backlog\n  automations:\n  - id: audit\n    uses: audit.yml\n- id: done\n  name: Done\n  automations: []\n"
	const automation = "apiVersion: v2\nkind: Automation\nname: Audit repository\ntriggers:\n- uses: manual\n  run_context: [workspace]\nsteps:\n- name: Scan\n  bash: echo scanning\n"
	files := map[string]string{
		"index":    "templates:\n- name: audit\n  description: Check dependencies\n  manifest: main.yml\n",
		"manifest": manifest, "automation": automation, "broken": "wrong: file\n",
	}
	client := workspaceTemplatesGitHubClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		encoder := json.NewEncoder(w)
		path := strings.TrimPrefix(r.URL.Path, "/repos/"+repository)
		switch path {
		case "":
			require.NoError(t, encoder.Encode(map[string]any{"full_name": repository, "private": false}))
		case "/git/commits/" + sha, "/git/commits/" + broken:
			revision := strings.TrimPrefix(path, "/git/commits/")
			require.NoError(t, encoder.Encode(map[string]any{"sha": revision, "tree": map[string]string{"sha": revision}}))
		case "/git/trees/" + sha, "/git/trees/" + broken:
			job := "automation"
			if strings.HasSuffix(path, broken) {
				job = "broken"
			}
			entries := []map[string]any{}
			for name, blob := range map[string]string{"templates.yml": "index", "main.yml": "manifest", "audit.yml": job} {
				entries = append(entries, map[string]any{"path": name, "mode": "100644", "type": "blob", "sha": blob, "size": len(files[blob])})
			}
			require.NoError(t, encoder.Encode(map[string]any{"tree": entries}))
		default:
			file, ok := files[strings.TrimPrefix(path, "/git/blobs/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			require.NoError(t, encoder.Encode(map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(file))}))
		}
	}))
	registry := &AdminWorkspaceTemplatesService{client: client}
	service := &FactoryService{}
	registered, err := registry.RegisterTemplateRepository(ctx, &admin.RegisterTemplateRepositoryRequest{Repository: repository, Sha: sha})
	require.NoError(t, err)
	require.Equal(t, handle, registered.Templates[0].Handle)
	require.Equal(t, "Audit", registered.Templates[0].GetName())
	_, err = registry.RegisterTemplateRepository(ctx, &admin.RegisterTemplateRepositoryRequest{Repository: repository, Sha: broken})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.ErrorContains(t, err, "audit.yml")
	resolved, err := service.ResolveWorkspaceTemplate(ctx, &pb.ResolveWorkspaceTemplateRequest{Handle: handle})
	require.NoError(t, err)
	require.Equal(t, sha, resolved.Template.Sha)
	require.Equal(t, "main.yml", resolved.Bundle.ManifestPath)
	require.Equal(t, automation, resolved.Bundle.Files[0].Content)
	available, err := service.ListWorkspaceTemplates(ctx, &pb.ListWorkspaceTemplatesRequest{})
	require.NoError(t, err)
	require.Contains(t, available.GetTemplates(), registered.Templates[0])
	list, err := registry.ListTemplateRepositories(ctx, &emptypb.Empty{})
	require.NoError(t, err)
	require.Contains(t, list.Templates, resolved.Template)
	_, err = registry.WithdrawTemplateRepository(ctx, &admin.WithdrawTemplateRepositoryRequest{Owner: "example", Repository: "templates"})
	require.NoError(t, err)
	_, err = service.ResolveWorkspaceTemplate(ctx, &pb.ResolveWorkspaceTemplateRequest{Handle: handle})
	require.Equal(t, codes.NotFound, status.Code(err))
}

func TestRefreshStandardLibraryReplacesTheExpectedRevision(t *testing.T) {
	support.Setup(t)
	ctx := t.Context()
	repository := workspaceconfig.StdlibRepository
	previousSHA := strings.Repeat("a", 40)
	headSHA := strings.Repeat("b", 40)
	const manifest = `apiVersion: v2
kind: Factory
name: Dependency audit
stages:
- id: backlog
  name: Backlog
  automations: []
- id: done
  name: Done
  automations: []
`
	responses := map[string]any{
		"":                        &gh.Repository{FullName: gh.Ptr(repository), Private: gh.Ptr(true), DefaultBranch: gh.Ptr("stable")},
		"/git/ref/heads/stable":   &gh.Reference{Object: &gh.GitObject{SHA: gh.Ptr(headSHA), Type: gh.Ptr("commit")}},
		"/git/commits/" + headSHA: &gh.Commit{SHA: gh.Ptr(headSHA), Tree: &gh.Tree{SHA: gh.Ptr("root")}},
		"/git/trees/root": &gh.Tree{Entries: []*gh.TreeEntry{
			{Path: gh.Ptr("dependency-audit"), Mode: gh.Ptr("040000"), Type: gh.Ptr("tree"), SHA: gh.Ptr("audit")},
		}},
		"/git/trees/audit": &gh.Tree{Entries: []*gh.TreeEntry{
			{Path: gh.Ptr("main.yml"), Mode: gh.Ptr("100644"), Type: gh.Ptr("blob"), SHA: gh.Ptr("manifest"), Size: gh.Ptr(len(manifest))},
		}},
		"/git/blobs/manifest": &gh.Blob{Encoding: gh.Ptr("base64"), Content: gh.Ptr(base64.StdEncoding.EncodeToString([]byte(manifest)))},
	}
	client := workspaceTemplatesGitHubClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/repos/"+repository)
		response, ok := responses[path]
		if !ok {
			t.Errorf("unexpected GitHub request: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Errorf("encode GitHub response: %v", err)
		}
	}))
	registry := &AdminWorkspaceTemplatesService{stdlibClient: func(context.Context) (*gh.Client, error) { return client, nil }}
	listStandardLibrary := func() []*pb.WorkspaceTemplate {
		listed, err := registry.ListTemplateRepositories(ctx, &emptypb.Empty{})
		require.NoError(t, err)
		return slices.DeleteFunc(listed.GetTemplates(), func(template *pb.WorkspaceTemplate) bool {
			return template.GetRepository() != repository
		})
	}
	t.Cleanup(func() {
		require.NoError(t, models.ReplaceWorkspaceTemplateRepository(database.DB(context.Background()), repository, nil))
	})
	require.NoError(t, models.ReplaceWorkspaceTemplateRepository(database.DB(ctx), repository, []models.WorkspaceTemplate{
		{
			Handle:       "@superplanehq/old-template",
			Repository:   repository,
			SHA:          previousSHA,
			ManifestPath: "old-template/main.yml",
			Files:        map[string]string{"old-template/main.yml": manifest},
		},
	}))

	request := &admin.RefreshStandardLibraryRequest{ExpectedSha: previousSHA}
	refreshed, err := registry.RefreshStandardLibrary(ctx, request)
	require.NoError(t, err)
	require.Len(t, refreshed.GetTemplates(), 1)
	template := refreshed.GetTemplates()[0]
	require.Equal(t, "@superplanehq/dependency-audit", template.GetHandle())
	require.Equal(t, headSHA, template.GetSha())
	require.Equal(t, refreshed.GetTemplates(), listStandardLibrary())

	_, err = registry.RefreshStandardLibrary(ctx, request)
	require.Equal(t, codes.Aborted, status.Code(err))
	_, err = registry.WithdrawTemplateRepository(ctx, &admin.WithdrawTemplateRepositoryRequest{Owner: "superplanehq", Repository: "stdlib"})
	require.NoError(t, err)
	_, err = registry.RefreshStandardLibrary(ctx, &admin.RefreshStandardLibraryRequest{ExpectedSha: headSHA})
	require.Equal(t, codes.Aborted, status.Code(err))
	require.Empty(t, listStandardLibrary())
}

func workspaceTemplatesGitHubClient(t *testing.T, handler http.HandlerFunc) *gh.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	baseURL, err := url.Parse(server.URL + "/")
	require.NoError(t, err)
	client := gh.NewClient(server.Client())
	client.BaseURL = baseURL
	return client
}

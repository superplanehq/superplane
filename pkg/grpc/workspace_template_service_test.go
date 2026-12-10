package grpc

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	gh "github.com/google/go-github/v84/github"
	"github.com/stretchr/testify/require"
	admin "github.com/superplanehq/superplane/pkg/protos/admin/workspace_templates"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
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
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	t.Cleanup(server.Close)
	baseURL, err := url.Parse(server.URL + "/")
	require.NoError(t, err)
	client := gh.NewClient(server.Client())
	client.BaseURL = baseURL
	registry := &AdminWorkspaceTemplatesService{client: client}
	service := &FactoryService{}
	registered, err := registry.RegisterTemplateRepository(ctx, &admin.RegisterTemplateRepositoryRequest{Repository: repository, Sha: sha})
	require.NoError(t, err)
	require.Equal(t, handle, registered.Templates[0].Handle)
	_, err = registry.RegisterTemplateRepository(ctx, &admin.RegisterTemplateRepositoryRequest{Repository: repository, Sha: broken})
	require.Equal(t, codes.InvalidArgument, status.Code(err))
	require.ErrorContains(t, err, "audit.yml")
	resolved, err := service.ResolveWorkspaceTemplate(ctx, &pb.ResolveWorkspaceTemplateRequest{Handle: handle})
	require.NoError(t, err)
	require.Equal(t, sha, resolved.Template.Sha)
	require.Equal(t, "main.yml", resolved.Bundle.ManifestPath)
	require.Equal(t, automation, resolved.Bundle.Files[0].Content)
	list, err := registry.ListTemplateRepositories(ctx, &emptypb.Empty{})
	require.NoError(t, err)
	require.Contains(t, list.Templates, resolved.Template)
	_, err = registry.WithdrawTemplateRepository(ctx, &admin.WithdrawTemplateRepositoryRequest{Owner: "example", Repository: "templates"})
	require.NoError(t, err)
	_, err = service.ResolveWorkspaceTemplate(ctx, &pb.ResolveWorkspaceTemplateRequest{Handle: handle})
	require.Equal(t, codes.NotFound, status.Code(err))
}

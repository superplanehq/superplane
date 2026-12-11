package workspaceconfig

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	gh "github.com/google/go-github/v84/github"
	"github.com/stretchr/testify/require"
)

func TestLoadGitHubCatalogFindsStdlibFactoriesAndTheirReferencedAutomations(t *testing.T) {
	const repository = "superplanehq/stdlib"
	const manifest = "apiVersion: v2\nkind: Factory\nname: Review\nstages:\n- id: backlog\n  name: Backlog\n  automations:\n  - id: review\n    uses: review.yml\n"
	const automation = "apiVersion: v2\nkind: Automation\nname: Review\n"
	sha := strings.Repeat("a", 40)

	directory := func(name string) *gh.TreeEntry {
		return &gh.TreeEntry{Path: gh.Ptr(name), Mode: gh.Ptr("040000"), Type: gh.Ptr("tree"), SHA: gh.Ptr(name)}
	}
	file := func(name, content string) *gh.TreeEntry {
		return &gh.TreeEntry{Path: gh.Ptr(name), Mode: gh.Ptr("100644"), Type: gh.Ptr("blob"), SHA: gh.Ptr(name), Size: gh.Ptr(len(content))}
	}
	responses := map[string]any{
		"":                    &gh.Repository{FullName: gh.Ptr(repository), Private: gh.Ptr(true)},
		"/git/commits/" + sha: &gh.Commit{SHA: gh.Ptr(sha), Tree: &gh.Tree{SHA: gh.Ptr("root")}},
		"/git/trees/root":     &gh.Tree{Entries: []*gh.TreeEntry{directory("code-review"), directory("docs")}},
		"/git/trees/code-review": &gh.Tree{Entries: []*gh.TreeEntry{
			file("main.yml", manifest), file("review.yml", automation), file("unused.yml", "unused"),
		}},
		"/git/trees/docs":       &gh.Tree{Entries: []*gh.TreeEntry{file("README.md", "Documentation")}},
		"/git/blobs/main.yml":   &gh.Blob{Encoding: gh.Ptr("base64"), Content: gh.Ptr(base64.StdEncoding.EncodeToString([]byte(manifest)))},
		"/git/blobs/review.yml": &gh.Blob{Encoding: gh.Ptr("base64"), Content: gh.Ptr(base64.StdEncoding.EncodeToString([]byte(automation)))},
	}
	client := configurationGitHubClient(t, func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/repos/"+repository)
		response, ok := responses[path]
		if !ok {
			t.Errorf("unexpected GitHub request: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		writeConfigurationGitHubJSON(t, w, response)
	})

	templates, err := LoadGitHubCatalog(t.Context(), client, repository, sha)
	require.NoError(t, err)
	require.Len(t, templates, 1)
	require.Equal(t, "code-review", templates[0].Name)
	require.Equal(t, "code-review/main.yml", templates[0].Manifest)
	require.Equal(t, []File{
		{Path: "code-review/main.yml", Content: manifest},
		{Path: "code-review/review.yml", Content: automation},
	}, templates[0].Bundle.Files)
}

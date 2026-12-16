package workspaceconfig

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	gh "github.com/google/go-github/v84/github"
	"github.com/stretchr/testify/require"
)

func TestLoadGitHubConfigurationUsesOneHeadAndOnlyReferencedFiles(t *testing.T) {
	manifest := "apiVersion: v2\nkind: Factory\nname: Example\nstages:\n  - id: backlog\n    name: Backlog\n    automations:\n      - id: one\n        uses: ../shared/job.yml\n      - id: two\n        uses: ../shared/job.yml\n"
	requests := map[string]int{}
	client := configurationGitHubClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests[r.URL.Path]++
		switch r.URL.Path {
		case "/repos/acme/config/git/ref/heads/release/config":
			require.Equal(t, 1, requests[r.URL.Path], "a moving branch is resolved once")
			writeConfigurationGitHubJSON(t, w, map[string]any{"object": map[string]string{"sha": "checked-commit", "type": "commit"}})
		case "/repos/acme/config/git/commits/checked-commit":
			writeConfigurationGitHubJSON(t, w, map[string]any{"sha": "checked-commit", "tree": map[string]string{"sha": "root"}})
		case "/repos/acme/config/git/trees/root":
			writeConfigurationGitHubJSON(t, w, map[string]any{"tree": []map[string]string{{"path": ".superplane", "mode": "040000", "type": "tree", "sha": "manifest-dir"}, {"path": "shared", "mode": "040000", "type": "tree", "sha": "shared-dir"}, {"path": "unrelated.yml", "mode": "100644", "type": "blob", "sha": "unrelated"}}})
		case "/repos/acme/config/git/trees/manifest-dir":
			writeConfigurationGitHubJSON(t, w, map[string]any{"tree": []map[string]any{{"path": "main.yml", "mode": "100644", "type": "blob", "sha": "manifest", "size": len(manifest)}}})
		case "/repos/acme/config/git/trees/shared-dir":
			writeConfigurationGitHubJSON(t, w, map[string]any{"tree": []map[string]any{{"path": "job.yml", "mode": "100755", "type": "blob", "sha": "job", "size": len("name: shared\n")}}})
		case "/repos/acme/config/git/blobs/manifest":
			writeConfigurationGitHubJSON(t, w, map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(manifest))})
		case "/repos/acme/config/git/blobs/job":
			writeConfigurationGitHubJSON(t, w, map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte("name: shared\n"))})
		default:
			t.Errorf("unexpected GitHub request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	commit, bundle, err := LoadGitHubConfiguration(t.Context(), client, "acme/config", "release/config", ManifestPath)
	require.NoError(t, err)
	require.Equal(t, "checked-commit", commit)
	require.Equal(t, ManifestPath, bundle.ManifestPath)
	require.Equal(t, []File{{Path: ManifestPath, Content: manifest}, {Path: "shared/job.yml", Content: "name: shared\n"}}, bundle.Files)
	require.Equal(t, 1, requests["/repos/acme/config/git/blobs/job"], "shared references are loaded once")
}

func TestLoadGitHubConfigurationRejectsUnsafeAndMissingEntries(t *testing.T) {
	for _, tc := range []struct {
		name, directoryMode, directoryType, leafMode, leafType, uses string
		missing, truncated                                           bool
		content                                                      string
		line                                                         int32
		blob                                                         *gh.Blob
		message                                                      string
	}{
		{name: "manifest symlink", directoryMode: "040000", directoryType: "tree", leafMode: "120000", leafType: "blob"},
		{name: "manifest submodule", directoryMode: "040000", directoryType: "tree", leafMode: "160000", leafType: "commit"},
		{name: "parent symlink", directoryMode: "120000", directoryType: "blob", leafMode: "100644", leafType: "blob"},
		{name: "parent submodule", directoryMode: "160000", directoryType: "commit", leafMode: "100644", leafType: "blob"},
		{name: "missing manifest", directoryMode: "040000", directoryType: "tree", missing: true},
		{name: "truncated tree", truncated: true},
		{name: "reference traversal", directoryMode: "040000", directoryType: "tree", leafMode: "100644", leafType: "blob", uses: "../../outside.yml"},
		{name: "invalid YAML", directoryMode: "040000", directoryType: "tree", leafMode: "100644", leafType: "blob", content: "apiVersion: [\n", line: 1},
		{name: "unknown field", directoryMode: "040000", directoryType: "tree", leafMode: "100644", leafType: "blob", content: "apiVersion: v2\nkind: Factory\nname: Example\nunknown: true\nstages: []\n", line: 4},
		{name: "missing reference", directoryMode: "040000", directoryType: "tree", leafMode: "100644", leafType: "blob", uses: "missing.yml"},
		{name: "unsupported blob encoding", directoryMode: "040000", directoryType: "tree", leafMode: "100644", leafType: "blob", blob: &gh.Blob{Encoding: gh.Ptr("utf-8")}, message: "unsupported encoding"},
		{name: "blob size mismatch", directoryMode: "040000", directoryType: "tree", leafMode: "100644", leafType: "blob", blob: &gh.Blob{Encoding: gh.Ptr("base64"), Size: gh.Ptr(1)}, message: "size does not match its tree entry"},
		{name: "invalid base64", directoryMode: "040000", directoryType: "tree", leafMode: "100644", leafType: "blob", blob: &gh.Blob{Encoding: gh.Ptr("base64"), Content: gh.Ptr("!!")}, message: "invalid base64"},
		{name: "truncated blob", directoryMode: "040000", directoryType: "tree", leafMode: "100644", leafType: "blob", blob: &gh.Blob{Encoding: gh.Ptr("base64"), Content: gh.Ptr("YQ==")}, message: "decoded Git blob size"},
		{name: "oversized response", directoryMode: "040000", directoryType: "tree", leafMode: "100644", leafType: "blob", blob: &gh.Blob{Encoding: gh.Ptr("base64"), Content: gh.Ptr(strings.Repeat("\n", 4<<20))}, message: "Git blob response exceeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uses := tc.uses
			if uses == "" {
				uses = `"@superplane/review-request"`
			}
			manifest := "apiVersion: v2\nkind: Factory\nname: Example\nstages:\n- id: backlog\n  name: Backlog\n  automations:\n  - id: job\n    uses: " + uses + "\n"
			if tc.content != "" {
				manifest = tc.content
			}
			client := configurationGitHubClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/acme/config/git/ref/heads/main":
					writeConfigurationGitHubJSON(t, w, map[string]any{"object": map[string]string{"sha": "checked", "type": "commit"}})
				case "/repos/acme/config/git/commits/checked":
					writeConfigurationGitHubJSON(t, w, map[string]any{"tree": map[string]string{"sha": "root"}})
				case "/repos/acme/config/git/trees/root":
					writeConfigurationGitHubJSON(t, w, map[string]any{"truncated": tc.truncated, "tree": []map[string]string{{"path": ".superplane", "mode": tc.directoryMode, "type": tc.directoryType, "sha": "directory"}}})
				case "/repos/acme/config/git/trees/directory":
					entries := []map[string]any{}
					if !tc.missing {
						entries = append(entries, map[string]any{"path": "main.yml", "mode": tc.leafMode, "type": tc.leafType, "sha": "manifest", "size": len(manifest)})
					}
					writeConfigurationGitHubJSON(t, w, map[string]any{"tree": entries})
				case "/repos/acme/config/git/blobs/manifest":
					if tc.blob != nil {
						content, err := json.Marshal(tc.blob)
						require.NoError(t, err)
						w.Header().Set("Content-Type", "application/json")
						// The loader can close an oversized response before the server finishes writing.
						_, _ = w.Write(content)
						return
					}
					writeConfigurationGitHubJSON(t, w, map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(manifest))})
				default:
					t.Errorf("unsafe entry reached a blob read: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			commit, bundle, err := LoadGitHubConfiguration(t.Context(), client, "acme/config", "main", ManifestPath)
			require.Equal(t, "checked", commit)
			require.Nil(t, bundle)
			var loadError *LoadError
			require.ErrorAs(t, err, &loadError)
			require.NotEmpty(t, loadError.Path)
			if tc.message != "" {
				require.Contains(t, loadError.Cause.Error(), tc.message)
			}
			if tc.line != 0 {
				require.Equal(t, tc.line, loadError.Line)
			}
		})
	}
}

func TestLoadGitHubConfigurationRejectsInputsBeyondBudgetsBeforeDownloading(t *testing.T) {
	for _, tc := range []struct {
		name             string
		references       int
		manifestBytes    int
		wantBlobRequests int32
		wantMessage      string
	}{
		{name: "oversized file", manifestBytes: maxConfigurationFileBytes + 1, wantMessage: "1 MiB"},
		{name: "reference limit", references: maxConfigurationReferences + 1, wantBlobRequests: 1, wantMessage: "automation files"},
		{name: "bundle limit", references: maxConfigurationBundleBytes / maxConfigurationFileBytes, wantBlobRequests: maxConfigurationBundleBytes / maxConfigurationFileBytes, wantMessage: "8 MiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var manifest strings.Builder
			manifest.WriteString("apiVersion: v2\nkind: Factory\nname: Bounded input\nstages:\n- id: backlog\n  name: Backlog\n")
			if tc.references == 0 {
				manifest.WriteString("  automations: []\n")
			} else {
				manifest.WriteString("  automations:\n")
			}
			entries := []map[string]any{}
			for index := range tc.references {
				fmt.Fprintf(&manifest, "  - id: job-%d\n    uses: automation-%d.yml\n", index, index)
				entries = append(entries, map[string]any{"path": fmt.Sprintf("automation-%d.yml", index), "mode": "100644", "type": "blob", "sha": fmt.Sprintf("automation-%d", index), "size": maxConfigurationFileBytes})
			}
			manifestBytes := len(manifest.String())
			if tc.manifestBytes != 0 {
				manifestBytes = tc.manifestBytes
			}
			entries = append(entries, map[string]any{"path": "main.yml", "mode": "100644", "type": "blob", "sha": "manifest", "size": manifestBytes})
			encodedReference := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", maxConfigurationFileBytes)))
			var blobRequests atomic.Int32
			client := configurationGitHubClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/repos/acme/config/git/ref/heads/main":
					writeConfigurationGitHubJSON(t, w, map[string]any{"object": map[string]string{"sha": "checked", "type": "commit"}})
				case "/repos/acme/config/git/commits/checked":
					writeConfigurationGitHubJSON(t, w, map[string]any{"tree": map[string]string{"sha": "root"}})
				case "/repos/acme/config/git/trees/root":
					writeConfigurationGitHubJSON(t, w, map[string]any{"tree": entries})
				case "/repos/acme/config/git/blobs/manifest":
					blobRequests.Add(1)
					writeConfigurationGitHubJSON(t, w, map[string]any{"encoding": "base64", "size": manifest.Len(), "content": base64.StdEncoding.EncodeToString([]byte(manifest.String()))})
				default:
					if !strings.HasPrefix(r.URL.Path, "/repos/acme/config/git/blobs/automation-") {
						t.Errorf("unexpected GitHub request: %s", r.URL.Path)
						http.NotFound(w, r)
						return
					}
					blobRequests.Add(1)
					writeConfigurationGitHubJSON(t, w, map[string]any{"encoding": "base64", "size": maxConfigurationFileBytes, "content": encodedReference})
				}
			})
			commit, bundle, err := LoadGitHubConfiguration(t.Context(), client, "acme/config", "main", "main.yml")
			require.Equal(t, "checked", commit)
			require.Nil(t, bundle)
			var loadError *LoadError
			require.ErrorAs(t, err, &loadError)
			require.Contains(t, loadError.Cause.Error(), tc.wantMessage)
			require.Equal(t, tc.wantBlobRequests, blobRequests.Load(), "reject an input before downloading beyond its budget")
		})
	}
}

func configurationGitHubClient(t *testing.T, handler http.HandlerFunc) *gh.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client := gh.NewClient(server.Client())
	baseURL, err := url.Parse(server.URL + "/")
	require.NoError(t, err)
	client.BaseURL = baseURL
	return client
}

func writeConfigurationGitHubJSON(t *testing.T, w http.ResponseWriter, value any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	require.NoError(t, json.NewEncoder(w).Encode(value))
}

func TestOpenConfigurationPR(t *testing.T) {
	for _, collision := range []bool{false, true} {
		t.Run(fmt.Sprint(collision), func(t *testing.T) {
			client := configurationGitHubClient(t, func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				require.Equal(t, http.MethodPost, r.Method)
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				switch r.URL.Path {
				case "/repos/acme/config/git/trees":
					require.Equal(t, "root", body["base_tree"])
					require.Equal(t, []any{map[string]any{
						"path": "teams/delivery.yaml", "mode": "100644", "type": "blob", "content": "name: Review",
					}}, body["tree"])
					writeConfigurationGitHubJSON(t, w, map[string]string{"sha": "edited"})
				case "/repos/acme/config/git/commits":
					require.Equal(t, []any{"original"}, body["parents"])
					require.Equal(t, "edited", body["tree"])
					writeConfigurationGitHubJSON(t, w, map[string]string{"sha": "new"})
				case "/repos/acme/config/git/refs":
					require.Equal(t, "refs/heads/team/review", body["ref"])
					require.Equal(t, "new", body["sha"])
					if collision {
						http.Error(w, "{}", 422)
						return
					}
					writeConfigurationGitHubJSON(t, w, map[string]string{"ref": "refs/heads/team/review"})
				case "/repos/acme/config/pulls":
					require.False(t, collision)
					require.Equal(t, "team/review", body["head"])
					require.Equal(t, "release", body["base"])
					require.Equal(t, "Review the stages", body["body"])
					writeConfigurationGitHubJSON(t, w, map[string]string{"html_url": "https://github.com/acme/config/pull/7"})
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			})
			change := GitHubChange{Repository: "acme/config", Base: "release", Branch: "team/review", Description: "Review the stages", Parent: "original", Tree: "root", ManifestPath: "teams/delivery.yaml"}
			_, err := change.Open(t.Context(), client, []File{{Path: ".superplane/other.yaml", Content: "name: Other"}})
			require.Error(t, err)
			link, err := change.Open(t.Context(), client, []File{{Path: change.ManifestPath, Content: "name: Review"}})
			if collision {
				require.ErrorIs(t, err, ErrBranchRejected)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "https://github.com/acme/config/pull/7", link)
		})
	}
}

package workspaceconfig

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
)

type bitbucketConfigurationHTTP func(*http.Request) (*http.Response, error)

func (f bitbucketConfigurationHTTP) Do(r *http.Request) (*http.Response, error) { return f(r) }

func TestLoadBitbucketConfigurationPinsEveryFileToOneCommit(t *testing.T) {
	const commit = "0123456789012345678901234567890123456789"
	manifest := "apiVersion: v2\nkind: Factory\nname: Example\nstages:\n- id: backlog\n  name: Backlog\n  automations:\n  - id: one\n    uses: ../shared/one.yml\n  - id: two\n    uses: ../shared/two.yml\n"
	files := map[string]string{ManifestPath: manifest, "shared/one.yml": "name: One\n", "shared/two.yml": "name: Two\n"}
	heads := 0
	client := &bitbucket.Client{Token: "source-token", HTTP: bitbucketConfigurationHTTP(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "Bearer source-token", r.Header.Get("Authorization"))
		body := ""
		if strings.Contains(r.URL.Path, "/refs/branches/") {
			heads++
			require.Equal(t, "/2.0/repositories/acme/config/refs/branches/release/config", r.URL.Path)
			head := commit
			if heads > 1 {
				head = strings.Repeat("f", 40)
			}
			body = `{"target":{"hash":"` + head + `"}}`
		} else {
			require.Contains(t, r.URL.Path, "/src/"+commit+"/")
			path := strings.SplitN(r.URL.Path, "/src/"+commit+"/", 2)[1]
			content, exists := files[path]
			if r.URL.Query().Get("format") == "meta" {
				kind := "commit_directory"
				if exists {
					kind = "commit_file"
				}
				encoded, err := json.Marshal(map[string]any{"type": kind, "path": path, "size": len(content), "attributes": []string{}, "commit": map[string]string{"hash": commit}})
				require.NoError(t, err)
				body = string(encoded)
			} else {
				require.True(t, exists, "only selected files can be downloaded: %s", path)
				body = content
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	gotCommit, bundle, err := LoadBitbucketConfiguration(t.Context(), client, "acme/config", "release/config", ManifestPath)
	require.NoError(t, err)
	require.Equal(t, commit, gotCommit)
	require.Equal(t, 1, heads)
	require.Equal(t, []File{{Path: ManifestPath, Content: manifest}, {Path: "shared/one.yml", Content: files["shared/one.yml"]}, {Path: "shared/two.yml", Content: files["shared/two.yml"]}}, bundle.Files)
}

func TestLoadBitbucketConfigurationReportsUnsafeFilesAndYAML(t *testing.T) {
	for _, tc := range []struct {
		name, content, kind, attribute string
		size                           int64
		status                         int
	}{
		{name: "missing", status: 404},
		{name: "symlink", kind: "commit_file", attribute: "link"},
		{name: "submodule", kind: "commit_file", attribute: "subrepository"},
		{name: "directory", kind: "commit_directory"},
		{name: "incorrect declared size", kind: "commit_file", size: 1, content: "ab"},
		{name: "oversized", kind: "commit_file", size: maxConfigurationFileBytes + 1},
		{name: "missing reference", kind: "commit_file", content: "apiVersion: v2\nkind: Factory\nname: Example\nstages:\n- id: backlog\n  name: Backlog\n  automations:\n  - id: one\n    uses: missing.yml\n"},
		{name: "invalid YAML", kind: "commit_file", content: "apiVersion: [\n"},
		{name: "invalid reference", kind: "commit_file", content: "apiVersion: v2\nkind: Factory\nname: Example\nstages:\n- id: backlog\n  name: Backlog\n  automations:\n  - id: one\n    uses: ../../outside.yml\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &bitbucket.Client{HTTP: bitbucketConfigurationHTTP(func(r *http.Request) (*http.Response, error) {
				body := `{"target":{"hash":"0123456789012345678901234567890123456789"}}`
				status := 200
				if strings.Contains(r.URL.Path, "/src/") {
					if tc.status != 0 {
						status = tc.status
					}
					body = tc.content
					if strings.HasSuffix(r.URL.Path, "/missing.yml") {
						status = http.StatusNotFound
					}
					if r.URL.Query().Get("format") == "meta" {
						size := tc.size
						if size == 0 {
							size = int64(len(tc.content))
						}
						attributes := []string{}
						if tc.attribute != "" {
							attributes = append(attributes, tc.attribute)
						}
						encoded, _ := json.Marshal(map[string]any{"type": tc.kind, "size": size, "attributes": attributes})
						body = string(encoded)
					}
				}
				return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			_, bundle, err := LoadBitbucketConfiguration(t.Context(), client, "acme/config", "main", "main.yml")
			require.Nil(t, bundle)
			var diagnostic *LoadError
			require.ErrorAs(t, err, &diagnostic)
			expectedPath := "main.yml"
			if tc.name == "missing reference" {
				expectedPath = "missing.yml"
			}
			require.Equal(t, expectedPath, diagnostic.Path)
			if tc.name == "invalid YAML" {
				require.Positive(t, diagnostic.Line)
			}
		})
	}
}

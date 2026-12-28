package workspaces

import (
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkspaceDiscovery(t *testing.T) {
	const templates = `[{"handle":"@acme/audit","name":"Audit","description":"Check dependencies"}]`
	const page = `{"repositories":["acme/payments"],"nextCursor":"another"}`
	for _, test := range []struct {
		resource, format, query, response, expected string
		flags                                       []string
	}{
		{"templates", "text", "", `{"templates":` + templates + `}`, "@acme/audit Audit Check dependencies", nil},
		{"templates", "json", "", `{"templates":` + templates + `}`, templates, nil},
		{"repositories", "text", "", page, "acme/payments Next cursor: another", nil},
		{"repositories", "json", "cursor=prev&limit=2&search=pay", page, page, []string{"--search", "pay", "--limit", "2", "--cursor", "prev"}},
		{"repositories", "yaml", "", "{}", "repositories: []", nil},
	} {
		t.Run(test.resource+"/"+test.format, func(t *testing.T) {
			root, out := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, test.query, r.URL.Query().Encode())
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(test.response))
			})
			root.PersistentFlags().StringP("output", "o", "", "Output format")
			root.SetArgs(append([]string{test.resource, "list", "-o", test.format}, test.flags...))
			require.NoError(t, root.Execute())
			if test.format == "json" {
				require.JSONEq(t, test.expected, out.String())
				return
			}
			require.Contains(t, strings.Join(strings.Fields(out.String()), " "), test.expected)
		})
	}
}

func TestWorkspaceModelSourcesList(t *testing.T) {
	const empty = `{"browserSetupRequired":true,"connectable":[{"id":"unconnected"}]}`
	const multiple = `"ready":[{"id":"second"},{"id":"first"}],"connectable":[{"id":"unconnected"}],"unavailable":[{"id":"offline"}]`
	for _, test := range []struct {
		name, format, sources, expected string
	}{
		{"needs an agent", "json", empty, `{"ready":[]}`},
		{"empty text", "text", empty, "No model sources are ready."},
		{"single source is the default", "json", singleSetupSource, `{"ready":["only"],"defaultSource":"only"}`},
		{"multiple with a default", "json", `{` + multiple + `,"defaultSource":"first"}`, `{"ready":["second","first"],"defaultSource":"first"}`},
		{"default marker", "text", `{` + multiple + `,"defaultSource":"first"}`, "second\nfirst (default)"},
		{"multiple without a default", "json", `{` + multiple + `}`, `{"ready":["second","first"]}`},
		{"default is not ready", "json", `{` + multiple + `,"defaultSource":"unconnected"}`, `{"ready":["second","first"]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			t.Chdir(directory)
			var requests atomic.Int32
			root, out := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/api/v1/workspace-setups/check", r.URL.Path)
				assert.Equal(t, "repository=my_team%2Fapp&repositoryHost=bitbucket.org", r.URL.Query().Encode())
				writeSetupSources(w, test.sources)
			})
			root.PersistentFlags().StringP("output", "o", "", "Output format")
			root.SetArgs([]string{"model-sources", "list", "--repo", " https://bitbucket.org:443/my_team/app.git ", "-o", test.format})

			require.NoError(t, root.Execute())
			require.EqualValues(t, 1, requests.Load())
			cwd, err := os.Getwd()
			require.NoError(t, err)
			require.Equal(t, directory, cwd)
			entries, err := os.ReadDir(".")
			require.NoError(t, err)
			require.Empty(t, entries)
			if test.format == "json" {
				require.JSONEq(t, test.expected, out.String())
				return
			}
			require.Equal(t, test.expected, strings.TrimSpace(out.String()))
		})
	}
}

func TestWorkspaceModelSourcesListRejectsInvalidInput(t *testing.T) {
	for _, test := range []struct {
		name  string
		flags []string
		err   string
	}{
		{"missing repository", nil, "repo"},
		{"blank repository", []string{"--repo", " \t"}, "--repo"},
		{"invalid repository", []string{"--repo", "acme/.."}, "--repo"},
		{"invalid host", []string{"--repo", "acme/widget", "--host", "example.com"}, "use --host"},
		{"host mismatch", []string{"--repo", "https://bitbucket.org/acme/widget", "--host", "github.com"}, "matches --host"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("unexpected %s %s", r.Method, r.URL)
				http.NotFound(w, r)
			})
			root.SetArgs(append([]string{"model-sources", "list"}, test.flags...))
			require.ErrorContains(t, root.Execute(), test.err)
		})
	}
}

func TestWorkspaceModelSourcesListReportsSetupBlockers(t *testing.T) {
	for _, test := range []struct{ response, action string }{
		{`{"repositoryAccessRequired":true}`, "grant repository access"},
		{`{"billingRequired":true}`, "ask your organization admin to complete billing setup"},
	} {
		t.Run(test.action, func(t *testing.T) {
			var requests atomic.Int32
			root, out := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/api/v1/workspace-setups/check", r.URL.Path)
				assert.Equal(t, "repository=acme%2Fwidget&repositoryHost=github.com", r.URL.Query().Encode())
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(test.response))
			})
			root.SetArgs([]string{"model-sources", "list", "--repo", "acme/widget"})

			require.ErrorContains(t, root.Execute(), test.action)
			require.EqualValues(t, 1, requests.Load())
			require.Empty(t, out.String())
		})
	}
}

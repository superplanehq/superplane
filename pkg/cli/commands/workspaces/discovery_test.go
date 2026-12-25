package workspaces

import (
	"net/http"
	"strings"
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

func TestWorkspaceModelSourcesCommandWasRemoved(t *testing.T) {
	root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	})
	root.SetArgs([]string{"model-sources", "list"})
	require.ErrorContains(t, root.Execute(), `unknown command "model-sources"`)
}

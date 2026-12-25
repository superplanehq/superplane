package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

func TestModelSourcesList(t *testing.T) {
	const response = `{"defaultSource":"hosted","sources":[` +
		`{"id":"hosted","displayName":"Hosted","connectionStatus":"not_applicable","workspaceCreation":"eligible"},` +
		`{"id":"subscription","displayName":"Codex","connectionStatus":"connected","workspaceCreation":"ineligible","reason":"Hosted models are the default."},` +
		`{"id":"cursor-subscription","displayName":"Grok Build","connectionStatus":"connected","workspaceCreation":"ineligible","reason":"Select a task owner in the browser."},` +
		`{"id":"openai","displayName":"OpenAI","connectionStatus":"unknown","workspaceCreation":"unknown"}]}`
	for _, tc := range []struct {
		name, format, env, flag, workspace, wantOrg, wantError string
	}{
		{name: "saved", format: "text", wantOrg: "saved"},
		{name: "environment", format: "json", env: "other", wantOrg: "other"},
		{name: "explicit overrides environment", format: "json", env: "other", flag: "explicit", wantOrg: "explicit"},
		{name: "explicit without saved organization", format: "json", flag: "explicit", wantOrg: "explicit"},
		{name: "qualified workspace selects organization only", format: "json", workspace: "other/DEMO", wantOrg: "other"},
		{name: "bare workspace key", format: "json", workspace: "DEMO", wantError: "Use --org"},
		{name: "bare workspace ID", format: "json", workspace: uuid.NewString(), wantError: "Use --org"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupOrganizationCLI(t)
			t.Chdir(t.TempDir())
			t.Setenv(envOrg, tc.env)
			t.Setenv(envWorkspace, "unrelated/DEMO")
			ids := map[string]uuid.UUID{"saved": uuid.New(), "other": uuid.New(), "explicit": uuid.New()}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.wantError != "" {
					t.Errorf("unexpected request for an invalid workspace: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				assert.Equal(t, http.MethodGet, r.Method)
				switch r.URL.Path {
				case cliauth.SessionPath:
					assert.NotEqual(t, "saved", tc.wantOrg)
					assert.Equal(t, tc.wantOrg, r.Header.Get(organizationHeader))
					id := ids[tc.wantOrg]
					_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &id, OrganizationSlug: tc.wantOrg, Email: "user@example.com"})
				case "/api/v1/model-sources":
					assert.Equal(t, ids[tc.wantOrg].String(), r.Header.Get(organizationHeader))
					assert.Empty(t, r.URL.RawQuery)
					_, _ = w.Write([]byte(response))
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			selected := ConfigContext{URL: server.URL, Email: "user@example.com", OrganizationID: ids["saved"].String()}
			if tc.name == "explicit without saved organization" {
				selected.OrganizationID = ""
			}
			saveDeviceContextForTest(t, selected)
			before, err := os.ReadFile(cfgFile)
			require.NoError(t, err)
			args := []string{"model-sources", "list", "-o", tc.format}
			if tc.flag != "" {
				args = append(args, "--org", tc.flag)
			}
			if tc.workspace != "" {
				args = append(args, "-W", tc.workspace)
			}
			output, err := executeOrganizationCLI(t, args...)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			after, err := os.ReadFile(cfgFile)
			require.NoError(t, err)
			require.Equal(t, before, after)
			if tc.format == "json" {
				require.JSONEq(t, response, output)
				return
			}
			for _, value := range []string{"hosted", "default", "subscription", "connected", "ineligible", "not_applicable", "unknown", "Select a task owner"} {
				require.Contains(t, output, value)
			}
		})
	}
}

func TestModelSourcesListRejectsConflictingWorkspaceTargets(t *testing.T) {
	setupOrganizationCLI(t)
	organizations := map[string]uuid.UUID{"acme": uuid.New(), "other": uuid.New()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slug := r.Header.Get(organizationHeader)
		if id, ok := organizations[slug]; r.URL.Path == cliauth.SessionPath && ok {
			_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &id, OrganizationSlug: slug, Email: "user@example.com"})
			return
		}
		t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}))
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "user@example.com"})
	for _, flag := range []string{"-W", "--workspace"} {
		_, err := executeOrganizationCLI(t, "model-sources", "list", "--org", "acme", flag, "other/DEMO")
		require.ErrorContains(t, err, "--org conflicts with the workspace organization")
	}
}

func TestModelSourcesListKeepsAPITokenBoundToItsOrganization(t *testing.T) {
	setupOrganizationCLI(t)
	id := uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/me" {
			_ = json.NewEncoder(w).Encode(map[string]any{"user": map[string]string{"organizationId": id}})
			return
		}
		if r.URL.Path == "/api/v1/organizations/"+id {
			_, _ = w.Write([]byte(`{"organization":{"metadata":{"slug":"acme"}}}`))
			return
		}
		t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		http.NotFound(w, r)
	}))
	defer server.Close()
	t.Setenv(EnvURL, server.URL)
	t.Setenv(EnvToken, "test-api-token")
	_, err := executeOrganizationCLI(t, "model-sources", "list", "--org", uuid.NewString())
	require.ErrorContains(t, err, "API token does not belong")
}

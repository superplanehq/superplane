package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ghodss/yaml"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

const usableModelSourcesResponse = `{"defaultSource":"hosted","sources":[` +
	`{"id":"hosted","displayName":"Hosted","connectionStatus":"not_applicable","workspaceCreation":"eligible"},` +
	`{"id":"subscription","displayName":"Codex","connectionStatus":"connected","workspaceCreation":"ineligible","reason":"Hosted models are the default."},` +
	`{"id":"claude-subscription","displayName":"Claude Code","connectionStatus":"connected","workspaceCreation":"ineligible","reason":"Hosted models are the default."},` +
	`{"id":"cursor-subscription","displayName":"Grok Build","connectionStatus":"connected","workspaceCreation":"ineligible","reason":"Hosted models are the default."},` +
	`{"id":"anthropic","displayName":"Anthropic","connectionStatus":"disconnected","workspaceCreation":"ineligible","reason":"This provider is not enabled for the organization."},` +
	`{"id":"openai","displayName":"OpenAI","connectionStatus":"connected","workspaceCreation":"ineligible","reason":"This provider is not enabled for the organization."},` +
	`{"id":"openrouter","displayName":"OpenRouter","connectionStatus":"unknown","workspaceCreation":"ineligible","reason":"This provider is not enabled for the organization."},` +
	`{"id":"custom","displayName":"Custom","connectionStatus":"disconnected","workspaceCreation":"ineligible","reason":"This provider is not enabled for the organization."}]}`

const emptyModelSourcesResponse = `{"defaultSourceUnavailableReason":"No usable model source is available.","sources":[` +
	`{"id":"hosted","displayName":"Hosted","connectionStatus":"not_applicable","workspaceCreation":"ineligible","reason":"No hosted default is configured."},` +
	`{"id":"subscription","displayName":"Codex","connectionStatus":"disconnected","workspaceCreation":"ineligible","reason":"Connect your subscription."},` +
	`{"id":"claude-subscription","displayName":"Claude Code","connectionStatus":"pending","workspaceCreation":"ineligible","reason":"Complete subscription sign-in."},` +
	`{"id":"cursor-subscription","displayName":"Grok Build","connectionStatus":"unknown","workspaceCreation":"unknown","reason":"Use a personal sign-in to check your subscription."},` +
	`{"id":"anthropic","displayName":"Anthropic","connectionStatus":"disconnected","workspaceCreation":"ineligible","reason":"This provider is not enabled for the organization."},` +
	`{"id":"openai","displayName":"OpenAI","connectionStatus":"connected","workspaceCreation":"unknown","reason":"SuperPlane could not verify the provider model catalog. Try again later."},` +
	`{"id":"openrouter","displayName":"OpenRouter","connectionStatus":"connected","workspaceCreation":"ineligible","reason":"SuperPlane could not find a usable agent model. Check the connection and model access."},` +
	`{"id":"custom","displayName":"Custom","connectionStatus":"reconnect_required","workspaceCreation":"ineligible","reason":"Connect a provider key."}]}`

func TestModelSourcesList(t *testing.T) {
	for _, tc := range []struct {
		name, format, env, flag, workspace, wantOrg string
	}{
		{name: "saved", format: "text", wantOrg: "saved"},
		{name: "environment", format: "json", env: "other", wantOrg: "other"},
		{name: "explicit overrides environment", format: "json", env: "other", flag: "explicit", wantOrg: "explicit"},
		{name: "explicit without saved organization", format: "json", flag: "explicit", wantOrg: "explicit"},
		{name: "qualified workspace selects organization only", format: "json", workspace: "other/DEMO", wantOrg: "other"},
		{name: "usable sources yaml", format: "yaml", wantOrg: "saved"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output := listModelSourcesForTest(t, usableModelSourcesResponse, tc.format, tc.env, tc.flag, tc.workspace, tc.wantOrg, tc.name == "explicit without saved organization")
			assertUsableModelSourcesOutput(t, tc.format, output)
		})
	}
	for _, format := range []string{"text", "json", "yaml"} {
		t.Run("empty "+format, func(t *testing.T) {
			output := listModelSourcesForTest(t, emptyModelSourcesResponse, format, "", "", "", "saved", false)
			assertEmptyModelSourcesOutput(t, format, output)
		})
	}
	setupOrganizationCLI(t)
	help, err := executeOrganizationCLI(t, "model-sources", "list", "--help")
	require.NoError(t, err)
	require.Contains(t, help, "usable")
	require.NotContains(t, help, "eligibility")
	initHelp, err := executeOrganizationCLI(t, "workspace", "init", "--help")
	require.NoError(t, err)
	require.Contains(t, initHelp, "usable source IDs")
	require.NotContains(t, initHelp, "eligibility")
	for _, args := range [][]string{{"model-sources", "list"}, {"workspace", "init"}} {
		cmd, _, err := RootCmd.Find(args)
		require.NoError(t, err)
		require.NoError(t, cmd.Flags().Set("help", "false"))
	}
}

func listModelSourcesForTest(t *testing.T, response, format, env, flag, workspace, wantOrg string, withoutSavedOrg bool) string {
	t.Helper()
	setupOrganizationCLI(t)
	t.Chdir(t.TempDir())
	t.Setenv(envOrg, env)
	t.Setenv(envWorkspace, "unrelated/DEMO")
	ids := map[string]uuid.UUID{"saved": uuid.New(), "other": uuid.New(), "explicit": uuid.New()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.Equal(t, http.MethodGet, r.Method)
		switch r.URL.Path {
		case cliauth.SessionPath:
			assert.NotEqual(t, "saved", wantOrg)
			assert.Equal(t, wantOrg, r.Header.Get(organizationHeader))
			id := ids[wantOrg]
			_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &id, OrganizationSlug: wantOrg, Email: "user@example.com"})
		case "/api/v1/model-sources":
			assert.Equal(t, ids[wantOrg].String(), r.Header.Get(organizationHeader))
			assert.Empty(t, r.URL.RawQuery)
			_, _ = w.Write([]byte(response))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	selected := ConfigContext{URL: server.URL, Email: "user@example.com", OrganizationID: ids["saved"].String()}
	if withoutSavedOrg {
		selected.OrganizationID = ""
	}
	saveDeviceContextForTest(t, selected)
	before, err := os.ReadFile(cfgFile)
	require.NoError(t, err)
	args := []string{"model-sources", "list", "-o", format}
	if flag != "" {
		args = append(args, "--org", flag)
	}
	if workspace != "" {
		args = append(args, "-W", workspace)
	}
	output, err := executeOrganizationCLI(t, args...)
	require.NoError(t, err)
	after, err := os.ReadFile(cfgFile)
	require.NoError(t, err)
	require.Equal(t, before, after)
	return output
}

func assertUsableModelSourcesOutput(t *testing.T, format, output string) {
	t.Helper()
	wantIDs := []string{"hosted", "subscription", "claude-subscription", "cursor-subscription"}
	hidden := []string{"anthropic", "openai", "openrouter", "custom", "workspaceCreation", "WORKSPACE CREATION", "REASON", "ineligible", "not enabled"}
	if format == "text" {
		require.Contains(t, output, "Workspace creation default:")
		require.Contains(t, output, "hosted")
		require.Contains(t, output, "SOURCE ID")
		require.Contains(t, output, "NAME")
		require.Contains(t, output, "CONNECTION")
		for _, id := range wantIDs {
			require.Contains(t, output, id)
		}
		for _, value := range hidden {
			require.NotContains(t, output, value)
		}
		require.Equal(t, 4, countListedModelSourceRows(output, wantIDs))
		return
	}
	var payload struct {
		Sources                        []map[string]any `json:"sources"`
		DefaultSource                  string           `json:"defaultSource"`
		DefaultSourceUnavailableReason string           `json:"defaultSourceUnavailableReason"`
	}
	if format == "yaml" {
		require.NoError(t, yaml.Unmarshal([]byte(output), &payload))
	} else {
		require.NoError(t, json.Unmarshal([]byte(output), &payload))
	}
	require.Equal(t, "hosted", payload.DefaultSource)
	require.Empty(t, payload.DefaultSourceUnavailableReason)
	require.Len(t, payload.Sources, 4)
	for i, id := range wantIDs {
		require.Equal(t, id, payload.Sources[i]["id"])
		require.Contains(t, payload.Sources[i], "displayName")
		require.Contains(t, payload.Sources[i], "connectionStatus")
		require.NotContains(t, payload.Sources[i], "workspaceCreation")
		require.NotContains(t, payload.Sources[i], "reason")
	}
	require.NotContains(t, output, "workspaceCreation")
	require.NotContains(t, output, `"reason"`)
}

func assertEmptyModelSourcesOutput(t *testing.T, format, output string) {
	t.Helper()
	if format == "text" {
		require.Contains(t, output, "Workspace creation default:")
		require.Contains(t, output, "No usable model source is available.")
		require.Contains(t, output, "SOURCE ID")
		require.Contains(t, output, "CONNECTION")
		require.NotContains(t, output, "WORKSPACE CREATION")
		require.Equal(t, 0, countListedModelSourceRows(output, []string{"hosted", "subscription", "claude-subscription", "cursor-subscription", "anthropic", "openai", "openrouter", "custom"}))
		return
	}
	var payload struct {
		Sources                        []map[string]any `json:"sources"`
		DefaultSource                  string           `json:"defaultSource"`
		DefaultSourceUnavailableReason string           `json:"defaultSourceUnavailableReason"`
	}
	if format == "yaml" {
		require.NoError(t, yaml.Unmarshal([]byte(output), &payload))
	} else {
		require.JSONEq(t, `{"sources":[],"defaultSourceUnavailableReason":"No usable model source is available."}`, output)
		require.NoError(t, json.Unmarshal([]byte(output), &payload))
	}
	require.Empty(t, payload.DefaultSource)
	require.Equal(t, "No usable model source is available.", payload.DefaultSourceUnavailableReason)
	require.Empty(t, payload.Sources)
	require.NotContains(t, output, "workspaceCreation")
}

func countListedModelSourceRows(output string, ids []string) int {
	count := 0
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		for _, id := range ids {
			if fields[0] == id {
				count++
			}
		}
	}
	return count
}

func TestModelSourcesListRejectsConflictingWorkspaceTargets(t *testing.T) {
	setupOrganizationCLI(t)
	ids := map[string]uuid.UUID{"other": uuid.New(), "acme": uuid.New()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		org := r.Header.Get(organizationHeader)
		if id, ok := ids[org]; r.URL.Path == cliauth.SessionPath && ok {
			_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &id, OrganizationSlug: org, Email: "user@example.com"})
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

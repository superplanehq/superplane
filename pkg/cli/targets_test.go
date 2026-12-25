package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/ghodss/yaml"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

func TestWorkspaceListWithoutSavedOrganization(t *testing.T) {
	setupOrganizationCLI(t)
	acme, ops := uuid.New(), uuid.New()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.True(t, strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "+cliauth.CredentialPrefix))
		switch r.URL.Path {
		case cliauth.OrganizationsPath:
			_ = json.NewEncoder(w).Encode([]cliauth.Organization{{ID: acme.String(), Slug: "acme"}, {ID: ops.String(), Slug: "ops"}})
		case cliauth.SessionPath:
			id, slug := acme, "acme"
			if ref := r.Header.Get(organizationHeader); ref == "ops" || ref == ops.String() {
				id, slug = ops, "ops"
			}
			_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &id, OrganizationSlug: slug, Email: "alice@example.com"})
		case "/api/v1/factories", "/api/v1/factories/DEMO":
			org := r.Header.Get(organizationHeader)
			assert.Contains(t, []string{acme.String(), ops.String()}, org)
			factory := fmt.Sprintf(`{"id":%q,"key":"DEMO","name":%q,"onboarding":{"appRepository":"acme/project"}}`, org, org)
			if r.URL.Path == "/api/v1/factories" {
				_, _ = fmt.Fprintf(w, `{"factories":[%s]}`, factory)
				return
			}
			_, _ = fmt.Fprintf(w, `{"factory":%s}`, factory)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "alice@example.com"})
	before, _ := GetCurrentContext()

	output, err := executeOrganizationCLI(t, "workspace", "list", "-o", "json")
	require.NoError(t, err)
	var rows []struct{ Organization, Key string }
	require.NoError(t, json.Unmarshal([]byte(output), &rows))
	require.Len(t, rows, 2)
	require.Equal(t, "DEMO", rows[0].Key)
	require.Equal(t, "DEMO", rows[1].Key)
	require.ElementsMatch(t, []string{"acme", "ops"}, []string{rows[0].Organization, rows[1].Organization})

	output, err = executeOrganizationCLI(t, "workspace", "describe", "-W", "ops/DEMO", "-o", "json")
	require.NoError(t, err)
	var workspace struct{ ID string }
	require.NoError(t, json.Unmarshal([]byte(output), &workspace))
	require.Equal(t, ops.String(), workspace.ID)
	_, err = executeOrganizationCLI(t, "workspace", "describe", "--org", "acme", "-W", "ops/DEMO")
	require.ErrorContains(t, err, "--org conflicts")
	output, err = executeOrganizationCLI(t, "workspace", "list", "--org", ops.String(), "-o", "yaml")
	require.NoError(t, err)
	rows = nil
	require.NoError(t, yaml.Unmarshal([]byte(output), &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "ops", rows[0].Organization)

	t.Chdir(t.TempDir())
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q").Run())
	require.NoError(t, exec.CommandContext(t.Context(), "git", "remote", "add", "origin", "https://github.com/acme/project.git").Run())
	_, err = executeOrganizationCLI(t, "workspace", "describe")
	require.ErrorContains(t, err, "Git remote matches multiple workspaces")

	after, _ := GetCurrentContext()
	require.Equal(t, before, after)
	_, err = executeOrganizationCLI(t, "organizations", "set", "acme")
	require.NoError(t, err)
	output, err = executeOrganizationCLI(t, "workspace", "list", "-o", "json")
	require.NoError(t, err)
	rows = nil
	require.NoError(t, json.Unmarshal([]byte(output), &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "acme", rows[0].Organization)
}

func TestWorkspaceTargetSelectsHostBeforeCredentials(t *testing.T) {
	setupOrganizationCLI(t)
	org := uuid.NewString()
	stage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer staging-test-token", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get(organizationHeader))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/factories/DEMO", "/api/v1/factories/demo-abcd1234":
			_, _ = fmt.Fprint(w, `{"factory":{"id":"stage-workspace","key":"DEMO"}}`)
		case "/api/v1/factories/DEMO/orders", "/api/v1/factories/demo-abcd1234/orders":
			_, _ = fmt.Fprint(w, `{"orders":[{"title":"Staging task"}]}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer stage.Close()
	prod := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer production-test-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/me":
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, org)
		case "/api/v1/organizations/" + org:
			_, _ = fmt.Fprint(w, `{"organization":{"metadata":{"slug":"prod"}}}`)
		case "/api/v1/factories":
			_, _ = fmt.Fprint(w, `{"factories":[{"key":"DEMO"}]}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer prod.Close()
	stageHost := strings.TrimPrefix(stage.URL, "http://")
	for _, account := range []ConfigContext{
		{URL: stage.URL, APIToken: "staging-test-token", Email: "alice@example.com", OrganizationID: org, OrganizationSlug: "stage"},
		{URL: stage.URL, APIToken: "other-test-token", Email: "bob@example.com", OrganizationID: uuid.NewString(), OrganizationSlug: "other"},
		{URL: prod.URL, APIToken: "production-test-token", Email: "alice@example.com", OrganizationID: org, OrganizationSlug: "prod"},
	} {
		_, err := UpsertContext(account)
		require.NoError(t, err)
	}
	_, err := executeOrganizationCLI(t, "auth", "switch", "--hostname", stageHost, "--user", "alice")
	require.NoError(t, err)
	output, err := executeOrganizationCLI(t, "auth", "status", "-o", "json")
	require.NoError(t, err)
	var hosts map[string][]struct {
		User   string
		Active bool
	}
	require.NoError(t, json.Unmarshal([]byte(output), &hosts))
	require.Len(t, hosts[stageHost], 2)
	for _, account := range hosts[stageHost] {
		require.Equal(t, account.User == "alice@example.com", account.Active)
	}
	current, _ := GetCurrentContext()
	require.Equal(t, prod.URL, current.URL)
	before, err := os.ReadFile(cfgFile)
	require.NoError(t, err)

	t.Setenv(EnvURL, prod.URL)
	t.Setenv(EnvToken, "production-test-token")
	t.Setenv(envOrg, "prod")
	for _, ref := range []string{stageHost + "/stage/DEMO", stage.URL + "/stage/workspaces/demo-abcd1234"} {
		output, err := executeOrganizationCLI(t, "tasks", "list", "-W", ref, "-o", "json")
		require.NoError(t, err)
		require.Contains(t, output, "Staging task")
	}
	t.Setenv(envHost, stageHost)
	t.Setenv(envOrg, "stage")
	t.Setenv(envWorkspace, "DEMO")
	output, err = executeOrganizationCLI(t, "workspace", "describe", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "stage-workspace")

	_, err = executeOrganizationCLI(t, "workspace", "describe", "--hostname", prod.URL, "-W", stageHost+"/stage/DEMO")
	require.ErrorContains(t, err, "--hostname conflicts")
	_, err = executeOrganizationCLI(t, "workspace", "list", "--hostname", prod.URL, "--org", "other")
	require.ErrorContains(t, err, "API token does not belong")
	output, err = executeOrganizationCLI(t, "workspace", "list", "--hostname", prod.URL, "--org", "prod", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, `"organization": "prod"`)
	after, err := os.ReadFile(cfgFile)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghodss/yaml"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

func TestWorkspaceListWithoutSavedOrganization(t *testing.T) {
	setupOrganizationCLI(t)
	t.Chdir(t.TempDir())
	acme, ops, denied := uuid.New(), uuid.New(), uuid.New()
	var organizationLookups atomic.Int32
	var includeDenied atomic.Bool
	var opsRepositoryHost atomic.Value
	opsRepositoryHost.Store("acme.ghe.com")
	includeDenied.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		assert.True(t, strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "+cliauth.CredentialPrefix))
		switch r.URL.Path {
		case cliauth.OrganizationsPath:
			orgs := []cliauth.Organization{{ID: acme.String(), Slug: "acme"}}
			if includeDenied.Load() {
				orgs = append(orgs, cliauth.Organization{ID: denied.String(), Slug: "denied"})
			}
			orgs = append(orgs, cliauth.Organization{ID: ops.String(), Slug: "ops"})
			_ = json.NewEncoder(w).Encode(orgs)
		case cliauth.SessionPath:
			organizationLookups.Add(1)
			id, slug := acme, "acme"
			if ref := r.Header.Get(organizationHeader); ref == "ops" || ref == ops.String() {
				id, slug = ops, "ops"
			}
			if r.Header.Get(organizationHeader) == denied.String() {
				id, slug = denied, "denied"
			}
			_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &id, OrganizationSlug: slug, Email: "alice@example.com"})
		case "/api/v1/factories", "/api/v1/factories/DEMO", "/api/v1/factories/" + acme.String(), "/api/v1/factories/" + ops.String():
			org := r.Header.Get(organizationHeader)
			if org == denied.String() {
				w.WriteHeader(http.StatusNotFound)
				_, _ = fmt.Fprint(w, `{"code":5,"message":"Denied workspace list unavailable"}`)
				return
			}
			assert.Contains(t, []string{acme.String(), ops.String()}, org)
			vcsHost := "github.com"
			if org == ops.String() {
				vcsHost = opsRepositoryHost.Load().(string)
			}
			factory := fmt.Sprintf(`{"id":%q,"key":"DEMO","name":%q,"onboarding":{"appRepository":"acme/project","vcsProvider":"github","repositoryHost":%q}}`, org, org, vcsHost)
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
	require.Equal(t, []string{"acme", "ops"}, []string{rows[0].Organization, rows[1].Organization})

	output, err = executeOrganizationCLI(t, "workspace", "describe", "-W", "ops/DEMO", "-o", "json")
	require.NoError(t, err)
	var workspace struct{ ID string }
	require.NoError(t, json.Unmarshal([]byte(output), &workspace))
	require.Equal(t, ops.String(), workspace.ID)
	customConfig := cfgFile + " with 'quotes'.yaml"
	config, err := os.ReadFile(cfgFile)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(customConfig, config, 0o600))
	credential, err := before.loadCredential()
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(customConfig+".credentials", 0o700))
	require.NoError(t, os.WriteFile(customConfig+".credentials/"+before.CredentialID, []byte(credential), 0o600))
	output, err = executeOrganizationCLI(t, "workspace", "describe", "-W", "ops/DEMO", "--credential-id", before.CredentialID, "--config", customConfig)
	require.NoError(t, err)
	commandArgs := " --workspace '" + server.URL + "/" + ops.String() + "/workspaces/" + ops.String() + "' --credential-id '" + before.CredentialID + "'"
	configArg := " --config '" + cfgFile + ` with '"'"'quotes'"'"'.yaml'`
	for _, command := range []string{"automations list", "tasks list"} {
		require.Contains(t, output, "superplane "+command+commandArgs+configArg)
	}
	t.Setenv(envOrg, "ops")
	t.Setenv(envWorkspace, "DEMO")
	_, err = executeOrganizationCLI(t, "workspace", "describe", "--org", "acme")
	require.ErrorContains(t, err, "--org conflicts with SUPERPLANE_WORKSPACE")
	for _, args := range [][]string{{"--org", ops.String()}, {"--org", "acme", "-W", "DEMO"}} {
		_, err = executeOrganizationCLI(t, append([]string{"workspace", "describe"}, args...)...)
		require.NoError(t, err)
	}
	t.Setenv(envOrg, "")
	t.Setenv(envWorkspace, "")
	_, err = executeOrganizationCLI(t, "workspace", "describe", "--org", "acme", "-W", "ops/DEMO")
	require.ErrorContains(t, err, "--org conflicts")
	for _, org := range []string{"ops", ops.String()} {
		organizationLookups.Store(0)
		output, err = executeOrganizationCLI(t, "workspace", "list", "--org", org, "-o", "yaml")
		require.NoError(t, err)
		rows = nil
		require.NoError(t, yaml.Unmarshal([]byte(output), &rows))
		require.Len(t, rows, 1)
		require.Equal(t, "ops", rows[0].Organization)
		require.Equal(t, int32(1), organizationLookups.Load())
	}
	_, err = executeOrganizationCLI(t, "workspace", "list", "--org", denied.String())
	require.Error(t, err)

	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q").Run())
	require.NoError(t, exec.CommandContext(t.Context(), "git", "remote", "add", "origin", "https://github.com/acme/project.git").Run())
	// Inference must fail if it cannot check every membership for a duplicate.
	_, err = executeOrganizationCLI(t, "workspace", "describe")
	require.ErrorContains(t, err, "Denied workspace list unavailable")
	includeDenied.Store(false)
	for _, origin := range []struct{ host, id string }{{"github.com", acme.String()}, {"acme.ghe.com", ops.String()}, {"bitbucket.org", ops.String()}} {
		if origin.host == "bitbucket.org" {
			opsRepositoryHost.Store("bitbucket.org")
		}
		require.NoError(t, exec.CommandContext(t.Context(), "git", "remote", "set-url", "origin", "https://"+origin.host+"/acme/project.git").Run())
		output, err = executeOrganizationCLI(t, "workspace", "describe", "-o", "json")
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal([]byte(output), &workspace))
		require.Equal(t, origin.id, workspace.ID)
	}
	require.NoError(t, exec.CommandContext(t.Context(), "git", "remote", "set-url", "origin", "https://github.com/acme/project.git").Run())
	opsRepositoryHost.Store("github.com")
	_, err = executeOrganizationCLI(t, "workspace", "describe")
	require.ErrorContains(t, err, "Git remote matches multiple workspaces")
	opsRepositoryHost.Store("")
	_, err = executeOrganizationCLI(t, "workspace", "describe")
	require.ErrorContains(t, err, "cannot determine the repository host")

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

	output, err = executeOrganizationCLI(t, "workspace", "describe", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, acme.String())
	require.NoError(t, exec.CommandContext(t.Context(), "git", "remote", "set-url", "origin", "acme/project.git").Run())
	_, err = executeOrganizationCLI(t, "workspace", "describe")
	require.ErrorContains(t, err, "workspace is required")
}

func TestIntegrationResourcesUseSelectedOrganization(t *testing.T) {
	setupOrganizationCLI(t)
	orgID := uuid.New()
	integrationID := uuid.NewString()
	integrationPath := "/api/v1/organizations/" + orgID.String() + "/integrations/" + integrationID
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == cliauth.SessionPath {
			assert.Equal(t, "ops", r.Header.Get(organizationHeader))
			_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &orgID, OrganizationSlug: "ops", Email: "alice@example.com"})
			return
		}
		if r.Header.Get(organizationHeader) != orgID.String() {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/v1/me":
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, orgID)
		case integrationPath:
			_, _ = fmt.Fprintf(w, `{"integration":{"metadata":{"id":%q}}}`, integrationID)
		case integrationPath + "/resources":
			assert.Equal(t, "repository", r.URL.Query().Get("type"))
			_, _ = fmt.Fprint(w, `{"resources":[{"id":"repo-1","type":"repository"}]}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "alice@example.com"})

	output, err := executeOrganizationCLI(t, "integrations", "list-resources", "--org", "ops", "--id", integrationID, "--type", "repository", "-o", "json")
	require.NoError(t, err)
	require.JSONEq(t, `[{"id":"repo-1","type":"repository"}]`, output)
}

func TestWorkspaceTargetResolvesReassignedOrganizationSlug(t *testing.T) {
	setupOrganizationCLI(t)
	oldOrg, newOrg := uuid.New(), uuid.New()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		org := r.Header.Get(organizationHeader)
		switch r.URL.Path {
		case cliauth.SessionPath:
			if org == oldOrg.String() || org == "team-old" {
				_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &oldOrg, OrganizationSlug: "team-old", Email: "alice@example.com"})
				return
			}
			assert.Equal(t, "team", org)
			_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &newOrg, OrganizationSlug: "team", Email: "alice@example.com"})
		case "/api/v1/factories":
			assert.Equal(t, oldOrg.String(), org)
			_, _ = fmt.Fprintf(w, `{"factories":[{"id":%q,"key":"DEMO"}]}`, org)
		case "/api/v1/factories/DEMO":
			_, _ = fmt.Fprintf(w, `{"factory":{"id":%q,"key":"DEMO"}}`, org)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "alice@example.com", OrganizationID: oldOrg.String(), OrganizationSlug: "team"})
	before, _ := GetCurrentContext()
	output, err := executeOrganizationCLI(t, "workspace", "list", "-o", "json")
	require.NoError(t, err)
	var rows []struct{ Organization, Key string }
	require.NoError(t, json.Unmarshal([]byte(output), &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "team-old", rows[0].Organization)
	output, err = executeOrganizationCLI(t, "workspace", "describe", "-W", rows[0].Organization+"/"+rows[0].Key, "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, oldOrg.String())
	output, err = executeOrganizationCLI(t, "workspace", "describe", "-W", "team/DEMO", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, newOrg.String())
	output, err = executeOrganizationCLI(t, "workspace", "describe", "-W", oldOrg.String()+"/DEMO", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, oldOrg.String())
	after, _ := GetCurrentContext()
	require.Equal(t, before, after)
}

func TestWorkspaceListBoundsConcurrentMembershipReads(t *testing.T) {
	setupOrganizationCLI(t)
	orgs := make([]cliauth.Organization, 10)
	want := make([]string, len(orgs))
	for i := range orgs {
		want[i] = uuid.NewString()
		orgs[i] = cliauth.Organization{ID: want[i], Slug: fmt.Sprintf("org-%d", i)}
	}
	started := make(chan struct{}, len(orgs))
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case cliauth.OrganizationsPath:
			_ = json.NewEncoder(w).Encode(orgs)
		case "/api/v1/factories":
			started <- struct{}{}
			<-release
			_, _ = fmt.Fprintf(w, `{"factories":[{"id":%q}]}`, r.Header.Get(organizationHeader))
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "alice@example.com"})
	go func() {
		defer close(release)
		timeout := time.After(3 * time.Second)
		for range 4 {
			select {
			case <-started:
			case <-timeout:
				t.Error("four membership requests did not run concurrently")
				return
			}
		}
		select {
		case <-started:
			t.Error("more than four membership requests ran concurrently")
		case <-time.After(50 * time.Millisecond):
		}
	}()

	output, err := executeOrganizationCLI(t, "workspace", "list", "-o", "json")
	require.NoError(t, err)
	var rows []struct{ ID, OrganizationID string }
	require.NoError(t, json.Unmarshal([]byte(output), &rows))
	require.Len(t, rows, len(want))
	for i, row := range rows {
		require.Equal(t, want[i], row.ID)
		require.Equal(t, want[i], row.OrganizationID)
	}
}

func TestWorkspaceListWithFactoriesOnlyToken(t *testing.T) {
	setupOrganizationCLI(t)
	org := uuid.NewString()
	var identityUnavailable atomic.Bool
	var responseHasOrganization atomic.Bool
	var identityReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/me":
			identityReads.Add(1)
			if identityUnavailable.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q,"organizationSlug":"team"}}`, org)
		case "/api/v1/organizations/" + org:
			w.WriteHeader(http.StatusNotFound)
		case "/api/v1/factories":
			if responseHasOrganization.Load() {
				_, _ = fmt.Fprintf(w, `{"factories":[{"key":"DEMO"}],"organizationId":%q,"organizationSlug":"team"}`, org)
				return
			}
			_, _ = fmt.Fprint(w, `{"factories":[{"key":"DEMO"}]}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv(EnvURL, server.URL)
	t.Setenv(EnvToken, "unsaved-test-token")
	listArgs := []string{"workspace", "list", "-o", "json"}
	output, err := executeOrganizationCLI(t, listArgs...)
	require.NoError(t, err)
	var rows []struct{ Key, Organization, OrganizationID string }
	require.NoError(t, json.Unmarshal([]byte(output), &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "DEMO", rows[0].Key)
	require.Equal(t, org, rows[0].Organization)
	require.Equal(t, org, rows[0].OrganizationID)

	identityUnavailable.Store(true)
	responseHasOrganization.Store(true)
	identityReads.Store(0)
	output, err = executeOrganizationCLI(t, listArgs...)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(output), &rows))
	require.Len(t, rows, 1)
	require.Equal(t, "DEMO", rows[0].Key)
	require.Equal(t, "team", rows[0].Organization)
	require.Equal(t, org, rows[0].OrganizationID)
	require.Zero(t, identityReads.Load())
	for _, ref := range []string{"team", org} {
		output, err = executeOrganizationCLI(t, "workspace", "list", "--org", ref, "-o", "json")
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal([]byte(output), &rows))
		require.Len(t, rows, 1)
		require.Equal(t, org, rows[0].OrganizationID)
	}
	_, err = executeOrganizationCLI(t, "workspace", "list", "--org", "other", "-o", "json")
	require.ErrorContains(t, err, "API token does not belong")
	responseHasOrganization.Store(false)
	_, err = executeOrganizationCLI(t, "workspace", "list", "--org", "team", "-o", "json")
	require.Error(t, err)
	identityUnavailable.Store(false)
	t.Setenv(EnvToken, "factories-only-test-token")
	_, err = UpsertContext(ConfigContext{URL: server.URL, APIToken: "factories-only-test-token", OrganizationID: org, OrganizationSlug: "old-team"})
	require.NoError(t, err)
	for _, args := range [][]string{{}, {"--org", org}, {"--org", "team"}} {
		output, err := executeOrganizationCLI(t, append([]string{"workspace", "list", "-o", "json"}, args...)...)
		require.NoError(t, err)
		var rows []struct{ Key, Organization, OrganizationID string }
		require.NoError(t, json.Unmarshal([]byte(output), &rows))
		require.Len(t, rows, 1)
		require.Equal(t, "DEMO", rows[0].Key)
		require.Equal(t, org, rows[0].Organization)
		require.Equal(t, org, rows[0].OrganizationID)
	}
	_, err = executeOrganizationCLI(t, "workspace", "list", "--org", "old-team")
	require.ErrorContains(t, err, "API token does not belong")
}

func TestWorkspaceListSelectsSavedTokenByCredentialID(t *testing.T) {
	setupOrganizationCLI(t)
	stageOrg, prodOrg := uuid.NewString(), uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer staging-test-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/stage/api/v1/me" {
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, stageOrg)
			return
		}
		if r.URL.Path != "/stage/api/v1/factories" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, `{"factories":[{"key":"STAGE"}]}`)
	}))
	defer server.Close()
	for _, account := range []struct{ path, org, token string }{{"/stage", stageOrg, "staging-test-token"}, {"/prod", prodOrg, "production-test-token"}} {
		saved := ConfigContext{URL: server.URL + account.path, OrganizationID: account.org, CredentialKind: apiTokenCredential, CredentialID: uuid.NewString(), CredentialInFile: true}
		require.NoError(t, writeCredentialFile(saved.CredentialID, account.token))
		require.NoError(t, SaveContexts(append(GetContexts(), saved)))
		_, err := saveCurrent(saved)
		require.NoError(t, err)
	}
	stage := GetContexts()[0]
	before, _ := GetCurrentContext()
	require.Equal(t, prodOrg, before.OrganizationID)
	output, err := executeOrganizationCLI(t, "workspace", "list", "--credential-id", stage.CredentialID, "--org", stageOrg, "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "STAGE")
	after, _ := GetCurrentContext()
	require.Equal(t, before, after)
	t.Setenv(EnvURL, server.URL+"/prod")
	t.Setenv(EnvToken, "environment-test-token")
	for _, selector := range [][]string{nil, {"--hostname", strings.TrimPrefix(server.URL, "http://")}} {
		output, err = executeOrganizationCLI(t, append([]string{"workspace", "list", "--credential-id", stage.CredentialID, "-o", "json"}, selector...)...)
		require.NoError(t, err)
		require.Contains(t, output, "STAGE")
	}
	_, err = executeOrganizationCLI(t, "workspace", "list", "--credential-id", stage.CredentialID, "--hostname", server.URL+"/prod")
	require.ErrorContains(t, err, "no saved sign-in matches")
	t.Setenv(EnvURL, server.URL+"/stage")
	_, err = executeOrganizationCLI(t, "workspace", "list", "--credential-id", stage.CredentialID)
	require.ErrorContains(t, err, "environment authentication")
	require.NoError(t, os.Unsetenv(EnvURL))
	require.NoError(t, os.Unsetenv(EnvToken))
	require.NoError(t, SaveContexts(append(GetContexts(), stage)))
	_, err = executeOrganizationCLI(t, "workspace", "list", "--credential-id", stage.CredentialID)
	require.ErrorContains(t, err, "multiple saved sign-ins")
}

func TestHostSelectorMatchesDefaultHTTPSPort(t *testing.T) {
	setupOrganizationCLI(t)
	_, err := UpsertContext(ConfigContext{URL: "https://example.test:443", APIToken: "test-token", OrganizationID: uuid.NewString()})
	require.NoError(t, err)
	output, err := executeOrganizationCLI(t, "auth", "status", "--hostname", "example.test:443", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "https://example.test:443")
	for _, host := range []string{"http://example.test:443", "example.test:8443"} {
		_, err := executeOrganizationCLI(t, "workspace", "list", "--hostname", host)
		require.ErrorContains(t, err, "no saved sign-in")
	}
}

func TestMissingSignInHintQuotesInstallation(t *testing.T) {
	setupOrganizationCLI(t)
	_, err := executeOrganizationCLI(t, "workspace", "list", "--hostname", "https://example.test/team;west")
	require.ErrorContains(t, err, "superplane auth login --hostname 'https://example.test/team;west'")
}

func TestCredentialSelectionRequiresExplicitURLForLegacyHTTP(t *testing.T) {
	setupOrganizationCLI(t)
	legacy, err := UpsertContext(ConfigContext{URL: "http://legacy.example.test", APIToken: "legacy-test-token"})
	require.NoError(t, err)
	_, _, err = credentialForTarget("legacy.example.test", "")
	require.ErrorContains(t, err, "no saved sign-in")
	selected, _, err := credentialForTarget(legacy.URL, "")
	require.NoError(t, err)
	require.Equal(t, legacy.URL, selected.URL)

	loopback, err := UpsertContext(ConfigContext{URL: "http://127.0.0.1:8000", APIToken: "local-test-token"})
	require.NoError(t, err)
	selected, _, err = credentialForTarget("127.0.0.1:8000", "")
	require.NoError(t, err)
	require.Equal(t, loopback.URL, selected.URL)
}

func TestWorkspaceRejectsBlankTargetFlags(t *testing.T) {
	setupOrganizationCLI(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()
	_, err := UpsertContext(ConfigContext{URL: server.URL, APIToken: "test-token", OrganizationID: uuid.NewString()})
	require.NoError(t, err)
	for _, flag := range []string{"--hostname", "--org"} {
		for _, value := range []string{"", " \t"} {
			_, err := executeOrganizationCLI(t, "workspace", "describe", "DEMO", flag, value)
			require.ErrorContains(t, err, flag)
		}
	}
}

func TestAuthSwitchKeepsActiveAccountsPerInstallation(t *testing.T) {
	setupOrganizationCLI(t)
	stage, prod := "https://example.test/stage/team", "https://example.test/stage%2Fteam"
	for _, account := range []ConfigContext{
		{URL: "https://example.test:443/stage/team", Email: "alice@example.com"},
		{URL: stage, Email: "bob@example.com"},
		{URL: prod, Email: "alice@example.com"},
	} {
		account.APIToken, account.OrganizationID = "test-token", uuid.NewString()
		_, err := UpsertContext(account)
		require.NoError(t, err)
	}
	_, err := executeOrganizationCLI(t, "auth", "switch", "--hostname", "example.test", "--user", "alice")
	require.ErrorContains(t, err, "pass a full installation URL")
	_, err = executeOrganizationCLI(t, "auth", "switch", "--hostname", stage+"/", "--user", "alice")
	require.NoError(t, err)
	current, _ := GetCurrentContext()
	require.Equal(t, prod, current.URL)
	output, err := executeOrganizationCLI(t, "auth", "status", "-o", "json")
	require.NoError(t, err)
	var hosts map[string][]authAccount
	require.NoError(t, json.Unmarshal([]byte(output), &hosts))
	require.Len(t, hosts["example.test"], 3)
	for _, account := range hosts["example.test"] {
		require.Equal(t, account.User != "bob@example.com", account.Active, account.URL)
	}
	output, err = executeOrganizationCLI(t, "auth", "status", "-o", "text")
	require.NoError(t, err)
	require.Regexp(t, `(?m)^ +\* alice@example\.com[^\n]*https://example\.test/stage/team`, output)
	require.Regexp(t, `(?m)^ +bob@example\.com[^\n]*https://example\.test/stage/team`, output)
	require.Regexp(t, `(?m)^ +\* alice@example\.com[^\n]*https://example\.test/stage%2Fteam`, output)
	t.Setenv(EnvURL, stage)
	t.Setenv(EnvToken, "environment-test-token")
	_, err = executeOrganizationCLI(t, "auth", "switch", "--hostname", stage, "--user", "bob")
	require.ErrorContains(t, err, "environment authentication takes precedence")
}

func TestAuthSwitchSelectsInlineAPIKeyByOrganizationID(t *testing.T) {
	setupOrganizationCLI(t)
	const host = "https://example.test"
	stage, prod := uuid.NewString(), uuid.NewString()
	for _, org := range []string{stage, prod} {
		_, err := UpsertContext(ConfigContext{URL: host, APIToken: "test-token", OrganizationID: org, OrganizationSlug: "team-" + org})
		require.NoError(t, err)
	}
	output, err := executeOrganizationCLI(t, "auth", "status")
	require.NoError(t, err)
	require.Contains(t, output, "  "+stage+"\n")
	_, err = executeOrganizationCLI(t, "auth", "switch", "--hostname", host, "--user", stage)
	require.NoError(t, err)
	current, ok := GetCurrentContext()
	require.True(t, ok)
	require.Equal(t, stage, current.OrganizationID)
}

func TestWorkspaceTargetSelectsInlineAPIKeyByOrganization(t *testing.T) {
	setupOrganizationCLI(t)
	stage, prod := uuid.NewString(), uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Header.Get("Authorization") {
		case "Bearer stage-test-token":
			switch r.URL.Path {
			case "/api/v1/me":
				_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q,"organizationSlug":"stage"}}`, stage)
			case "/api/v1/factories":
				_, _ = fmt.Fprintf(w, `{"factories":[{"id":%q,"key":"DEMO"}]}`, stage)
			case "/api/v1/factories/DEMO":
				_, _ = fmt.Fprintf(w, `{"factory":{"id":%q,"key":"DEMO"}}`, stage)
			default:
				http.NotFound(w, r)
			}
		case "Bearer environment-test-token":
			assert.Equal(t, "/api/v1/me", r.URL.Path)
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q,"organizationSlug":"prod"}}`, prod)
		case "Bearer prod-test-token":
			assert.Equal(t, "/api/v1/me", r.URL.Path)
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q,"organizationSlug":"prod"}}`, prod)
		default:
			t.Errorf("unexpected credential for %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	for _, account := range []ConfigContext{
		{URL: server.URL, APIToken: "stage-test-token", OrganizationID: stage, OrganizationSlug: "stage"},
		{URL: server.URL, APIToken: "prod-test-token", OrganizationID: prod, OrganizationSlug: "prod"},
	} {
		_, err := UpsertContext(account)
		require.NoError(t, err)
	}
	before, err := os.ReadFile(cfgFile)
	require.NoError(t, err)
	for _, args := range [][]string{{"workspace", "list", "--org", stage}, {"workspace", "describe", "-W", stage + "/DEMO"}, {"workspace", "list", "--org", "stage"}} {
		output, err := executeOrganizationCLI(t, append(args, "-o", "json")...)
		require.NoError(t, err)
		require.Contains(t, output, stage)
	}
	after, err := os.ReadFile(cfgFile)
	require.NoError(t, err)
	require.Equal(t, before, after)

	t.Setenv(EnvURL, server.URL)
	t.Setenv(EnvToken, "environment-test-token")
	_, err = executeOrganizationCLI(t, "workspace", "list", "--org", stage)
	require.ErrorContains(t, err, "API token does not belong")
	require.NoError(t, os.Unsetenv(EnvURL))
	require.NoError(t, os.Unsetenv(EnvToken))

	contexts := GetContexts()
	duplicate := contexts[0]
	require.NoError(t, SaveContexts(append(contexts, duplicate)))
	output, err := executeOrganizationCLI(t, "workspace", "list", "--org", stage, "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, stage)

	duplicate.APIToken = "duplicate-test-token"
	require.NoError(t, SaveContexts(append(contexts, duplicate)))
	for _, org := range []string{stage, "stage"} {
		_, err = executeOrganizationCLI(t, "workspace", "list", "--org", org)
		require.ErrorContains(t, err, "multiple saved API tokens")
	}
}

func TestCommandsRejectUnusedTargetFlags(t *testing.T) {
	setupOrganizationCLI(t)
	stage, prod := "https://example.test/stage", "https://example.test/prod"
	_, err := UpsertContext(ConfigContext{URL: prod, APIToken: "test-token", Organization: "production", OrganizationID: uuid.NewString()})
	require.NoError(t, err)
	before, err := os.ReadFile(cfgFile)
	require.NoError(t, err)
	for _, args := range [][]string{
		{"auth", "logout", "--org", "staging"},
		{"contexts", prod, "--hostname", stage, "production"},
		{"contexts", prod, "--org", "staging", "production"},
	} {
		_, err := executeOrganizationCLI(t, args...)
		require.ErrorContains(t, err, "does not apply")
	}
	after, err := os.ReadFile(cfgFile)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

func TestRunsListFiltersWorkspaceHistoryByAutomation(t *testing.T) {
	setupOrganizationCLI(t)
	org := uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/factories/DEMO/stage-runs":
			assert.Equal(t, "canvas-id", r.URL.Query().Get("automationId"))
			if r.URL.Query().Get("status") == "failed" {
				_, _ = fmt.Fprint(w, `{"runs":[{"run":{"id":"failed-run"}}]}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"runs":[{"run":{"id":"workspace-run"}}]}`)
		case "/api/v1/me":
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q,"organizationSlug":"ops"}}`, org)
		case "/api/v1/canvases/canvas-id/runs":
			_, _ = fmt.Fprint(w, `{"runs":[{"id":"automation-run"}]}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	_, err := UpsertContext(ConfigContext{URL: server.URL, APIToken: "test-token", OrganizationID: org})
	require.NoError(t, err)
	output, err := executeOrganizationCLI(t, "runs", "list", "--workspace", "DEMO", "--automation", "canvas-id", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "workspace-run")

	t.Setenv(envWorkspace, "ops/DEMO")
	output, err = executeOrganizationCLI(t, "runs", "list", "--automation", "canvas-id", "--status", "failed", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "failed-run")
	output, err = executeOrganizationCLI(t, "runs", "list", "--automation", "canvas-id", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "automation-run")
}

func TestRunsDescribeUsesEnvironmentWorkspaceForHistory(t *testing.T) {
	setupOrganizationCLI(t)
	org, runID := uuid.NewString(), uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/stage/api/v1/me":
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, org)
		case "/stage/api/v1/factories/DEMO/stage-runs/" + runID:
			_, _ = fmt.Fprintf(w, `{"run":{"run":{"id":%q,"canvasId":"canvas-id"}}}`, runID)
		case "/prod/api/v1/canvases/canvas-id/runs/" + runID:
			_, _ = fmt.Fprintf(w, `{"run":{"id":%q,"canvasId":"canvas-id"}}`, runID)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	for _, installation := range []string{"/stage", "/prod"} {
		_, err := UpsertContext(ConfigContext{URL: server.URL + installation, APIToken: "test-token", OrganizationID: org})
		require.NoError(t, err)
	}
	t.Setenv(envWorkspace, server.URL+"/stage/"+org+"/workspaces/DEMO")
	args := []string{"runs", "describe", runID, "--automation", "canvas-id", "-o", "json"}
	for _, flag := range []string{"--full", "--attempts"} {
		output, err := executeOrganizationCLI(t, append(args, flag)...)
		require.NoError(t, err)
		require.Contains(t, output, `"workspaceId": "DEMO"`)
	}
	output, err := executeOrganizationCLI(t, args...)
	require.NoError(t, err)
	require.Contains(t, output, `"appId": "canvas-id"`)
}

func TestRunsListInfersWorkspaceForHistoryWithAutomation(t *testing.T) {
	setupOrganizationCLI(t)
	t.Chdir(t.TempDir())
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q").Run())
	require.NoError(t, exec.CommandContext(t.Context(), "git", "remote", "add", "origin", "https://github.com/acme/project.git").Run())
	workspace := uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/factories":
			_, _ = fmt.Fprintf(w, `{"factories":[{"id":%q,"onboarding":{"appRepository":"acme/project","repositoryHost":"github.com"}}]}`, workspace)
		case "/api/v1/factories/" + workspace + "/stage-runs":
			assert.Equal(t, "failed", r.URL.Query().Get("status"))
			_, _ = fmt.Fprint(w, `{"runs":[{"run":{"id":"workspace-run"}}]}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	_, err := UpsertContext(ConfigContext{URL: server.URL, OrganizationID: uuid.NewString(), APIToken: "test-token"})
	require.NoError(t, err)
	for _, args := range [][]string{{"--automation", "canvas-id"}, nil} {
		if args == nil {
			current, ok := GetCurrentContext()
			require.True(t, ok)
			app := "saved-app"
			current.App = &app
			_, err := UpsertContext(current)
			require.NoError(t, err)
		}
		output, err := executeOrganizationCLI(t, append([]string{"runs", "list", "--status", "failed", "-o", "json"}, args...)...)
		require.NoError(t, err)
		require.Contains(t, output, "workspace-run")
	}
}

func TestOrganizationUpdateScopesEnvironmentOrganization(t *testing.T) {
	setupOrganizationCLI(t)
	savedOrg, team := uuid.New(), uuid.New()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case cliauth.SessionPath:
			assert.Equal(t, "team", r.Header.Get(organizationHeader))
			_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &team, OrganizationSlug: "team", Email: "alice@example.com"})
		case "/api/v1/me":
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, r.Header.Get(organizationHeader))
		case "/stage/api/v1/me":
			assert.Equal(t, "Bearer stage-test-token", r.Header.Get("Authorization"))
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, team.String())
		case "/stage/api/v1/organizations/" + team.String():
			assert.Equal(t, http.MethodPatch, r.Method)
			assert.Equal(t, "Bearer stage-test-token", r.Header.Get("Authorization"))
			_, _ = fmt.Fprintf(w, `{"organization":{"metadata":{"id":%q}}}`, team.String())
		case "/api/v1/organizations/" + savedOrg.String(), "/api/v1/organizations/" + team.String():
			assert.Equal(t, http.MethodPatch, r.Method)
			id := strings.TrimPrefix(r.URL.Path, "/api/v1/organizations/")
			_, _ = fmt.Fprintf(w, `{"organization":{"metadata":{"id":%q}}}`, id)
		case "/prod" + cliauth.SessionPath:
			assert.Equal(t, "team", r.Header.Get(organizationHeader))
			_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &team, OrganizationSlug: "team", Email: "alice@example.com"})
		case "/prod/api/v1/me":
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, r.Header.Get(organizationHeader))
		case "/prod/api/v1/organizations/" + savedOrg.String(), "/prod/api/v1/organizations/" + team.String():
			assert.Equal(t, http.MethodPatch, r.Method)
			id := strings.TrimPrefix(r.URL.Path, "/prod/api/v1/organizations/")
			_, _ = fmt.Fprintf(w, `{"organization":{"metadata":{"id":%q}}}`, id)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "alice@example.com", OrganizationID: savedOrg.String()})
	t.Setenv(envOrg, "team")
	t.Setenv(envWorkspace, "https://stage.example.test/team/workspaces")
	_, err := executeOrganizationCLI(t, "organizations", "update", "--name", "Renamed")
	require.ErrorContains(t, err, envWorkspace)
	require.Zero(t, requests.Load())
	output, err := executeOrganizationCLI(t, "organizations", "update", "--hostname", server.URL, "--org", "team", "--name", "Renamed", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, team.String())

	t.Setenv(envWorkspace, "https://stage.example.test/team/workspaces/DEMO")
	output, err = executeOrganizationCLI(t, "organizations", "update", "--hostname", server.URL, "--name", "Renamed", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, savedOrg.String())
	output, err = executeOrganizationCLI(t, "organizations", "update", "--hostname", server.URL, "--org", "team", "--name", "Renamed", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, team.String())
	_, err = executeOrganizationCLI(t, "organizations", "update", "--name", "Renamed")
	require.ErrorContains(t, err, "no saved sign-in for https://stage.example.test")

	stage, prod := server.URL+"/stage", server.URL+"/prod"
	staging, err := UpsertContext(ConfigContext{URL: stage, OrganizationID: team.String(), APIToken: "stage-test-token"})
	require.NoError(t, err)
	production := ConfigContext{URL: prod, OrganizationID: savedOrg.String(), CredentialKind: deviceCredential, CredentialID: uuid.NewString(), CredentialInFile: true}
	require.NoError(t, writeCredentialFile(production.CredentialID, cliauth.CredentialPrefix+strings.Repeat("x", 43)))
	require.NoError(t, SaveContexts(append(GetContexts(), production)))
	t.Setenv(envWorkspace, stage+"/team/workspaces/DEMO")
	t.Setenv(envOrg, team.String())
	output, err = executeOrganizationCLI(t, "organizations", "update", "--name", "Renamed", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, team.String())

	_, err = saveCurrent(staging)
	require.NoError(t, err)
	t.Setenv(envWorkspace, "")
	t.Setenv(envOrg, "team")
	output, err = executeOrganizationCLI(t, "organizations", "update", "--hostname", prod, "--name", "Renamed", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, team.String())

	t.Setenv(envHost, stage)
	output, err = executeOrganizationCLI(t, "organizations", "update", "--hostname", prod, "--name", "Renamed", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, savedOrg.String())
}

func TestOIDCVerifyChecksInstallationSelectorsBeforeDiscovery(t *testing.T) {
	setupOrganizationCLI(t)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Contains(t, []string{"/stage/.well-known/openid-configuration", "/prod/.well-known/openid-configuration"}, r.URL.Path)
		requests.Add(1)
		http.NotFound(w, r)
	}))
	defer server.Close()
	stage, prod := server.URL+"/stage", server.URL+"/prod"
	savedArgs := []string{"oidc", "verify", "--token", "example", "--audience", "build"}
	_, err := executeOrganizationCLI(t, append(savedArgs, "--hostname", stage)...)
	require.ErrorContains(t, err, "fetch OIDC discovery document: unexpected status 404")
	require.EqualValues(t, 1, requests.Swap(0))

	_, err = UpsertContext(ConfigContext{URL: prod, APIToken: "test-token", OrganizationID: uuid.NewString()})
	require.NoError(t, err)
	args := []string{"oidc", "verify", "--url", stage, "--token", "example", "--audience", "build"}
	_, err = executeOrganizationCLI(t, append(args, "--hostname", prod)...)
	require.ErrorContains(t, err, "--hostname conflicts with --url")
	for _, flag := range []string{"--org", "--credential-id"} {
		_, err = executeOrganizationCLI(t, append(args, flag, "example")...)
		require.ErrorContains(t, err, flag+" does not apply")
	}
	_, err = executeOrganizationCLI(t, append(savedArgs, "--org", "example")...)
	require.ErrorContains(t, err, "use --claim org_id=ID")
	require.Zero(t, requests.Load())

	// An explicit installation URL is enough for unauthenticated discovery.
	_, err = executeOrganizationCLI(t, append(args, "--hostname", stage)...)
	require.ErrorContains(t, err, "fetch OIDC discovery document: unexpected status 404")
	require.EqualValues(t, 1, requests.Load())
	_, err = executeOrganizationCLI(t, savedArgs...)
	require.ErrorContains(t, err, "fetch OIDC discovery document: unexpected status 404")
	require.EqualValues(t, 2, requests.Load())
}

func TestTaskCloseRejectsConflictingEnvironmentTargets(t *testing.T) {
	setupOrganizationCLI(t)
	var requests atomic.Int32
	org := uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/stage/api/v1/me" {
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, org)
			return
		}
		requests.Add(1)
		assert.Equal(t, http.MethodPatch, r.Method)
		switch r.URL.Path {
		case "/stage/api/v1/factories/STAGE/orders/42/close", "/prod/api/v1/factories/STAGE/orders/42/close":
			_, _ = fmt.Fprint(w, `{"order":{"key":"STAGE-42","result":"RESULT_COMPLETED"}}`)
		case "/prod/api/v1/factories/RELEASE/orders/42/close":
			_, _ = fmt.Fprint(w, `{"order":{"key":"RELEASE-42","result":"RESULT_COMPLETED"}}`)
		default:
			t.Errorf("unexpected close target: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	stage, prod := server.URL+"/stage", server.URL+"/prod"
	staging, err := UpsertContext(ConfigContext{URL: stage, APIToken: "stage-test-token", OrganizationID: org})
	require.NoError(t, err)
	production := ConfigContext{URL: prod, OrganizationID: org, CredentialKind: apiTokenCredential, CredentialID: uuid.NewString(), CredentialInFile: true}
	require.NoError(t, writeCredentialFile(production.CredentialID, "prod-test-token"))
	require.NoError(t, SaveContexts(append(GetContexts(), production)))
	_, err = saveCurrent(production)
	require.NoError(t, err)
	t.Setenv(envHost, prod)
	t.Setenv(envWorkspace, stage+"/"+org+"/workspaces/STAGE")
	args := []string{"tasks", "close", "--task", "42"}
	_, err = executeOrganizationCLI(t, args...)
	require.ErrorContains(t, err, "SUPERPLANE_HOST conflicts with SUPERPLANE_WORKSPACE")
	_, err = executeOrganizationCLI(t, append(args, "--hostname", prod)...)
	require.ErrorContains(t, err, "pass --workspace")
	require.Zero(t, requests.Load())
	output, err := executeOrganizationCLI(t, append(args, "--hostname", stage)...)
	require.NoError(t, err)
	require.Contains(t, output, "STAGE-42")
	output, err = executeOrganizationCLI(t, append(args, "--hostname", prod, "--workspace", "RELEASE")...)
	require.NoError(t, err)
	require.Contains(t, output, "RELEASE-42")
	require.EqualValues(t, 2, requests.Load())

	_, err = saveCurrent(staging)
	require.NoError(t, err)
	t.Setenv(envHost, "")
	t.Setenv(envWorkspace, "STAGE")
	for _, selector := range [][]string{{"--hostname", prod}, {"--credential-id", production.CredentialID}} {
		_, err = executeOrganizationCLI(t, append(args, selector...)...)
		require.ErrorContains(t, err, "SUPERPLANE_WORKSPACE belongs to a different installation")
	}
	require.EqualValues(t, 2, requests.Load())
	output, err = executeOrganizationCLI(t, args...)
	require.NoError(t, err)
	require.Contains(t, output, "STAGE-42")
}

func TestTaskCloseRejectsEnvironmentWorkspaceInDifferentOrganization(t *testing.T) {
	setupOrganizationCLI(t)
	staging, production := uuid.New(), uuid.New()
	var closes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == cliauth.SessionPath {
			switch r.Header.Get(organizationHeader) {
			case "staging", staging.String():
				_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &staging, OrganizationSlug: "staging", Email: "user@example.com"})
				return
			case production.String():
				_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &production, OrganizationSlug: "production", Email: "user@example.com"})
				return
			}
		}
		if r.Method == http.MethodPatch {
			closes.Add(1)
			switch r.Header.Get(organizationHeader) {
			case staging.String():
				assert.Equal(t, "/api/v1/factories/DEMO/orders/42/close", r.URL.Path)
				_, _ = fmt.Fprint(w, `{"order":{"key":"DEMO-42"}}`)
			case production.String():
				key := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1/factories/"), "/orders/42/close")
				assert.Contains(t, []string{"DEMO", "RELEASE"}, key)
				_, _ = fmt.Fprintf(w, `{"order":{"key":%q}}`, key+"-42")
			default:
				t.Errorf("unexpected close organization: %s", r.Header.Get(organizationHeader))
			}
			return
		}
		t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	}))
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, OrganizationID: production.String(), Email: "user@example.com", Workspace: new("RELEASE")})
	t.Setenv(envWorkspace, "staging/DEMO")
	args := []string{"tasks", "close", "--task", "42", "--org"}
	_, err := executeOrganizationCLI(t, append(args, production.String())...)
	require.ErrorContains(t, err, "--org conflicts with SUPERPLANE_WORKSPACE")
	require.Zero(t, closes.Load())
	output, err := executeOrganizationCLI(t, append(args, staging.String())...)
	require.NoError(t, err)
	require.Contains(t, output, "DEMO-42")
	output, err = executeOrganizationCLI(t, append(args, production.String(), "--workspace", "RELEASE")...)
	require.NoError(t, err)
	require.Contains(t, output, "RELEASE-42")

	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, OrganizationID: staging.String(), Email: "user@example.com"})
	t.Setenv(envWorkspace, "DEMO")
	before := closes.Load()
	_, err = executeOrganizationCLI(t, append(args, production.String())...)
	require.ErrorContains(t, err, "--org conflicts with SUPERPLANE_WORKSPACE")
	require.Equal(t, before, closes.Load())
	output, err = executeOrganizationCLI(t, append(args, "staging")...)
	require.NoError(t, err)
	require.Contains(t, output, "DEMO-42")

	other := ConfigContext{URL: server.URL, OrganizationID: production.String(), Email: "other@example.com", CredentialKind: deviceCredential, CredentialID: uuid.NewString(), CredentialInFile: true}
	require.NoError(t, writeCredentialFile(other.CredentialID, cliauth.CredentialPrefix+strings.Repeat("y", 43)))
	require.NoError(t, SaveContexts(append(GetContexts(), other)))
	before = closes.Load()
	_, err = executeOrganizationCLI(t, "tasks", "close", "--task", "42", "--credential-id", other.CredentialID)
	require.ErrorContains(t, err, "--credential-id conflicts with SUPERPLANE_WORKSPACE")
	require.Equal(t, before, closes.Load())
}

func TestExplicitOrganizationUsesVerifiedTokenScopeOnce(t *testing.T) {
	setupOrganizationCLI(t)
	savedOrg, tokenOrg := uuid.NewString(), uuid.NewString()
	var identities, descriptions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/me":
			identities.Add(1)
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q,"organizationSlug":"token-org"}}`, tokenOrg)
		case "/api/v1/organizations/" + tokenOrg:
			descriptions.Add(1)
			_, _ = fmt.Fprintf(w, `{"organization":{"metadata":{"id":%q}}}`, tokenOrg)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	_, err := UpsertContext(ConfigContext{URL: server.URL, APIToken: "token", OrganizationID: savedOrg})
	require.NoError(t, err)

	_, err = executeOrganizationCLI(t, "organizations", "get", "--org", savedOrg)
	require.ErrorContains(t, err, "the API token does not belong to organization")
	require.EqualValues(t, 1, identities.Load())
	require.Zero(t, descriptions.Load())

	output, err := executeOrganizationCLI(t, "organizations", "get", "--org", "token-org", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, tokenOrg)
	require.EqualValues(t, 2, identities.Load())
	require.EqualValues(t, 1, descriptions.Load())
}

func TestBrowserCredentialRequiresHTTPSOutsideLoopback(t *testing.T) {
	setupOrganizationCLI(t)
	t.Setenv(EnvURL, "http://example.test")
	t.Setenv(EnvToken, cliauth.CredentialPrefix+strings.Repeat("x", 43))
	selected, ok := GetEnvironmentContext()
	require.True(t, ok)
	_, err := clientForContext(selected)
	require.ErrorContains(t, err, "use an HTTPS URL")
}

func TestUnqualifiedWorkspaceDefaultDoesNotCrossTokens(t *testing.T) {
	setupOrganizationCLI(t)
	defaultOrg, otherOrg := uuid.NewString(), uuid.NewString()
	var closes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/me":
			tokenOrg := defaultOrg
			if r.Header.Get("Authorization") == "Bearer other-token" {
				tokenOrg = otherOrg
			}
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, tokenOrg)
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/factories/DEMO/orders/42/close":
			closes.Add(1)
			_, _ = fmt.Fprint(w, `{"order":{"key":"DEMO-42"}}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	_, err := UpsertContext(ConfigContext{URL: server.URL, APIToken: "other-token", OrganizationID: otherOrg})
	require.NoError(t, err)
	_, err = UpsertContext(ConfigContext{URL: server.URL, APIToken: "default-token", Organization: "legacy"})
	require.NoError(t, err)
	t.Setenv(envWorkspace, "DEMO")
	args := []string{"tasks", "close", "--task", "42", "--org"}
	_, err = executeOrganizationCLI(t, append(args, otherOrg)...)
	require.ErrorContains(t, err, "--org conflicts with SUPERPLANE_WORKSPACE")
	require.Zero(t, closes.Load())

	output, err := executeOrganizationCLI(t, append(args, defaultOrg)...)
	require.NoError(t, err)
	require.Contains(t, output, "DEMO-42")
	require.EqualValues(t, 1, closes.Load())
}

func TestWorkspaceEnvironmentURLSelectsInstallationWithBareHostname(t *testing.T) {
	setupOrganizationCLI(t)
	t.Chdir(t.TempDir())
	org := uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/stage/api/v1/me", "/prod/api/v1/me":
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, org)
		case "/stage/api/v1/organizations/" + org, "/prod/api/v1/organizations/" + org:
			_, _ = fmt.Fprint(w, `{"organization":{"metadata":{"slug":"team"}}}`)
		case "/stage/api/v1/factories/DEMO", "/prod/api/v1/factories/DEMO":
			installation := strings.Split(r.URL.Path, "/")[1]
			assert.Equal(t, "Bearer "+installation+"-test-token", r.Header.Get("Authorization"))
			_, _ = fmt.Fprintf(w, `{"factory":{"id":%q,"key":"DEMO"}}`, installation+"-workspace")
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	stage, prod := server.URL+"/stage", server.URL+"/prod"
	for _, account := range []ConfigContext{
		{URL: stage, OrganizationID: org, APIToken: "stage-test-token"},
		{URL: prod, OrganizationID: org, APIToken: "prod-test-token"},
	} {
		account.CredentialID = uuid.NewString()
		account.CredentialInFile = true
		require.NoError(t, writeCredentialFile(account.CredentialID, account.APIToken))
		account.APIToken = ""
		require.NoError(t, SaveContexts(append(GetContexts(), account)))
		_, err := saveCurrent(account)
		require.NoError(t, err)
	}
	host := strings.TrimPrefix(server.URL, "http://")
	_, err := executeOrganizationCLI(t, "workspace", "describe", "--hostname", host, "--workspace", "DEMO")
	require.ErrorContains(t, err, "pass a full installation URL")
	output, err := executeOrganizationCLI(t, "workspace", "describe", "--hostname", host, "--workspace", stage+"/team/workspaces/DEMO", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "stage-workspace")

	t.Setenv(envWorkspace, stage+"/team/workspaces/DEMO")
	t.Setenv(envOrg, "stage-only")
	output, err = executeOrganizationCLI(t, "workspace", "describe", "--hostname", host, "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "stage-workspace")
	_, err = executeOrganizationCLI(t, "workspace", "describe", "--hostname", prod)
	require.ErrorContains(t, err, "SUPERPLANE_WORKSPACE belongs to a different installation")
	_, err = executeOrganizationCLI(t, "workspace", "describe", "--credential-id", GetContexts()[1].CredentialID)
	require.ErrorContains(t, err, "SUPERPLANE_WORKSPACE belongs to a different installation")
	t.Setenv(envHost, host)
	output, err = executeOrganizationCLI(t, "workspace", "describe", "--hostname", prod, "--workspace", "DEMO", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "prod-workspace")

	t.Setenv(EnvURL, stage)
	t.Setenv(EnvToken, "stage-test-token")
	t.Setenv(envHost, host)
	t.Setenv(envOrg, "team")
	for _, workspace := range []string{"team/DEMO", "DEMO"} {
		t.Setenv(envWorkspace, workspace)
		output, err = executeOrganizationCLI(t, "workspace", "describe", "--hostname", host, "-o", "json")
		require.NoError(t, err)
		require.Contains(t, output, "stage-workspace")
		for _, selector := range [][]string{{"--hostname", prod}, {"--credential-id", GetContexts()[1].CredentialID}} {
			_, err = executeOrganizationCLI(t, append([]string{"workspace", "describe"}, selector...)...)
			require.ErrorContains(t, err, "SUPERPLANE_WORKSPACE belongs to a different installation")
			output, err = executeOrganizationCLI(t, append([]string{"workspace", "describe", "--org", "team", "--workspace", "DEMO", "-o", "json"}, selector...)...)
			require.NoError(t, err)
			require.Contains(t, output, "prod-workspace")
		}
	}
	t.Setenv(envOrg, "stage-only")
	output, err = executeOrganizationCLI(t, "workspace", "describe", "--hostname", prod, "--workspace", "DEMO", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "prod-workspace")

	t.Setenv(envWorkspace, prod+"/team/workspaces/DEMO")
	output, err = executeOrganizationCLI(t, "workspace", "describe", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "prod-workspace")
}

func TestWorkspaceTargetSelectsHostBeforeCredentials(t *testing.T) {
	setupOrganizationCLI(t)
	org := uuid.NewString()
	stage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer staging-test-token", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get(organizationHeader))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/prefix/api/v1/me":
			_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, org)
		case "/prefix/api/v1/organizations/" + org:
			_, _ = fmt.Fprint(w, `{"organization":{"metadata":{"slug":"stage"}}}`)
		case "/prefix/api/v1/factories/DEMO", "/prefix/api/v1/factories/demo-abcd1234":
			_, _ = fmt.Fprint(w, `{"factory":{"id":"stage-workspace","key":"DEMO"}}`)
		case "/prefix/api/v1/factories/DEMO/orders", "/prefix/api/v1/factories/demo-abcd1234/orders":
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
		{URL: stage.URL + "/prefix", APIToken: "staging-test-token", Email: "alice@example.com", OrganizationID: org, OrganizationSlug: "stage"},
		{URL: stage.URL + "/prefix", APIToken: "other-test-token", Email: "bob@example.com", OrganizationID: uuid.NewString(), OrganizationSlug: "other"},
		{URL: prod.URL, APIToken: "production-test-token", Email: "alice@example.com", OrganizationID: org, OrganizationSlug: "old-prod"},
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
	for _, ref := range []string{stageHost + "/stage/DEMO", stage.URL + "/prefix/stage/workspaces/demo-abcd1234", stage.URL + "/prefix/stage/workspaces/demo-abcd1234/overview?tab=setup#summary"} {
		output, err := executeOrganizationCLI(t, "tasks", "list", "-W", ref, "-o", "json")
		require.NoError(t, err)
		require.Contains(t, output, "Staging task")
	}
	_, err = executeOrganizationCLI(t, "workspace", "describe", "-W", stage.URL+"/prefix/stage/workspaces/demo-abcd1234/unrelated")
	require.ErrorContains(t, err, "workspace URL")
	t.Setenv(envHost, stageHost)
	t.Setenv(envOrg, "stage")
	t.Setenv(envWorkspace, "DEMO")
	output, err = executeOrganizationCLI(t, "workspace", "describe", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, "stage-workspace")

	_, err = executeOrganizationCLI(t, "workspace", "describe", "--hostname", prod.URL, "-W", stageHost+"/stage/DEMO")
	require.ErrorContains(t, err, "--hostname conflicts")
	_, err = executeOrganizationCLI(t, "workspace", "list", "--hostname", prod.URL, "--org", "old-prod")
	require.ErrorContains(t, err, "API token does not belong")
	output, err = executeOrganizationCLI(t, "workspace", "list", "--hostname", prod.URL, "--org", "prod", "-o", "json")
	require.NoError(t, err)
	require.Contains(t, output, `"organization": "prod"`)
	after, err := os.ReadFile(cfgFile)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

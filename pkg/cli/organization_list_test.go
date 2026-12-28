package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/ghodss/yaml"
	"github.com/google/uuid"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

func TestOrganizationsList(t *testing.T) {
	currentID, otherID, earlierID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	memberships := []cliauth.Organization{
		{ID: otherID, Name: "Team", Slug: "team-other"},
		{ID: currentID, Name: "Team", Slug: "team-current", PendingWorkspaceSetup: true},
		{ID: earlierID, Name: "Alpha", Slug: "alpha"},
	}
	for _, tc := range []struct {
		name, format, credential, failureCode, wantError string
	}{
		{name: "device text", format: "text"},
		{name: "device JSON", format: "json"},
		{name: "device YAML", format: "yaml"},
		{name: "saved API token", format: "json", credential: "saved"},
		{name: "environment token overrides saved device", format: "json", credential: "environment"},
		{name: "no memberships", format: "text"},
		{name: "expired session", failureCode: "sign_in_required", wantError: "The CLI session is no longer valid. Run superplane auth login again"},
		{name: "SSO required", failureCode: "sso_required", wantError: "this organization requires SSO. Sign in through the organization in your browser, then run superplane auth login again"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupOrganizationCLI(t)

			token := cliauth.CredentialPrefix + strings.Repeat("x", 43)
			if tc.credential != "" {
				token = "test-api-token"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "Bearer "+token, r.Header.Get("Authorization"))
				w.Header().Set("Content-Type", "application/json")
				if tc.credential == "" && r.URL.Path == cliauth.OrganizationsPath {
					assert.Empty(t, r.Header.Get(organizationHeader))
					switch {
					case tc.failureCode != "":
						w.WriteHeader(http.StatusUnauthorized)
						_ = json.NewEncoder(w).Encode(cliauth.Error{Code: tc.failureCode})
					case tc.name == "no memberships":
						_, _ = fmt.Fprint(w, `[]`)
					default:
						_ = json.NewEncoder(w).Encode(memberships)
					}
					return
				}
				if tc.credential != "" {
					assert.Empty(t, r.Header.Get(organizationHeader))
					switch r.URL.Path {
					case "/api/v1/me":
						_, _ = fmt.Fprintf(w, `{"user":{"organizationId":%q}}`, otherID)
						return
					case "/api/v1/organizations/" + otherID:
						_, _ = fmt.Fprintf(w, `{"organization":{"metadata":{"id":%q,"name":"Token Team","slug":"token-team"}}}`, otherID)
						return
					}
				}
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				http.NotFound(w, r)
			}))
			defer server.Close()

			selected := ConfigContext{URL: server.URL, Email: "user@example.com", OrganizationID: currentID}
			if tc.name == "no memberships" {
				selected.OrganizationID = ""
			}
			if tc.credential == "saved" {
				selected.APIToken = token
				selected.OrganizationID = otherID
				require.NoError(t, SaveContexts([]ConfigContext{selected}))
				_, err := saveCurrent(selected)
				require.NoError(t, err)
			} else {
				saveDeviceContextForTest(t, selected)
			}
			if tc.credential == "environment" {
				t.Setenv(EnvURL, server.URL)
				t.Setenv(EnvToken, token)
			}
			before, _ := GetCurrentContext()
			args := []string{"organizations", "list"}
			if tc.format != "" {
				args = append(args, "-o", tc.format)
			}
			output, err := executeOrganizationCLI(t, args...)
			after, _ := GetCurrentContext()
			require.Equal(t, before, after)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			switch {
			case tc.name == "no memberships":
				require.Equal(t, "No organizations. Run superplane workspace init to create one.\n", output)
			case tc.format == "text":
				lines := strings.Split(strings.TrimSpace(output), "\n")
				require.Len(t, lines, 4)
				require.Equal(t, []string{"NAME", "SLUG", "ID"}, strings.Fields(lines[0]))
				require.Equal(t, []string{"Alpha", "alpha", earlierID}, strings.Fields(lines[1]))
				require.Equal(t, []string{"Team", "*", "team-current", currentID}, strings.Fields(lines[2]))
				require.Equal(t, []string{"Team", "team-other", otherID}, strings.Fields(lines[3]))
			default:
				var rows []map[string]any
				decode := json.Unmarshal
				if tc.format == "yaml" {
					decode = yaml.Unmarshal
				}
				require.NoError(t, decode([]byte(output), &rows))
				if tc.credential != "" {
					require.Equal(t, []map[string]any{{"id": otherID, "name": "Token Team", "slug": "token-team", "current": true}}, rows)
					return
				}
				require.Equal(t, []map[string]any{
					{"id": earlierID, "name": "Alpha", "slug": "alpha", "current": false},
					{"id": currentID, "name": "Team", "slug": "team-current", "current": true},
					{"id": otherID, "name": "Team", "slug": "team-other", "current": false},
				}, rows)
			}
		})
	}
}

func executeOrganizationCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	previousConfigFile := cfgFile
	var output bytes.Buffer
	RootCmd.SetOut(&output)
	RootCmd.SetArgs(args)
	t.Cleanup(func() {
		RootCmd.SetOut(nil)
		RootCmd.SetArgs(nil)
		require.NoError(t, RootCmd.PersistentFlags().Set("output", ""))
	})
	err := RootCmd.Execute()
	cfgFile = previousConfigFile
	RootCmd.PersistentFlags().Lookup("config").Changed = false
	for _, name := range []string{"output", "hostname", "org", "credential-id"} {
		flag := RootCmd.PersistentFlags().Lookup(name)
		require.NoError(t, flag.Value.Set(flag.DefValue))
		flag.Changed = false
	}
	if cmd, _, findErr := RootCmd.Find(args); findErr == nil {
		for _, name := range []string{"workspace", "user", "automation", "status", "name", "url", "with-token", "token", "audience", "local", "task", "full", "attempts"} {
			if flag := cmd.Flags().Lookup(name); flag != nil {
				require.NoError(t, flag.Value.Set(flag.DefValue))
				flag.Changed = false
			}
		}
	}
	return output.String(), err
}

func TestOrganizationDiscoveryGuidance(t *testing.T) {
	setupOrganizationCLI(t)
	for _, args := range [][]string{{"context", "--help"}, {"workspace", "init", "--help"}} {
		output, err := executeOrganizationCLI(t, args...)
		require.NoError(t, err)
		require.Contains(t, output, "superplane organizations list")
		cmd, _, err := RootCmd.Find(args)
		require.NoError(t, err)
		require.NoError(t, cmd.Flags().Set("help", "false"))
	}
	_, err := executeOrganizationCLI(t, "workspace", "init")
	require.ErrorContains(t, err, "superplane organizations list")

	orgID := uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case cliauth.SessionPath:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(cliauth.Error{Code: "organization_unavailable"})
		case cliauth.OrganizationsPath:
			_ = json.NewEncoder(w).Encode([]cliauth.Organization{{ID: orgID, Name: "Team", Slug: "team"}})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "user@example.com"})
	_, err = executeOrganizationCLI(t, "context", "missing")
	require.ErrorContains(t, err, "superplane organizations list")
	_, err = executeOrganizationCLI(t, "workspace", "init", "--repo", "example/project", "--template", "@example/review")
	require.ErrorContains(t, err, "superplane organizations list")
	cmd, _, err := RootCmd.Find([]string{"workspace", "init"})
	require.NoError(t, err)
	require.NoError(t, cmd.Flags().Set("repo", ""))
	require.NoError(t, cmd.Flags().Set("template", ""))
}

func setupOrganizationCLI(t *testing.T) {
	t.Helper()
	setupViper(t)
	previousConfigFile := cfgFile
	cfgFile = viper.ConfigFileUsed()
	t.Cleanup(func() { cfgFile = previousConfigFile })
	for _, key := range []string{EnvURL, EnvToken, envHost, envOrg, envWorkspace} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
}

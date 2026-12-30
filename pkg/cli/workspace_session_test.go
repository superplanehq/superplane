package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

func TestWorkspaceSessionSelection(t *testing.T) {
	for _, test := range []struct {
		name      string
		stale     bool
		members   int
		selection string
		action    string
	}{
		{"new account", false, 0, "", "manual link"},
		{"one membership", false, 1, "\r", "press Enter"},
		{"Bitbucket handoff", false, 1, "\r", "Bitbucket"},
		{"resume Bitbucket handoff", false, 1, "\r", "resume"},
		{"stale selection", true, 2, "\x1b[B\r", "cancel with Esc"},
		{"explicit stale selection", true, 2, "", "reject stale target"},
		{"search by slug", false, 2, "/team-2\r", "cancel with Ctrl+C"},
		{"cancel selection", false, 2, "\x1b", "cancel selection"},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupOrganizationCLI(t)
			stale, first, second := uuid.New(), uuid.New(), uuid.New()
			members := []cliauth.Organization{{ID: first.String(), Name: "Team", Slug: "team"}, {ID: second.String(), Name: "Team", Slug: "team-2"}}
			resume := test.action == "resume"
			var browserReady atomic.Bool
			if resume {
				members[0].PendingWorkspaceSetup = true
			}
			org := first
			if test.members == 2 {
				org = second
			}
			request := uuid.New()
			cancelled := make(chan struct{}, 1)
			var host string
			if test.action == "Bitbucket" || resume {
				host = "bitbucket.org"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				assert.Equal(t, "Bearer "+cliauth.CredentialPrefix+strings.Repeat("x", 43), r.Header.Get("Authorization"))
				switch r.URL.Path {
				case "/api/v1/workspace-setups/check":
					assert.Equal(t, org.String(), r.Header.Get(organizationHeader))
					if r.URL.Query().Get("repository") != "" {
						_, _ = w.Write([]byte(`{"modelSources":{"ready":[{"id":"only"}]}}`))
						return
					}
					if resume {
						assert.Equal(t, host, r.URL.Query().Get("repositoryHost"))
						_, _ = w.Write([]byte(`{}`))
						return
					}
					_, _ = w.Write([]byte(`{"repositoryAccessRequired":true}`))
				case cliauth.OnboardingPath:
					assert.False(t, browserReady.Load(), "setup should reuse the completed browser request")
					_ = json.NewEncoder(w).Encode(cliauth.Onboarding{RequestID: request, Interval: 1, ExpiresIn: 10})
				case cliauth.OnboardingPath + "/" + request.String():
					if r.Method == http.MethodDelete {
						cancelled <- struct{}{}
						w.WriteHeader(http.StatusNoContent)
						return
					}
					_ = json.NewEncoder(w).Encode(cliauth.Onboarding{
						RequestID: request, Status: "ready", OrganizationID: org.String(), RepositoryHost: host,
					})
				case "/api/v1/workspace-setups/repositories":
					assert.Equal(t, org.String(), r.Header.Get(organizationHeader))
					assert.Equal(t, host, r.URL.Query().Get("repositoryHost"))
					_, _ = w.Write([]byte(`{"repositories":["acme/project","acme/web"]}`))
				case "/api/v1/workspace-templates":
					assert.Equal(t, org.String(), r.Header.Get(organizationHeader))
					_, _ = w.Write([]byte(`{"templates":[{"name":"Audit","handle":"@acme/audit"}]}`))
				case cliauth.OrganizationsPath:
					if test.action == "reject stale target" {
						t.Error("setup must not offer alternatives for an explicit organization")
					}
					if resume && !browserReady.Load() {
						_ = json.NewEncoder(w).Encode(members[:0])
						return
					}
					_ = json.NewEncoder(w).Encode(members[:test.members])
				case cliauth.SessionPath:
					if r.Header.Get(organizationHeader) == "" {
						_ = json.NewEncoder(w).Encode(cliauth.Session{Email: "user@example.com"})
						return
					}
					id := uuid.MustParse(r.Header.Get(organizationHeader))
					if id == stale {
						w.WriteHeader(404)
						_ = json.NewEncoder(w).Encode(cliauth.Error{Code: "organization_unavailable"})
						return
					}
					_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &id, Email: "user@example.com"})
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer server.Close()
			current := ConfigContext{URL: server.URL, Email: "user@example.com"}
			if test.stale {
				current.OrganizationID = stale.String()
			}
			saveDeviceContextForTest(t, current)
			before, _ := GetCurrentContext()
			opened := recordBrowserLaunch(t)
			if test.action == "press Enter" && runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
				t.Skip("uses the desktop browser launcher on Linux and macOS")
			}
			options := identityBindOptions()
			link := server.URL + cliauth.OnboardingPage + request.String()
			if resume {
				var output strings.Builder
				cmd := workspaces.NewCommand(options, workspaces.InitOptions{BindOptions: options, Resolve: resolveWorkspaceSession}, nil)
				cmd.SetIn(strings.NewReader(""))
				cmd.SetOut(&output)
				cmd.SetArgs([]string{"init"})
				require.ErrorContains(t, cmd.ExecuteContext(t.Context()), "complete workspace setup in your browser")
				require.Contains(t, output.String(), link)
				browserReady.Store(true)
			}

			master, terminal, err := pty.Open()
			require.NoError(t, err)
			defer master.Close()
			defer terminal.Close()
			require.NoError(t, pty.Setsize(terminal, &pty.Winsize{Rows: 24, Cols: 120}))
			cmd := workspaces.NewCommand(options, workspaces.InitOptions{BindOptions: options, Resolve: resolveWorkspaceSession}, nil)
			cmd.SetIn(terminal)
			cmd.SetErr(terminal)
			cmd.PersistentFlags().String("org", "", "Organization")
			args := []string{"init"}
			if test.action == "reject stale target" {
				args = append(args, "--org", stale.String())
			}
			cmd.SetArgs(args)
			timeout, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				done <- cmd.ExecuteContext(timeout)
				terminal.Close()
			}()
			if test.action == "reject stale target" {
				require.ErrorContains(t, <-done, "not a member of that organization")
				after, _ := GetCurrentContext()
				require.Equal(t, before, after)
				return
			}
			var screen strings.Builder
			wait := func(text string) {
				t.Helper()
				buf := make([]byte, 4096)
				for !strings.Contains(screen.String(), text) {
					n, err := master.Read(buf)
					require.NoError(t, err, "waiting for %s: %s", text, screen.String())
					screen.Write(buf[:n])
				}
			}
			send := func(keys string) {
				t.Helper()
				_, err := master.WriteString(keys)
				require.NoError(t, err)
			}
			if test.members > 0 {
				wait(members[test.members-1].Slug)
				send(test.selection)
			}
			if test.action == "cancel selection" {
				require.NoError(t, <-done)
				current, _ := GetCurrentContext()
				require.Empty(t, current.OrganizationID)
				return
			}
			if !resume {
				wait(link)
				wait("Open browser")
				require.Contains(t, screen.String(), "Git provider")
				require.NoFileExists(t, opened)
			}
			if test.action == "press Enter" {
				send("\r")
				wait("Waiting for setup")
			}
			if test.action == "cancel with Esc" || test.action == "cancel with Ctrl+C" {
				if test.action == "cancel with Esc" {
					send("\x1b")
				} else {
					send("\x03")
				}
				require.ErrorContains(t, <-done, "workspace setup cancelled")
				require.Len(t, cancelled, 1)
			} else {
				wait("acme/project")
				send("\r")
				wait("Audit")
				send("\x03")
				require.NoError(t, <-done)
				require.Empty(t, cancelled)
			}
			if test.action == "press Enter" {
				actual, err := os.ReadFile(opened)
				require.NoError(t, err)
				require.Equal(t, link, string(actual))
			} else {
				require.NoFileExists(t, opened)
			}
			saved, _ := GetCurrentContext()
			require.Equal(t, before.CredentialID, saved.CredentialID)
			require.Equal(t, org.String(), saved.OrganizationID)
			require.Nil(t, saved.PendingWorkspaceSetup)
		})
	}
}

func TestUnattendedWorkspaceSetupRetry(t *testing.T) {
	for _, field := range []string{"repositoryAccessRequired", "billingRequired", "modelSources"} {
		t.Run(field, func(t *testing.T) {
			setupOrganizationCLI(t)
			t.Chdir(t.TempDir())
			org, id := uuid.New(), uuid.New()
			prod := uuid.New()
			opened := recordBrowserLaunch(t)
			checks, requests, creates := 0, 0, 0
			selectedSource := "cursor-subscription"
			if field == "modelSources" {
				selectedSource = "claude-subscription"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case cliauth.SessionPath:
					if r.Header.Get(organizationHeader) == prod.String() {
						_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &prod, OrganizationSlug: "production", Email: "user@example.com"})
						return
					}
					assert.Contains(t, []string{"staging", org.String()}, r.Header.Get(organizationHeader))
					_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &org, OrganizationSlug: "staging", Email: "user@example.com"})
				case "/api/v1/workspace-setups/check":
					assert.Equal(t, org.String(), r.Header.Get(organizationHeader))
					checks++
					assert.Equal(t, "acme/project", r.URL.Query().Get("repository"))
					if field == "modelSources" {
						if checks > 2 {
							_, _ = w.Write([]byte(`{"modelSources":{"defaultSource":"claude-subscription","ready":[{"id":"claude-subscription"}]}}`))
							return
						}
						_, _ = w.Write([]byte(`{"modelSources":{"browserSetupRequired":true,"connectable":[{"id":"claude-subscription"}]}}`))
						return
					}
					if checks > 2 {
						_, _ = w.Write([]byte(`{"modelSources":{"defaultSource":"hosted","ready":[{"id":"hosted"},{"id":"cursor-subscription"}]}}`))
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]bool{field: true})
				case cliauth.OnboardingPath + "/" + id.String():
					_ = json.NewEncoder(w).Encode(cliauth.Onboarding{RequestID: id, Status: "ready", OrganizationID: org.String(), Repository: "acme/project"})
				case cliauth.OnboardingPath:
					requests++
					assert.Equal(t, http.MethodPost, r.Method)
					var input cliauth.Onboarding
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&input))
					assert.Equal(t, org.String(), input.OrganizationID)
					assert.Equal(t, "acme/project", input.Repository)
					_ = json.NewEncoder(w).Encode(cliauth.Onboarding{RequestID: id, Interval: 1, ExpiresIn: 1800})
				case "/api/v1/workspace-templates":
					_, _ = w.Write([]byte(`{"templates":[{"handle":"@acme/audit"}]}`))
				case "/api/v1/workspace-setups:preview", "/api/v1/workspace-setups":
					assert.Equal(t, org.String(), r.Header.Get(organizationHeader))
					var body map[string]string
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					assert.Equal(t, selectedSource, body["modelSource"])
					if r.URL.Path == "/api/v1/workspace-setups" {
						creates++
					}
					_, _ = w.Write([]byte(`{"modelSource":"` + selectedSource + `","sourceSha":"revision","repository":"acme/project","workspaceName":"Audit","manifestPath":".superplane/main.yml","files":[{"path":".superplane/main.yml","content":"apiVersion: v2\nkind: Factory\nname: Audit\nstages:\n  - id: audit\n    name: Audit\n    run: audit\n    automations:\n      - id: audit\n        uses: \"@superplane/implement\"\n"}],"workspaceKey":"AUDIT","factoryId":"factory","workspaceUrl":"https://example.com/workspaces/factory"}`))
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			activeWorkspace := "PROD"
			saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "user@example.com", OrganizationID: prod.String(), Workspace: &activeWorkspace})
			t.Setenv(envHost, "https://ignored.example.com")
			t.Setenv(envOrg, prod.String())
			t.Setenv(envWorkspace, "ignored.example.com/production/PROD")
			var output strings.Builder
			run := func(template string, selectors ...string) error {
				options := identityBindOptions()
				cmd := workspaces.NewCommand(options, workspaces.InitOptions{BindOptions: options, Resolve: resolveWorkspaceSession}, nil)
				cmd.PersistentFlags().StringP("output", "o", "", "Output format")
				cmd.PersistentFlags().String("org", "", "Organization")
				cmd.PersistentFlags().String("hostname", "", "Installation")
				cmd.SetOut(&output)
				cmd.SetErr(&output)
				args := []string{"init", "-W", server.URL + "/staging/workspaces/OLD", "--repo", "acme/project", "--template", template, "--model-source", selectedSource, "-o", "json"}
				cmd.SetArgs(append(args, selectors...))
				return cmd.ExecuteContext(t.Context())
			}
			if field == "repositoryAccessRequired" {
				require.ErrorContains(t, run("@acme/audit", "--hostname", "https://other.example.com"), "--hostname conflicts with the workspace host")
				require.ErrorContains(t, run("@acme/audit", "--org", prod.String()), "--org conflicts with the workspace organization")
				require.Zero(t, checks)
				output.Reset()
			}
			require.ErrorContains(t, run("@acme/missing"), "not registered")
			var failure map[string]string
			require.NoError(t, json.Unmarshal([]byte(output.String()), &failure))
			require.Contains(t, failure["error"], "not registered")
			require.Zero(t, requests)
			output.Reset()
			require.Error(t, run("@acme/audit"))
			require.JSONEq(t, `{"status":"needs_user_action","repository":"acme/project","next_action":{"type":"open_url","url":"`+server.URL+cliauth.OnboardingPage+id.String()+`"}}`, output.String())
			require.NoDirExists(t, ".superplane")
			require.NoFileExists(t, opened)
			require.Zero(t, creates)
			output.Reset()
			require.NoError(t, run("@acme/audit"))
			var created struct {
				NextCommands []string `json:"next_commands"`
			}
			require.NoError(t, json.Unmarshal([]byte(output.String()), &created))
			target := server.URL + "/" + org.String() + "/workspaces/factory"
			require.Equal(t, []string{
				"superplane workspace plan --workspace '" + target + "'",
				"superplane workspace apply --workspace '" + target + "'",
			}, created.NextCommands)
			saved, _ := GetCurrentContext()
			require.Equal(t, prod.String(), saved.OrganizationID)
			require.Equal(t, &activeWorkspace, saved.Workspace)
			require.Nil(t, saved.pendingSetup(org.String()))
			require.Equal(t, 3, checks)
			require.Equal(t, 1, requests)
			require.Equal(t, 1, creates)
			require.FileExists(t, ".superplane/main.yml")
		})
	}
}

func TestUnattendedFirstWorkspaceSetup(t *testing.T) {
	for _, scenario := range []string{"text", "json", "host from environment", "cancelled", "expired", "rate limited", "different repository", "different host", "concurrent organization"} {
		t.Run(scenario, func(t *testing.T) {
			setupOrganizationCLI(t)
			t.Chdir(t.TempDir())
			org, other, id, retryID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
			status := "pending"
			requests, polls := 0, 0
			repository, host := "acme/project", ""
			if scenario == "different host" {
				repository, host = "", "acme.ghe.com"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case cliauth.OrganizationsPath:
					memberships := []cliauth.Organization{}
					if status == "cancelled" || status == "expired" {
						memberships = append(memberships, cliauth.Organization{ID: org.String(), PendingWorkspaceSetup: true})
					}
					_ = json.NewEncoder(w).Encode(memberships)
				case cliauth.SessionPath:
					var orgID *uuid.UUID
					if header := r.Header.Get(organizationHeader); header != "" {
						selected := uuid.MustParse(header)
						orgID = &selected
					}
					if orgID != nil && scenario == "concurrent organization" {
						current, _ := GetCurrentContext()
						current.OrganizationID = other.String()
						assert.NoError(t, updateCLIIdentity(r.Context(), current))
					}
					_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: orgID, Email: "user@example.com"})
				case cliauth.OnboardingPath:
					requests++
					var input cliauth.Onboarding
					assert.NoError(t, json.NewDecoder(r.Body).Decode(&input))
					assert.Empty(t, input.OrganizationID)
					assert.Equal(t, repository, input.Repository)
					assert.Equal(t, host, input.RepositoryHost)
					requestID := id
					if requests > 1 {
						requestID = retryID
					}
					_ = json.NewEncoder(w).Encode(cliauth.Onboarding{RequestID: requestID, Interval: 1, ExpiresIn: 60})
				case cliauth.OnboardingPath + "/" + id.String():
					polls++
					if status == "rate limited" {
						w.WriteHeader(http.StatusTooManyRequests)
						_ = json.NewEncoder(w).Encode(cliauth.Error{Code: cliauth.SlowDown})
						return
					}
					result := cliauth.Onboarding{RequestID: id, Status: status, Repository: "acme/project"}
					if status == "ready" {
						result.OrganizationID = org.String()
					}
					_ = json.NewEncoder(w).Encode(result)
				case "/api/v1/workspace-setups/check":
					assert.Equal(t, org.String(), r.Header.Get(organizationHeader))
					_, _ = w.Write([]byte(`{"modelSources":{"ready":[{"id":"only"}]}}`))
				case "/api/v1/workspace-setups:preview":
					assert.Equal(t, org.String(), r.Header.Get(organizationHeader))
					http.Error(w, "preview reached", http.StatusBadRequest)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
				}
			}))
			defer server.Close()
			saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "user@example.com"})
			if scenario == "host from environment" {
				t.Setenv(envHost, server.URL)
			}
			opened := recordBrowserLaunch(t)
			run := func() (string, error) {
				var output strings.Builder
				options := identityBindOptions()
				cmd := workspaces.NewCommand(options, workspaces.InitOptions{BindOptions: options, Resolve: resolveWorkspaceSession}, nil)
				cmd.PersistentFlags().StringP("output", "o", "", "Output format")
				cmd.SetOut(&output)
				cmd.SetErr(&output)
				args := []string{"init"}
				if repository != "" {
					args = append(args, "--repo", repository, "--template", "@acme/audit")
				}
				if host != "" {
					args = append(args, "--host", host)
				}
				if scenario != "text" {
					args = append(args, "-o", "json")
				}
				cmd.SetArgs(args)
				err := cmd.ExecuteContext(t.Context())
				return output.String(), err
			}
			link := server.URL + cliauth.OnboardingPage
			output, err := run()
			require.ErrorContains(t, err, "complete workspace setup in your browser")
			require.Contains(t, output, link+id.String())
			if scenario != "text" && scenario != "different host" {
				require.JSONEq(t, `{"status":"needs_user_action","repository":"acme/project","next_action":{"type":"open_url","url":"`+link+id.String()+`"}}`, output)
			}
			require.NoFileExists(t, opened)
			if scenario == "rate limited" || scenario == "different repository" || scenario == "different host" {
				status = "rate limited"
			}
			if scenario == "different repository" || scenario == "different host" {
				if scenario == "different repository" {
					repository = "acme/other"
				} else {
					host = "bitbucket.org"
				}
				output, err = run()
				require.Error(t, err)
				require.Contains(t, output, link+retryID.String())
				require.NotContains(t, output, link+id.String())
				require.Zero(t, polls)
				return
			}
			output, err = run()
			require.Error(t, err)
			require.Contains(t, output, link+id.String())
			require.Equal(t, 1, requests)

			status = "ready"
			if scenario == "cancelled" || scenario == "expired" {
				status = scenario
				output, err = run()
				require.Error(t, err)
				require.Contains(t, output, link+retryID.String())
				require.Equal(t, 2, requests)
				return
			}
			_, err = run()
			require.Error(t, err)
			current, _ := GetCurrentContext()
			if scenario == "concurrent organization" {
				require.ErrorContains(t, err, "organization selection changed")
				require.Equal(t, other.String(), current.OrganizationID)
				return
			}
			require.Equal(t, org.String(), current.OrganizationID)
			require.Nil(t, current.PendingWorkspaceSetup)
			require.Equal(t, 1, requests)
		})
	}
}

func TestUnattendedWorkspaceSetupIsResumableByOrganization(t *testing.T) {
	setupOrganizationCLI(t)
	t.Chdir(t.TempDir())
	stage, prod := uuid.NewString(), uuid.NewString()
	stageRequest, prodRequest := uuid.New(), uuid.New()
	requests := map[string]uuid.UUID{stage: stageRequest, prod: prodRequest}
	starts := 0
	stageReady := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		org := r.Header.Get(organizationHeader)
		switch r.URL.Path {
		case cliauth.SessionPath:
			id := uuid.MustParse(org)
			_ = json.NewEncoder(w).Encode(cliauth.Session{OrganizationID: &id, Email: "user@example.com"})
		case "/api/v1/workspace-setups/check":
			if org == stage && stageReady {
				_, _ = w.Write([]byte(`{"modelSources":{"ready":[{"id":"only"}]}}`))
				return
			}
			_, _ = w.Write([]byte(`{"repositoryAccessRequired":true}`))
		case "/api/v1/workspace-templates":
			_, _ = w.Write([]byte(`{"templates":[{"handle":"@acme/audit"}]}`))
		case "/api/v1/workspace-setups:preview":
			assert.Equal(t, stage, org)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":3,"message":"preview reached"}`))
		case cliauth.OnboardingPath:
			var input cliauth.Onboarding
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&input))
			assert.Equal(t, "acme/project", input.Repository)
			starts++
			_ = json.NewEncoder(w).Encode(cliauth.Onboarding{RequestID: requests[input.OrganizationID], Interval: 1, ExpiresIn: 60})
		case cliauth.OnboardingPath + "/" + stageRequest.String(), cliauth.OnboardingPath + "/" + prodRequest.String():
			result := cliauth.Onboarding{RequestID: prodRequest, Status: "pending", OrganizationID: prod, Repository: "acme/project"}
			if strings.HasSuffix(r.URL.Path, stageRequest.String()) {
				result.OrganizationID, result.RequestID = stage, stageRequest
				if stageReady {
					result.Status = "ready"
				}
			}
			_ = json.NewEncoder(w).Encode(result)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{
		URL: server.URL, Email: "user@example.com", OrganizationID: stage,
		PendingWorkspaceSetup: &pendingWorkspaceSetup{ID: stageRequest.String(), Repository: "acme/project"},
	})
	run := func(org string) (string, error) {
		var output strings.Builder
		options := identityBindOptions()
		cmd := workspaces.NewCommand(options, workspaces.InitOptions{BindOptions: options, Resolve: resolveWorkspaceSession}, nil)
		cmd.PersistentFlags().String("org", "", "Organization")
		cmd.SetOut(&output)
		cmd.SetErr(&output)
		cmd.SetArgs([]string{"init", "--org", org, "--repo", "acme/project", "--template", "@acme/audit"})
		err := cmd.ExecuteContext(t.Context())
		return output.String(), err
	}
	assertHandoff := func(org string) {
		t.Helper()
		output, err := run(org)
		require.ErrorContains(t, err, "complete workspace setup in your browser")
		require.Contains(t, output, server.URL+cliauth.OnboardingPage+requests[org].String())
	}
	// Trying another organization must leave the legacy staging request available.
	assertHandoff(prod)
	saved, _ := GetCurrentContext()
	require.Equal(t, stageRequest.String(), saved.PendingWorkspaceSetup.requestID())
	assertHandoff(stage)
	saved, _ = GetCurrentContext()
	require.Nil(t, saved.PendingWorkspaceSetup)
	require.Equal(t, 1, starts)
	stageReady = true
	_, err := run(stage)
	require.ErrorContains(t, err, "preview reached")
	assertHandoff(prod)
	require.Equal(t, 1, starts)
}

package workspaces

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	clitest "github.com/superplanehq/superplane/test/support/cli"
)

func TestInitRequiresAnOrganizationContextBeforeStarting(t *testing.T) {
	root := NewCommand(core.BindOptions{}, InitOptions{}, nil)
	root.SilenceUsage, root.SilenceErrors = true, true
	root.SetIn(strings.NewReader(""))
	root.SetArgs([]string{"init"})

	err := root.Execute()
	require.ErrorContains(t, err, "superplane connect")
	require.ErrorContains(t, err, "superplane organizations set")
}

func TestInitExplainsHowToReconnectWhenCredentialsExpire(t *testing.T) {
	root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/workspace-setups/check", r.URL.Path)
		w.WriteHeader(http.StatusUnauthorized)
	})
	root.SetArgs([]string{"init", "--repo", "acme/widget", "--template", "@acme/audit"})

	require.ErrorContains(t, root.Execute(), "superplane connect")
}

func TestInitReportsRequiredActionForAPITokens(t *testing.T) {
	for _, test := range []struct{ response, action string }{
		{`{"repositoryAccessRequired":true}`, "repository access"},
		{`{"billingRequired":true}`, "billing"},
		{`{"modelSources":{"browserSetupRequired":true}}`, "connect an agent"},
	} {
		t.Run(test.action, func(t *testing.T) {
			root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/api/v1/workspace-setups/check", r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(test.response))
			})
			root.PersistentFlags().StringP("output", "o", "", "Output format")
			root.SetArgs([]string{"init", "--repo", "acme/widget", "--template", "@acme/audit", "-o", "json"})

			err := root.Execute()
			require.ErrorContains(t, err, test.action)
			var result map[string]string
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
			require.Equal(t, err.Error(), result["error"])
		})
	}
}

func TestInitValidatesRepositoryForSelectedHost(t *testing.T) {
	for _, test := range []struct {
		repository, host string
		valid            bool
	}{
		{"https://bitbucket.org/my_team/app.git", "", true},
		{"https://bitbucket.org:443/my_team/app.git", "", true},
		{"ssh://git@bitbucket.org:22/my_team/app.git", "", true},
		{"ssh://git@bitbucket.org:443/my_team/app.git", "", false},
		{"my_team/app", "bitbucket.org", true},
		{"my_team/app", "github.com", false},
		{"https://bitbucket.org/my_team/app", "github.com", false},
		{"my_team/..", "bitbucket.org", false},
	} {
		t.Run(test.repository+" "+test.host, func(t *testing.T) {
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				assert.True(t, test.valid)
				assert.Equal(t, "my_team/app", r.URL.Query().Get("repository"))
				assert.Equal(t, "bitbucket.org", r.URL.Query().Get("repositoryHost"))
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"repositoryAccessRequired":true}`))
			})
			root.SetArgs([]string{"init", "--repo", test.repository, "--host", test.host, "--template", "@acme/audit"})
			err := root.Execute()
			if test.valid {
				require.ErrorContains(t, err, "repository access")
				return
			}
			require.ErrorContains(t, err, "--repo")
		})
	}
}

func TestInitReportsMissingOptionsBeforeCallingAPI(t *testing.T) {
	root, stdout := configurationCLI(t, func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
	})
	root.PersistentFlags().StringP("output", "o", "", "Output format")
	root.SetArgs([]string{"init", "-o", "json"})

	err := root.Execute()

	require.ErrorContains(t, err, "--template")
	require.ErrorContains(t, err, "--repo")
	var result map[string]string
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	require.Equal(t, err.Error(), result["error"])
}

func TestInitDownloadsTemplateOutsideGit(t *testing.T) {
	t.Chdir(t.TempDir())
	var requests []string
	var installation string
	root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		installation = "http://" + r.Host
		if r.URL.Path == "/api/v1/workspace-setups/check" {
			writeSetupSources(w, `{"ready":[{"id":"other"},{"id":"preferred"}],"defaultSource":"preferred","showConnectAgent":true}`)
			return
		}
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.NotContains(t, body, "idempotencyKey")
		require.Equal(t, "acme/widget", body["repository"])
		require.Equal(t, "@acme/audit", body["template"])
		require.Equal(t, "preferred", body["modelSource"])
		if r.URL.Path == "/api/v1/workspace-setups" {
			require.Equal(t, "pinned", body["sourceSha"])
			require.Equal(t, "Audit", body["workspaceName"])
		}
		writeInitFixture(t, w, r.URL.Path == "/api/v1/workspace-setups", "preferred")
	})
	root.SetErr(os.Stderr)
	root.PersistentFlags().StringP("output", "o", "", "Output format")
	root.PersistentFlags().String("credential-id", "", "Saved credential ID")
	root.SetArgs([]string{"init", "--repo", "acme/widget", "--template", "@acme/audit", "--credential-id", "staging-credential", "-o", "json"})

	require.NoError(t, root.Execute())

	var result map[string]any
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	require.Equal(t, "AUDIT", result["workspace_key"])
	require.Equal(t, "https://example.test/workspaces/factory", result["workspace_url"])
	require.Equal(t, "acme/widget", result["repository"])
	require.Equal(t, "pinned", result["template_revision"])
	require.Equal(t, ".superplane/main.yml", result["manifest_path"])
	require.NotContains(t, result, "setup_id")
	target := installation + "/test-organization/workspaces/factory"
	require.Equal(t, target, result["workspace_target"])
	require.Equal(t, []any{
		"superplane workspace plan --workspace '" + target + "' --credential-id 'staging-credential'",
		"superplane workspace apply --workspace '" + target + "' --credential-id 'staging-credential'",
	}, result["next_commands"])
	require.Equal(t, []string{"/api/v1/workspace-setups/check", "/api/v1/workspace-setups:preview", "/api/v1/workspace-setups"}, requests)
	manifest, err := os.ReadFile(".superplane/main.yml")
	require.NoError(t, err)
	require.Equal(t, configurationManifest, string(manifest))
}

func TestInitPrintsWorkspaceIDAndInstallationWithoutIdentity(t *testing.T) {
	t.Chdir(t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/prefix/api/v1/me":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/prefix/api/v1/workspace-setups/check":
			writeSetupSources(w, singleSetupSource)
		case "/prefix/api/v1/workspace-setups:preview", "/prefix/api/v1/workspace-setups":
			writeInitFixture(t, w, r.URL.Path == "/prefix/api/v1/workspace-setups", "only", map[string]string{
				"workspaceUrl": "https://public.example.test/team/workspaces/audit-abcdefgh",
			})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	ctx, stdout := clitest.NewCommandContext(t, server, "json")
	ctx.API.GetConfig().Servers[0].URL = server.URL + "/prefix"
	options := core.BindOptions{
		NewAPIClient:        func() *openapi_client.APIClient { return ctx.API },
		NewConfigContext:    func() core.ConfigContext { return &clitest.FakeConfig{} },
		DefaultOutputFormat: func() string { return "json" },
	}
	root := NewCommand(options, InitOptions{BindOptions: options}, nil)
	root.PersistentFlags().String("config", "", "Config file")
	root.SetOut(stdout)
	root.SetIn(strings.NewReader(""))
	root.SetArgs([]string{"init", "--repo", "acme/widget", "--template", "@acme/audit", "--config", "staging config.yml"})
	require.NoError(t, root.Execute())
	var result workspaceSetupOutput
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	require.Equal(t, "factory", result.WorkspaceTarget)
	require.Equal(t, "https://public.example.test/team/workspaces/audit-abcdefgh", result.WorkspaceURL)
	args := " --hostname '" + server.URL + "/prefix' --workspace 'factory' --config 'staging config.yml'"
	require.Equal(t, []string{"superplane workspace plan" + args, "superplane workspace apply" + args}, result.NextCommands)
	require.FileExists(t, ".superplane/main.yml")
}

func TestInitConfirmsThePreviewedEnterpriseRepositoryID(t *testing.T) {
	t.Chdir(t.TempDir())
	const repositoryID = "9007199254740993"
	var confirmed bool
	root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/workspace-setups/check" {
			writeSetupSources(w, `{"ready":[{"id":"hosted"}],"defaultSource":"hosted"}`)
			return
		}
		created := r.URL.Path == "/api/v1/workspace-setups"
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		if created {
			require.Equal(t, repositoryID, body["enterpriseRepositoryId"])
			confirmed = true
		} else {
			require.NotContains(t, body, "enterpriseRepositoryId")
		}
		writeInitFixture(t, w, created, "hosted", map[string]string{"enterpriseRepositoryId": repositoryID})
	})
	root.SetArgs([]string{"init", "--repo", "https://acme.ghe.com/acme/widget", "--template", "@acme/audit"})
	require.NoError(t, root.Execute())
	require.True(t, confirmed)
}

func TestUnattendedInitRequiresAReadyModelSourceWithoutADefault(t *testing.T) {
	for _, requested := range []string{"", "unconnected", "second"} {
		t.Run("source="+requested, func(t *testing.T) {
			t.Chdir(t.TempDir())
			var selected []string
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/workspace-setups/check" {
					writeSetupSources(w, `{"ready":[{"id":"first"},{"id":"second"}],"connectable":[{"id":"unconnected"}],"showConnectAgent":true}`)
					return
				}
				var body map[string]string
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				selected = append(selected, body["modelSource"])
				writeInitFixture(t, w, r.URL.Path == "/api/v1/workspace-setups", "second")
			})
			args := []string{"init", "--repo", "acme/widget", "--template", "@acme/audit"}
			if requested != "" {
				args = append(args, "--model-source", requested)
			}
			root.SetArgs(args)
			err := root.Execute()
			if requested == "second" {
				require.NoError(t, err)
				require.Equal(t, []string{"second", "second"}, selected)
				return
			}
			require.ErrorContains(t, err, "--model-source")
			require.ErrorContains(t, err, "first, second")
			if requested != "" {
				require.ErrorContains(t, err, requested)
				require.ErrorContains(t, err, "superplane model-sources list")
			}
			require.Empty(t, selected)
		})
	}
}

func TestUnattendedInitRejectsExplicitSourceBeforeAgentHandoff(t *testing.T) {
	root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/workspace-setups/check", r.URL.Path)
		writeSetupSources(w, `{"browserSetupRequired":true,"connectable":[{"id":"claude-subscription"}]}`)
	})
	root.SetArgs([]string{"init", "--repo", "acme/widget", "--template", "@acme/audit", "--model-source", "cursor-subscription"})
	err := root.Execute()
	require.ErrorContains(t, err, `model source "cursor-subscription" is not ready`)
	require.ErrorContains(t, err, "superplane model-sources list")
}

const singleSetupSource = `{"ready":[{"id":"only","displayName":"Only source"}]}`

func writeSetupSources(w http.ResponseWriter, sources string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"modelSources":` + sources + `}`))
}

func TestInitRejectsConflictingFilesBeforeCreatingWorkspace(t *testing.T) {
	for _, conflict := range []string{"file", "symbolic link"} {
		t.Run(conflict, func(t *testing.T) {
			t.Chdir(t.TempDir())
			require.NoError(t, os.Mkdir(".superplane", 0755))
			switch conflict {
			case "file":
				require.NoError(t, os.WriteFile(".superplane/main.yml", []byte("my edits"), 0600))
			case "symbolic link":
				require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "other.yml"), ".superplane/main.yml"))
			}
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/workspace-setups/check" {
					writeSetupSources(w, singleSetupSource)
					return
				}
				require.Equal(t, "/api/v1/workspace-setups:preview", r.URL.Path)
				writeInitFixture(t, w, false, "only")
			})
			root.SetArgs([]string{"init", "--repo", "acme/widget", "--template", "@acme/audit"})

			require.ErrorContains(t, root.Execute(), ".superplane/main.yml")
		})
	}
}

func TestInitNamesTheCreatedWorkspaceWhenTheDownloadFails(t *testing.T) {
	t.Chdir(t.TempDir())
	var requests []string
	root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/workspace-setups/check" {
			writeSetupSources(w, singleSetupSource)
			return
		}
		requests = append(requests, r.URL.Path)
		if r.URL.Path == "/api/v1/workspace-setups" {
			// A file appearing after the preview makes the download fail.
			require.NoError(t, os.MkdirAll(".superplane", 0755))
			require.NoError(t, os.WriteFile(".superplane/main.yml", []byte("my edits"), 0600))
		}
		writeInitFixture(t, w, r.URL.Path == "/api/v1/workspace-setups", "only")
	})
	root.SetArgs([]string{"init", "--repo", "acme/widget", "--template", "@acme/audit"})

	err := root.Execute()

	require.ErrorContains(t, err, "created empty workspace Audit (key AUDIT, https://example.test/workspaces/factory)")
	require.ErrorContains(t, err, "could not download the template")
	require.Equal(t, []string{"/api/v1/workspace-setups:preview", "/api/v1/workspace-setups"}, requests)
	manifest, readErr := os.ReadFile(".superplane/main.yml")
	require.NoError(t, readErr)
	require.Equal(t, "my edits", string(manifest))
}

func TestInitPublicationPreservesConcurrentFiles(t *testing.T) {
	for _, conflict := range []string{"replacement after backup", "conflict on a later file"} {
		t.Run(conflict, func(t *testing.T) {
			t.Chdir(t.TempDir())
			require.NoError(t, os.WriteFile("existing.yml", []byte("original"), 0600))
			files := []openapi_client.FactoriesFactoryConfigurationFile{
				{Path: new("existing.yml"), Content: new("template")},
				{Path: new("new.yml"), Content: new("template")},
			}
			originals, err := snapshotWorkspaceSetupDestinations(files)
			require.NoError(t, err)
			root, err := openConfigurationInputDirectory(".")
			require.NoError(t, err)
			defer root.Close()
			var staged []*workspaceSetupFile
			for _, file := range files {
				item, err := stageWorkspaceSetupFile(root, file, originals[file.GetPath()])
				require.NoError(t, err)
				require.NoError(t, item.captureOriginal(root))
				staged = append(staged, item)
			}
			conflictingPath := "new.yml"
			if conflict == "replacement after backup" {
				conflictingPath = "existing.yml"
			}
			require.NoError(t, os.WriteFile(conflictingPath, []byte("concurrent edit"), 0600))
			publishErr := finishWorkspaceSetupFiles(staged, publishWorkspaceSetupFiles(root, staged))
			require.ErrorIs(t, publishErr, os.ErrExist)
			current, err := os.ReadFile(conflictingPath)
			require.NoError(t, err)
			require.Equal(t, "concurrent edit", string(current))
			originalPath := "existing.yml"
			if conflictingPath == originalPath {
				originalPath = filepath.Join(staged[0].private, "original")
				require.ErrorContains(t, publishErr, staged[0].private+" for recoverable copies of existing.yml")
			}
			original, err := os.ReadFile(originalPath)
			require.NoError(t, err)
			require.Equal(t, "original", string(original))
		})
	}
}

func TestInitWizardStopsWithoutRepositoryAccess(t *testing.T) {
	root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/workspace-setups/repositories", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"repositories":[]}`))
	})
	master, terminal, err := pty.Open()
	require.NoError(t, err)
	defer master.Close()
	defer terminal.Close()
	root.SetIn(terminal)
	root.SetErr(terminal)
	root.SetArgs([]string{"init"})

	require.ErrorContains(t, root.ExecuteContext(t.Context()), "no repositories are available")
}

func TestInitWizardReview(t *testing.T) {
	for _, scenario := range []struct {
		name, key, beforeCreate, duringCreate, wantFile, wantError string
		existing, creates                                          bool
	}{
		{name: "cancel", key: "\x03"},
		{name: "confirm", key: "\r", creates: true, wantFile: configurationManifest},
		{name: "confirm overwrite", key: "Y", existing: true, creates: true, wantFile: configurationManifest},
		{name: "decline overwrite", key: "N", existing: true, wantFile: "my edits"},
		{name: "changed content", key: "Y", existing: true, beforeCreate: "modify", wantFile: "new edit", wantError: "changed since review"},
		{name: "replaced identity", key: "Y", existing: true, beforeCreate: "replace", wantFile: "my edits", wantError: "changed since review"},
		{name: "deleted original", key: "Y", existing: true, beforeCreate: "delete", wantError: "changed since review"},
		{name: "changed during creation", key: "Y", existing: true, duringCreate: "modify", creates: true, wantFile: "new edit", wantError: "created empty workspace Audit (key AUDIT, https://example.test/workspaces/factory)"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			runInitReview(t, scenario.key, scenario.beforeCreate, scenario.duringCreate, scenario.wantFile, scenario.wantError, scenario.existing, scenario.creates)
		})
	}
}

func runInitReview(t *testing.T, finalKey, beforeCreate, duringCreate, wantFile, wantError string, existingManifest, wantCreate bool) {
	t.Helper()
	t.Chdir(t.TempDir())
	const manifestPath = ".superplane/main.yml"
	changeManifest := func(change string) {
		switch change {
		case "modify":
			info, err := os.Stat(manifestPath)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(manifestPath, []byte("new edit"), 0600))
			require.NoError(t, os.Chtimes(manifestPath, info.ModTime(), info.ModTime()))
		case "replace":
			info, err := os.Stat(manifestPath)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile("replacement.yml", []byte("my edits"), 0600))
			require.NoError(t, os.Chtimes("replacement.yml", info.ModTime(), info.ModTime()))
			require.NoError(t, os.Rename("replacement.yml", manifestPath))
		case "delete":
			require.NoError(t, os.Remove(manifestPath))
		}
	}
	require.NoError(t, exec.Command("git", "init", "-q").Run())
	require.NoError(t, exec.Command("git", "remote", "add", "origin", "git@github.com:acme/local.git").Run())
	if existingManifest {
		require.NoError(t, os.Mkdir(".superplane", 0755))
		require.NoError(t, os.WriteFile(".superplane/main.yml", []byte("my edits"), 0600))
	}
	creates := 0
	root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/workspace-setups/check":
			writeSetupSources(w, singleSetupSource)
		case "/api/v1/workspace-setups/repositories":
			repositories := []string{}
			for _, name := range []string{"acme/widget", "acme/local"} {
				if strings.Contains(name, r.URL.Query().Get("search")) {
					repositories = append(repositories, name)
				}
			}
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"repositories": repositories}))
		case "/api/v1/workspace-templates":
			_, _ = w.Write([]byte(`{"templates":[{"name":"Unrelated","handle":"@acme/unrelated"},{"name":"Audit","handle":"@acme/audit","description":"Audit dependencies"}]}`))
		case "/api/v1/workspace-setups:preview", "/api/v1/workspace-setups":
			var body map[string]string
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "acme/widget", body["repository"])
			require.Equal(t, "@acme/audit", body["template"])
			require.Equal(t, "only", body["modelSource"])
			created := r.URL.Path == "/api/v1/workspace-setups"
			if created {
				creates++
				changeManifest(duringCreate)
				require.Equal(t, "pinned", body["sourceSha"])
				require.Equal(t, "Audit", body["workspaceName"])
			}
			writeInitFixture(t, w, created, "only")
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	master, terminal, err := pty.Open()
	require.NoError(t, err)
	defer master.Close()
	defer terminal.Close()
	require.NoError(t, pty.Setsize(terminal, &pty.Winsize{Rows: 36, Cols: 100}))
	t.Setenv("TERM", "xterm-256color")
	root.SetErr(terminal)
	root.SetIn(terminal)
	root.SetArgs([]string{"init", "--template", "@acme/unrelated"})

	updates := make(chan string, 64)
	go func() {
		defer close(updates)
		buffer := make([]byte, 4096)
		for {
			n, err := master.Read(buffer)
			if n > 0 {
				select {
				case updates <- string(buffer[:n]):
				case <-t.Context().Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(t.Context()) }()
	waitFor := func(expected string) {
		t.Helper()
		timeout := time.NewTimer(5 * time.Second)
		defer timeout.Stop()
		var screen strings.Builder
		for !strings.Contains(screen.String(), expected) {
			select {
			case update, ok := <-updates:
				require.True(t, ok, "terminal closed before rendering %q", expected)
				screen.WriteString(update)
			case <-timeout.C:
				t.Fatalf("terminal did not render %q: %q", expected, screen.String())
			}
		}
	}
	send := func(keys string) {
		t.Helper()
		_, err := master.WriteString(keys)
		require.NoError(t, err)
	}

	waitFor("▸ acme/local")
	send("/widget")
	waitFor("▸ acme/widget")
	send("\r")
	waitFor("@acme/unrelated")
	// Wait for the review after submitting the search. The terminal can draw the query in pieces.
	send("/audit\r")
	if existingManifest {
		waitFor("Y Overwrite and create workspace")
		if finalKey == "N" {
			send("\rN")
			waitFor("workspace template do you want to use?")
			finalKey = "\x03"
		}
	} else {
		waitFor("Enter Create workspace")
		send("\x1b[D")
		waitFor("templates · audit")
		send("\t")
		waitFor("Enter Create workspace")
	}
	changeManifest(beforeCreate)
	send(finalKey)
	waitFor("\x1b[?1049l")

	select {
	case err := <-done:
		if wantError == "" {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, wantError)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("workspace init did not exit after review")
	}
	if wantCreate {
		require.Equal(t, 1, creates)
	} else {
		require.Zero(t, creates)
		require.Empty(t, stdout.String())
	}
	manifest, err := os.ReadFile(manifestPath)
	if wantFile == "" {
		require.ErrorIs(t, err, os.ErrNotExist)
	} else {
		require.NoError(t, err)
		require.Equal(t, wantFile, string(manifest))
	}
}

func writeInitFixture(t *testing.T, w http.ResponseWriter, created bool, source string, repositoryIdentity ...map[string]string) {
	t.Helper()
	files := []map[string]string{{"path": ".superplane/main.yml", "content": configurationManifest}}
	result := map[string]any{
		"sourceSha": "pinned", "repository": "acme/widget", "template": "@acme/audit",
		"branch": "trunk", "manifestPath": ".superplane/main.yml", "files": files,
		"workspaceName": "Audit", "organizationName": "acme", "modelSource": source,
	}
	if created {
		result["workspaceKey"] = "AUDIT"
		result["factoryId"] = "factory"
		result["workspaceUrl"] = "https://example.test/workspaces/factory"
	}
	for _, identity := range repositoryIdentity {
		for field, id := range identity {
			result[field] = id
		}
	}
	w.Header().Set("Content-Type", "application/json")
	require.NoError(t, json.NewEncoder(w).Encode(result))
}

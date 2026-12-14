package workspaces

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/require"
)

const setupID = "2301fe4a-93f1-426e-a63e-a17b94e1141f"

const setupManifestWithAutomation = `apiVersion: v2
kind: Factory
name: Audit
stages:
  - id: review
    name: Review
    run: review
    automations:
      - id: review
        uses: ./automations/review.yml
`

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
	root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, setupID, body["idempotencyKey"])
		require.Equal(t, "acme/widget", body["repository"])
		require.Equal(t, "@acme/audit", body["template"])
		if r.URL.Path == "/api/v1/workspace-setups" {
			require.Equal(t, "pinned", body["sourceSha"])
			require.Equal(t, "Audit", body["workspaceName"])
		}
		writeInitFixture(t, w, r.URL.Path == "/api/v1/workspace-setups", false)
	})
	root.SetErr(os.Stderr)
	root.PersistentFlags().StringP("output", "o", "", "Output format")
	root.SetArgs([]string{"init", "--repo", "acme/widget", "--template", "@acme/audit", "--idempotency-key", setupID, "-o", "json"})

	require.NoError(t, root.Execute())

	var result map[string]any
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	require.Equal(t, "AUDIT", result["workspace_key"])
	require.Equal(t, "https://example.test/workspaces/factory", result["workspace_url"])
	require.Equal(t, "acme/widget", result["repository"])
	require.Equal(t, "pinned", result["template_revision"])
	require.Equal(t, ".superplane/main.yml", result["manifest_path"])
	require.Equal(t, setupID, result["setup_id"])
	require.Equal(t, []any{
		"superplane workspace plan --workspace AUDIT",
		"superplane workspace apply --workspace AUDIT",
	}, result["next_commands"])
	require.Equal(t, []string{"/api/v1/workspace-setups:preview", "/api/v1/workspace-setups"}, requests)
	manifest, err := os.ReadFile(".superplane/main.yml")
	require.NoError(t, err)
	require.Equal(t, configurationManifest, string(manifest))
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
				require.Equal(t, "/api/v1/workspace-setups:preview", r.URL.Path)
				writeInitFixture(t, w, false, false)
			})
			root.SetArgs([]string{"init", "--repo", "acme/widget", "--template", "@acme/audit", "--idempotency-key", setupID})

			require.ErrorContains(t, root.Execute(), ".superplane/main.yml")
		})
	}
}

func TestInitRecoversMissingFileWithoutOverwritingEdits(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, os.Mkdir(".superplane", 0755))
	require.NoError(t, os.WriteFile(".superplane/main.yml", []byte("my edits"), 0600))
	root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/workspace-setups:preview", r.URL.Path)
		var body map[string]string
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, map[string]string{"idempotencyKey": setupID}, body)
		writeInitFixture(t, w, true, true)
	})
	root.SetArgs([]string{"init", "--idempotency-key", setupID})

	require.NoError(t, root.Execute())

	require.Contains(t, stdout.String(), "AUDIT")
	manifest, err := os.ReadFile(".superplane/main.yml")
	require.NoError(t, err)
	require.Equal(t, "my edits", string(manifest))
	automation, err := os.ReadFile(".superplane/automations/review.yml")
	require.NoError(t, err)
	require.Equal(t, customAutomationSource, string(automation))
}

func TestInitWizardSearchesBothPickersAndCancelsFromReview(t *testing.T) {
	t.Chdir(t.TempDir())
	require.NoError(t, exec.Command("git", "init", "-q").Run())
	require.NoError(t, exec.Command("git", "remote", "add", "origin", "git@github.com:acme/local.git").Run())
	root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/workspace-setups/repositories":
			_, _ = w.Write([]byte(`{"repositories":["acme/widget","acme/local"],"organizationName":"acme"}`))
		case "/api/v1/workspace-templates":
			_, _ = w.Write([]byte(`{"templates":[{"name":"Unrelated","handle":"@acme/unrelated"},{"name":"Audit","handle":"@acme/audit","description":"Audit dependencies"}]}`))
		case "/api/v1/workspace-setups:preview":
			var body map[string]string
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, "acme/widget", body["repository"])
			require.Equal(t, "@acme/audit", body["template"])
			writeInitFixture(t, w, false, false)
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
	root.SetArgs([]string{"init", "--idempotency-key", setupID, "--template", "@acme/unrelated"})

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
	waitFor("widget▏")
	send("\r")
	waitFor("workspace template do you want to use?")
	send("/audit")
	waitFor("audit▏")
	send("\r")
	waitFor("Enter Create workspace")
	send("\x1b[D")
	waitFor("templates · audit")
	send("\t")
	waitFor("Enter Create workspace")
	send("\x03")
	waitFor("\x1b[?1049l")

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("workspace init did not exit after cancellation")
	}
	require.Empty(t, stdout.String())
	_, err = os.Stat(".superplane")
	require.ErrorIs(t, err, os.ErrNotExist)
}

func writeInitFixture(t *testing.T, w http.ResponseWriter, created, recovered bool) {
	t.Helper()
	manifest := configurationManifest
	if recovered {
		manifest = setupManifestWithAutomation
	}
	files := []map[string]string{{"path": ".superplane/main.yml", "content": manifest}}
	if recovered {
		files = append(files, map[string]string{"path": ".superplane/automations/review.yml", "content": customAutomationSource})
	}
	result := map[string]any{
		"id": setupID, "sourceSha": "pinned", "repository": "acme/widget", "template": "@acme/audit",
		"branch": "trunk", "manifestPath": ".superplane/main.yml", "files": files,
		"workspaceName": "Audit", "organizationName": "acme", "recovered": recovered,
	}
	if created {
		result["workspaceKey"] = "AUDIT"
		result["factoryId"] = "factory"
		result["workspaceUrl"] = "https://example.test/workspaces/factory"
	}
	w.Header().Set("Content-Type", "application/json")
	require.NoError(t, json.NewEncoder(w).Encode(result))
}

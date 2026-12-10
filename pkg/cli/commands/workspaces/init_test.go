package workspaces

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os/exec"
	"testing"

	"github.com/creack/pty"
	"github.com/stretchr/testify/require"
)

func TestInitReportsAllMissingOptionsBeforeSetup(t *testing.T) {
	t.Chdir(t.TempDir())
	root, stdout := configurationCLI(t, func(_ http.ResponseWriter, r *http.Request) { t.Errorf("unexpected request to %s", r.URL) })
	root.PersistentFlags().StringP("output", "o", "", "Output format")
	root.SetArgs([]string{"init", "-o", "json"})
	err := root.Execute()
	var result map[string]string
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
	require.Equal(t, err.Error(), result["error"])
	for _, option := range []string{"--template", "--repo", "--pr", "--sync"} {
		require.ErrorContains(t, err, option)
	}
}

func TestInitRecoversAnIDPrintedBeforeThePreviewWasSaved(t *testing.T) {
	t.Chdir(t.TempDir())
	root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/workspace-setups:preview", r.URL.Path)
		http.NotFound(w, r)
	})
	root.SetArgs([]string{"init", "--idempotency-key", "2301fe4a-93f1-426e-a63e-a17b94e1141f"})
	err := root.Execute()
	for _, flag := range []string{"--template", "--repo", "--pr", "--sync"} {
		require.ErrorContains(t, err, flag)
	}
}

func TestInitUsesRemoteAndKeepsJSONSeparateFromPrompts(t *testing.T) {
	for _, interactive := range []bool{false, true} {
		t.Run(map[bool]string{true: "interactive", false: "unattended"}[interactive], func(t *testing.T) {
			t.Chdir(t.TempDir())
			require.NoError(t, exec.Command("git", "init").Run())
			require.NoError(t, exec.Command("git", "remote", "add", "origin", "git@github.com:acme/widget.git").Run())
			var messages bytes.Buffer
			var calls []string
			var key string
			root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				calls = append(calls, r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				if r.Method == http.MethodGet {
					require.Equal(t, "/api/v1/workspace-templates", r.URL.Path)
					_, _ = w.Write([]byte(`{"templates":[{"handle":"@acme/audit","description":"Audit dependencies"}]}`))
					return
				}
				var body struct {
					IdempotencyKey, Template, Repository, SourceSha, BaseSha string
					Pr, Sync                                                 *bool
				}
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				require.Equal(t, "@acme/audit", body.Template)
				require.Equal(t, "acme/widget", body.Repository)
				require.NotNil(t, body.Pr)
				require.NotNil(t, body.Sync)
				require.Equal(t, interactive, *body.Pr)
				require.False(t, *body.Sync)
				if r.URL.Path == "/api/v1/workspace-setups:preview" {
					key = body.IdempotencyKey
					require.NotEmpty(t, key)
					require.Contains(t, messages.String(), key)
					_, _ = w.Write([]byte(`{"sourceSha":"source","baseSha":"base","repository":"acme/widget","branch":"trunk","manifestPath":".superplane/test.yml","files":[{"path":".superplane/test.yml","after":"kind: Factory\n"}]}`))
					return
				}
				require.Equal(t, "/api/v1/workspace-setups", r.URL.Path)
				require.Equal(t, key, body.IdempotencyKey)
				require.Equal(t, "source", body.SourceSha)
				require.Equal(t, "base", body.BaseSha)
				require.Contains(t, messages.String(), "+kind: Factory")
				_, _ = w.Write([]byte(`{"workspaceKey":"AUDIT","factoryId":"factory"}`))
			})
			root.SetErr(&messages)
			root.PersistentFlags().StringP("output", "o", "", "Output format")
			args := []string{"init", "-o", "json", "--sync=false"}
			if interactive {
				master, terminal, err := pty.Open()
				require.NoError(t, err)
				defer master.Close()
				defer terminal.Close()
				root.SetIn(terminal)
				_, err = master.WriteString("1\n\ny\n")
				require.NoError(t, err)
			} else {
				args = append(args, "--template", "@acme/audit", "--pr=false")
			}
			root.SetArgs(args)
			require.NoError(t, root.Execute())
			var result map[string]any
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
			require.Equal(t, "AUDIT", result["workspaceKey"])
			expected := []string{"/api/v1/workspace-setups:preview", "/api/v1/workspace-setups"}
			if interactive {
				expected = append([]string{"/api/v1/workspace-templates"}, expected...)
			}
			require.Equal(t, expected, calls)
		})
	}
}

func TestInitResumesWithOnlySetupID(t *testing.T) {
	const key = "2301fe4a-93f1-426e-a63e-a17b94e1141f"
	var calls []string
	root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.URL.Path)
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, key, body["idempotencyKey"])
		for _, field := range []string{"template", "repository", "pr", "sync"} {
			require.NotContains(t, body, field)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"sourceSha":"source","baseSha":"base","workspaceKey":"AUDIT","factoryId":"factory","pullRequestUrl":"https://github.com/acme/widget/pull/5"}`))
	})
	root.SetArgs([]string{"init", "--idempotency-key", key})
	require.NoError(t, root.Execute())
	require.Contains(t, stdout.String(), "https://github.com/acme/widget/pull/5")
	require.Equal(t, []string{"/api/v1/workspace-setups:preview", "/api/v1/workspace-setups"}, calls)
}

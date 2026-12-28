package workspaces

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	clitest "github.com/superplanehq/superplane/test/support/cli"
)

const customAutomationSource = "apiVersion: v2\nkind: Automation\nname: Review changes\ntriggers:\n  - uses: manual\nsteps:\n  - name: Review\n    prompt: Review the changes.\n"

const configurationManifest = `apiVersion: v2
kind: Factory
name: Example workspace
stages:
  - id: implementation
    name: Implement
    run: implement
    automations:
      - id: implement
        uses: "@superplane/implement"
        with:
          agent:
            additional_instructions: Follow AGENTS.md.
`

func configurationCLI(t *testing.T, handler http.HandlerFunc) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	ctx, stdout := clitest.NewCommandContext(t, server, "text")
	ctx.API.GetConfig().AddDefaultHeader("x-organization-id", "test-organization")
	options := core.BindOptions{
		NewAPIClient: func() *openapi_client.APIClient { return ctx.API },
		NewConfigContext: func() core.ConfigContext {
			return &clitest.FakeConfig{ActiveWorkspace: "active-workspace"}
		},
	}
	root := NewCommand(options, InitOptions{BindOptions: options}, nil)
	root.SetOut(stdout)
	root.SetErr(stdout)
	root.SetIn(strings.NewReader(""))
	root.SilenceErrors = true
	root.SilenceUsage = true
	return root, stdout
}

func writeConfigurationInput(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "main.yml")
	require.NoError(t, os.WriteFile(path, []byte(configurationManifest), 0600))
	return path
}

func exportPayload(content string) map[string]any {
	return map[string]any{
		"coverage": "Workspace name, stages, and automations",
		"bundle": map[string]any{
			"manifestPath": ".superplane/main.yml",
			"files":        []map[string]any{{"path": ".superplane/main.yml", "content": content}},
		},
	}
}

func TestConfigurationCommandsRequireExplicitWorkspace(t *testing.T) {
	for _, operation := range []string{"export", "plan", "apply"} {
		t.Run(operation, func(t *testing.T) {
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unexpected API call: %s", r.URL) })
			args := []string{operation}
			if operation == "export" {
				args = append(args, "--output-dir", t.TempDir())
			} else {
				args = append(args, "-f", writeConfigurationInput(t))
			}
			root.SetArgs(args)
			require.ErrorContains(t, root.Execute(), "workspace")
		})
	}
}

func TestExportConfigurationManifestDestination(t *testing.T) {
	for _, scenario := range []struct {
		name string
		args []string
		want string
		json bool
	}{
		{name: "default", want: ".superplane/main.yml"},
		{name: "output directory only", args: []string{"--output-dir", "exported"}, want: "exported/.superplane/main.yml"},
		{name: "same directory", args: []string{"--output-file", ".superplane/codex.yml"}, want: ".superplane/codex.yml"},
		{name: "bare filename", args: []string{"--output-file", "codex.yml"}, want: "codex.yml"},
		{name: "nested under output directory", args: []string{"--output-dir", "exported", "--output-file", "./configs//workspaces/codex.yaml"}, want: "exported/configs/workspaces/codex.yaml", json: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				require.NoError(t, json.NewEncoder(w).Encode(exportPayload(configurationManifest)))
			})
			args := append([]string{"export", "--workspace", "example"}, scenario.args...)
			if scenario.json {
				root.PersistentFlags().StringP("output", "o", "", "Output format")
				args = append(args, "--output", "json")
			}
			root.SetArgs(args)
			require.NoError(t, root.Execute())
			actual, err := os.ReadFile(scenario.want)
			require.NoError(t, err)
			assert.Equal(t, configurationManifest, string(actual))
			if !strings.HasSuffix(scenario.want, ".superplane/main.yml") {
				require.NoFileExists(t, ".superplane/main.yml")
				require.NoFileExists(t, "exported/.superplane/main.yml")
			}
			if scenario.json {
				var result map[string]string
				require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
				assert.Equal(t, filepath.FromSlash(scenario.want), result["manifest_path"])
				return
			}
			assert.Contains(t, stdout.String(), filepath.FromSlash(scenario.want))
		})
	}
}

func TestExportConfigurationRejectsInvalidOutputFile(t *testing.T) {
	for _, outputFile := range []string{"", " ", "/tmp/codex.yml", "../codex.yml", "configs/../../codex.yml", "codex.json"} {
		t.Run(fmt.Sprintf("%q", outputFile), func(t *testing.T) {
			outputDir := filepath.Join(t.TempDir(), "exported")
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				t.Errorf("invalid output file reached API: %s", r.URL)
			})
			root.SetArgs([]string{"export", "--workspace", "example", "--output-dir", outputDir, "--output-file", outputFile})
			require.ErrorContains(t, root.Execute(), "output-file:")
			require.NoDirExists(t, outputDir)
		})
	}
}

func TestExportConfigurationProtectsLocalFiles(t *testing.T) {
	outputDir := t.TempDir()
	unrelated := filepath.Join(outputDir, "README.md")
	require.NoError(t, os.WriteFile(unrelated, []byte("Keep this file."), 0600))
	content := configurationManifest
	root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/v1/factories/example/configuration", r.URL.Path)
		assert.Empty(t, r.URL.Query().Get("lineId"))
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode(exportPayload(content)))
	})
	args := []string{"export", "--workspace", "example", "--output-dir", outputDir, "--output-file", "configs/codex.yml"}
	root.SetArgs(args)
	require.NoError(t, root.Execute())
	require.Contains(t, stdout.String(), "Workspace name, stages, and automations")
	manifest := filepath.Join(outputDir, "configs", "codex.yml")
	actual, err := os.ReadFile(manifest)
	require.NoError(t, err)
	assert.Equal(t, configurationManifest, string(actual))

	content = strings.ReplaceAll(configurationManifest, "Follow AGENTS.md.", "Use the UI changes.")
	root.SetArgs(args)
	require.ErrorContains(t, root.Execute(), "--overwrite")
	actual, err = os.ReadFile(manifest)
	require.NoError(t, err)
	assert.Equal(t, configurationManifest, string(actual))

	root.SetArgs(append(args, "--overwrite"))
	require.NoError(t, root.Execute())
	actual, err = os.ReadFile(manifest)
	require.NoError(t, err)
	assert.Equal(t, content, string(actual))
	actual, err = os.ReadFile(unrelated)
	require.NoError(t, err)
	assert.Equal(t, "Keep this file.", string(actual))
}

func TestExportConfigurationRejectsInvalidResponsesBeforeOverwrite(t *testing.T) {
	for _, scenario := range []string{"missing bundle", "missing coverage", "unsafe manifest", "unsafe file", "extra file", "missing content", "invalid YAML", "missing stages", "unknown field", "unknown binding", "repository selection", "stage kind", "zero concurrency", "unknown runner", "YAML alias"} {
		t.Run(scenario, func(t *testing.T) {
			outputDir := t.TempDir()
			require.NoError(t, os.Mkdir(filepath.Join(outputDir, ".superplane"), 0755))
			manifest := filepath.Join(outputDir, ".superplane", "main.yml")
			require.NoError(t, os.WriteFile(manifest, []byte("existing content"), 0600))
			payload := exportPayload(configurationManifest)
			bundle := payload["bundle"].(map[string]any)
			files := bundle["files"].([]map[string]any)
			switch scenario {
			case "missing bundle":
				delete(payload, "bundle")
			case "missing coverage":
				delete(payload, "coverage")
			case "unsafe manifest":
				bundle["manifestPath"] = "../main.yml"
			case "unsafe file":
				files[0]["path"] = "/tmp/main.yml"
			case "extra file":
				bundle["files"] = append(files, map[string]any{"path": "README.md", "content": "overwrite"})
			case "missing content":
				delete(files[0], "content")
			case "invalid YAML":
				files[0]["content"] = "apiVersion: ["
			case "missing stages":
				files[0]["content"] = "apiVersion: v2\nkind: Factory\nname: Example workspace\n"
			case "unknown field":
				files[0]["content"] = configurationManifest + "unsupported: true\n"
			case "unknown binding":
				files[0]["content"] = strings.Replace(configurationManifest, "        with:", "        binding:\n          credentials: secret\n        with:", 1)
			case "repository selection":
				files[0]["content"] = configurationManifest + "repositories: {}\n"
			case "stage kind":
				files[0]["content"] = strings.Replace(configurationManifest, "name: Implement", "name: Implement\n    kind: phase", 1)
			case "zero concurrency":
				files[0]["content"] = strings.Replace(configurationManifest, "run: implement", "run: implement\n    max_parallelism: 0", 1)
			case "unknown runner":
				files[0]["content"] = strings.Replace(configurationManifest, "    run: implement", "    run: missing", 1)
			case "YAML alias":
				aliased := strings.ReplaceAll(configurationManifest, "name: Example workspace", "name: &workspace Example workspace")
				files[0]["content"] = strings.ReplaceAll(aliased, "name: Implement", "name: *workspace")
			}
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				require.NoError(t, json.NewEncoder(w).Encode(payload))
			})
			root.SetArgs([]string{"export", "--workspace", "example", "--output-dir", outputDir, "--overwrite"})
			require.Error(t, root.Execute())
			actual, err := os.ReadFile(manifest)
			require.NoError(t, err)
			assert.Equal(t, "existing content", string(actual))
		})
	}
}

func TestExportConfigurationRejectsSymlinks(t *testing.T) {
	for _, location := range []string{"output", "directory", "manifest", "selected manifest"} {
		t.Run(location, func(t *testing.T) {
			outputDir := filepath.Join(t.TempDir(), "output")
			targetDir := t.TempDir()
			target := filepath.Join(targetDir, "main.yml")
			require.NoError(t, os.WriteFile(target, []byte("Keep this file."), 0600))
			args := []string{"export", "--workspace", "example", "--output-dir", outputDir, "--overwrite"}
			switch location {
			case "output":
				require.NoError(t, os.Symlink(targetDir, outputDir))
			case "directory":
				require.NoError(t, os.MkdirAll(outputDir, 0755))
				require.NoError(t, os.Symlink(targetDir, filepath.Join(outputDir, ".superplane")))
			case "manifest":
				require.NoError(t, os.MkdirAll(filepath.Join(outputDir, ".superplane"), 0755))
				require.NoError(t, os.Symlink(target, filepath.Join(outputDir, ".superplane", "main.yml")))
			case "selected manifest":
				require.NoError(t, os.MkdirAll(outputDir, 0755))
				require.NoError(t, os.Symlink(target, filepath.Join(outputDir, "codex.yml")))
				args = append(args, "--output-file", "codex.yml")
			}
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				require.NoError(t, json.NewEncoder(w).Encode(exportPayload(configurationManifest)))
			})
			root.SetArgs(args)
			require.ErrorContains(t, root.Execute(), "unsafe export")
			actual, err := os.ReadFile(target)
			require.NoError(t, err)
			assert.Equal(t, "Keep this file.", string(actual))
		})
	}
}

func TestApplyConfigurationSubmitsCapturedPlanInput(t *testing.T) {
	path := writeConfigurationInput(t)
	var requests []string
	var planned map[string]any
	root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		assert.Equal(t, http.MethodPost, r.Method)
		w.Header().Set("Content-Type", "application/json")
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.NotContains(t, body, "lineId")
		switch r.URL.Path {
		case "/api/v1/factories/example/configuration:plan":
			planned = body
			require.NoError(t, os.WriteFile(path, []byte("changed after preview"), 0600))
			_, _ = fmt.Fprint(w, `{"coverage":"Workspace name, stages, and automations","baseStateToken":"preview-token","changes":[{"resource":"stages.implementation.automations.implement","fieldPath":"stages[0].automations[0].with.agent.additional_instructions","previousValue":"old\nsecond line","requestedValue":"Follow AGENTS.md."}]}`)
		case "/api/v1/factories/example/configuration:apply":
			assert.Equal(t, "preview-token", body["baseStateToken"])
			assert.Equal(t, planned["bundle"], body["bundle"])
			bundle := body["bundle"].(map[string]any)
			files := bundle["files"].([]any)
			assert.Equal(t, configurationManifest, files[0].(map[string]any)["content"])
			_, _ = fmt.Fprint(w, `{"coverage":"Workspace name, stages, and automations","changed":true}`)
		default:
			t.Errorf("unexpected API call: %s", r.URL)
			http.NotFound(w, r)
		}
	})
	root.SetArgs([]string{"apply", "--workspace", "example", "-f", path, "--yes", "--diff"})
	require.NoError(t, root.Execute())
	assert.Len(t, requests, 2)
	assert.Contains(t, stdout.String(), "- second line\n")
	assert.Contains(t, stdout.String(), "+ Follow AGENTS.md.\n")
}

func TestConfigurationRoundTripsCustomFilesAcrossStages(t *testing.T) {
	manifest := strings.Replace(configurationManifest, `        with:
          agent:
            additional_instructions: Follow AGENTS.md.
`, `        with:
          agent:
            timeout: 0s
            skip_setup_commands: false
          template:
            draft_pull_requests: false
`, 1) + `  - id: custom-review
    name: Review changes
    auto_advance: false
    automations:
      - id: review
        name: Review changes
        uses: automations/review.yaml
  - id: verify
    name: Verify
    auto_advance: true
    automations:
      - id: confidence
        name: Merge confidence
        uses: "@superplane/merge-confidence"
        with:
          template:
            enabled_checks: []
            publish_results: false
      - id: review-request
        name: Review request
        uses: "@superplane/review-request"
        with:
          template:
            merge_confidence:
              stage: verify
              automation: confidence
            fallback_reviewer: ""
      - id: discussion
        name: Pull request discussion
        uses: "@superplane/pr-discussion"
        with:
          pr_feedback:
            mention: ""
            allowed_bots: []
  - id: backlog
    name: Backlog
    automations:
      - id: issues
        name: GitHub issues
        uses: "@superplane/intake/github-issues"
        with:
          intake:
            confidence_pct: 0
            labels: []
            new_issues: false
      - id: linear
        name: Linear issues
        uses: "@superplane/intake/linear-issues"
        binding:
          team_id: engineering
  - id: done
    name: Done
    automations: []
`
	source := customAutomationSource
	output := t.TempDir()
	manifestPath := filepath.Join(output, "configs", "workspaces", "codex.yml")
	customPath := filepath.Join(filepath.Dir(manifestPath), "automations", "review.yaml")
	var requests []string
	var planned map[string]any
	root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		requests = append(requests, r.URL.Path)
		if r.URL.Path == "/api/v1/factories/example/configuration" {
			payload := exportPayload(manifest)
			bundle := payload["bundle"].(map[string]any)
			bundle["files"] = append(bundle["files"].([]map[string]any), map[string]any{"path": ".superplane/automations/review.yaml", "content": source})
			require.NoError(t, json.NewEncoder(w).Encode(payload))
			return
		}
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		if strings.HasSuffix(r.URL.Path, ":plan") {
			bundle := body["bundle"].(map[string]any)
			assert.Equal(t, "codex.yml", bundle["manifestPath"])
			files := bundle["files"].([]any)
			require.Len(t, files, 2)
			assert.Equal(t, manifest, files[0].(map[string]any)["content"])
			assert.Equal(t, "automations/review.yaml", files[1].(map[string]any)["path"])
			assert.Equal(t, source, files[1].(map[string]any)["content"])
			if planned == nil {
				planned = bundle
				_, _ = fmt.Fprint(w, `{"coverage":"Workspace name, stages, and automations"}`)
				return
			}
			planned = bundle
			require.NoError(t, os.WriteFile(customPath, []byte("changed after preview"), 0600))
			_, _ = fmt.Fprint(w, `{"coverage":"Workspace name, stages, and automations","baseStateToken":"preview-token","changes":[{"resource":"custom-review/review","fieldPath":"steps","previousValue":"old","requestedValue":"new"}]}`)
			return
		}
		assert.Equal(t, planned, body["bundle"])
		assert.Equal(t, "preview-token", body["baseStateToken"])
		_, _ = fmt.Fprint(w, `{"coverage":"Workspace name, stages, and automations","changed":true}`)
	})
	root.SetArgs([]string{"export", "--workspace", "example", "--output-dir", output, "--output-file", "configs/workspaces/codex.yml"})
	require.NoError(t, root.Execute())
	actual, err := os.ReadFile(customPath)
	require.NoError(t, err)
	require.Equal(t, source, string(actual))
	root.SetArgs([]string{"plan", "--workspace", "example", "-f", manifestPath})
	require.NoError(t, root.Execute())
	root.SetArgs([]string{"apply", "--workspace", "example", "-f", manifestPath, "--yes"})
	require.NoError(t, root.Execute())
	assert.Equal(t, []string{
		"/api/v1/factories/example/configuration",
		"/api/v1/factories/example/configuration:plan",
		"/api/v1/factories/example/configuration:plan",
		"/api/v1/factories/example/configuration:apply",
	}, requests)
}

func TestConfigurationRejectsUnsafeCustomFiles(t *testing.T) {
	for _, scenario := range []string{"traversal", "absolute", "backslash", "symlink", "missing", "stdin"} {
		t.Run(scenario, func(t *testing.T) {
			directory := t.TempDir()
			reference := "automations/custom.yaml"
			switch scenario {
			case "traversal":
				reference = "../custom.yaml"
			case "absolute":
				reference = "/tmp/custom.yaml"
			case "backslash":
				reference = "..\\custom.yaml"
			case "symlink":
				require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(directory, "automations")))
			}
			manifest := strings.Replace(configurationManifest, "\"@superplane/implement\"", "'"+reference+"'", 1)
			input := filepath.Join(directory, "main.yml")
			require.NoError(t, os.WriteFile(input, []byte(manifest), 0600))
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unsafe input reached API: %s", r.URL) })
			if scenario == "stdin" {
				input = "-"
				root.SetIn(strings.NewReader(manifest))
			}
			root.SetArgs([]string{"plan", "--workspace", "example", "-f", input})
			require.Error(t, root.Execute())
		})
	}
}

func TestExportConfigurationChecksEveryFileBeforeReplacement(t *testing.T) {
	manifest := strings.Replace(configurationManifest, "\"@superplane/implement\"", "automations/custom.yaml", 1)
	for _, scenario := range []string{"unsafe path", "missing referenced file", "duplicate path", "symlink", "existing custom file", "existing relocated custom file", "manifest and custom file share destination", "named credentials"} {
		t.Run(scenario, func(t *testing.T) {
			output := t.TempDir()
			directory := filepath.Join(output, ".superplane")
			require.NoError(t, os.MkdirAll(filepath.Join(directory, "automations"), 0755))
			manifestPath := filepath.Join(directory, "main.yml")
			payload := exportPayload(manifest)
			bundle := payload["bundle"].(map[string]any)
			files := bundle["files"].([]map[string]any)
			custom := map[string]any{"path": ".superplane/automations/custom.yaml", "content": customAutomationSource}
			args := []string{"export", "--workspace", "example", "--output-dir", output, "--overwrite"}
			existingManifest := scenario != "existing custom file" && scenario != "existing relocated custom file" && scenario != "manifest and custom file share destination"
			if existingManifest {
				require.NoError(t, os.WriteFile(manifestPath, []byte("keep manifest"), 0600))
			}
			switch scenario {
			case "unsafe path":
				custom["path"] = "../custom.yaml"
			case "named credentials":
				custom["content"] = customAutomationSource + "agent: {harness: codex, credentials: {source: integration, name: Saved}}\n"
			case "duplicate path":
				files = append(files, custom)
			case "symlink":
				require.NoError(t, os.Remove(filepath.Join(directory, "automations")))
				require.NoError(t, os.Symlink(t.TempDir(), filepath.Join(directory, "automations")))
			case "existing custom file":
				require.NoError(t, os.WriteFile(filepath.Join(directory, "automations", "custom.yaml"), []byte("keep custom"), 0600))
				args = args[:len(args)-1]
			case "existing relocated custom file":
				manifestPath = filepath.Join(output, "configs", "codex.yml")
				customPath := filepath.Join(output, "configs", "automations", "custom.yaml")
				require.NoError(t, os.MkdirAll(filepath.Dir(customPath), 0755))
				require.NoError(t, os.WriteFile(customPath, []byte("keep custom"), 0600))
				args = append(args[:len(args)-1], "--output-file", "configs/codex.yml")
			case "manifest and custom file share destination":
				files[0]["content"] = strings.Replace(manifest, "automations/custom.yaml", "custom.yaml", 1)
				custom["path"] = ".superplane/custom.yaml"
				manifestPath = filepath.Join(output, "configs", "custom.yaml")
				args = append(args, "--output-file", "configs/custom.yaml")
			}
			if scenario != "missing referenced file" {
				files = append(files, custom)
			}
			bundle["files"] = files
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				require.NoError(t, json.NewEncoder(w).Encode(payload))
			})
			root.SetArgs(args)
			err := root.Execute()
			require.Error(t, err)
			if scenario == "manifest and custom file share destination" {
				require.ErrorContains(t, err, "conflicting export paths")
			}
			if scenario == "existing relocated custom file" {
				require.ErrorContains(t, err, "--overwrite")
			}
			if !existingManifest {
				_, err := os.Stat(manifestPath)
				require.ErrorIs(t, err, os.ErrNotExist)
				return
			}
			actual, err := os.ReadFile(manifestPath)
			require.NoError(t, err)
			require.Equal(t, "keep manifest", string(actual))
		})
	}
}

func TestConfigurationPlanAndApplyStopBeforePublishing(t *testing.T) {
	for _, scenario := range []string{"plan", "unchanged", "diagnostics", "confirmation unavailable", "missing token"} {
		t.Run(scenario, func(t *testing.T) {
			var calls int
			root, stdout := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				assert.Equal(t, "/api/v1/factories/example/configuration:plan", r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				response := map[string]any{"coverage": "Workspace name, stages, and automations", "baseStateToken": "token"}
				if scenario != "unchanged" && scenario != "diagnostics" {
					response["changes"] = []map[string]string{{"resource": "implementation/implement", "fieldPath": "with.agent.additional_instructions", "previousValue": "old", "requestedValue": "new"}}
				}
				if scenario == "diagnostics" {
					response["diagnostics"] = []map[string]string{{"path": "main.yml", "field": "stages", "message": "Unsupported stage."}}
				}
				if scenario == "missing token" {
					delete(response, "baseStateToken")
				}
				require.NoError(t, json.NewEncoder(w).Encode(response))
			})
			operation := "apply"
			if scenario == "plan" {
				operation = "plan"
			}
			manifestPath := writeConfigurationInput(t)
			root.SetArgs([]string{operation, "--workspace", "example", "-f", manifestPath})
			err := root.Execute()
			switch scenario {
			case "plan", "unchanged":
				require.NoError(t, err)
				if scenario == "unchanged" {
					assert.Contains(t, stdout.String(), "No changes.")
					assert.NotContains(t, stdout.String(), "Apply these changes?")
				}
			case "diagnostics":
				var reported *core.ReportedError
				require.ErrorAs(t, err, &reported)
				assert.Contains(t, stdout.String(), manifestPath+": stages: Unsupported stage.")
				assert.NotContains(t, stdout.String(), "Apply these changes?")
			case "confirmation unavailable":
				require.ErrorContains(t, err, "--yes")
			case "missing token":
				require.ErrorContains(t, err, "token")
			}
			assert.Equal(t, 1, calls)
		})
	}
}

func TestConfigurationPlanReadsManifestFromCurrentDirectory(t *testing.T) {
	for _, scenario := range []string{"default", "override", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			directory := t.TempDir()
			t.Chdir(directory)
			require.NoError(t, os.Mkdir(".superplane", 0755))
			args := []string{"plan", "--workspace", "example"}
			switch scenario {
			case "default":
				require.NoError(t, os.WriteFile(".superplane/main.yml", []byte(configurationManifest), 0600))
			case "override":
				require.NoError(t, os.WriteFile(".superplane/main.yml", []byte("invalid manifest"), 0600))
				args = append(args, "-f", writeConfigurationInput(t))
			}
			calls := 0
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				assert.Equal(t, "/api/v1/factories/example/configuration:plan", r.URL.Path)
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				bundle := body["bundle"].(map[string]any)
				assert.Equal(t, "main.yml", bundle["manifestPath"])
				files := bundle["files"].([]any)
				require.Len(t, files, 1)
				assert.Equal(t, configurationManifest, files[0].(map[string]any)["content"])
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"coverage":"Workspace name, stages, and automations"}`)
			})
			root.SetArgs(args)
			err := root.Execute()
			if scenario == "missing" {
				require.ErrorContains(t, err, ".superplane/main.yml")
				assert.Zero(t, calls)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 1, calls)
		})
	}
}

// A shared source can serve independent manifests while only selected files reach the API.
func TestConfigurationPackagesSelectedManifestWithinRoot(t *testing.T) {
	for _, folder := range []string{".superplane", ".superplane/workspaces"} {
		t.Run(folder, func(t *testing.T) {
			directory := t.TempDir()
			t.Chdir(directory)
			require.NoError(t, os.MkdirAll(folder, 0755))
			require.NoError(t, os.MkdirAll(".superplane/automations", 0755))
			reference := "automations/review.yml"
			if folder != ".superplane" {
				reference = "../automations/review.yml"
			}
			manifest := strings.Replace(configurationManifest, "\"@superplane/implement\"", reference, 1)
			manifest = strings.Replace(manifest, "run: implement", "run: second-review", 1)
			manifest += "  - id: backlog\n    name: Backlog\n    automations:\n      - id: second-review\n        uses: " + strings.Replace(reference, "review.yml", "./review.yml", 1) + "\n"
			manifest += "  - id: second-phase\n    name: Second phase\n    run: second-review\n    automations: []\n"
			require.NoError(t, os.WriteFile(filepath.Join(folder, "workspace-1.yml"), []byte(manifest), 0600))
			require.NoError(t, os.WriteFile(filepath.Join(folder, "workspace-2.yml"), []byte("unrelated manifest"), 0600))
			source := "apiVersion: v2\nkind: Automation\nname: Shared review\ntriggers:\n  - uses: manual\nsteps:\n  - name: Review\n    bash: echo review\n"
			require.NoError(t, os.WriteFile(".superplane/automations/review.yml", []byte(source), 0600))
			calls := 0
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body map[string]any
				require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				bundle := body["bundle"].(map[string]any)
				assert.Equal(t, folder+"/workspace-1.yml", bundle["manifestPath"])
				files := bundle["files"].([]any)
				require.Len(t, files, 2)
				assert.Equal(t, folder+"/workspace-1.yml", files[0].(map[string]any)["path"])
				assert.Equal(t, manifest, files[0].(map[string]any)["content"])
				assert.Equal(t, ".superplane/automations/review.yml", files[1].(map[string]any)["path"])
				assert.Equal(t, source, files[1].(map[string]any)["content"])
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"coverage":"Workspace name, stages, and automations"}`)
			})
			root.SetArgs([]string{"plan", "--workspace", "example", "--root", ".", "-f", folder + "/workspace-1.yml"})
			require.NoError(t, root.Execute())
			assert.Equal(t, 1, calls)
		})
	}
}

func TestConfigurationRejectsUnsafeManifestInputs(t *testing.T) {
	for _, scenario := range []string{"manifest symlink", "parent symlink", "directory", "outside root", "reference directory", "self reference", "old stage key", "stage concurrency", "duplicate automation ID", "merged binding"} {
		t.Run(scenario, func(t *testing.T) {
			directory := t.TempDir()
			manifest := configurationManifest
			input := filepath.Join(directory, "workspace.yml")
			args := []string{"plan", "--workspace", "example", "-f", input}
			switch scenario {
			case "manifest symlink":
				target := filepath.Join(t.TempDir(), "workspace.yml")
				require.NoError(t, os.WriteFile(target, []byte(manifest), 0600))
				require.NoError(t, os.Symlink(target, input))
			case "parent symlink":
				target := t.TempDir()
				require.NoError(t, os.WriteFile(filepath.Join(target, "workspace.yml"), []byte(manifest), 0600))
				require.NoError(t, os.Symlink(target, filepath.Join(directory, "linked")))
				args = []string{"plan", "--workspace", "example", "-f", filepath.Join(directory, "linked", "workspace.yml")}
			case "directory":
				require.NoError(t, os.Mkdir(input, 0755))
			case "outside root":
				args = append(args, "--root", t.TempDir())
			case "reference directory":
				manifest = strings.Replace(manifest, "\"@superplane/implement\"", "automations/review.yml", 1)
				require.NoError(t, os.MkdirAll(filepath.Join(directory, "automations", "review.yml"), 0755))
			case "self reference":
				manifest = strings.Replace(manifest, "\"@superplane/implement\"", "./workspace.yml", 1)
			case "old stage key":
				manifest = strings.Replace(manifest, "  - id: implementation", "  - key: implementation", 1)
			case "stage concurrency":
				manifest = strings.Replace(manifest, "    run: implement", "    max_parallelism: 20\n    run: implement", 1)
			case "merged binding":
				manifest = strings.Replace(manifest, "        with:", "        binding: {<<: {resource_id: acme/app}}\n        with:", 1)
			case "duplicate automation ID":
				manifest += "  - id: backlog\n    name: Backlog\n    automations:\n      - id: implement\n        uses: '@superplane/implement'\n"
			}
			if scenario != "manifest symlink" && scenario != "parent symlink" && scenario != "directory" {
				require.NoError(t, os.WriteFile(input, []byte(manifest), 0600))
			}
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) { t.Errorf("unsafe input reached API: %s", r.URL) })
			root.SetArgs(args)
			require.Error(t, root.Execute())
		})
	}
}

func TestConfigurationReadsStdinAndFilesystemRoot(t *testing.T) {
	for _, scenario := range []string{"stdin", "filesystem root"} {
		t.Run(scenario, func(t *testing.T) {
			args := []string{"plan", "--workspace", "example", "-f", "-"}
			if scenario == "filesystem root" {
				args = []string{"plan", "--workspace", "example", "--root", "/", "-f", writeConfigurationInput(t)}
			}
			calls := 0
			root, _ := configurationCLI(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"coverage":"Workspace name, stages, and automations"}`)
			})
			root.SetIn(strings.NewReader(configurationManifest))
			root.SetArgs(args)
			require.NoError(t, root.Execute())
			assert.Equal(t, 1, calls)
		})
	}
}

func TestValidateConfigurationReportsLocalFileDiagnostics(t *testing.T) {
	for _, test := range []struct{ name, adjustment, file, field string }{
		{name: "valid file"},
		{name: "duplicate ID", adjustment: "  - id: implementation\n    name: Duplicate\n    automations: []\n", file: "main.yml", field: "stages[1].id"},
		{name: "null stage", adjustment: "  - null\n", file: "main.yml", field: "stages[1]"},
		{name: "missing reference", file: "review.yml", field: "stages.automations.uses"},
		{name: "symlink escape", file: "review.yml", field: "stages.automations.uses"},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := writeConfigurationInput(t)
			manifest := configurationManifest + test.adjustment
			if test.file == "review.yml" {
				manifest = strings.Replace(manifest, `"@superplane/implement"`, "review.yml", 1)
			}
			if test.name == "symlink escape" {
				outside := filepath.Join(t.TempDir(), "outside.yml")
				require.NoError(t, os.WriteFile(outside, []byte(customAutomationSource), 0600))
				require.NoError(t, os.Symlink(outside, filepath.Join(filepath.Dir(input), "review.yml")))
			}
			require.NoError(t, os.WriteFile(input, []byte(manifest), 0600))
			root := NewCommand(core.BindOptions{NewAPIClient: func() *openapi_client.APIClient {
				t.Fatal("offline validation constructed an API client")
				return nil
			}}, InitOptions{}, nil)
			var stdout bytes.Buffer
			root.SetOut(&stdout)
			root.SilenceUsage, root.SilenceErrors = true, true
			root.PersistentFlags().StringP("output", "o", "", "Output format")
			root.SetArgs([]string{"validate", "-f", input, "-o", "json"})
			err := root.Execute()
			var result struct {
				Valid       bool
				Diagnostics []struct {
					File, Field, Message string
					Line, Column         int
				}
			}
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
			if test.field == "" {
				require.NoError(t, err)
				require.True(t, result.Valid)
				return
			}
			require.Error(t, err)
			require.False(t, result.Valid)
			require.Len(t, result.Diagnostics, 1)
			diagnostic := result.Diagnostics[0]
			require.Equal(t, test.file, filepath.Base(diagnostic.File))
			require.Equal(t, test.field, diagnostic.Field)
			if test.name == "duplicate ID" {
				require.Positive(t, diagnostic.Line)
				require.Positive(t, diagnostic.Column)
			}
		})
	}
}

package workspaces

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type previewChange struct {
	Resource  string `json:"resource" yaml:"resource"`
	Field     string `json:"fieldPath" yaml:"fieldPath"`
	Previous  string `json:"previousValue" yaml:"previousValue"`
	Requested string `json:"requestedValue" yaml:"requestedValue"`
}

func configurationPreviewResponse(t *testing.T, changes []previewChange) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v1/factories/OSVSC/configuration:plan", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode(map[string]any{
			"coverage": configurationCoverage, "baseStateToken": "plan-token", "changes": changes,
		}))
	}
}

func TestWorkspacePlanListsEachOSVSCResourceOnce(t *testing.T) {
	changes := []previewChange{{"stages", "stages", "[]", `["backlog","implement","verify","done"]`}}
	type automation struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Uses string `json:"uses"`
	}
	stages := []struct {
		id, name    string
		automations []automation
	}{
		{"backlog", "Backlog", []automation{
			{"backlog", "Backlog", "@superplane/task-analysis"},
			{"osv-vulnerability-scan", "OSV vulnerability scan", "osv-vulnerability-scan.yml"},
		}},
		{"implement", "Implement", []automation{{"implement", "Implement", "@superplane/implement"}}},
		{"verify", "Verify", []automation{
			{"address-pr-feedback", "Address PR feedback", "@superplane/pr-discussion"},
			{"fix-pull-request-checks", "Fix pull request checks", "@superplane/pr-checks"},
			{"merge-confidence", "Merge confidence", "@superplane/merge-confidence"},
			{"review-request", "Review request", "@superplane/review-request"},
		}},
		{"done", "Done", []automation{{"pr-closure", "PR Closure", "@superplane/pr-closure"}}},
	}
	for i, stage := range stages {
		snapshot, err := json.Marshal(map[string]any{"id": stage.id, "name": stage.name, "automations": stage.automations})
		require.NoError(t, err)
		resource := "stages." + stage.id
		field := fmt.Sprintf("stages[%d]", i)
		changes = append(changes, previewChange{resource, field, "null", string(snapshot)})
		if stage.id == "done" {
			continue
		}
		for j, automation := range stage.automations {
			snapshot, err := json.Marshal(automation)
			require.NoError(t, err)
			changes = append(changes, previewChange{resource + ".automations." + automation.ID, fmt.Sprintf("%s.automations[%d]", field, j), "null", string(snapshot)})
		}
	}

	root, stdout := configurationCLI(t, configurationPreviewResponse(t, changes))
	root.SetArgs([]string{"plan", "--workspace", "OSVSC", "-f", writeConfigurationInput(t)})
	require.NoError(t, root.Execute())

	output := stdout.String()
	assert.Contains(t, output, "Workspace OSVSC")
	assert.Contains(t, output, "Plan: 12 to add, 0 to change, 0 to remove.")
	assert.Contains(t, output, "Use --diff")
	assert.NotContains(t, output, "\x1b")
	var resourceLines []string
	for _, line := range strings.Split(output, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "+ ") {
			resourceLines = append(resourceLines, strings.Join(strings.Fields(line), " "))
		}
	}
	assert.Equal(t, []string{
		"+ Backlog",
		"+ Backlog @superplane/task-analysis",
		"+ OSV vulnerability scan osv-vulnerability-scan.yml",
		"+ Implement",
		"+ Implement @superplane/implement",
		"+ Verify",
		"+ Address PR feedback @superplane/pr-discussion",
		"+ Fix pull request checks @superplane/pr-checks",
		"+ Merge confidence @superplane/merge-confidence",
		"+ Review request @superplane/review-request",
		"+ Done",
		"+ PR Closure @superplane/pr-closure",
	}, resourceLines)
}

func TestWorkspacePlanShowsMixedChanges(t *testing.T) {
	changes := []previewChange{
		{"workspace", "name", "Before", "Example workspace"},
		{"stages", "stages", `["build","verify","obsolete"]`, `["verify","implementation","build"]`},
		{"stages.verify", "stages[0].name", "Check", "Verify"},
		{"stages.verify", "stages[0].auto_advance", "true", "false"},
		{"stages.implementation", "stages[1]", "null", `{"id":"implementation","name":"Implement","automations":[{"id":"implement","name":"Implement","uses":"@superplane/implement"}]}`},
		{"stages.implementation.automations.implement", "stages[1].automations[0].stage", "verify", "implementation"},
		{"stages.implementation.automations.implement", "stages[1].automations[0].with.agent.timeout", "1h", "2h"},
		{"stages.implementation.automations.implement", "stages[1].automations[0].with.agent.max_simultaneous_runs", "5", "10"},
		{"stages.implementation.automations.implement", "stages[1].automations[0].with.agent.additional_instructions", "Run relevant repository tests.", "Run relevant repository tests.\nRecord the results in the pull request."},
		{"stages.implementation.automations.implement", "stages[1].automations[0].with.template.labels", `["old"]`, `["ops","release"]`},
		{"stages.verify.automations.notify", "stages[0].automations[0]", "null", `{"id":"notify","name":"Notify owner","uses":"notify-owner.yml","with":{"message":"First line\nSecond line","labels":["ops"]}}`},
		{"stages.verify.automations.scan", ".superplane/scan.yml", "name: Scan\nrun: before\n", "name: Scan\nrun: after\n"},
		{"stages.obsolete", "stages", `{"id":"obsolete","name":"Obsolete","auto_advance":false,"automations":null}`, "null"},
		{"stages.obsolete.automations.review", "stages.automations", `{"id":"review","name":"Review request","uses":"@superplane/review-request","with":{"agent":{"timeout":"3h"}}}`, "null"},
		{"future-resource", "future.field", "before", "after"},
	}
	for _, mode := range []string{"compact", "diff", "json", "yaml"} {
		t.Run(mode, func(t *testing.T) {
			root, stdout := configurationCLI(t, configurationPreviewResponse(t, changes))
			root.PersistentFlags().String("output", "text", "output format")
			path := writeConfigurationInput(t)
			manifest := strings.Replace(configurationManifest, "      - id: implement\n", "      - id: implement\n        name: Implement\n", 1)
			require.NoError(t, os.WriteFile(path, []byte(manifest), 0600))
			args := []string{"plan", "--workspace", "OSVSC", "-f", path}
			switch mode {
			case "diff":
				args = append(args, "--diff")
			case "json", "yaml":
				args = append(args, "--diff", "--output", mode)
			}
			root.SetArgs(args)
			require.NoError(t, root.Execute())

			output := stdout.String()
			if mode == "json" || mode == "yaml" {
				var response struct {
					Token   string          `json:"baseStateToken" yaml:"baseStateToken"`
					Changes []previewChange `json:"changes" yaml:"changes"`
				}
				if mode == "json" {
					require.NoError(t, json.Unmarshal([]byte(output), &response))
				} else {
					require.NoError(t, yaml.Unmarshal([]byte(output), &response))
				}
				assert.Equal(t, "plan-token", response.Token)
				assert.Equal(t, changes, response.Changes)
				assert.NotContains(t, output, "Workspace OSVSC")
				return
			}
			assert.Contains(t, output, "Before → Example workspace")
			assert.Contains(t, output, "build, verify, obsolete → verify, implementation, build")
			assert.Contains(t, output, "\n+ Implement\n")
			assert.Contains(t, output, "verify → implementation")
			assert.Contains(t, output, "~ Verify")
			assert.Contains(t, output, "Check → Verify")
			assert.Contains(t, output, "true → false")
			assert.Contains(t, output, "1h → 2h")
			assert.Contains(t, output, "5 → 10")
			assert.Contains(t, output, "- Review request")
			assert.Contains(t, output, "- Obsolete")
			assert.Contains(t, output, "+ Notify owner")
			assert.Contains(t, output, ".superplane/scan.yml")
			assert.Contains(t, output, "before → after")
			assert.Equal(t, 1, strings.Count(output, "\n  ~ Implement"))
			assert.Contains(t, output, "Plan: 2 to add, 5 to change, 2 to remove.")
			if mode == "compact" {
				assert.Contains(t, output, "agent.additional_instructions")
				assert.Contains(t, output, "changed")
				assert.NotContains(t, output, "Record the results")
				assert.NotContains(t, output, "Second line")
				return
			}
			assert.Contains(t, output, "agent:\n")
			assert.Contains(t, output, "~ timeout: 1h → 2h")
			assert.Contains(t, output, "- Run relevant repository tests.\n")
			assert.Contains(t, output, "+ Record the results in the pull request.\n")
			assert.Contains(t, output, "First line\n")
			assert.Contains(t, output, "Second line\n")
			assert.Contains(t, output, "timeout: 3h")
			assert.Contains(t, output, "auto_advance: false")
			assert.Contains(t, output, "- run: before")
			assert.Contains(t, output, "+ run: after")
			assert.Contains(t, output, "template:\n")
			assert.Contains(t, output, "  - ops\n")
			assert.Contains(t, output, "+ - release\n")
			assert.NotContains(t, output, "Use --diff")
		})
	}
}

func TestWorkspacePlanTerminalColorsAndConfirmation(t *testing.T) {
	changes := []previewChange{
		{"stages.verify", "stages[0]", "null", `{"id":"verify","name":"Verify"}`},
		{"stages.verify.automations.notify", "stages[0].automations[0]", "null", `{"id":"notify","name":"Notify\u001b","uses":"@superplane/review-request"}`},
		{"stages.verify.automations.deploy", "stages[0].automations[1].with.agent.timeout", "1h\r", "2h"},
		{"stages.verify.automations.review", "stages[0].automations", `{"id":"review","name":"Review request"}`, "null"},
	}
	for _, scenario := range []string{"color", "no-color", "dumb", "redirected"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("TERM", "xterm")
			t.Setenv("NO_COLOR", "")
			if scenario == "no-color" {
				t.Setenv("NO_COLOR", "1")
			}
			if scenario == "dumb" {
				t.Setenv("TERM", "dumb")
			}

			root, _ := configurationCLI(t, configurationPreviewResponse(t, changes))
			operation := "plan"
			var readOutput func() string
			if scenario == "redirected" {
				file, err := os.CreateTemp(t.TempDir(), "plan")
				require.NoError(t, err)
				defer file.Close()
				root.SetOut(file)
				readOutput = func() string {
					raw, err := os.ReadFile(file.Name())
					require.NoError(t, err)
					return string(raw)
				}
			} else {
				master, terminal, err := pty.Open()
				require.NoError(t, err)
				defer master.Close()
				defer terminal.Close()
				root.SetOut(terminal)
				readOutput = func() string {
					require.NoError(t, terminal.Close())
					raw, err := io.ReadAll(master)
					if err != nil {
						require.ErrorIs(t, err, syscall.EIO)
					}
					return string(raw)
				}
				if scenario == "color" {
					operation = "apply"
					root.SetIn(terminal)
					_, err := master.Write([]byte("\n"))
					require.NoError(t, err)
				}
			}

			root.SetArgs([]string{operation, "--workspace", "OSVSC", "-f", writeConfigurationInput(t)})
			err := root.Execute()
			if operation == "apply" {
				require.ErrorContains(t, err, "apply canceled")
			} else {
				require.NoError(t, err)
			}
			output := readOutput()
			assert.NotContains(t, output, "Notify\x1b")
			assert.NotContains(t, output, "1h\r")
			if scenario == "color" {
				assert.Contains(t, output, "\x1b[32m+")
				assert.Contains(t, output, "\x1b[33m~")
				assert.Contains(t, output, "\x1b[31m-")
				assert.Contains(t, output, "\x1b[1mVerify")
				assert.Contains(t, output, "\x1b[1m2 to add")
				assert.Contains(t, output, "\x1b[2m@superplane/review-request")
				assert.Contains(t, output, "Apply these changes? [y/N]:")
			} else {
				assert.NotContains(t, output, "\x1b")
				assert.Contains(t, output, "+ Notify")
			}
		})
	}
}

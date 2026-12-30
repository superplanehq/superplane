package automationspec_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automationspec"
)

func TestReviewAutomation(t *testing.T) {
	source, err := os.ReadFile("../../.superplane/automations/review-pull-request.yaml")
	require.NoError(t, err)
	document, err := automationspec.Parse(string(source))
	require.NoError(t, err)
	inputs, inputErr := document.ResolveInputs(nil)
	require.Nil(t, inputErr)

	dir := t.TempDir()
	for _, folder := range []string{"review", "superplane_mcp"} {
		require.NoError(t, os.CopyFS(dir+"/"+folder, os.DirFS("../components/runner/"+folder)))
	}
	for _, file := range []string{"task_cli.js", "runner_credentials.js"} {
		data, err := os.ReadFile("../components/runner/" + file)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(dir+"/"+file, data, 0600))
	}
	require.True(t, document.PublishReviewCheck)
	require.Zero(t, document.MaxSimultaneousRuns)
	require.Equal(t, "P2", inputs["minimum_severity"])
	require.Len(t, document.Steps, 3)
	require.Contains(t, document.Steps[0].Prompt, "start_review_collection")
	require.Contains(t, document.Steps[1].Prompt, "start_review_verification")
	require.Equal(t, "superplane task review publish", document.Steps[2].Bash)
	data, err := json.Marshal(document.Steps)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dir+"/steps.json", data, 0o600))
	fixture, err := os.ReadFile("testdata/review_automation.mjs")
	require.NoError(t, err)
	cmd := exec.Command("node", "--input-type=module", "-e", string(fixture), "review", dir)
	cmd.Env = append(os.Environ(), "REVIEW_MIN_SEVERITY="+inputs["minimum_severity"])
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestReviewPromptRejectsUnknownInputAfterLiteralBraces(t *testing.T) {
	_, err := automationspec.Parse(`apiVersion: v2
kind: Automation
name: Check rules
publish_review_check: true
inputs:
  severity: {type: string, default: P2}
agent: {enable_reviewer: true}
triggers:
  - uses: pull_request_updated
  - uses: manual
    run_context: [task]
steps:
  - name: Check
    prompt: 'Check {{ at {{ inputs.missing }}.'
`)
	require.ErrorContains(t, err, "Declare the input \"missing\"")
}

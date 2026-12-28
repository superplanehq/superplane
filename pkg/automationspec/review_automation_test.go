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
	require.NoError(t, os.CopyFS(dir+"/review", os.DirFS("../components/runner/review")))
	var commands []string
	for _, step := range document.Steps {
		require.NotEmpty(t, step.Bash)
		commands = append(commands, automationspec.BindInputText(step.Bash, inputs, func(s string) string { return s }))
	}
	data, err := json.Marshal(commands)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(dir+"/commands.json", data, 0o600))
	fixture, err := os.ReadFile("testdata/review_automation.mjs")
	require.NoError(t, err)
	cmd := exec.Command("node", "--input-type=module", "-e", string(fixture), "review", dir)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

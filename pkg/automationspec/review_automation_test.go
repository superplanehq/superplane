package automationspec_test

import (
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
	for _, strategy := range []string{"classic", "indexed"} {
		t.Run(strategy, func(t *testing.T) {
			testReviewAutomation(t, document, strategy)
		})
	}
}

func testReviewAutomation(t *testing.T, document *automationspec.Document, strategy string) {
	t.Helper()
	supplied := map[string]any{"strategy": strategy}
	if strategy == "indexed" {
		supplied["diagnostic_app_id"] = 73
	}
	inputs, inputErr := document.ResolveInputs(supplied)
	require.Nil(t, inputErr)

	dir := t.TempDir()
	script := automationspec.BindInputText(document.Steps[0].JavaScript, inputs, func(s string) string { return s })
	require.NoError(t, os.WriteFile(dir+"/review.mjs", []byte(script), 0o600))
	other := "indexed"
	if strategy == "indexed" {
		other = "classic"
	}
	otherInputs, inputErr := document.ResolveInputs(map[string]any{"strategy": other})
	require.Nil(t, inputErr)
	otherScript := automationspec.BindInputText(document.Steps[0].JavaScript, otherInputs, func(s string) string { return s })
	require.NoError(t, os.WriteFile(dir+"/other.mjs", []byte(otherScript), 0o600))
	fixture, err := os.ReadFile("testdata/review_automation.mjs")
	require.NoError(t, err)
	cmd := exec.Command("node", "--input-type=module", "-e", string(fixture), "review", dir, strategy)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
}

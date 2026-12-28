package factories

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/runners/agent"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
)

func TestAutomationJavaScriptInputsSurviveDispatch(t *testing.T) {
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
	source, err := automationspec.Parse(`apiVersion: v2
kind: Automation
name: Read input
inputs: {title: {type: string}}
triggers:
  - uses: manual
steps:
  - name: Read
    javascript: |
      import assert from "node:assert/strict";
      assert.equal('{{ inputs.title }}', process.env.EXPECTED_INPUT);
      assert.equal("{{ inputs.title }}", process.env.EXPECTED_INPUT);
      assert.equal(` + "`{{ inputs.title }}`" + `, process.env.EXPECTED_INPUT);
`)
	require.NoError(t, err)
	value := "O'Reilly \"quoted\" C:\\reports\\new\nnext\rline\t\a` ${process.exit(17)} {{ root().data }} }} \u2028"
	inputs, inputErr := source.ResolveInputs(map[string]any{"title": value})
	require.Nil(t, inputErr)
	settings, err := automationCanvasSettings("verify", source, &intakeAgent{}, inputs)
	require.NoError(t, err)
	configuration := map[string]any{}
	setCustomAutomationSteps(configuration, settings.Steps)
	resolved, err := contexts.NewNodeConfigurationBuilder(nil, uuid.Nil).Build(configuration)
	require.NoError(t, err)
	var spec struct{ Steps []runner.AgentStep }
	decoder, err := runner.NewSpecDecoder(&spec)
	require.NoError(t, err)
	require.NoError(t, decoder.Decode(resolved))
	commands, files := runner.BuildAgentTask(runner.AgentTaskInput{RunScriptName: "run.js", Steps: spec.Steps})
	work := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	exit, output, err := (&agent.HostExecutor{TaskWorkDir: work}).Execute(ctx, &api.TaskPayload{
		ID: "javascript-input", Commands: commands[1:], Files: files,
		Environment: []runner.TaskEnvironmentVariable{{Name: "EXPECTED_INPUT", Value: value}},
	}, nil, filepath.Join(work, "result.json"))
	require.NoError(t, err, output)
	require.Zero(t, exit, output)
}

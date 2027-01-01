package public

import (
	"testing"

	"github.com/stretchr/testify/assert"

	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
)

func TestAssistantToolsWithoutTheTaskChatFeatureHaveNoActions(t *testing.T) {
	all := runneraction.AllowedRunnerTools(runneraction.RunnerFlowAssistant, runneraction.ScopesForFlow(runneraction.RunnerFlowAssistant))
	assert.Subset(t, all, taskChatActionTools)

	off := withoutDisabledTaskChatActions(append([]string{}, all...), false)
	for _, name := range taskChatActionTools {
		assert.NotContains(t, off, name)
	}
	assert.Contains(t, off, "ask_user")
	assert.Equal(t, all, withoutDisabledTaskChatActions(append([]string{}, all...), true))
}

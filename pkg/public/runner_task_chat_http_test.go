package public

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/models"
)

func TestSearchTaskChatRejectsABadTime(t *testing.T) {
	server := &Server{}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/runner/task-chat/search?before=yesterday", nil)
	response := httptest.NewRecorder()
	server.handleRunnerTaskChatSearch(response, request)
	assert.Equal(t, http.StatusBadRequest, response.Code)
	assert.Contains(t, response.Body.String(), "before is not a time")
}

func TestWriteTaskChatActionErrorUses400ForABadRevision(t *testing.T) {
	response := httptest.NewRecorder()
	writeTaskChatActionError(response, models.ErrTaskChatRevision)
	assert.Equal(t, http.StatusBadRequest, response.Code)

	response = httptest.NewRecorder()
	writeTaskChatActionError(response, models.ErrTaskChatRequestConflict)
	assert.Equal(t, http.StatusBadRequest, response.Code)
}

func TestRequireAssistantFlowRejectsATaskRun(t *testing.T) {
	response := httptest.NewRecorder()
	ok := (&Server{}).requireAssistantFlow(response, &runneraction.RunnerScope{Flow: runneraction.RunnerFlowTask})
	require.False(t, ok)
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Contains(t, response.Body.String(), "This run cannot use this tool")
}

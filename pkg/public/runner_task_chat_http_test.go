package public

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestPlanningRunListsAutomationsThenAsksWithThatID(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	app, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runneraction.AttachRunnerEnv(ctx, nil, 60))
	require.NotEmpty(t, token)

	listed := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task-chat/automations", "")
	require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())
	assert.Contains(t, listed.Body.String(), app.ID.String())

	asked := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/ask",
		`{"questions":[{"prompt":"Start implementation?","options":[{"label":"Start implementation","action":{"type":"start_automation","automation":"`+app.ID.String()+`"}}]}]}`)
	require.Equal(t, http.StatusOK, asked.Code, asked.Body.String())

	db := database.DB(t.Context())
	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	messages, err := chat.ListMessages(db, 10)
	require.NoError(t, err)
	require.NotEmpty(t, messages)
	assert.Contains(t, string(messages[0].Data), app.ID.String())
	assert.Contains(t, string(messages[0].Data), "start_automation")
}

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
	assert.Equal(t, http.StatusConflict, response.Code)
}

func TestWriteTaskChatActionErrorMapsGRPCStatus(t *testing.T) {
	cases := []struct {
		code int
		err  error
	}{
		{http.StatusBadRequest, status.Error(codes.InvalidArgument, "The instructions are too long.")},
		{http.StatusConflict, status.Error(codes.FailedPrecondition, "This automation does not start from the task chat.")},
		{http.StatusNotFound, status.Error(codes.NotFound, "missing")},
		{http.StatusForbidden, status.Error(codes.PermissionDenied, "no")},
	}
	for _, item := range cases {
		response := httptest.NewRecorder()
		writeTaskChatActionError(response, item.err)
		assert.Equal(t, item.code, response.Code)
	}
}

func TestWriteTaskChatActionErrorMapsClosedAndBusy(t *testing.T) {
	response := httptest.NewRecorder()
	writeTaskChatActionError(response, models.ErrTaskChatActionClosed)
	assert.Equal(t, http.StatusConflict, response.Code)
	assert.NotContains(t, response.Body.String(), "SQLSTATE")

	response = httptest.NewRecorder()
	writeTaskChatActionError(response, models.ErrTaskChatChoiceRequired)
	assert.Equal(t, http.StatusBadRequest, response.Code)

	response = httptest.NewRecorder()
	writeTaskChatActionError(response, &pgconn.PgError{Code: "55P03", Message: "could not obtain lock SQLSTATE 55P03"})
	assert.Equal(t, http.StatusConflict, response.Code)
	assert.Contains(t, response.Body.String(), "The task is busy. Try again.")
	assert.NotContains(t, response.Body.String(), "SQLSTATE")
}

func TestRequireAssistantFlowRejectsATaskRun(t *testing.T) {
	response := httptest.NewRecorder()
	ok := (&Server{}).requireAssistantFlow(response, &runneraction.RunnerScope{Flow: runneraction.RunnerFlowTask})
	require.False(t, ok)
	assert.Equal(t, http.StatusForbidden, response.Code)
	assert.Contains(t, response.Body.String(), "This run cannot use this tool")
}

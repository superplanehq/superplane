package public

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	eebilling "github.com/superplanehq/superplane/ee/billing"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/blob/filesystem"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/datatypes"
)

type failingResponseWriter struct {
	header http.Header
}

func (w *failingResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *failingResponseWriter) WriteHeader(int) {}

func (w *failingResponseWriter) Write([]byte) (int, error) {
	return 0, errors.New("dropped")
}

func TestTaskChatWaitRedeliversWhenTheWriteFails(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("BASE_URL", "http://files.test")
	t.Setenv("BLOB_STORAGE_SIGNING_KEY", "test")
	store, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	previousStore := blob.Current()
	blob.SetCurrent(store)
	t.Cleanup(func() { blob.SetCurrent(previousStore) })
	signer := jwt.NewSigner("test")
	server := newRunnerArtifactTestServer(t, r, signer)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Redeliver", "", &r.User, nil, nil)
	require.NoError(t, err)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "assistant", Type: models.NodeTypeComponent}}, nil)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "assistant", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Update("canvas_run_id", run.ID).Error)
	message, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, AuthorUserID: &r.User,
	})
	require.NoError(t, err)
	file, err := models.CreatePendingFile(db, models.CreateFileParams{
		OrganizationID: r.Organization.ID, FactoryID: factory.ID, WorkOrderID: order.ID,
		Scope: blob.ScopeTask, Filename: "recording.mp4", ContentType: "video/mp4", CreatedByID: r.User,
	})
	require.NoError(t, err)
	require.NoError(t, file.MarkReady(db, 100, ""))
	require.NoError(t, chat.AddAttachment(db, message.ID, file.ID, file.Filename, file.ContentType))
	token, err := runneraction.MintTaskChatToken(signer, runneraction.TaskChatScope{
		OrganizationID: r.Organization.ID,
		FactoryID:      factory.ID,
		ChatID:         chat.ID,
		CanvasRunID:    run.ID,
	}, time.Minute)
	require.NoError(t, err)

	request := httptest.NewRequest(http.MethodGet, "/api/v1/runner/task-chats/wait", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	server.handleRunnerTaskChatWait(&failingResponseWriter{}, request)

	pending, err := chat.ListMessages(db, 10)
	require.NoError(t, err)
	require.NotEmpty(t, pending)
	assert.False(t, pending[len(pending)-1].Delivered)

	again := httptest.NewRequest(http.MethodGet, "/api/v1/runner/task-chats/wait", nil)
	again.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	server.handleRunnerTaskChatWait(response, again)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var turn struct {
		Files []runneraction.AttachmentManifestFile `json:"files"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &turn))
	require.Len(t, turn.Files, 1)
	assert.Equal(t, file.ID.String(), turn.Files[0].ID)
	assert.Equal(t, "video", turn.Files[0].Kind)
	assert.Contains(t, turn.Files[0].URL, "sp_file=1")

	pending, err = chat.ListMessages(db, 10)
	require.NoError(t, err)
	assert.True(t, pending[len(pending)-1].Delivered)
	opening, err := runneraction.MintDispatchForRun(core.ExecutionContext{RunID: run.ID, NodeID: "assistant"}, 60, nil)
	require.NoError(t, err)
	require.Len(t, opening.Attachments, 1)
	assert.Equal(t, file.ID.String(), opening.Attachments[0].ID)
}

func TestStopTaskChatSkipsBilling(t *testing.T) {
	t.Cleanup(billing.Bind(eebilling.New(polar.NewRuntime())))
	r := support.Setup(t)
	db := database.DB(t.Context())
	plan := billingmodels.BillingPlan{
		Key: "task_chat_" + uuid.NewString()[:8], Name: "Card required", Category: "paid",
		Visibility: "private", CreditFrequency: "none", CreditExpiration: "never",
	}
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	_, err := billingmodels.SetAdminOrganizationPlan(db, r.Organization.ID, plan.Key, nil)
	require.NoError(t, err)
	plan.RequirePaymentMethod = true
	require.NoError(t, billingmodels.SaveBillingPlan(db, &plan))
	polarServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[],"pagination":{"max_page":1}}`))
	}))
	t.Cleanup(polarServer.Close)
	t.Setenv("POLAR_ACCESS_TOKEN", "test")
	t.Setenv("POLAR_API_BASE_URL", polarServer.URL)
	t.Setenv("JWT_SECRET", "test")

	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	signer := jwt.NewSigner("test")
	server := newRunnerArtifactTestServer(t, r, signer)
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Updates(map[string]any{
		"canvas_id": ctx.WorkflowID, "canvas_run_id": ctx.RunID, "state": models.TaskChatStateRunning,
	}).Error)
	token := runnerTokenFrom(runneraction.AttachRunnerEnv(ctx, []runneraction.TaskEnvironmentVariable{{
		Name: runneraction.EnvSuperplaneTaskChatID, Value: chat.ID.String(),
	}}, 60))
	require.NotEmpty(t, token)
	message, err := chat.AppendMessage(db, models.TaskChatMessageInput{
		Kind: models.TaskChatMessageUser, Text: "Stop the run", AuthorUserID: &r.User,
	})
	require.NoError(t, err)
	waited, err := chat.BeginWait(db)
	require.NoError(t, err)
	require.Equal(t, message.ID, waited.ID)
	body := `{"intent":"explicit","origin_message_id":"` + message.ID.String() + `"`

	started := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start", body+`,"automation":"`+uuid.NewString()+`"}`)
	assert.Equal(t, http.StatusPaymentRequired, started.Code, started.Body.String())
	assert.Contains(t, started.Body.String(), "A payment method is required")

	stopped := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/stop", body+`,"run_id":"`+uuid.NewString()+`"}`)
	assert.NotEqual(t, http.StatusPaymentRequired, stopped.Code, stopped.Body.String())
	assert.NotContains(t, stopped.Body.String(), "payment method")
}

func TestTaskChatStartDisambiguatesAutomationReferences(t *testing.T) {
	t.Setenv(billing.BillingEnabledEnv, "no")
	t.Setenv("JWT_SECRET", "test")
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	db := database.DB(t.Context())
	manifestCanvas, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Plan", "start")
	legacyCanvas, legacyEntry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Build", "start")
	dispatch, err := order.LatestLineDispatch(db)
	require.NoError(t, err)
	line, err := factory.FindLine(db, dispatch.LineID)
	require.NoError(t, err)
	require.NoError(t, line.UpdateConfiguration(db, nil, []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: manifestCanvas.ID, Entrypoint: entry},
		{Type: models.FactoryLineStepTypeRunApp, AppID: legacyCanvas.ID, Entrypoint: legacyEntry},
	}, nil, nil))
	binding := models.FactoryConfigurationAutomation{OrganizationID: factory.OrganizationID, FactoryID: factory.ID,
		LineID: line.ID, StageKey: "backlog", ManifestID: legacyCanvas.ID.String(), CanvasID: manifestCanvas.ID}
	require.NoError(t, binding.Save(db))
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Updates(map[string]any{
		"canvas_id": ctx.WorkflowID, "canvas_run_id": ctx.RunID, "state": models.TaskChatStateRunning,
	}).Error)
	message, err := chat.AppendMessage(db, models.TaskChatMessageInput{Kind: models.TaskChatMessageUser, Text: "Plan the changes", AuthorUserID: &r.User})
	require.NoError(t, err)
	_, err = chat.BeginWait(db)
	require.NoError(t, err)
	const credential = "opaque-action-instructions-credential"
	token := verifiedTaskChatTestToken(t, r, ctx, []runneraction.TaskEnvironmentVariable{{
		Name: runneraction.EnvSuperplaneTaskChatID, Value: chat.ID.String(),
	}}, credential)
	require.NotEmpty(t, token)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	listed := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task-chat/automations", "")
	require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())
	var catalog struct {
		Automations []struct {
			CanvasID   string  `json:"canvas_id"`
			ManifestID *string `json:"manifest_id"`
		} `json:"automations"`
	}
	require.NoError(t, json.Unmarshal(listed.Body.Bytes(), &catalog))
	manifestIDs := make(map[string]*string)
	for _, automation := range catalog.Automations {
		manifestIDs[automation.CanvasID] = automation.ManifestID
	}
	require.Contains(t, manifestIDs, legacyCanvas.ID.String())
	assert.Nil(t, manifestIDs[legacyCanvas.ID.String()])
	require.NotNil(t, manifestIDs[manifestCanvas.ID.String()])
	assert.Equal(t, legacyCanvas.ID.String(), *manifestIDs[manifestCanvas.ID.String()])
	for field, expected := range map[string]uuid.UUID{"automation": manifestCanvas.ID, "canvas_id": legacyCanvas.ID, "manifest_id": manifestCanvas.ID} {
		body := `{"intent":"inferred","origin_message_id":"` + message.ID.String() + `","request_id":"` + field + `","` + field + `":"` + legacyCanvas.ID.String() + `"}`
		response := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start", body)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var request models.TaskChatRunRequest
		require.NoError(t, db.Where("chat_id = ? AND request_id = ?", chat.ID, field).Take(&request).Error)
		require.NotNil(t, request.CanvasID)
		assert.Equal(t, expected, *request.CanvasID, field)
	}
	redactedStart := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start",
		`{"intent":"inferred","origin_message_id":"`+message.ID.String()+`","request_id":"redact","canvas_id":"`+legacyCanvas.ID.String()+`","instructions":"Use `+credential+`"}`)
	require.Equal(t, http.StatusOK, redactedStart.Code, redactedStart.Body.String())
	var cardResult struct {
		CardID uuid.UUID `json:"card_id"`
	}
	require.NoError(t, json.Unmarshal(redactedStart.Body.Bytes(), &cardResult))
	card, err := chat.FindMessage(db, cardResult.CardID)
	require.NoError(t, err)
	assert.Contains(t, string(card.Data), "Use [REDACTED]")
	assert.NotContains(t, string(card.Data), credential)
	alias := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start",
		`{"intent":"inferred","origin_message_id":"`+message.ID.String()+`","request_id":"automation","canvas_id":"`+manifestCanvas.ID.String()+`"}`)
	assert.Equal(t, http.StatusOK, alias.Code, alias.Body.String())
	// A legacy direct-canvas request must not replay as a manifest bound to a different canvas.
	canvasHash := models.TaskChatRunRequestHash("canvas\x00"+legacyCanvas.ID.String(), "", "", models.TaskChatActionIntentInferred)
	require.NoError(t, db.Model(&models.TaskChatRunRequest{}).Where("chat_id = ? AND request_id = ?", chat.ID, "canvas_id").Update("payload_hash", canvasHash).Error)
	ambiguous := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start",
		`{"intent":"inferred","origin_message_id":"`+message.ID.String()+`","request_id":"canvas_id","manifest_id":"`+legacyCanvas.ID.String()+`"}`)
	assert.Equal(t, http.StatusConflict, ambiguous.Code, ambiguous.Body.String())

	manifestStart := `{"intent":"inferred","origin_message_id":"` + message.ID.String() + `","request_id":"manifest_id","manifest_id":"` + legacyCanvas.ID.String() + `"}`
	before := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start", manifestStart)
	require.Equal(t, http.StatusOK, before.Code, before.Body.String())
	require.NoError(t, db.Delete(&binding).Error)
	after := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start", manifestStart)
	require.Equal(t, http.StatusOK, after.Code, after.Body.String())
	assert.JSONEq(t, before.Body.String(), after.Body.String())

	// The legacy selector now resolves to the unbound canvas. It is not an exact replay.
	alternate := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start",
		`{"intent":"inferred","origin_message_id":"`+message.ID.String()+`","request_id":"manifest_id","automation":"`+legacyCanvas.ID.String()+`"}`)
	assert.Equal(t, http.StatusConflict, alternate.Code, alternate.Body.String())

	for _, tc := range []struct{ selector, ref string }{
		{"automation", "plan-changes"},
		{"manifest_id", "plan-changes"},
		{"manifest_id", legacyCanvas.ID.String()},
	} {
		binding.ManifestID = tc.ref
		binding.CanvasID = manifestCanvas.ID
		require.NoError(t, binding.Save(db))
		requestID := "old-" + tc.selector + "-" + tc.ref
		body := `{"intent":"inferred","origin_message_id":"` + message.ID.String() + `","request_id":"` + requestID + `","` + tc.selector + `":"` + tc.ref + `"}`
		original := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start", body)
		require.Equal(t, http.StatusOK, original.Code, original.Body.String())
		// The old writer stored the reference but hashed only its resolved canvas.
		hash := models.TaskChatRunRequestHash("canvas\x00"+manifestCanvas.ID.String(), "", "", models.TaskChatActionIntentInferred)
		require.NoError(t, db.Model(&models.TaskChatRunRequest{}).Where("chat_id = ? AND request_id = ?", chat.ID, requestID).Update("payload_hash", hash).Error)
		require.NoError(t, db.Delete(&binding).Error)
		binding.CanvasID = legacyCanvas.ID
		require.NoError(t, binding.Save(db))
		remapped := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start", body)
		assert.Equal(t, http.StatusOK, remapped.Code, remapped.Body.String())
		assert.JSONEq(t, original.Body.String(), remapped.Body.String())
		changed := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start", body[:len(body)-1]+`,"instructions":"different"}`)
		assert.Equal(t, http.StatusConflict, changed.Code, changed.Body.String())
		require.NoError(t, db.Delete(&binding).Error)
		removed := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/start", body)
		assert.Equal(t, http.StatusOK, removed.Code, removed.Body.String())
		assert.JSONEq(t, original.Body.String(), removed.Body.String())
	}
}

func TestPlanningRunListsAutomationsThenAsksWithThatID(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Implement", "start")
	// The task is on another line, so the app must accept a task event.
	require.NoError(t, database.DB(t.Context()).Model(&models.CanvasNode{}).Where("workflow_id = ? AND node_id = ?", app.ID, entry).
		Update("ref", datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "onWorkOrder"}})).Error)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	const credential = "opaque-example-credential-for-the-test"
	token := verifiedTaskChatTestToken(t, r, ctx, nil, credential)
	require.NotEmpty(t, token)

	listed := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task-chat/automations", "")
	require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())
	assert.Contains(t, listed.Body.String(), app.ID.String())

	db := database.DB(t.Context())
	blocked, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Feedback", "start")
	refused := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/ask",
		`{"questions":[{"prompt":"Start?","options":[{"label":"Start","action":{"type":"start_automation","automation":"`+blocked.ID.String()+`"}}]}]}`)
	require.Equal(t, http.StatusConflict, refused.Code, refused.Body.String())
	assert.Contains(t, refused.Body.String(), "starts from other events")
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	request, _, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "ask-actor", PayloadHash: "hash", Status: "accepted", ActingUserID: &r.User,
	})
	require.NoError(t, err)
	require.NoError(t, request.BindRun(db, ctx.RunID, "accepted", nil))

	var notice messages.FactoryWorkOrderNotificationMessage
	restore := messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		notice = message
		return nil
	})
	t.Cleanup(restore)
	asked := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/ask",
		`{"questions":[{"prompt":"Start implementation?","options":[{"label":"Start implementation","action":{"type":"start_automation","automation":"`+app.ID.String()+`","instructions":"Use `+credential+`","revision":{"branch":"work-branch"}}}]}]}`)
	require.Equal(t, http.StatusOK, asked.Code, asked.Body.String())
	assert.Equal(t, factoryevents.EventTypeOrderAgentQuestion, notice.EventType)
	assert.Equal(t, "Start implementation?", notice.QuestionPrompt)
	assert.Equal(t, order.ID.String(), notice.OrderID)
	assert.Equal(t, r.User.String(), notice.SessionStarterUserID)

	chat, err = models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	messages, err := chat.ListMessages(db, 10)
	require.NoError(t, err)
	require.NotEmpty(t, messages)
	assert.Contains(t, string(messages[0].Data), app.ID.String())
	assert.Contains(t, string(messages[0].Data), "start_automation")
	assert.Contains(t, string(messages[0].Data), "work-branch")
	assert.Contains(t, string(messages[0].Data), "[REDACTED]")
	assert.NotContains(t, string(messages[0].Data), credential)
}

func TestAgentQuestionUsesTheFirstAssigneeWhenTheRunHasNoActor(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := verifiedTaskChatTestToken(t, r, ctx, nil, "")
	_, err := order.AddAssignee(database.DB(t.Context()), r.User, r.User)
	require.NoError(t, err)

	var notice messages.FactoryWorkOrderNotificationMessage
	restore := messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		notice = message
		return nil
	})
	t.Cleanup(restore)
	asked := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/ask", `{"questions":[{"prompt":"Who owns this?","options":[{"label":"Me"}]}]}`)
	require.Equal(t, http.StatusOK, asked.Code, asked.Body.String())
	assert.Equal(t, r.User.String(), notice.SessionStarterUserID)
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
	writeTaskChatActionError(response, models.ErrFactoryWorkOrderLineDispatchActive)
	assert.Equal(t, http.StatusConflict, response.Code)
	response = httptest.NewRecorder()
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

func TestRunnerChatTextHidesTheRunnerToken(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := verifiedTaskChatTestToken(t, r, ctx, nil, "")
	require.NotEmpty(t, token)
	scope, err := runneraction.ParseRunnerToken(jwt.NewSigner("test"), token)
	require.NoError(t, err)
	db := database.DB(t.Context())
	lifecycle := models.RunnerTaskLogLifecycle{TaskID: scope.RunnerTaskID}
	require.NoError(t, db.Delete(&lifecycle).Error)
	denied := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/messages",
		`{"text":"Do not store this progress note"}`)
	require.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())
	lifecycle.State = models.RunnerTaskLogStateActive
	lifecycle.ActiveStore = "fs"
	require.NoError(t, db.Create(&lifecycle).Error)

	posted := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/messages",
		`{"text":"The token is `+token+`."}`)
	require.Equal(t, http.StatusOK, posted.Code, posted.Body.String())
	asked := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/ask",
		`{"questions":[{"prompt":"Use `+token+`?","options":[{"label":"Yes `+token+`"}],"recommended_option":"Yes `+token+`"}]}`)
	require.Equal(t, http.StatusOK, asked.Code, asked.Body.String())

	chat, err := models.FindTaskChatByWorkOrder(db, order.ID)
	require.NoError(t, err)
	stored, err := chat.ListMessages(db, 10)
	require.NoError(t, err)
	require.Len(t, stored, 2)
	for _, message := range stored {
		assert.NotContains(t, message.Text, token)
		assert.NotContains(t, string(message.Data), token)
	}
	assert.Contains(t, stored[0].Text+stored[1].Text, "[REDACTED]")
}

func TestCodexAssistantCanPublishAfterCredentialCoverage(t *testing.T) {
	r := support.Setup(t)
	support.EnableTaskChat(t, r)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	db := database.DB(t.Context())
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	require.NoError(t, db.Model(chat).Updates(map[string]any{
		"canvas_id": ctx.WorkflowID, "canvas_run_id": ctx.RunID, "state": models.TaskChatStateRunning,
	}).Error)
	signer := jwt.NewSigner("test")
	server := newRunnerArtifactTestServer(t, r, signer)
	spec := api.TaskPayload{IsolateRefinementEnv: true, Environment: []api.EnvironmentVariable{
		{Name: runneraction.EnvCodexSubscriptionToken, Value: "opaque-delivery-credential"},
	}}
	env := []runneraction.TaskEnvironmentVariable{{Name: runneraction.EnvSuperplaneTaskChatID, Value: chat.ID.String()}}
	token := bindPublicationTask(t, r, runnerTokenFrom(runneraction.AttachRunnerEnv(ctx, env, 60)), spec)
	scope, err := runneraction.ParseRunnerToken(signer, token)
	require.NoError(t, err)
	const credential = "opaque-provider-credential"
	post := func() *httptest.ResponseRecorder {
		return runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/messages", `{"text":"Working `+credential+`"}`)
	}
	require.Equal(t, http.StatusForbidden, post().Code)
	require.NoError(t, server.recordCodexIssuedCredentials(t.Context(), &runneraction.CodexSubscriptionScope{
		TaskID: scope.RunnerTaskID, OrganizationID: factory.OrganizationID, FactoryID: factory.ID, Refinement: true,
	}, []string{credential}, ""))
	response := post()
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	response = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task-chat/ask",
		`{"questions":[{"prompt":"Use `+credential+`?","options":[{"label":"Yes"}]}]}`)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	stored, err := chat.ListMessages(db, 10)
	require.NoError(t, err)
	require.Len(t, stored, 2)
	for _, message := range stored {
		assert.Contains(t, message.Text, "[REDACTED]")
		assert.NotContains(t, message.Text, credential)
	}
}

func verifiedTaskChatTestToken(t *testing.T, r *support.ResourceRegistry, ctx core.ExecutionContext, environment []runneraction.TaskEnvironmentVariable, credential string) string {
	t.Helper()
	payload := api.TaskPayload{}
	if credential != "" {
		payload.Environment = []api.EnvironmentVariable{{Name: "TEST_API_KEY", Value: credential}}
	}
	return bindPublicationTask(t, r, runnerTokenFrom(runneraction.AttachRunnerEnv(ctx, environment, 60)), payload)
}

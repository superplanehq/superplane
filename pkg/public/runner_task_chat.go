package public

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/blob"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func (s *Server) taskChatDeps() factoryactions.IntakeDependencies {
	return factoryactions.IntakeDependencies{
		Registry:       s.registry,
		Encryptor:      s.encryptor,
		AuthService:    s.authService,
		WebhookBaseURL: s.WebhooksBaseURL,
	}
}

// taskChatRedactor removes the task credentials from agent chat text. When the
// server cannot read the task payload, it still removes the runner token and
// common credential forms. A chat reply must not fail on this check.
func (s *Server) taskChatRedactor(r *http.Request, scope *runneraction.RunnerScope) func(string) string {
	if redact := s.loadRunnerRedactor(r, scope, runnerPublication); redact != nil {
		return redact
	}
	return runneraction.NewOutputRedactor(api.TaskPayload{}, bearerToken(r.Header.Get("Authorization")))
}

func redactTaskChatQuestions(questions []models.TaskChatQuestionInput, redact func(string) string) error {
	for i := range questions {
		question := &questions[i]
		question.Prompt = redact(question.Prompt)
		question.RecommendedOption = redact(question.RecommendedOption)
		for j := range question.Options {
			option := &question.Options[j]
			option.Label = redact(option.Label)
			if option.Action != nil {
				option.Action.Instructions = redact(option.Action.Instructions)
				if redact(option.Action.Automation) != option.Action.Automation {
					return models.ErrTaskChatQuestionInvalid
				}
				if err := validateTaskChatRevisionRedaction(option.Action.Revision, redact); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Reject a credential in a revision instead of changing which ref will run.
func validateTaskChatRevisionRedaction(revision datatypes.JSON, redact func(string) string) error {
	text, err := models.TaskChatRevisionText(revision)
	if err != nil {
		return err
	}
	if redact(text) != text {
		return models.ErrTaskChatRevision
	}
	return nil
}

func (s *Server) handleRunnerTaskChatAutomations(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeTasksRead)
	if !ok {
		return
	}
	db := database.DB(r.Context())
	factoryModel, order, ok := s.taskChatOrder(w, db, scope)
	if !ok {
		return
	}
	views, err := factoryactions.ListTaskChatAutomations(db, factoryModel, order)
	if err != nil {
		http.Error(w, "Could not list automations", http.StatusInternalServerError)
		return
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{"automations": views})
}

func (s *Server) handleRunnerTaskChatStart(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChatAct)
	if !ok || !s.requireAssistantFlow(w, scope) {
		return
	}
	var body struct {
		Automation      string          `json:"automation"`
		ManifestID      string          `json:"manifest_id"`
		CanvasID        string          `json:"canvas_id"`
		Instructions    string          `json:"instructions"`
		RequestID       string          `json:"request_id"`
		Intent          string          `json:"intent"`
		OriginMessageID string          `json:"origin_message_id"`
		Revision        json.RawMessage `json:"revision"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}
	if body.Intent != models.TaskChatActionIntentExplicit && body.Intent != models.TaskChatActionIntentInferred {
		http.Error(w, "intent must be explicit or inferred", http.StatusBadRequest)
		return
	}
	selection, err := taskChatStartSelection(body.Automation, body.ManifestID, body.CanvasID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	db := database.DB(r.Context())
	factoryModel, order, originID, actor, ok := s.taskChatActingUser(w, r, db, scope, body.OriginMessageID, "work_orders", "update")
	if !ok {
		return
	}
	if !writeTaskChatBilling(w, db, scope.OrganizationID) {
		return
	}
	redact, ok := s.requireRunnerPublicationRedactor(w, r, scope)
	if !ok {
		return
	}
	if redact(body.RequestID) != body.RequestID || redact(body.Automation) != body.Automation || redact(body.ManifestID) != body.ManifestID {
		http.Error(w, "Invalid request or automation ID", http.StatusBadRequest)
		return
	}
	if err := validateTaskChatRevisionRedaction(datatypes.JSON(body.Revision), redact); err != nil {
		writeTaskChatActionError(w, err)
		return
	}
	body.Instructions = redact(body.Instructions)
	var effects *factoryactions.TaskChatEffects
	var result map[string]any
	err = db.Transaction(func(tx *gorm.DB) error {
		var startErr error
		result, effects, startErr = factoryactions.StartTaskChatAutomationFromRunner(r.Context(), s.taskChatDeps(), tx, factoryModel, order, factoryactions.RunnerTaskChatStart{
			Automation:   selection.Automation,
			ManifestID:   selection.ManifestID,
			CanvasID:     selection.CanvasID,
			Instructions: body.Instructions,
			RequestID:    body.RequestID,
			Intent:       body.Intent,
			OriginID:     originID,
			Revision:     datatypes.JSON(body.Revision),
			Actor:        actor,
		})
		return startErr
	})
	if err != nil {
		writeTaskChatActionError(w, err)
		return
	}
	factoryactions.PublishTaskChatEffects(factoryModel, order, effects)
	status := http.StatusOK
	if result["status"] == "accepted" {
		status = http.StatusCreated
	}
	_ = writeJSON(w, status, result)
}

func taskChatStartSelection(automation, manifestID, rawCanvasID string) (factoryactions.RunnerTaskChatStart, error) {
	automation, manifestID, rawCanvasID = strings.TrimSpace(automation), strings.TrimSpace(manifestID), strings.TrimSpace(rawCanvasID)
	switch {
	case automation != "" && manifestID == "" && rawCanvasID == "":
		// Legacy callers use UUIDs as canvas IDs.
		canvasID, _ := uuid.Parse(automation)
		return factoryactions.RunnerTaskChatStart{Automation: automation, CanvasID: canvasID}, nil
	case manifestID != "" && automation == "" && rawCanvasID == "":
		return factoryactions.RunnerTaskChatStart{ManifestID: manifestID}, nil
	case rawCanvasID != "" && automation == "" && manifestID == "":
		canvasID, err := uuid.Parse(rawCanvasID)
		if err == nil && canvasID != uuid.Nil {
			return factoryactions.RunnerTaskChatStart{CanvasID: canvasID}, nil
		}
		return factoryactions.RunnerTaskChatStart{}, errors.New("Invalid canvas ID")
	default:
		return factoryactions.RunnerTaskChatStart{}, errors.New("Specify exactly one of automation, manifest_id, or canvas_id")
	}
}

func (s *Server) handleRunnerTaskChatAsk(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChatAsk)
	if !ok {
		return
	}
	var body struct {
		Questions []models.TaskChatQuestionInput `json:"questions"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "Invalid question", http.StatusBadRequest)
		return
	}
	db := database.DB(r.Context())
	factoryModel, order, ok := s.taskChatOrder(w, db, scope)
	if !ok {
		return
	}
	canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(db, scope.CanvasID)
	name := "Automation"
	if err == nil {
		name = canvas.Name
	}
	redact, ok := s.requireRunnerPublicationRedactor(w, r, scope)
	if !ok {
		return
	}
	if err := redactTaskChatQuestions(body.Questions, redact); err != nil {
		writeTaskChatActionError(w, err)
		return
	}
	message, err := factoryactions.AskTaskChatUser(db, order, scope.CanvasRunID, name, body.Questions)
	if err != nil {
		writeTaskChatActionError(w, err)
		return
	}
	factoryactions.PublishTaskChatEffects(factoryModel, order, nil)
	messages.PublishTaskChatAgentQuestion(db, order, scope.CanvasRunID, body.Questions)
	_ = writeJSON(w, http.StatusOK, map[string]any{"message_id": message.ID.String()})
}

func (s *Server) handleRunnerTaskChatPost(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChatPost)
	if !ok {
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "Invalid message", http.StatusBadRequest)
		return
	}
	db := database.DB(r.Context())
	factoryModel, order, ok := s.taskChatOrder(w, db, scope)
	if !ok {
		return
	}
	text := s.taskChatRedactor(r, scope)(body.Text)
	message, err := factoryactions.PostTaskChatRunMessage(db, order, scope.CanvasRunID, text)
	if err != nil {
		writeTaskChatActionError(w, err)
		return
	}
	factoryactions.PublishTaskChatEffects(factoryModel, order, nil)
	_ = writeJSON(w, http.StatusOK, map[string]any{"message_id": message.ID.String()})
}

func (s *Server) handleRunnerTaskChatRuns(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChatAct)
	if !ok || !s.requireAssistantFlow(w, scope) {
		return
	}
	db := database.DB(r.Context())
	_, order, ok := s.taskChatOrder(w, db, scope)
	if !ok {
		return
	}
	runs, err := order.ListRuns(db)
	if err != nil {
		http.Error(w, "Could not list runs", http.StatusInternalServerError)
		return
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{"runs": runs})
}

func (s *Server) handleRunnerTaskChatRun(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChatAct)
	if !ok || !s.requireAssistantFlow(w, scope) {
		return
	}
	runID, err := uuid.Parse(mux.Vars(r)["run_id"])
	if err != nil {
		http.Error(w, "Run not found", http.StatusNotFound)
		return
	}
	db := database.DB(r.Context())
	_, order, ok := s.taskChatOrder(w, db, scope)
	if !ok {
		return
	}
	view, err := factoryactions.DescribeTaskChatRun(db, order, runID)
	if err != nil {
		writeTaskChatActionError(w, err)
		return
	}
	_ = writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleRunnerTaskChatStop(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChatAct)
	if !ok || !s.requireAssistantFlow(w, scope) {
		return
	}
	var body struct {
		RunID           string `json:"run_id"`
		Intent          string `json:"intent"`
		OriginMessageID string `json:"origin_message_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}
	runID, err := uuid.Parse(strings.TrimSpace(body.RunID))
	if err != nil {
		http.Error(w, "run_id is required", http.StatusBadRequest)
		return
	}
	if body.Intent != models.TaskChatActionIntentExplicit && body.Intent != models.TaskChatActionIntentInferred {
		http.Error(w, "intent must be explicit or inferred", http.StatusBadRequest)
		return
	}
	db := database.DB(r.Context())
	factoryModel, order, originID, actor, ok := s.taskChatActingUser(w, r, db, scope, body.OriginMessageID, "canvases", "update")
	if !ok {
		return
	}
	var effects *factoryactions.TaskChatEffects
	var result map[string]any
	err = db.Transaction(func(tx *gorm.DB) error {
		var stopErr error
		result, effects, stopErr = factoryactions.StopTaskChatRunFromRunner(tx, factoryModel, order, runID, originID, actor, body.Intent)
		return stopErr
	})
	if err != nil {
		writeTaskChatActionError(w, err)
		return
	}
	factoryactions.PublishTaskChatEffects(factoryModel, order, effects)
	_ = writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleRunnerTaskChatMove(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChatAct)
	if !ok || !s.requireAssistantFlow(w, scope) {
		return
	}
	var body struct {
		Stage           string `json:"stage"`
		Intent          string `json:"intent"`
		OriginMessageID string `json:"origin_message_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Stage) == "" {
		http.Error(w, "stage is required", http.StatusBadRequest)
		return
	}
	if body.Intent != models.TaskChatActionIntentExplicit && body.Intent != models.TaskChatActionIntentInferred {
		http.Error(w, "intent must be explicit or inferred", http.StatusBadRequest)
		return
	}
	db := database.DB(r.Context())
	factoryModel, order, originID, actor, ok := s.taskChatActingUser(w, r, db, scope, body.OriginMessageID, "work_orders", "update")
	if !ok {
		return
	}
	allowed, err := s.authService.CheckOrganizationPermission(r.Context(), actor.String(), scope.OrganizationID.String(), "canvases", "update")
	if err != nil || !allowed {
		http.Error(w, "You cannot do that on this task", http.StatusForbidden)
		return
	}
	if !writeTaskChatBilling(w, db, scope.OrganizationID) {
		return
	}
	var effects *factoryactions.TaskChatEffects
	var result map[string]any
	err = db.Transaction(func(tx *gorm.DB) error {
		var moveErr error
		result, effects, moveErr = factoryactions.MoveTaskChatFromRunner(tx, factoryModel, order, body.Stage, originID, actor, body.Intent)
		return moveErr
	})
	if err != nil {
		writeTaskChatActionError(w, err)
		return
	}
	factoryactions.PublishTaskChatEffects(factoryModel, order, effects)
	_ = writeJSON(w, http.StatusOK, result)
}

func (s *Server) taskChatActingUser(w http.ResponseWriter, r *http.Request, db *gorm.DB, scope *runneraction.RunnerScope, origin, resource, action string) (*models.Factory, *models.FactoryWorkOrder, uuid.UUID, uuid.UUID, bool) {
	originID, err := uuid.Parse(strings.TrimSpace(origin))
	if err != nil {
		http.Error(w, "origin_message_id is required", http.StatusBadRequest)
		return nil, nil, uuid.Nil, uuid.Nil, false
	}
	factoryModel, order, ok := s.taskChatOrder(w, db, scope)
	if !ok {
		return nil, nil, uuid.Nil, uuid.Nil, false
	}
	chat, err := models.EnsureTaskChat(db, order)
	if err != nil {
		http.Error(w, "Could not load the task chat", http.StatusInternalServerError)
		return nil, nil, uuid.Nil, uuid.Nil, false
	}
	message, err := chat.FindMessage(db, originID)
	if err != nil {
		http.Error(w, "The origin message has no user", http.StatusBadRequest)
		return nil, nil, uuid.Nil, uuid.Nil, false
	}
	actor, err := chat.ActingUserForOrigin(message)
	if err != nil {
		http.Error(w, "The origin message is not from this turn", http.StatusBadRequest)
		return nil, nil, uuid.Nil, uuid.Nil, false
	}
	allowed, err := s.authService.CheckOrganizationPermission(r.Context(), actor.String(), scope.OrganizationID.String(), resource, action)
	if err != nil || !allowed {
		http.Error(w, "You cannot do that on this task", http.StatusForbidden)
		return nil, nil, uuid.Nil, uuid.Nil, false
	}
	return factoryModel, order, originID, actor, true
}

func writeTaskChatBilling(w http.ResponseWriter, db *gorm.DB, orgID uuid.UUID) bool {
	if err := billing.AssertOrganizationPaymentMethod(db, orgID); err != nil {
		http.Error(w, "A payment method is required", http.StatusPaymentRequired)
		return false
	}
	if err := billing.AssertOrganizationPlanAllowsRuns(db, orgID); err != nil {
		http.Error(w, "The plan does not allow runs", http.StatusPaymentRequired)
		return false
	}
	return true
}

func (s *Server) handleRunnerTaskChatSearch(w http.ResponseWriter, r *http.Request) {
	before, err := parseTaskChatTime(r.URL.Query().Get("before"))
	if err != nil {
		http.Error(w, "before is not a time", http.StatusBadRequest)
		return
	}
	after, err := parseTaskChatTime(r.URL.Query().Get("after"))
	if err != nil {
		http.Error(w, "after is not a time", http.StatusBadRequest)
		return
	}
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChatAct)
	if !ok || !s.requireAssistantFlow(w, scope) {
		return
	}
	query := r.URL.Query().Get("q")
	db := database.DB(r.Context())
	_, order, ok := s.taskChatOrder(w, db, scope)
	if !ok {
		return
	}
	messages, err := factoryactions.SearchTaskChatMessages(db, order, query, before, after, 50)
	if err != nil {
		http.Error(w, "Could not search the chat", http.StatusInternalServerError)
		return
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{"messages": messages})
}

func (s *Server) handleRunnerTaskChatWait(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r.Header.Get("Authorization"))
	scope, err := runneraction.ParseTaskChatToken(s.jwt, token)
	if err != nil {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	deadline := time.Now().Add(45 * time.Second)
	if ctxDeadline, ok := r.Context().Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	db := database.DB(r.Context())
	for {
		_ = models.TouchTaskChatHeartbeat(db, scope.ChatID)
		chat, err := models.FindTaskChat(db, scope.ChatID)
		if err != nil || chat.CanvasRunID == nil || *chat.CanvasRunID != scope.CanvasRunID {
			http.Error(w, "Task chat not found", http.StatusNotFound)
			return
		}
		waitBefore := chat.WaitState
		message, err := chat.BeginWait(db)
		if err != nil {
			http.Error(w, "Could not wait for a message", http.StatusInternalServerError)
			return
		}
		publishTaskChatWaitChange(chat, waitBefore, message != nil)
		if message != nil {
			order := &models.FactoryWorkOrder{}
			if err := db.First(order, "id = ?", chat.WorkOrderID).Error; err != nil {
				http.Error(w, "Could not load the task", http.StatusInternalServerError)
				return
			}
			continuation, err := models.BuildTaskChatTurnContext(db, order, chat)
			if err != nil {
				continuation = message.Text
			}
			files, err := runneraction.TaskChatTurnAttachments(r.Context(), db, chat, message.ID, false, blob.DispatchDownloadTTL(0))
			if err != nil {
				http.Error(w, "Could not load chat attachments", http.StatusInternalServerError)
				return
			}
			if err := writeJSON(w, http.StatusOK, map[string]any{
				"status":       "message",
				"text":         message.Text,
				"continuation": continuation,
				"files":        runneraction.NewAttachmentManifest(files).Files,
			}); err != nil {
				return
			}
			_ = chat.AcknowledgeWait(db, message.ID)
			return
		}
		if !time.Now().Before(deadline) || r.Context().Err() != nil {
			_ = writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
			return
		}
		select {
		case <-r.Context().Done():
			_ = writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
			return
		case <-ticker.C:
		}
	}
}

// publishTaskChatWaitChange refreshes the board when the assistant starts or
// ends a turn. The board shows "Assistant working" from the wait state, and
// only this loop changes it. It publishes on a change, not on every tick.
func publishTaskChatWaitChange(chat *models.TaskChat, before string, delivered bool) {
	after := models.TaskChatWaitPending
	if delivered {
		after = models.TaskChatWaitResolved
	}
	if before == after {
		return
	}
	// The board reads this state from the list, not from the task, so the
	// reason tells the UI to reload the list.
	_ = messages.PublishFactoryWorkOrderUpdated(chat.FactoryID.String(), chat.WorkOrderID.String(), "task_chat_wait")
}

func (s *Server) requireAssistantFlow(w http.ResponseWriter, scope *runneraction.RunnerScope) bool {
	if scope.Flow == runneraction.RunnerFlowAssistant {
		return true
	}
	writeRunnerFlowMismatch(w)
	return false
}

func (s *Server) taskChatOrder(w http.ResponseWriter, db *gorm.DB, scope *runneraction.RunnerScope) (*models.Factory, *models.FactoryWorkOrder, bool) {
	factoryModel, err := models.FindFactory(db, scope.OrganizationID, scope.FactoryID)
	if err != nil {
		http.Error(w, "Workspace not found", http.StatusNotFound)
		return nil, nil, false
	}
	order, err := factoryModel.FindWorkOrder(db, scope.WorkOrderID)
	if err != nil {
		http.Error(w, "Task not found", http.StatusNotFound)
		return nil, nil, false
	}
	return factoryModel, order, true
}

func parseTaskChatTime(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, err
	}
	return parsed, nil
}

func writeTaskChatActionError(w http.ResponseWriter, err error) {
	if statusError, ok := status.FromError(err); ok && statusError.Code() != codes.Unknown {
		switch statusError.Code() {
		case codes.InvalidArgument:
			http.Error(w, statusError.Message(), http.StatusBadRequest)
		case codes.FailedPrecondition:
			http.Error(w, statusError.Message(), http.StatusConflict)
		case codes.NotFound:
			http.Error(w, statusError.Message(), http.StatusNotFound)
		case codes.PermissionDenied:
			http.Error(w, statusError.Message(), http.StatusForbidden)
		case codes.Aborted:
			http.Error(w, statusError.Message(), http.StatusConflict)
		default:
			http.Error(w, statusError.Message(), http.StatusInternalServerError)
		}
		return
	}
	switch {
	case errors.Is(err, models.ErrTaskChatNotFound):
		http.Error(w, "Run not found", http.StatusNotFound)
	case errors.Is(err, models.ErrFactoryTaskMoveInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, models.ErrTaskChatRevision):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, models.ErrTaskChatRequestConflict), errors.Is(err, models.ErrTaskChatRequestBusy):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, models.ErrTaskChatAutomationActive), errors.Is(err, models.ErrFactoryWorkOrderLineDispatchActive):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, models.ErrTaskChatActionsDisabled), errors.Is(err, models.ErrTaskChatReadOnly):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, models.ErrTaskChatPostLimit), errors.Is(err, models.ErrTaskChatQuestionInvalid), errors.Is(err, models.ErrTaskChatChoiceRequired):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, models.ErrTaskChatActionClosed), errors.Is(err, models.ErrTaskChatActionExpired), errors.Is(err, models.ErrTaskChatQuestionClosed):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && (pgErr.Code == "55P03" || pgErr.Code == "40P01") {
			http.Error(w, "The task is busy. Try again.", http.StatusConflict)
			return
		}
		http.Error(w, "Could not update the task chat", http.StatusInternalServerError)
	}
}

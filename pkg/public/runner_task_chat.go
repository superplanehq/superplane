package public

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	workersctx "github.com/superplanehq/superplane/pkg/workers/contexts"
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

func (s *Server) handleRunnerTaskChatAutomations(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChatAct)
	if !ok || !s.requireAssistantFlow(w, scope) {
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
	originID, err := uuid.Parse(strings.TrimSpace(body.OriginMessageID))
	if err != nil {
		http.Error(w, "origin_message_id is required", http.StatusBadRequest)
		return
	}
	db := database.DB(r.Context())
	factoryModel, order, ok := s.taskChatOrder(w, db, scope)
	if !ok {
		return
	}
	chat, err := models.EnsureTaskChat(db, order)
	if err != nil {
		http.Error(w, "Could not load the task chat", http.StatusInternalServerError)
		return
	}
	message, err := chat.FindMessage(db, originID)
	if err != nil || message.AuthorUserID == nil {
		http.Error(w, "The origin message has no user", http.StatusBadRequest)
		return
	}
	allowed, err := s.authService.CheckOrganizationPermission(r.Context(), message.AuthorUserID.String(), scope.OrganizationID.String(), "work_orders", "update")
	if err != nil || !allowed {
		http.Error(w, "You cannot do that on this task", http.StatusForbidden)
		return
	}
	var events []models.CanvasEvent
	var result map[string]any
	err = db.Transaction(func(tx *gorm.DB) error {
		var startErr error
		result, events, startErr = factoryactions.StartTaskChatAutomationFromRunner(r.Context(), s.taskChatDeps(), tx, factoryModel, order, factoryactions.RunnerTaskChatStart{
			Automation:   body.Automation,
			Instructions: body.Instructions,
			RequestID:    body.RequestID,
			Intent:       body.Intent,
			OriginID:     originID,
			Revision:     datatypes.JSON(body.Revision),
			Actor:        *message.AuthorUserID,
		})
		return startErr
	})
	if err != nil {
		writeTaskChatActionError(w, err)
		return
	}
	s.publishTaskChatEvents(factoryModel, order, events)
	status := http.StatusOK
	if result["status"] == "accepted" {
		status = http.StatusCreated
	}
	_ = writeJSON(w, status, result)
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
	_, order, ok := s.taskChatOrder(w, db, scope)
	if !ok {
		return
	}
	canvas, err := models.FindCanvasWithoutOrgScopeInTransaction(db, scope.CanvasID)
	name := "Automation"
	if err == nil {
		name = canvas.Name
	}
	message, err := factoryactions.AskTaskChatUser(db, order, scope.CanvasRunID, name, body.Questions)
	if err != nil {
		writeTaskChatActionError(w, err)
		return
	}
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
	_, order, ok := s.taskChatOrder(w, db, scope)
	if !ok {
		return
	}
	message, err := factoryactions.PostTaskChatRunMessage(db, order, scope.CanvasRunID, body.Text)
	if err != nil {
		writeTaskChatActionError(w, err)
		return
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{"message_id": message.ID.String()})
}

func (s *Server) handleRunnerTaskChatDecision(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChatAct)
	if !ok || !s.requireAssistantFlow(w, scope) {
		return
	}
	var body struct {
		Text            string `json:"text"`
		SourceMessageID string `json:"source_message_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "Invalid decision", http.StatusBadRequest)
		return
	}
	sourceID := uuid.Nil
	if strings.TrimSpace(body.SourceMessageID) != "" {
		parsed, err := uuid.Parse(body.SourceMessageID)
		if err != nil {
			http.Error(w, "Invalid source message", http.StatusBadRequest)
			return
		}
		sourceID = parsed
	}
	db := database.DB(r.Context())
	_, order, ok := s.taskChatOrder(w, db, scope)
	if !ok {
		return
	}
	message, err := factoryactions.RecordTaskChatDecision(db, order, uuid.Nil, body.Text, sourceID)
	if err != nil {
		writeTaskChatActionError(w, err)
		return
	}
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

func (s *Server) handleRunnerTaskChatSearch(w http.ResponseWriter, r *http.Request) {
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
	messages, err := factoryactions.SearchTaskChatMessages(db, order, query, 50)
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
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	db := database.DB(r.Context())
	for {
		chat, err := models.FindTaskChat(db, scope.ChatID)
		if err != nil || chat.CanvasRunID == nil || *chat.CanvasRunID != scope.CanvasRunID {
			http.Error(w, "Task chat not found", http.StatusNotFound)
			return
		}
		message, err := chat.BeginWait(db)
		if err != nil {
			http.Error(w, "Could not wait for a message", http.StatusInternalServerError)
			return
		}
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
			_ = writeJSON(w, http.StatusOK, map[string]any{
				"status":       "message",
				"text":         message.Text,
				"continuation": continuation,
			})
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

func (s *Server) publishTaskChatEvents(factoryModel *models.Factory, order *models.FactoryWorkOrder, events []models.CanvasEvent) {
	if factoryModel == nil || order == nil {
		return
	}
	workersctx.PublishWorkOrderCreatedEvents(factoryModel.OrganizationID, events)
	_ = messages.PublishFactoryWorkOrderUpdated(factoryModel.ID.String(), order.ID.String(), "task_chat")
}

func writeTaskChatActionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, models.ErrTaskChatRequestConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, models.ErrTaskChatAutomationActive):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, models.ErrTaskChatActionsDisabled), errors.Is(err, models.ErrTaskChatReadOnly):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, models.ErrTaskChatPostLimit), errors.Is(err, models.ErrTaskChatQuestionInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		http.Error(w, "Could not update the task chat", http.StatusInternalServerError)
	}
}

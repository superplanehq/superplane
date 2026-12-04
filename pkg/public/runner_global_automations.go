package public

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
)

func (s *Server) assistantAutomationTarget(w http.ResponseWriter, r *http.Request, permission runner.RunnerToolScope) (*taskOwnerTarget, bool) {
	scope, ok := s.authenticateRunner(w, r, permission)
	if !ok {
		return nil, false
	}
	target, ok := s.runnerTaskTarget(w, r, scope)
	if !ok {
		return nil, false
	}
	if target.session == nil || !target.session.IsTaskAssistant() {
		http.Error(w, "Only the task assistant can use automation tools", http.StatusForbidden)
		return nil, false
	}
	return target, true
}

func (s *Server) handleRunnerListAutomations(w http.ResponseWriter, r *http.Request) {
	target, ok := s.assistantAutomationTarget(w, r, runner.ScopeAutomationsRead)
	if !ok {
		return
	}
	db := database.DB(r.Context())
	canvases, err := target.factory.ListCanvases(db)
	if err != nil {
		http.Error(w, "Could not list automations", http.StatusInternalServerError)
		return
	}
	result := []map[string]any{}
	for _, canvas := range canvases {
		if canvas.ID == target.canvasID {
			continue
		}
		reason := "This automation has no published version."
		if canvas.LiveVersionID != nil {
			nodes, _, err := models.FindLiveCanvasSpecInTransaction(db, canvas.ID)
			if err != nil {
				http.Error(w, "Could not read automation", http.StatusInternalServerError)
				return
			}
			reason = models.AssistantAutomationUnavailable(nodes)
		}
		result = append(result, map[string]any{"id": canvas.ID, "name": canvas.Name, "description": canvas.Description, "column": canvas.ColumnKey, "can_run": reason == "", "unavailable_reason": reason})
	}
	writeJSON(w, http.StatusOK, map[string]any{"automations": result})
}

func (s *Server) handleRunnerListAutomationRuns(w http.ResponseWriter, r *http.Request) {
	target, ok := s.assistantAutomationTarget(w, r, runner.ScopeAutomationsRead)
	if !ok {
		return
	}
	query := models.TaskRunHistoryQuery{Limit: 50}
	if before := r.URL.Query().Get("before_run_id"); before != "" {
		id, err := uuid.Parse(before)
		if err != nil {
			http.Error(w, "Invalid before_run_id", http.StatusBadRequest)
			return
		}
		// Resolve cursors only from this task's history.
		runs, err := target.order.ListRuns(database.DB(r.Context()))
		if err != nil {
			http.Error(w, "Could not read run history", http.StatusInternalServerError)
			return
		}
		for _, run := range runs {
			if run.ID == id && run.CreatedAt != nil {
				query.Before = &models.TaskRunCursor{ID: id, CreatedAt: *run.CreatedAt}
				break
			}
		}
		if query.Before == nil {
			http.Error(w, "Run not found on this task", http.StatusNotFound)
			return
		}
	}
	history, err := target.order.ListTaskRunHistory(database.DB(r.Context()), query)
	if err != nil {
		http.Error(w, "Could not read run history", http.StatusInternalServerError)
		return
	}
	runs := []map[string]any{}
	for _, run := range history.Runs {
		runs = append(runs, map[string]any{"id": run.ID, "automation_id": run.AutomationID, "automation_name": run.AutomationName, "state": run.State, "result": run.Result, "created_at": run.CreatedAt, "finished_at": run.FinishedAt})
	}
	writeJSON(w, http.StatusOK, map[string]any{"runs": runs, "has_more": history.HasNextPage})
}

func (s *Server) handleRunnerRunAutomation(w http.ResponseWriter, r *http.Request) {
	target, ok := s.assistantAutomationTarget(w, r, runner.ScopeAutomationsRun)
	if !ok {
		return
	}
	var req struct {
		AutomationID string `json:"automation_id"`
		Instructions string `json:"instructions"`
		RequestID    string `json:"request_id"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32*1024)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	id, err := uuid.Parse(req.AutomationID)
	req.RequestID = strings.TrimSpace(req.RequestID)
	req.Instructions = strings.TrimSpace(req.Instructions)
	if err != nil || req.Instructions == "" || len(req.Instructions) > 16000 || req.RequestID == "" || len(req.RequestID) > 128 {
		http.Error(w, "Provide automation_id, instructions (1–16000 bytes), and request_id (1–128 bytes)", http.StatusBadRequest)
		return
	}
	event, err := contexts.StartAssistantAutomation(database.DB(r.Context()), target.session.ID, target.canvasRunID, target.order, id, req.Instructions, req.RequestID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err := messages.PublishCanvasEventCreatedMessage(event); err != nil {
		log.WithError(err).Warn("Could not notify workers about assistant automation run")
		http.Error(w, "Run was saved but notification failed. Retry with the same request_id.", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run_id": event.RunID, "automation_id": id, "status": "accepted"})
}

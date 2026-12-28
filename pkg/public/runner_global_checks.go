package public

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	log "github.com/sirupsen/logrus"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
)

const (
	runnerChecksBodyMaxBytes    = 64 * 1024
	runnerRemoveChecksBodyBytes = 16 * 1024
)

type runnerCheckInput struct {
	Key      string   `json:"key"`
	Name     string   `json:"name"`
	Score    *float64 `json:"score"`
	MaxScore *float64 `json:"max_score"`
	Level    string   `json:"level"`
	Reason   string   `json:"reason"`
}

type runnerAddChecksRequest struct {
	Checks []runnerCheckInput `json:"checks"`
}

type runnerRemoveChecksRequest struct {
	Keys []string `json:"keys"`
}

type runnerCheckView struct {
	Key      string  `json:"key"`
	Name     string  `json:"name"`
	Score    float64 `json:"score"`
	MaxScore float64 `json:"max_score"`
	Level    string  `json:"level"`
	Reason   string  `json:"reason"`
}

func (s *Server) handleRunnerListChecks(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChecksRead)
	if !ok {
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("task"))
	if ref == "" {
		http.Error(w, "task is required", http.StatusBadRequest)
		return
	}

	db := database.DB(r.Context())
	factoryModel, err := models.FindFactory(db, scope.OrganizationID, scope.FactoryID)
	if err != nil {
		writeRunnerChecksError(w, err)
		return
	}
	order, err := factoryModel.FindWorkOrderByRef(db, ref)
	if err == nil && order.IsArchived() {
		err = models.ErrFactoryWorkOrderNotFound
	}
	if err != nil {
		writeRunnerChecksError(w, err)
		return
	}
	checks, err := order.ListChecks(db)
	if err != nil {
		writeRunnerChecksError(w, err)
		return
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{"checks": runnerCheckViews(checks)})
}

func (s *Server) handleRunnerAddChecks(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeChecksWrite)
	if !ok {
		return
	}
	target, ok := s.runnerTaskTarget(w, r, scope)
	if !ok {
		return
	}
	var request runnerAddChecksRequest
	if err := decodeRunnerJSON(w, r, &request, runnerChecksBodyMaxBytes); err != nil {
		return
	}
	redact := s.loadCheckRedactor(r, scope)
	if redact == nil {
		http.Error(w, "Cannot verify credential protection for this run", http.StatusForbidden)
		return
	}
	params, err := runnerAgentCheckParams(request.Checks, &factoryevents.RunRef{ID: target.canvasRunID}, redact)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	checks, err := target.order.ReportAgentChecks(database.DB(r.Context()), params)
	if err != nil {
		writeRunnerChecksError(w, err)
		return
	}
	publishRunnerTaskUpdate(target.factory, target.order, factoryevents.EventTypeOrderCheckReported)
	_ = writeJSON(w, http.StatusOK, map[string]any{"checks": runnerCheckViews(checks)})
}

func (s *Server) handleRunnerRemoveChecks(w http.ResponseWriter, r *http.Request) {
	target, ok := s.runnerOwnerTarget(runneraction.ScopeChecksWrite)(w, r)
	if !ok {
		return
	}
	var request runnerRemoveChecksRequest
	if err := decodeRunnerJSON(w, r, &request, runnerRemoveChecksBodyBytes); err != nil {
		return
	}
	keys, err := models.AgentCheckKeys(request.Keys)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	removed, err := target.order.RemoveAgentChecks(database.DB(r.Context()), keys)
	if err != nil {
		writeRunnerChecksError(w, err)
		return
	}
	if len(removed) > 0 {
		publishRunnerTaskUpdate(target.factory, target.order, factoryevents.EventTypeOrderCheckReported)
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{"removed": removed})
}

func runnerAgentCheckParams(inputs []runnerCheckInput, run *factoryevents.RunRef, redact func(string) string) ([]models.FactoryWorkOrderCheckParams, error) {
	raw := make([]models.AgentCheckInput, 0, len(inputs))
	for i, input := range inputs {
		// Reject keys that need redaction so they cannot collide with other keys.
		if redact(input.Key) != input.Key {
			return nil, errors.New("check keys cannot contain credentials")
		}
		if len(strings.TrimSpace(input.Name)) > models.MaxFactoryWorkOrderCheckNameBytes {
			return nil, fmt.Errorf("checks[%d].name must be at most %d bytes", i, models.MaxFactoryWorkOrderCheckNameBytes)
		}
		raw = append(raw, models.AgentCheckInput{
			Key:      input.Key,
			Name:     input.Name,
			Score:    input.Score,
			MaxScore: input.MaxScore,
			Level:    input.Level,
			Reason:   input.Reason,
		})
	}
	params, err := models.AgentCheckParams(raw, run)
	if err != nil {
		return nil, err
	}
	for i := range params {
		params[i].Name = truncateRedactedCheckText(strings.TrimSpace(redact(inputs[i].Name)), models.MaxFactoryWorkOrderCheckNameBytes)
		params[i].Summary = redactCheckReason(inputs[i].Reason, redact)
	}
	return params, nil
}

func redactCheckReason(reason string, redact func(string) string) string {
	text := strings.TrimSpace(redact(reason))
	remaining := models.MaxAgentCheckReasonLength
	for offset := range text {
		if remaining == 0 {
			return truncateRedactedCheckText(text, offset)
		}
		remaining--
	}
	return text
}

func truncateRedactedCheckText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	// If the cut crosses a redaction marker, omit the whole marker.
	const marker = "[REDACTED]"
	if start := strings.LastIndexByte(text[:limit], '['); start >= 0 && limit-start < len(marker) && strings.HasPrefix(text[start:], marker) {
		limit = start
	}
	return strings.TrimSpace(text[:limit])
}

func runnerCheckViews(checks []models.FactoryWorkOrderCheck) []runnerCheckView {
	views := make([]runnerCheckView, 0, len(checks))
	for _, check := range checks {
		views = append(views, runnerCheckView{
			Key:      check.Key,
			Name:     check.Name,
			Score:    check.Score,
			MaxScore: check.MaxScore,
			Level:    check.Level,
			Reason:   check.Summary,
		})
	}
	return views
}

func writeRunnerChecksError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, models.ErrFactoryWorkOrderNotFound), errors.Is(err, models.ErrFactoryNotFound):
		http.Error(w, "Task not found", http.StatusNotFound)
	case errors.Is(err, models.ErrFactoryWorkOrderCheckOwned):
		http.Error(w, err.Error()+"; use another key", http.StatusConflict)
	case errors.Is(err, models.ErrFactoryWorkOrderCheckInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		log.WithError(err).Error("runner checks request failed")
		http.Error(w, "Checks request failed", http.StatusInternalServerError)
	}
}

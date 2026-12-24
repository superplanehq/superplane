package runnerapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type claudeUsageObservation struct {
	Model   string `json:"model"`
	Windows []struct {
		ID          string  `json:"id"`
		UsedPercent float64 `json:"usedPercent"`
		ResetsAt    int64   `json:"resetsAt"`
	} `json:"windows"`
}

func (s *Server) handleRunnerClaudeSubscriptionUsage(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateClaudeProxy(w, r)
	if !ok {
		return
	}
	var observation claudeUsageObservation
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if err := json.NewDecoder(r.Body).Decode(&observation); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	windows, ok := observation.usageWindows()
	if !ok {
		http.Error(w, "Invalid Claude usage windows", http.StatusBadRequest)
		return
	}
	model := strings.TrimSpace(observation.Model)
	if model != "" && (len(model) > 128 || !models.IsClaudeSubscriptionModel(model)) {
		http.Error(w, "Invalid Claude model", http.StatusBadRequest)
		return
	}
	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		connection, _, err := requireClaudeRunConnection(tx, scope, "")
		if err != nil {
			return err
		}
		// The CLI can report only the limit that applies to this prompt.
		if len(windows) > 0 {
			for _, saved := range connection.UsageWindows {
				if !slices.ContainsFunc(windows, func(w models.ClaudeUsageWindow) bool { return w.ID == saved.ID }) {
					windows = append(windows, saved)
				}
			}
			slices.SortFunc(windows, func(a, b models.ClaudeUsageWindow) int { return strings.Compare(a.ID, b.ID) })
		}
		catalog := connection.AvailableModels
		if connection.CatalogLoadedAt == nil && model != "" && len(catalog) < 100 && !slices.ContainsFunc(catalog, func(m models.ClaudeModel) bool { return m.ID == model }) {
			catalog = append(catalog, models.ClaudeModel{ID: model, DisplayName: model})
		}
		return connection.RecordUsage(tx, windows, catalog, time.Now())
	})
	if err != nil {
		writeClaudeRunError(w, err)
		return
	}
	_ = messages.PublishOrganizationClaudeConnectionUpdated(database.DB(r.Context()), scope.OrganizationID)
	w.WriteHeader(http.StatusNoContent)
}

func (observation claudeUsageObservation) usageWindows() ([]models.ClaudeUsageWindow, bool) {
	if len(observation.Windows) > 2 {
		return nil, false
	}
	var windows []models.ClaudeUsageWindow
	for _, value := range observation.Windows {
		var label string
		switch value.ID {
		case models.ClaudeUsageWindowFiveHour:
			label = "5-hour limit"
		case models.ClaudeUsageWindowSevenDay:
			label = "Weekly limit"
		default:
			return nil, false
		}
		if value.UsedPercent < 0 || value.UsedPercent > 100 || value.ResetsAt < 0 || value.ResetsAt > 253402300799 || slices.ContainsFunc(windows, func(w models.ClaudeUsageWindow) bool { return w.ID == value.ID }) {
			return nil, false
		}
		window := models.ClaudeUsageWindow{ID: value.ID, Label: label, UsedPercent: value.UsedPercent}
		if value.ResetsAt > 0 {
			reset := time.Unix(value.ResetsAt, 0).UTC()
			window.ResetsAt = &reset
		}
		windows = append(windows, window)
	}
	return windows, true
}

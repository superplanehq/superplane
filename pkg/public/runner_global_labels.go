package public

import (
	"net/http"
	"strconv"

	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
)

func (s *Server) handleRunnerListTaskLabels(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeTasksRead)
	if !ok {
		return
	}
	query := r.URL.Query()
	limit, err := runnerListLimit(query.Get("limit"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	offset := 0
	if raw := query.Get("offset"); raw != "" {
		offset, err = strconv.Atoi(raw)
		if err != nil || offset < 0 {
			http.Error(w, "offset must be a nonnegative integer", http.StatusBadRequest)
			return
		}
	}
	db := database.DB(r.Context())
	factoryModel, err := models.FindFactory(db, scope.OrganizationID, scope.FactoryID)
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}
	labels, total, err := factoryModel.ListTaskLabels(db, query.Get("search"), limit, offset)
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{"labels": labels, "total": total})
}

func runnerLabelActor(scope *runneraction.RunnerScope) models.TaskLabelActor {
	return models.TaskLabelActor{RunID: scope.CanvasRunID, CanvasID: scope.CanvasID}
}

// The feature can change after token issuance. Check before looking up the
// target or reusing a task with an existing origin.
func runnerTaskLabelsEnabled(w http.ResponseWriter, r *http.Request, scope *runneraction.RunnerScope) bool {
	enabled, err := models.OrganizationHasExperimentalFeatures(database.DB(r.Context()), scope.OrganizationID, features.FeatureFactoryTaskLabels)
	if err != nil {
		writeRunnerTaskError(w, err)
		return false
	}
	if !enabled {
		writeRunnerTaskError(w, models.ErrTaskLabelsDisabled)
		return false
	}
	return true
}

func runnerTaskLabels(labels []models.FactoryTaskLabel) []models.FactoryTaskLabel {
	if labels == nil {
		return []models.FactoryTaskLabel{}
	}
	return labels
}

func (s *Server) handleRunnerUpdateTaskLabels(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeTaskLabelsWrite)
	if !ok {
		return
	}
	var request struct {
		Task   *string  `json:"task"`
		Add    []string `json:"add"`
		Remove []string `json:"remove"`
	}
	if err := decodeRunnerJSON(w, r, &request, runnerTaskCreateBodyMaxBytes); err != nil {
		return
	}
	redact, ok := s.planningPublicationRedactor(w, r, scope)
	if !ok {
		return
	}
	for i := range request.Add {
		request.Add[i] = redact(request.Add[i])
	}
	target, ok := s.runnerMutationTarget(w, r, scope, request.Task)
	if !ok {
		return
	}
	var change models.TaskLabelChange
	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		if err := target.lockForMutation(tx, scope); err != nil {
			return err
		}
		var err error
		change, err = target.order.UpdateLabels(tx, request.Add, request.Remove, runnerLabelActor(scope))
		return err
	})
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}
	if change.Changed() {
		publishRunnerTaskUpdate(target.factory, target.order, factoryevents.EventTypeOrderLabelsUpdated)
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{
		"id":      target.order.ID.String(),
		"key":     target.factory.WorkOrderKey(target.order.Number),
		"labels":  runnerTaskLabels(target.order.Labels),
		"added":   runnerTaskLabels(change.Added),
		"removed": runnerTaskLabels(change.Removed),
	})
}

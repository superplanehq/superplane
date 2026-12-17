package public

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/google/uuid"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

func (s *Server) planningRedactor(w http.ResponseWriter, r *http.Request, scope *runner.PlanningSessionScope) (func(string) string, bool) {
	redact := s.loadPlanningRedactor(r, scope)
	if redact == nil {
		http.Error(w, "Cannot verify credential protection for this refinement run", http.StatusForbidden)
		return nil, false
	}
	return redact, true
}

func (s *Server) loadPlanningRedactor(r *http.Request, scope *runner.PlanningSessionScope) func(string) string {
	db := database.DB(r.Context())
	var task *models.RunnerTask
	var err error
	if scope.RunnerTaskID != uuid.Nil {
		task, err = models.FindRunnerTask(db, scope.RunnerTaskID)
	} else {
		task, err = models.FindActiveRunnerTaskForExecution(db, scope.OrganizationID, scope.CanvasRunID, scope.NodeExecutionID)
	}
	if err != nil {
		return nil
	}
	spec := s.loadPublicationPayload(r, task, scope.OrganizationID)
	if spec == nil || !spec.IsolateRefinementEnv || usesCodexSubscription(spec) {
		return nil
	}
	var stored runner.RunnerScope
	if json.Unmarshal(spec.Authorization, &stored) != nil || stored.Flow != runner.RunnerFlowPlanning ||
		stored.RunnerTaskID != task.ID || stored.OrganizationID != scope.OrganizationID || stored.FactoryID != scope.FactoryID ||
		stored.PlanningSessionID != scope.SessionID || stored.CanvasRunID != scope.CanvasRunID ||
		(scope.NodeExecutionID != uuid.Nil && stored.NodeExecutionID != scope.NodeExecutionID) || runner.ValidateRunnerScope(db, &stored) != nil {
		return nil
	}
	return runner.NewOutputRedactor(*spec, bearerToken(r.Header.Get("Authorization")))
}

func (s *Server) loadPublicationPayload(r *http.Request, task *models.RunnerTask, orgID uuid.UUID) *api.TaskPayload {
	if task.OrganizationID != orgID || task.State != models.RunnerTaskStateRunning || task.StartedAt == nil ||
		task.CancelRequestedAt != nil || len(task.PayloadCiphertext) == 0 || s.encryptor == nil {
		return nil
	}
	payload, err := encryption.ForDB(database.DB(r.Context()), s.encryptor).Decrypt(r.Context(), task.PayloadCiphertext, []byte(task.ID.String()))
	var spec api.TaskPayload
	if err != nil || json.Unmarshal(payload, &spec) != nil || spec.ID != task.ID.String() || api.ValidateEnvironment(spec.Environment) != "" {
		return nil
	}
	return &spec
}

func (s *Server) pullRequestRedactor(w http.ResponseWriter, r *http.Request, scope *runner.RunnerScope) (func(string) string, bool) {
	redact := s.loadRunnerRedactor(r, scope)
	if redact == nil {
		http.Error(w, "Cannot verify credential protection for this pull request publication", http.StatusForbidden)
		return nil, false
	}
	return redact, true
}

func (s *Server) loadRunnerRedactor(r *http.Request, scope *runner.RunnerScope) func(string) string {
	if scope.RunnerTaskID == uuid.Nil {
		return nil
	}
	task, err := models.FindRunnerTask(database.DB(r.Context()), scope.RunnerTaskID)
	if err != nil {
		return nil
	}
	spec := s.loadPublicationPayload(r, task, scope.OrganizationID)
	if spec == nil || usesCodexSubscription(spec) {
		return nil
	}
	return runner.NewOutputRedactor(*spec, bearerToken(r.Header.Get("Authorization")))
}

func usesCodexSubscription(spec *api.TaskPayload) bool {
	// The task can receive rotating credentials that are not in its payload.
	return slices.ContainsFunc(spec.Environment, func(item api.EnvironmentVariable) bool {
		return item.Name == runner.EnvCodexSubscriptionToken && item.Value != ""
	})
}

func redactPlanningSurvey(questions []models.PlanningSessionSurveyQuestion, redact func(string) string) {
	for i := range questions {
		q := &questions[i]
		q.Prompt = redact(q.Prompt)
		q.RecommendedOption = redact(q.RecommendedOption)
		for j := range q.Options {
			q.Options[j] = redact(q.Options[j])
		}
	}
}

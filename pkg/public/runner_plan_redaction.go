package public

import (
	"encoding/json"
	"net/http"
	"strings"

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
	if spec == nil || !spec.IsolateRefinementEnv {
		return nil
	}
	var stored runner.RunnerScope
	if json.Unmarshal(spec.Authorization, &stored) != nil || stored.Flow != runner.RunnerFlowPlanning ||
		stored.RunnerTaskID != task.ID || stored.OrganizationID != scope.OrganizationID || stored.FactoryID != scope.FactoryID ||
		stored.PlanningSessionID != scope.SessionID || stored.CanvasRunID != scope.CanvasRunID ||
		(scope.NodeExecutionID != uuid.Nil && stored.NodeExecutionID != scope.NodeExecutionID) || runner.ValidateRunnerScope(db, &stored) != nil {
		return nil
	}
	return spec.OutputRedactor(bearerToken(r.Header.Get("Authorization")))
}

func (s *Server) loadPublicationPayload(r *http.Request, task *models.RunnerTask, orgID uuid.UUID) *runner.StoredRunnerTaskPayload {
	if task.OrganizationID != orgID || task.State != models.RunnerTaskStateRunning || task.StartedAt == nil ||
		task.CancelRequestedAt != nil || len(task.PayloadCiphertext) == 0 || s.encryptor == nil {
		return nil
	}
	payload, err := encryption.ForDB(database.DB(r.Context()), s.encryptor).Decrypt(r.Context(), task.PayloadCiphertext, []byte(task.ID.String()))
	var spec runner.StoredRunnerTaskPayload
	if err != nil || json.Unmarshal(payload, &spec) != nil || spec.ID != task.ID.String() || api.ValidateEnvironment(spec.Environment) != "" {
		return nil
	}
	return &spec
}

type publicationKind int

const (
	artifactPublication publicationKind = iota
	commentPublication
	openPullRequestPublication
)

func (s *Server) pullRequestRedactor(w http.ResponseWriter, r *http.Request, scope *runner.RunnerScope, kind publicationKind) (func(string) string, bool) {
	redact := s.loadRunnerRedactor(r, scope, kind)
	if redact == nil {
		http.Error(w, "Cannot verify credential protection for this pull request publication", http.StatusForbidden)
		return nil, false
	}
	return redact, true
}

func (s *Server) loadRunnerRedactor(r *http.Request, scope *runner.RunnerScope, kind publicationKind) func(string) string {
	if scope.RunnerTaskID == uuid.Nil {
		return nil
	}
	task, err := models.FindRunnerTask(database.DB(r.Context()), scope.RunnerTaskID)
	if err != nil {
		return nil
	}
	spec := s.loadPublicationPayload(r, task, scope.OrganizationID)
	if spec == nil {
		return nil
	}
	token := bearerToken(r.Header.Get("Authorization"))
	if kind == openPullRequestPublication && spec.CodexImplement != nil {
		return spec.ImplementPublicationRedactor(database.DB(r.Context()), task, scope, token)
	}
	if !spec.IsolateRefinementEnv && runner.UsesCodexSubscription(spec.Environment) {
		return nil
	}
	return spec.OutputRedactor(token)
}

func (s *Server) loadCheckRedactor(r *http.Request, scope *runner.RunnerScope) func(string) string {
	if planning, ok := scope.PlanningSessionScope(); ok {
		return s.loadPlanningRedactor(r, planning)
	}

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
	if spec == nil {
		return nil
	}
	var stored runner.RunnerScope
	if json.Unmarshal(spec.Authorization, &stored) != nil || stored.RunnerTaskID != task.ID ||
		stored.OrganizationID != scope.OrganizationID || stored.FactoryID != scope.FactoryID || stored.Flow != scope.Flow ||
		stored.WorkOrderID != scope.WorkOrderID || stored.CanvasID != scope.CanvasID || stored.CanvasRunID != scope.CanvasRunID ||
		stored.NodeExecutionID != scope.NodeExecutionID || stored.NodeID != scope.NodeID || !stored.HasScope(runner.ScopeChecksWrite) {
		return nil
	}

	token := bearerToken(r.Header.Get("Authorization"))
	if spec.CodexImplement != nil {
		return spec.ImplementPublicationRedactor(db, task, scope, token)
	}
	if !spec.IsolateRefinementEnv && runner.UsesCodexSubscription(spec.Environment) {
		return nil
	}
	return spec.OutputRedactor(token)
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

func redactPlanningActivity(snapshot *models.PlanningSessionActivitySnapshot, redact func(string) string) {
	snapshot.Provider = strings.TrimSpace(redact(snapshot.Provider))
	for i := range snapshot.Items {
		item := &snapshot.Items[i]
		item.ID = redact(item.ID)
		if item.Type != "content" && item.Type != "tool" && item.Type != "notice" {
			item.Type = redact(item.Type)
		}
		if item.Type != "content" || (item.Kind != "reasoning" && item.Kind != "assistant") {
			item.Kind = redact(item.Kind)
		}
		if !validPlanningActivityStatus(item.Status) {
			item.Status = redact(item.Status)
		}
		item.Text = redact(item.Text)
		item.Name = redact(item.Name)
		item.Input = redact(item.Input)
		item.Output = redact(item.Output)
		item.ProviderStatus = redact(item.ProviderStatus)
		item.Code = redact(item.Code)
		item.Signal = redact(item.Signal)
		item.OutputStreams = redactPlanningActivityStreams(item.OutputStreams, redact)
	}
}

func redactPlanningActivityStreams(outputs []models.PlanningSessionActivityOutput, redact func(string) string) []models.PlanningSessionActivityOutput {
	type streamOutput struct {
		combined strings.Builder
		redacted string
		changed  bool
		written  bool
	}
	streams := make(map[string]*streamOutput)
	for _, output := range outputs {
		stream := streams[output.Stream]
		if stream == nil {
			stream = &streamOutput{}
			streams[output.Stream] = stream
		}
		stream.combined.WriteString(output.Text)
	}
	for _, stream := range streams {
		combined := stream.combined.String()
		stream.redacted = redact(combined)
		stream.changed = stream.redacted != combined
	}

	// Keep the original order for streams that did not need redaction.
	result := outputs[:0]
	for _, output := range outputs {
		stream := streams[output.Stream]
		if stream.changed {
			if stream.written {
				continue
			}
			output.Text = stream.redacted
			stream.written = true
		} else {
			output.Text = redact(output.Text)
		}
		if output.Stream != "stdout" && output.Stream != "stderr" {
			output.Stream = redact(output.Stream)
		}
		result = append(result, output)
	}
	return result
}

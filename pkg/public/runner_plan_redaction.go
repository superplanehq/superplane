package public

import (
	"encoding/json"
	"net/http"

	"github.com/google/uuid"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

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
	if spec == nil || (!spec.IsolateRefinementEnv && runner.UsesCodexSubscription(spec.Environment)) {
		return nil
	}
	return spec.OutputRedactor(bearerToken(r.Header.Get("Authorization")))
}

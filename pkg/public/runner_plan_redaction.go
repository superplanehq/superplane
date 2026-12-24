package public

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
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

type publicationKind int

const (
	runnerPublication publicationKind = iota
	commentPublication
	openPullRequestPublication
	binaryArtifactPublication
	taskChatPublication
)

func (s *Server) pullRequestRedactor(w http.ResponseWriter, r *http.Request, scope *runner.RunnerScope, kind publicationKind) (func(string) string, bool) {
	redact := s.loadRunnerRedactor(r, scope, kind)
	if redact == nil {
		http.Error(w, "Cannot verify credential protection for this pull request publication", http.StatusForbidden)
		return nil, false
	}
	return redact, true
}

func (s *Server) requirePublicationRedactor(w http.ResponseWriter, r *http.Request, scope *runner.RunnerScope, kind publicationKind) (func(string) string, bool) {
	redact := s.loadRunnerRedactor(r, scope, kind)
	if redact == nil {
		http.Error(w, "Cannot verify credential protection for this publication", http.StatusForbidden)
		return nil, false
	}
	return redact, true
}

func (s *Server) loadRunnerRedactor(r *http.Request, scope *runner.RunnerScope, kind publicationKind) func(string) string {
	if scope.RunnerTaskID == uuid.Nil {
		return nil
	}
	db := database.DB(r.Context())
	task, err := models.FindRunnerTask(db, scope.RunnerTaskID)
	if err != nil {
		return nil
	}
	spec := s.loadPublicationPayload(r, task, scope.OrganizationID)
	if spec == nil {
		return nil
	}
	if kind == binaryArtifactPublication && spec.IsolateRefinementEnv && runner.UsesCodexSubscription(spec.Environment) {
		// Binary content cannot be redacted before publication.
		return nil
	}
	token := bearerToken(r.Header.Get("Authorization"))
	var redact func(string) string
	if (kind == openPullRequestPublication || kind == taskChatPublication) && spec.CodexImplement != nil {
		redact = spec.ImplementPublicationRedactor(db, task, scope, token)
	} else if spec.IsolateRefinementEnv || !runner.UsesCodexSubscription(spec.Environment) {
		redact = spec.OutputRedactor(token)
	}
	if redact == nil {
		return nil
	}
	// Proxy and renewed runner tokens are recorded when issued, outside the payload.
	lifecycle, err := task.FindLifecycle(db)
	if kind == taskChatPublication && (err != nil || lifecycle.State != models.RunnerTaskLogStateActive ||
		(runner.UsesCodexSubscription(spec.Environment) && len(lifecycle.RedactionCiphertext) == 0)) {
		return nil
	}
	if errors.Is(err, models.ErrTaskLogLifecycleNotFound) && !spec.ClaudeSubscription && !spec.CursorSubscription {
		return redact
	}
	if err != nil || ((spec.ClaudeSubscription || spec.CursorSubscription) && len(lifecycle.RedactionCiphertext) == 0) {
		return nil
	}
	issued, err := runnerlogs.OpenRedaction(r.Context(), encryption.ForDB(db, s.encryptor), task.ID, lifecycle.RedactionCiphertext)
	if err != nil {
		return nil
	}
	return func(text string) string { return redact(issued.RedactText(text)) }
}

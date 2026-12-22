package runnerapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

// Only the runner process credential can renew a task's tool credential.
func (s *Server) issueTaskAccessToken(w http.ResponseWriter, r *http.Request) {
	runner, ok := runnerFromContext(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "runner credential is required")
		return
	}
	id, err := uuid.Parse(mux.Vars(r)["task_id"])
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid task ID")
		return
	}
	db := database.DB(r.Context())
	task, err := models.FindRunnerTask(db, id)
	if err != nil && !errors.Is(err, models.ErrRunnerTaskNotFound) {
		writeError(w, http.StatusInternalServerError, "runner task lookup failed")
		return
	}
	if err != nil || task.RunnerID == nil || *task.RunnerID != runner.ID || task.FleetID != runner.FleetID {
		writeError(w, http.StatusNotFound, "runner task not found")
		return
	}
	if task.State != models.RunnerTaskStateRunning || task.CancelRequestedAt != nil || task.StartedAt == nil {
		writeError(w, http.StatusForbidden, "runner task is inactive")
		return
	}
	payload, err := s.encryptor.Decrypt(r.Context(), task.PayloadCiphertext, []byte(id.String()))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "runner authorization is unavailable")
		return
	}
	var spec api.TaskPayload
	if json.Unmarshal(payload, &spec) != nil || len(spec.Authorization) == 0 {
		writeError(w, http.StatusForbidden, "task does not support renewable credentials")
		return
	}
	var scope runneraction.RunnerScope
	if json.Unmarshal(spec.Authorization, &scope) != nil || scope.RunnerTaskID != task.ID || scope.OrganizationID != task.OrganizationID {
		writeError(w, http.StatusForbidden, "runner authorization is invalid")
		return
	}
	if err := runneraction.ValidateRunnerScope(db, &scope); err != nil {
		if errors.Is(err, runneraction.ErrRunnerScopeDenied) {
			writeError(w, http.StatusForbidden, "runner execution is inactive")
			return
		}
		writeError(w, http.StatusInternalServerError, "runner authorization is unavailable")
		return
	}
	for provider := range scope.IntegrationBindings {
		id, err := runneraction.ActiveIntegrationBinding(db, &scope, provider)
		if err != nil {
			delete(scope.IntegrationBindings, provider)
			continue
		}
		connection, err := models.FindIntegrationInTransaction(db, scope.OrganizationID, id)
		if err != nil || connection.State != models.IntegrationStateReady || connection.AppName != provider {
			delete(scope.IntegrationBindings, provider)
		}
	}
	activePRScopes := runneraction.ActiveGitHubPullRequestScopes(db, &scope)
	scope.Scopes = slices.DeleteFunc(scope.Scopes, func(grant runneraction.RunnerToolScope) bool {
		return (grant == runneraction.ScopeIntegrationsCall && len(scope.IntegrationBindings) == 0) ||
			(runneraction.IsGitHubPullRequestScope(grant) && !slices.Contains(activePRScopes, grant))
	})
	timeout := api.DefaultExecutionTimeoutSeconds
	if spec.ExecutionTimeoutSeconds != nil && *spec.ExecutionTimeoutSeconds > 0 {
		timeout = *spec.ExecutionTimeoutSeconds
	}
	now := time.Now()
	deadline := task.StartedAt.Add(time.Duration(timeout) * time.Second)
	expires := now.Add(runneraction.RunnerAccessTokenTTL)
	if deadline.Before(expires) {
		expires = deadline
	}
	if !expires.After(now) {
		writeError(w, http.StatusForbidden, "runner execution timed out")
		return
	}
	// Never recalculate grants from current defaults. The saved scope is the ceiling.
	token, err := runneraction.MintRunnerToken(s.signer, scope, expires.Sub(now))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "runner credential creation failed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, api.RunnerAccessToken{Token: token, ExpiresAt: expires, ExecutionDeadline: deadline})
}

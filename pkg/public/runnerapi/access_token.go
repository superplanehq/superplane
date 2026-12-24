package runnerapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
	if json.Unmarshal(payload, &spec) != nil || (spec.CursorSubscription && !validCursorTask(spec, id)) || (len(spec.Authorization) == 0 && !spec.ClaudeSubscription && !spec.CursorSubscription) {
		writeError(w, http.StatusForbidden, "task does not support renewable credentials")
		return
	}
	now := time.Now()
	deadline := runnerTaskExecutionDeadline(*task.StartedAt, spec)
	expires := now.Add(runneraction.RunnerAccessTokenTTL)
	if deadline.Before(expires) {
		expires = deadline
	}
	if !expires.After(now) {
		writeError(w, http.StatusForbidden, "runner execution timed out")
		return
	}
	credential := api.RunnerAccessToken{ExpiresAt: expires, ExecutionDeadline: deadline}
	if len(spec.Authorization) > 0 {
		token, ok := s.mintTaskToolToken(w, db, task, spec.Authorization, expires.Sub(now))
		if !ok {
			return
		}
		credential.Token = token
	}
	if spec.CursorSubscription {
		token, err := s.mintCursorGrant(db, task, runner.ID, expires)
		if err != nil {
			writeError(w, cursorGrantStatus(err), "Grok Build subscription grant is unavailable")
			return
		}
		credential.CursorSubscriptionToken = token
	}
	if spec.ClaudeSubscription {
		token, ok := s.mintClaudeProxyGrant(w, db, task, expires)
		if !ok {
			return
		}
		credential.ClaudeSubscriptionToken = token
	}
	err = s.recordTokenRedaction(r.Context(), db, task, spec, credential)
	if errors.Is(err, models.ErrTaskLogLifecycleClosed) {
		writeError(w, http.StatusForbidden, "runner task is inactive")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "runner log redaction is unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, credential)
}

func runnerTaskExecutionDeadline(startedAt time.Time, spec api.TaskPayload) time.Time {
	timeout := api.DefaultExecutionTimeoutSeconds
	if spec.ExecutionTimeoutSeconds != nil && *spec.ExecutionTimeoutSeconds > 0 {
		timeout = *spec.ExecutionTimeoutSeconds
	}
	return startedAt.Add(time.Duration(timeout) * time.Second)
}

func (s *Server) recordTokenRedaction(ctx context.Context, db *gorm.DB, task *models.RunnerTask, spec api.TaskPayload, credential api.RunnerAccessToken) error {
	return db.Transaction(func(tx *gorm.DB) error {
		// Serialize renewals with each other and with log finalization.
		lifecycle, err := task.FindLifecycle(tx.Clauses(clause.Locking{Strength: "UPDATE"}))
		if err != nil {
			return err
		}
		if lifecycle.State != models.RunnerTaskLogStateActive {
			return models.ErrTaskLogLifecycleClosed
		}
		encryptor := encryption.ForDB(tx, s.encryptor)
		ciphertext, err := runnerlogs.ExtendRedaction(ctx, encryptor, task.ID, lifecycle.RedactionCiphertext, spec,
			credential.Token, credential.ClaudeSubscriptionToken, credential.CursorSubscriptionToken)
		if err != nil {
			return err
		}
		return task.SaveLogRedaction(tx, ciphertext)
	})
}

func (s *Server) mintTaskToolToken(w http.ResponseWriter, db *gorm.DB, task *models.RunnerTask, authorization json.RawMessage, ttl time.Duration) (string, bool) {
	var scope runneraction.RunnerScope
	if json.Unmarshal(authorization, &scope) != nil || scope.RunnerTaskID != task.ID || scope.OrganizationID != task.OrganizationID {
		writeError(w, http.StatusForbidden, "runner authorization is invalid")
		return "", false
	}
	if runneraction.ValidateRunnerScope(db, &scope) != nil {
		writeError(w, http.StatusForbidden, "runner execution is inactive")
		return "", false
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
	// Never recalculate grants from current defaults. The saved scope is the ceiling.
	token, err := runneraction.MintRunnerToken(s.signer, scope, ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "runner credential creation failed")
		return "", false
	}
	return token, true
}

func (s *Server) mintClaudeProxyGrant(w http.ResponseWriter, db *gorm.DB, task *models.RunnerTask, expires time.Time) (string, bool) {
	var lease *models.FactoryClaudeRunLease
	err := db.Transaction(func(tx *gorm.DB) error {
		var err error
		lease, err = models.FindClaudeRunLease(tx, task.ID)
		if err != nil {
			return err
		}
		if lease == nil {
			return models.ErrClaudeConnectionStale
		}
		_, err = lease.RequireConnection(tx, task, false)
		return err
	})
	if err != nil {
		var busy *models.CodexConnectionBusyError
		status := http.StatusInternalServerError
		if errors.As(err, &busy) {
			status = http.StatusServiceUnavailable
		} else if models.IsPermanentSubscriptionAdmissionError(err) {
			status = http.StatusForbidden
		}
		writeError(w, status, "Claude subscription grant is unavailable")
		return "", false
	}
	ttl := time.Until(expires)
	if ttl <= 0 {
		writeError(w, http.StatusForbidden, "runner execution timed out")
		return "", false
	}
	token, err := runneraction.MintClaudeSubscriptionToken(s.signer, runneraction.ClaudeSubscriptionScope{
		Purpose:        runneraction.ClaudeSubscriptionRunPurpose,
		OrganizationID: task.OrganizationID,
		ConnectionID:   lease.ConnectionID,
		TaskID:         task.ID,
		Generation:     lease.CredentialVersion,
	}, ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Claude subscription grant creation failed")
		return "", false
	}
	return token, true
}

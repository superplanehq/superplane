package public

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/datadog"
	"github.com/superplanehq/superplane/pkg/integrations/gitlab"
	"github.com/superplanehq/superplane/pkg/integrations/jira"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
	"github.com/superplanehq/superplane/pkg/integrations/sentry"
	"github.com/superplanehq/superplane/pkg/integrations/slack"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

// Requests retain the registry's HTTP policies while following runner cancellation.
type integrationCallHTTP struct {
	ctx        context.Context
	underlying core.HTTPContext
}

func (c integrationCallHTTP) Do(request *http.Request) (*http.Response, error) {
	ctx := c.ctx
	if deadline, ok := request.Context().Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		// The response body remains in use after Do returns.
		context.AfterFunc(c.ctx, cancel)
	}
	if core.UsesCredentialRedirectPolicy(request.Context()) {
		ctx = core.WithCredentialRedirectPolicy(ctx)
	}
	return c.underlying.Do(request.WithContext(ctx))
}

func (s *Server) handleRunnerIntegrationAction(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runner.ScopeIntegrationsCall)
	if !ok {
		return
	}
	provider, method := mux.Vars(r)["provider"], mux.Vars(r)["method"]
	db := database.DB(r.Context())
	installation, err := runnerIntegrationInstallation(r, scope, provider)
	if err != nil {
		http.Error(w, "The selected integration is unavailable", http.StatusForbidden)
		return
	}
	name := provider + "." + method
	callable, err := s.registry.GetCallableAction(name)
	if err != nil {
		http.Error(w, "Action does not support SDK calls", http.StatusNotFound)
		return
	}
	if !s.registry.CapabilityEnabled(installation, name) {
		http.Error(w, "The selected integration does not permit this action", http.StatusForbidden)
		return
	}
	var input map[string]any
	if decodeRunnerJSON(w, r, &input, runnerPullRequestBodyMaxBytes) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
	defer cancel()
	execution := &core.ActionCallExecution{ID: scope.NodeExecutionID, RunID: scope.CanvasRunID, RunnerTaskID: scope.RunnerTaskID}
	definition := callable.CallDefinition()
	if definition.RequiresExecutionDeadline {
		execution.Deadline, err = s.runnerIntegrationDeadline(ctx, scope)
		if err != nil || !execution.Deadline.After(time.Now()) {
			http.Error(w, "The runner execution is unavailable", http.StatusForbidden)
			return
		}
		var stop context.CancelFunc
		ctx, stop = context.WithDeadline(ctx, execution.Deadline)
		defer stop()
	}
	// A completed OAuth refresh must persist its rotated token even if the runner disconnects.
	storageContext, stopStorage := context.WithTimeout(context.WithoutCancel(r.Context()), 60*time.Second)
	defer stopStorage()
	integration := contexts.NewIntegrationContext(db.WithContext(storageContext), nil, installation, s.encryptor, s.registry, nil)
	logger := log.WithFields(log.Fields{"provider": provider, "action": method, "run_id": scope.CanvasRunID})
	call := core.ActionCallContext{Context: ctx, Configuration: input, HTTP: integrationCallHTTP{ctx: ctx, underlying: s.registry.HTTPContext()}, Integration: integration, Logger: logger, Execution: execution}
	call.WithResourceLock = func(key string, run func(core.HTTPContext) (any, error)) (any, error) {
		return s.withRunnerResourceLock(ctx, key, run)
	}
	call, err = call.Prepare(callable, definition)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	result, callErr := callable.Call(call)
	persistenceErr := integration.PersistMetadata()
	contextErr := ctx.Err()
	if callErr != nil || persistenceErr != nil || contextErr != nil {
		writeRunnerIntegrationError(w, logger, callErr, persistenceErr, contextErr)
		return
	}
	_ = writeJSON(w, http.StatusOK, result)
}

func (s *Server) withRunnerResourceLock(ctx context.Context, key string, run func(core.HTTPContext) (any, error)) (any, error) {
	db := database.DB(ctx)
	// Release the database connection between attempts so waiters do not fill the pool.
	retry := time.NewTicker(100 * time.Millisecond)
	defer retry.Stop()
	for {
		var locked bool
		var result any
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Raw("SELECT pg_try_advisory_xact_lock(hashtextextended(?, 0))", "runner-resource:"+key).Scan(&locked).Error; err != nil || !locked {
				return err
			}
			// The runner context bounds the call to at most 55 seconds. Keep
			// PostgreSQL from releasing the lock while the provider is responding.
			if err := tx.Exec("SET LOCAL idle_in_transaction_session_timeout = '60s'").Error; err != nil {
				return err
			}
			// Resolve outbound HTTP policy on this transaction as well.
			var err error
			result, err = run(integrationCallHTTP{ctx: ctx, underlying: s.registry.HTTPContextInTransaction(tx)})
			return err
		})
		if err != nil || locked {
			return result, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-retry.C:
		}
	}
}

func (s *Server) runnerIntegrationDeadline(ctx context.Context, scope *runner.RunnerScope) (time.Time, error) {
	db := database.DB(ctx)
	if scope.RunnerTaskID != uuid.Nil {
		task, err := models.FindRunnerTask(db, scope.RunnerTaskID)
		if err != nil || task.OrganizationID != scope.OrganizationID || task.State != models.RunnerTaskStateRunning || task.StartedAt == nil || task.CancelRequestedAt != nil {
			return time.Time{}, fmt.Errorf("runner task is inactive")
		}
		payload, err := s.encryptor.Decrypt(ctx, task.PayloadCiphertext, []byte(task.ID.String()))
		var spec api.TaskPayload
		if err != nil || json.Unmarshal(payload, &spec) != nil {
			return time.Time{}, fmt.Errorf("runner task deadline is unavailable")
		}
		timeout := api.DefaultExecutionTimeoutSeconds
		if spec.ExecutionTimeoutSeconds != nil && *spec.ExecutionTimeoutSeconds > 0 {
			timeout = *spec.ExecutionTimeoutSeconds
		}
		return task.StartedAt.Add(time.Duration(timeout) * time.Second), nil
	}
	// Older credentials have no runner task ID. The node's immutable settings
	// still supply a bounded lifetime without using the short token expiry.
	execution, err := models.FindNodeExecutionInTransaction(db, scope.CanvasID, scope.NodeExecutionID)
	if err != nil || execution.CreatedAt == nil {
		return time.Time{}, fmt.Errorf("runner execution deadline is unavailable")
	}
	timeout := float64(runner.DefaultExecutionTimeoutSeconds)
	if seconds, ok := execution.Configuration.Data()["executionTimeoutSeconds"].(float64); ok && seconds > 0 && seconds <= runner.MaxExecutionTimeoutSecondsRequest {
		timeout = seconds
	}
	return execution.CreatedAt.Add(time.Duration(timeout) * time.Second), nil
}

func runnerIntegrationInstallation(r *http.Request, scope *runner.RunnerScope, provider string) (*models.Integration, error) {
	db := database.DB(r.Context())
	id, err := runner.ActiveIntegrationBinding(db, scope, provider)
	if err != nil {
		return nil, err
	}
	installation, err := models.FindIntegrationInTransaction(db, scope.OrganizationID, id)
	if err != nil {
		return nil, err
	}
	if installation.AppName != provider || installation.State != models.IntegrationStateReady {
		return nil, fmt.Errorf("integration unavailable")
	}
	return installation, nil
}

func writeRunnerIntegrationError(w http.ResponseWriter, logger *log.Entry, callErr, persistenceErr, contextErr error) {
	err := callErr
	if err == nil {
		err = persistenceErr
	}
	if err == nil {
		err = contextErr
	}
	status, reason := classifyRunnerIntegrationError(err)
	if persistenceErr != nil {
		if callErr == nil {
			reason = "metadata_save_failed"
		} else {
			logger = logger.WithField("metadata_save_failed", true)
		}
	}
	if contextErr != nil {
		status = http.StatusGatewayTimeout
	}
	// Provider errors can include URLs or response bodies. Log only a fixed reason and the status.
	logger.WithFields(log.Fields{"reason": reason, "status": status}).Warn("runner integration action failed")
	if errors.Is(callErr, linear.ErrPartialLabelMutation) {
		http.Error(w, "Linear applied some label changes. Read the issue and labels before trying again.", status)
		return
	}
	http.Error(w, "The integration action failed. Check the connection permissions and action inputs.", status)
}

func classifyRunnerIntegrationError(err error) (int, string) {
	var githubError *github.ErrorResponse
	var gitlabError *gitlab.APIError
	var jiraError *jira.APIError
	var slackError *slack.APIError
	var datadogError *datadog.APIError
	var rateLimit *github.RateLimitError
	var abuseLimit *github.AbuseRateLimitError
	var inputError *core.ActionInputError
	switch {
	case errors.Is(err, linear.ErrPartialLabelMutation):
		return http.StatusBadGateway, "partial_label_mutation"
	case errors.As(err, &inputError):
		return http.StatusBadRequest, "action_input_invalid"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return http.StatusGatewayTimeout, "action_context_ended"
	case errors.As(err, &rateLimit), errors.As(err, &abuseLimit):
		return http.StatusTooManyRequests, "provider_rate_limited"
	case errors.As(err, &githubError) && githubError.Response != nil:
		return githubError.Response.StatusCode, "provider_response_error"
	case errors.As(err, &gitlabError):
		return gitlabError.StatusCode, "provider_response_error"
	case errors.Is(err, jira.ErrMissingOAuthAppCredentials):
		if errors.As(err, &jiraError) {
			return jiraError.StatusCode, "jira_oauth_app_credentials_missing"
		}
		return http.StatusBadGateway, "jira_oauth_app_credentials_missing"
	case errors.As(err, &jiraError):
		return jiraError.StatusCode, "provider_response_error"
	case errors.As(err, &slackError):
		if slackError.StatusCode == http.StatusTooManyRequests {
			return http.StatusTooManyRequests, "provider_rate_limited"
		}
		return slackError.StatusCode, "provider_response_error"
	case errors.As(err, &datadogError):
		switch datadogError.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return http.StatusForbidden, "provider_permission_denied"
		case http.StatusNotFound:
			return http.StatusNotFound, "provider_resource_missing"
		case http.StatusTooManyRequests:
			return http.StatusTooManyRequests, "provider_rate_limited"
		case http.StatusBadRequest, http.StatusConflict, http.StatusUnprocessableEntity:
			return datadogError.StatusCode, "provider_response_error"
		default:
			return http.StatusBadGateway, "provider_response_error"
		}
	case errors.Is(err, datadog.ErrErrorTrackingForbidden):
		return http.StatusForbidden, "provider_permission_denied"
	default:
		if status, ok := sentry.StatusCode(err); ok {
			if status == http.StatusTooManyRequests {
				return status, "provider_rate_limited"
			}
			if status >= 400 && status < 600 {
				return status, "provider_response_error"
			}
		}
		return http.StatusBadGateway, "action_call_failed"
	}
}

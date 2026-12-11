package public

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/gorilla/mux"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/jira"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
)

// Requests retain the registry's HTTP policies while following runner cancellation.
type integrationCallHTTP struct {
	ctx        context.Context
	underlying core.HTTPContext
}

func (c integrationCallHTTP) Do(request *http.Request) (*http.Response, error) {
	return c.underlying.Do(request.WithContext(c.ctx))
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
	action, err := s.registry.GetAction(name)
	if err != nil {
		http.Error(w, "Action not found", http.StatusNotFound)
		return
	}
	callable, err := s.registry.GetCallableAction(name)
	if err != nil {
		http.Error(w, "Action does not support SDK calls", http.StatusNotFound)
		return
	}
	if !installation.HasCapabilityEnabled(name) {
		http.Error(w, "The selected integration does not permit this action", http.StatusForbidden)
		return
	}
	var input map[string]any
	if decodeRunnerJSON(w, r, &input, runnerPullRequestBodyMaxBytes) != nil {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
	defer cancel()
	// A completed OAuth refresh must persist its rotated token even if the runner disconnects.
	storageContext, stopStorage := context.WithTimeout(context.WithoutCancel(r.Context()), 60*time.Second)
	defer stopStorage()
	integration := contexts.NewIntegrationContext(db.WithContext(storageContext), nil, installation, s.encryptor, s.registry, nil)
	logger := log.WithFields(log.Fields{"provider": provider, "action": method, "run_id": scope.CanvasRunID})
	call := core.ActionCallContext{Context: ctx, Configuration: input, HTTP: integrationCallHTTP{ctx: ctx, underlying: s.registry.HTTPContext()}, Integration: integration}
	call, err = call.Prepare(action, callable.CallDefinition())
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
	http.Error(w, "The integration action failed. Check the connection permissions and action inputs.", status)
}

func classifyRunnerIntegrationError(err error) (int, string) {
	var githubError *github.ErrorResponse
	var jiraError *jira.APIError
	var rateLimit *github.RateLimitError
	var abuseLimit *github.AbuseRateLimitError
	var inputError *core.ActionInputError
	switch {
	case errors.As(err, &inputError):
		return http.StatusBadRequest, "action_input_invalid"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return http.StatusGatewayTimeout, "action_context_ended"
	case errors.As(err, &rateLimit), errors.As(err, &abuseLimit):
		return http.StatusTooManyRequests, "provider_rate_limited"
	case errors.As(err, &githubError) && githubError.Response != nil:
		return githubError.Response.StatusCode, "provider_response_error"
	case errors.Is(err, jira.ErrMissingOAuthAppCredentials):
		if errors.As(err, &jiraError) {
			return jiraError.StatusCode, "jira_oauth_app_credentials_missing"
		}
		return http.StatusBadGateway, "jira_oauth_app_credentials_missing"
	case errors.As(err, &jiraError):
		return jiraError.StatusCode, "provider_response_error"
	default:
		return http.StatusBadGateway, "action_call_failed"
	}
}

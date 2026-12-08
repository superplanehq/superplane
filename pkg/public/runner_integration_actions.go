package public

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/gorilla/mux"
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
	id, err := runner.ActiveIntegrationBinding(db, scope, provider)
	if err != nil {
		http.Error(w, "This run cannot use this integration", http.StatusForbidden)
		return
	}
	installation, err := models.FindIntegrationInTransaction(db, scope.OrganizationID, id)
	if err != nil || installation.AppName != provider || installation.State != models.IntegrationStateReady {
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
	call := core.ActionCallContext{Context: ctx, Configuration: input, HTTP: integrationCallHTTP{ctx: ctx, underlying: s.registry.HTTPContext()}, Integration: integration}
	if err := call.Validate(action); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	result, err := callable.Call(call)
	if persistenceErr := integration.PersistMetadata(); err == nil {
		err = persistenceErr
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		writeRunnerIntegrationError(w, err)
		return
	}
	_ = writeJSON(w, http.StatusOK, result)
}

func writeRunnerIntegrationError(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	var githubError *github.ErrorResponse
	var jiraError *jira.APIError
	var rateLimit *github.RateLimitError
	var abuseLimit *github.AbuseRateLimitError
	var inputError *core.ActionInputError
	switch {
	case errors.As(err, &inputError):
		status = http.StatusBadRequest
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		status = http.StatusGatewayTimeout
	case errors.As(err, &rateLimit), errors.As(err, &abuseLimit):
		status = http.StatusTooManyRequests
	case errors.As(err, &githubError) && githubError.Response != nil:
		status = githubError.Response.StatusCode
	case errors.As(err, &jiraError):
		status = jiraError.StatusCode
	}
	// Provider error text can include request URLs or response bodies. Keep credentials server-side.
	http.Error(w, "The integration action failed. Check the connection permissions and action inputs.", status)
}

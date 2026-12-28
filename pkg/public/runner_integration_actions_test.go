package public

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/santhosh-tekuri/jsonschema/v6"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/issues"
	"github.com/superplanehq/superplane/pkg/integrations/gitlab"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
	"github.com/superplanehq/superplane/pkg/integrations/pagerduty"
	"github.com/superplanehq/superplane/pkg/integrations/slack"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

type recordingIntegrationAction struct {
	core.Action
	connection     uuid.UUID
	calls          int
	callContext    context.Context
	failure        error
	updateMetadata func(core.IntegrationContext)
}

func (a *recordingIntegrationAction) CallDefinition() core.ActionCallDefinition {
	return a.Action.(core.CallableAction).CallDefinition()
}

func (a *recordingIntegrationAction) Call(ctx core.ActionCallContext) (any, error) {
	a.connection, a.callContext = ctx.Integration.ID(), ctx.Context
	a.calls++
	if a.updateMetadata != nil {
		a.updateMetadata(ctx.Integration)
	}
	return map[string]any{"number": 42}, a.failure
}

type callableTestIntegration struct {
	core.Integration
	action core.Action
}

func (i callableTestIntegration) Actions() []core.Action { return []core.Action{i.action} }

func TestRunnerIntegrationBindingAuthorization(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	installation := models.NewIntegration(uuid.New(), r.Organization.ID, "github", "engineering-github", nil)
	installation.State = models.IntegrationStateReady
	require.NoError(t, db.Create(installation).Error)
	version, source := publishTestIntegrationBinding(t, execution, factory.ID, installation)
	original, err := r.Registry.GetIntegration("github")
	require.NoError(t, err)
	action := &recordingIntegrationAction{Action: &issues.GetIssue{}}
	r.Registry.Integrations["github"] = callableTestIntegration{Integration: original, action: action}
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	request := func(path, body string, status int) {
		t.Helper()
		response := runnerRequest(t, server, http.MethodPost, token, path, body)
		require.Equal(t, status, response.Code, response.Body.String())
		discovery := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tools", "")
		require.Equal(t, http.StatusOK, discovery.Code, discovery.Body.String())
		if status == http.StatusForbidden && path == "/api/v1/runner/integrations/github/actions/getIssue" {
			require.NotContains(t, discovery.Body.String(), "github_get_issue")
		}
		if status == http.StatusOK {
			require.Contains(t, discovery.Body.String(), "github_get_issue")
		}
	}
	const path = "/api/v1/runner/integrations/github/actions/getIssue"
	const input = `{"repository":"acme/api","issueNumber":"42"}`
	request(path, input, http.StatusOK)
	require.Equal(t, installation.ID, action.connection)
	_, bounded := action.callContext.Deadline()
	require.True(t, bounded)
	request(path, `{}`, http.StatusBadRequest)
	request("/api/v1/runner/integrations/jira/actions/getIssue", input, http.StatusForbidden)
	request("/api/v1/runner/integrations/github/actions/runWorkflow", input, http.StatusNotFound)
	require.Equal(t, 1, action.calls)
	// Renaming or recreating a name cannot retarget the published revision.
	require.NoError(t, db.Model(installation).Update("installation_name", "renamed").Error)
	request(path, input, http.StatusOK)
	require.Equal(t, installation.ID, action.connection)
	require.NoError(t, installation.SoftDeleteInTransaction(db))
	replacement := models.NewIntegration(uuid.New(), r.Organization.ID, "github", "engineering-github", nil)
	replacement.State = models.IntegrationStateReady
	require.NoError(t, db.Create(replacement).Error)
	request(path, input, http.StatusForbidden)
	require.Equal(t, 2, action.calls)
	// A live binding replacement does not expand an already issued token.
	for i := range version.Nodes {
		version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{"github": {Uses: "engineering-github", ID: replacement.ID}}}
	}
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	request(path, input, http.StatusForbidden)
	// A newly issued token uses the new connection and rechecks its capability.
	token = runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	request(path, input, http.StatusOK)
	require.Equal(t, replacement.ID, action.connection)
	require.NoError(t, db.Model(replacement).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{{Name: "github.getIssue", State: core.IntegrationCapabilityStateDisabled}})).Error)
	request(path, input, http.StatusForbidden)
	require.NoError(t, db.Model(replacement).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{{Name: "github.getIssue", State: core.IntegrationCapabilityStateEnabled}})).Error)
	originalSource := source.Source
	source.Source = githubToolsTestSource
	require.NoError(t, source.Save(db))
	request(path, input, http.StatusForbidden)
	source.Source = originalSource
	require.NoError(t, source.Save(db))
	otherOrg := support.CreateOrganization(t, r, r.User)
	foreign := models.NewIntegration(uuid.New(), otherOrg.ID, "github", "engineering-github", nil)
	foreign.State = models.IntegrationStateReady
	require.NoError(t, db.Create(foreign).Error)
	for i := range version.Nodes {
		version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{"github": {Uses: "engineering-github", ID: foreign.ID}}}
	}
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	token = runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	request(path, input, http.StatusForbidden)
	// Restore the valid binding so this denial specifically exercises execution completion.
	for i := range version.Nodes {
		version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{"github": {Uses: "engineering-github", ID: replacement.ID}}}
	}
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	token = runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateFinished).Error)
	require.Equal(t, http.StatusForbidden, runnerRequest(t, server, http.MethodPost, token, path, input).Code)
	require.Equal(t, http.StatusForbidden, runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tools", "").Code)
	require.Equal(t, 3, action.calls)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	previousHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(previousHooks) })
	hook := logtest.NewGlobal()
	const providerBody = "secret-provider-token"
	const providerHost = "private-provider.example"
	for _, failure := range []struct {
		err              error
		status           int
		reason           string
		metadataConflict bool
	}{
		{&github.ErrorResponse{Response: &http.Response{
			StatusCode: http.StatusForbidden,
			Request:    &http.Request{Method: http.MethodGet, URL: &url.URL{Scheme: "https", Host: providerHost}},
		}, Message: providerBody}, http.StatusForbidden, "provider_response_error", false},
		{context.DeadlineExceeded, http.StatusGatewayTimeout, "action_context_ended", false},
		{&github.RateLimitError{}, http.StatusTooManyRequests, "provider_rate_limited", false},
		{&github.AbuseRateLimitError{}, http.StatusTooManyRequests, "provider_rate_limited", false},
		{nil, http.StatusBadGateway, "metadata_save_failed", true},
	} {
		hook.Reset()
		action.failure = failure.err
		action.updateMetadata = nil
		if failure.metadataConflict {
			action.updateMetadata = func(integration core.IntegrationContext) {
				require.NoError(t, db.Model(replacement).Update("metadata", datatypes.NewJSONType(map[string]any{"state": "other write"})).Error)
				integration.SetMetadata(map[string]any{"state": "action write"})
			}
		}
		response := runnerRequest(t, server, http.MethodPost, token, path, input)
		require.Equal(t, failure.status, response.Code)
		require.NotContains(t, response.Body.String(), providerBody)
		require.NotContains(t, response.Body.String(), providerHost)

		var failureLogs []*log.Entry
		for _, entry := range hook.AllEntries() {
			text, err := entry.String()
			require.NoError(t, err)
			require.NotContains(t, text, providerBody)
			require.NotContains(t, text, providerHost)
			if entry.Data["run_id"] == execution.RunID && entry.Data["action"] == "getIssue" {
				failureLogs = append(failureLogs, entry)
			}
		}
		require.Len(t, failureLogs, 1)
		require.Equal(t, "github", failureLogs[0].Data["provider"])
		require.Equal(t, failure.reason, failureLogs[0].Data["reason"])
	}
}

func publishTestIntegrationBinding(t *testing.T, execution core.ExecutionContext, factoryID uuid.UUID, installation *models.Integration, additional ...*models.Integration) (*models.CanvasVersion, *models.AutomationSource) {
	t.Helper()
	db := database.DB(t.Context())
	canvasID := uuid.MustParse(execution.WorkflowID)
	version, err := models.FindLiveCanvasVersionInTransaction(db, canvasID)
	require.NoError(t, err)
	bindings := map[string]runner.PublishedIntegrationBinding{}
	var references []string
	for _, connection := range append([]*models.Integration{installation}, additional...) {
		bindings[connection.AppName] = runner.PublishedIntegrationBinding{Uses: connection.InstallationName, ID: connection.ID}
		references = append(references, fmt.Sprintf("%s: {uses: %q}", connection.AppName, connection.InstallationName))
	}
	for i := range version.Nodes {
		version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: bindings}
	}
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	sort.Strings(references)
	source := &models.AutomationSource{ID: uuid.New(), OrganizationID: installation.OrganizationID, FactoryID: factoryID, Name: "SDK integrations", Revision: 1, ArtifactID: canvasID.String(), ArtifactRevision: version.ID.String(), Source: githubToolsTestSource + "integrations: {" + strings.Join(references, ", ") + "}\n"}
	require.NoError(t, source.Save(db))
	return version, source
}

func TestRunnerGitLabSelectedConnection(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	const secret = "gitlab-connection-test-credential"
	var calls, downloads atomic.Int32
	download := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		downloads.Add(1)
		if req.Header.Get("Private-Token") != "" || req.Header.Get("Authorization") != "" {
			t.Error("GitLab credential reached a different origin")
		}
		_, _ = io.WriteString(w, "artifact")
	}))
	t.Cleanup(download.Close)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		if req.Header.Get("Private-Token") != secret {
			t.Error("GitLab did not receive the selected credential")
		}
		switch req.URL.Path {
		case "/api/v4/projects/42/issues/1":
			_, _ = io.WriteString(w, `{"iid":1,"title":"Selected project"}`)
		case "/api/v4/projects/42/issues/2":
			http.Error(w, secret+" https://private-gitlab.example/api", http.StatusForbidden)
		case "/api/v4/projects/42/jobs/8/artifacts":
			http.Redirect(w, req, download.URL+"/signed", http.StatusFound)
		case "/api/v4/projects/42/pipeline":
			http.Redirect(w, req, download.URL+"/unexpected-mutation", http.StatusTemporaryRedirect)
		default:
			t.Errorf("unexpected GitLab request path: %s", req.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(provider.Close)
	connectionID := uuid.New()
	ciphertext, err := r.Encryptor.Encrypt(t.Context(), []byte(secret), []byte(connectionID.String()))
	require.NoError(t, err)
	connection := models.NewIntegration(connectionID, r.Organization.ID, "gitlab", "engineering-gitlab", map[string]any{
		"baseUrl": provider.URL, "authType": gitlab.AuthTypePersonalAccessToken, "accessToken": base64.StdEncoding.EncodeToString(ciphertext),
	})
	connection.State = models.IntegrationStateReady
	connection.Metadata = datatypes.NewJSONType(map[string]any{"projects": []gitlab.ProjectMetadata{{ID: 42}}})
	require.NoError(t, db.Create(connection).Error)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	newToken := func() string { return runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60)) }
	token := newToken()
	invoke := func(method, input string, status int) string {
		t.Helper()
		response := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/integrations/gitlab/actions/"+method, input)
		require.Equal(t, status, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), secret)
		require.NotContains(t, response.Body.String(), "private-gitlab.example")
		return response.Body.String()
	}
	const input = `{"project":"42","issueIid":"1"}`
	invoke("getIssue", input, http.StatusForbidden)
	require.Zero(t, calls.Load())
	version, source := publishTestIntegrationBinding(t, execution, factory.ID, connection)
	token = newToken()
	var issue map[string]any
	require.NoError(t, json.Unmarshal([]byte(invoke("getIssue", input, http.StatusOK)), &issue))
	require.Equal(t, "Selected project", issue["title"])
	assertIntegrationInterfaces(t, server, token, "gitlab.getIssue", "gitlab_get_issue", input, issue)
	discover := func() string {
		t.Helper()
		tokens := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tools", "")
		require.Equal(t, http.StatusOK, tokens.Code)
		return tokens.Body.String()
	}
	require.Contains(t, discover(), "gitlab_get_job_artifacts")
	require.Contains(t, invoke("getJobArtifacts", `{"project":"42","jobId":"8"}`, http.StatusOK), "YXJ0aWZhY3Q=")
	invoke("runPipeline", `{"project":"42"}`, http.StatusBadGateway)
	require.Equal(t, int32(1), downloads.Load())
	previousHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(previousHooks) })
	hook := logtest.NewGlobal()
	invoke("getIssue", `{"project":"42","issueIid":"2"}`, http.StatusForbidden)
	require.NotEmpty(t, hook.AllEntries())
	for _, entry := range hook.AllEntries() {
		text, err := entry.String()
		require.NoError(t, err)
		require.NotContains(t, text, secret)
		require.NotContains(t, text, "private-gitlab.example")
	}
	require.Equal(t, int32(7), calls.Load())
	invoke("getIssue", `{"project":"99","issueIid":"1"}`, http.StatusBadRequest)
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{
		{Name: "gitlab.getIssue", State: core.IntegrationCapabilityStateDisabled},
		{Name: "gitlab.getJobArtifacts", State: core.IntegrationCapabilityStateEnabled},
	})).Error)
	invoke("getIssue", input, http.StatusForbidden)
	require.NotContains(t, discover(), "gitlab_get_issue\"")
	require.Contains(t, discover(), "gitlab_get_job_artifacts")
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{{Name: "gitlab.getIssue", State: core.IntegrationCapabilityStateEnabled}})).Error)
	originalSource := source.Source
	source.Source = githubToolsTestSource
	require.NoError(t, source.Save(db))
	invoke("getIssue", input, http.StatusForbidden)
	source.Source = originalSource
	require.NoError(t, source.Save(db))
	installationName := connection.InstallationName
	setBinding := func(id uuid.UUID) {
		t.Helper()
		for i := range version.Nodes {
			version.Nodes[i].Metadata[runner.IntegrationBindingsMetadataKey] = map[string]runner.PublishedIntegrationBinding{"gitlab": {Uses: installationName, ID: id}}
		}
		require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	}
	otherOrg := support.CreateOrganization(t, r, r.User)
	foreign := models.NewIntegration(uuid.New(), otherOrg.ID, "gitlab", connection.InstallationName, nil)
	foreign.State = models.IntegrationStateReady
	require.NoError(t, db.Create(foreign).Error)
	setBinding(foreign.ID)
	token = newToken()
	invoke("getIssue", input, http.StatusForbidden)
	setBinding(connection.ID)
	token = newToken()
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateFinished).Error)
	invoke("getIssue", input, http.StatusForbidden)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	require.NoError(t, db.Model(connection).Update("installation_name", "retired-gitlab").Error)
	require.NoError(t, connection.SoftDeleteInTransaction(db))
	invoke("getIssue", input, http.StatusForbidden)
	replacement := models.NewIntegration(uuid.New(), r.Organization.ID, "gitlab", installationName, nil)
	replacement.State = models.IntegrationStateReady
	require.NoError(t, db.Create(replacement).Error)
	setBinding(replacement.ID)
	invoke("getIssue", input, http.StatusForbidden)
	require.Equal(t, int32(7), calls.Load())
}

func createSentryTestConnection(t *testing.T, r *support.ResourceRegistry, baseURL, token string) *models.Integration {
	t.Helper()
	id := uuid.New()
	ciphertext, err := r.Encryptor.Encrypt(t.Context(), []byte(token), []byte(id.String()))
	require.NoError(t, err)
	connection := models.NewIntegration(id, r.Organization.ID, "sentry", "engineering-sentry", map[string]any{
		"baseUrl": baseURL, "userToken": base64.StdEncoding.EncodeToString(ciphertext),
	})
	connection.State = models.IntegrationStateReady
	connection.Metadata = datatypes.NewJSONType(map[string]any{"organization": map[string]any{"slug": "engineering"}})
	require.NoError(t, database.DB(t.Context()).Create(connection).Error)
	return connection
}

func TestRunnerSentryActionAuthorization(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	const secret = "sentry-provider-secret"
	const providerBody = "private upstream response"
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer "+secret || req.URL.Path != "/api/0/organizations/engineering/projects/" {
			t.Error("Unexpected Sentry request")
		}
		requests.Add(1)
		switch req.URL.Query().Get("cursor") {
		case "forbidden":
			http.Error(w, providerBody, http.StatusForbidden)
		case "limited":
			http.Error(w, providerBody, http.StatusTooManyRequests)
		default:
			_, _ = io.WriteString(w, `[{"id":"9","slug":"api","name":"API"}]`)
		}
	}))
	t.Cleanup(provider.Close)
	db := database.DB(t.Context())
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	connection := createSentryTestConnection(t, r, provider.URL, secret)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	request := func(body string, status int) string {
		t.Helper()
		response := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/integrations/sentry/actions/listProjects", body)
		require.Equal(t, status, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), secret)
		require.NotContains(t, response.Body.String(), providerBody)
		return response.Body.String()
	}
	request(`{}`, http.StatusForbidden)
	version, source := publishTestIntegrationBinding(t, execution, factory.ID, connection)
	token = runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	require.JSONEq(t, `{"items":[{"id":"9","slug":"api","name":"API"}],"nextCursor":""}`, request(`{}`, http.StatusOK))
	validToken := token
	claims, err := jwt.NewSigner("test").ValidateAndGetClaims(token)
	require.NoError(t, err)
	custom := map[string]string{}
	for key, value := range claims {
		if text, ok := value.(string); ok {
			custom[key] = text
		}
	}
	token, err = jwt.NewSigner("test").GenerateWithClaims(-time.Minute, custom)
	require.NoError(t, err)
	request(`{}`, http.StatusUnauthorized)
	token = validToken
	previousHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(previousHooks) })
	hook := logtest.NewGlobal()
	request(`{"cursor":"forbidden"}`, http.StatusForbidden)
	request(`{"cursor":"limited"}`, http.StatusTooManyRequests)
	for _, entry := range hook.AllEntries() {
		text, err := entry.String()
		require.NoError(t, err)
		require.NotContains(t, text, secret)
		require.NotContains(t, text, providerBody)
	}
	capability := models.CapabilityState{Name: "sentry.listProjects", State: core.IntegrationCapabilityStateDisabled}
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{capability})).Error)
	request(`{}`, http.StatusForbidden)
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{})).Error)
	originalSource := source.Source
	source.Source = githubToolsTestSource
	require.NoError(t, source.Save(db))
	request(`{}`, http.StatusForbidden)
	source.Source = originalSource
	require.NoError(t, source.Save(db))
	otherOrg := support.CreateOrganization(t, r, r.User)
	foreign := models.NewIntegration(uuid.New(), otherOrg.ID, "sentry", connection.InstallationName, nil)
	foreign.State = models.IntegrationStateReady
	require.NoError(t, db.Create(foreign).Error)
	setBinding := func(id uuid.UUID) {
		t.Helper()
		for i := range version.Nodes {
			version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{
				"sentry": {Uses: connection.InstallationName, ID: id},
			}}
		}
		require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	}
	setBinding(foreign.ID)
	request(`{}`, http.StatusForbidden) // The active token still refers to the old connection.
	token = runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	request(`{}`, http.StatusForbidden) // The new binding is not in the runner's tenant.
	setBinding(connection.ID)
	token = runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateFinished).Error)
	request(`{}`, http.StatusForbidden)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	require.NoError(t, db.Model(connection).Update("state", models.IntegrationStatePending).Error)
	request(`{}`, http.StatusForbidden)
	require.NoError(t, db.Model(connection).Update("state", models.IntegrationStateReady).Error)
	require.NoError(t, connection.SoftDeleteInTransaction(db))
	request(`{}`, http.StatusForbidden)
	require.EqualValues(t, 3, requests.Load())
}

type slackTestHTTP func(*http.Request) (*http.Response, error)

func (f slackTestHTTP) Do(req *http.Request) (*http.Response, error) { return f(req) }

type providerTestIntegration struct {
	core.Integration
	http core.HTTPContext
}

func (i providerTestIntegration) Actions() []core.Action {
	actions := i.Integration.Actions()
	for index, action := range actions {
		if callable, ok := action.(core.CallableIntegrationAction); ok {
			actions[index] = providerTestCanvasAction{action, providerTestAction{callable, i.http}}
		}
	}
	return actions
}

func (i providerTestIntegration) RunnerActions() []core.CallableIntegrationAction {
	actions := i.Integration.(core.RunnerActionProvider).RunnerActions()
	for index, action := range actions {
		actions[index] = providerTestAction{action, i.http}
	}
	return actions
}

type providerTestCanvasAction struct {
	core.Action
	call providerTestAction
}

func (a providerTestCanvasAction) CallDefinition() core.ActionCallDefinition {
	return a.call.CallDefinition()
}
func (a providerTestCanvasAction) Call(ctx core.ActionCallContext) (any, error) {
	return a.call.Call(ctx)
}

type providerTestAction struct {
	core.CallableIntegrationAction
	http core.HTTPContext
}

func (a providerTestAction) Call(ctx core.ActionCallContext) (any, error) {
	ctx.HTTP = a.http
	return a.CallableIntegrationAction.Call(ctx)
}

func createLinearTestConnection(t *testing.T, r *support.ResourceRegistry, accessToken string) *models.Integration {
	t.Helper()
	db := database.DB(t.Context())
	connection := models.NewIntegration(uuid.New(), r.Organization.ID, "linear", "engineering-linear", nil)
	connection.State = models.IntegrationStateReady
	require.NoError(t, db.Create(connection).Error)
	integration := contexts.NewIntegrationContext(db, nil, connection, r.Encryptor, r.Registry, nil)
	require.NoError(t, integration.SetSecret(linear.OAuthAccessToken, []byte(accessToken)))
	return connection
}

func TestRunnerLinearBindingAuthorization(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	const providerToken = "private-linear-provider-token"
	calls := 0
	r.Registry.Integrations["linear"] = providerTestIntegration{Integration: &linear.Linear{}, http: slackTestHTTP(func(request *http.Request) (*http.Response, error) {
		calls++
		if request.Header.Get("Authorization") != "Bearer "+providerToken {
			t.Error("Linear did not receive the selected connection's token")
		}
		return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(providerToken))}, nil
	})}
	connection := createLinearTestConnection(t, r, providerToken)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	issue := func(token string, status int) {
		t.Helper()
		response := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/integrations/linear/actions/getIssue", `{"issue":"ENG-42"}`)
		require.Equal(t, status, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), providerToken)
	}
	discover := func(token string, name string, want bool) {
		t.Helper()
		response := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tools", "")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, want, strings.Contains(response.Body.String(), `"`+name+`"`))
	}
	newToken := func() string { return runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60)) }
	unselected := newToken()
	issue(unselected, http.StatusForbidden)
	discover(unselected, "linear_get_issue", false)
	version, source := publishTestIntegrationBinding(t, execution, factory.ID, connection)
	token := newToken()
	discover(token, "linear_get_issue", true)
	discover(token, "linear_list_teams", true)
	issue(unselected, http.StatusForbidden)
	previousHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(previousHooks) })
	hook := logtest.NewGlobal()
	issue(token, http.StatusBadGateway)
	for _, entry := range hook.AllEntries() {
		text, err := entry.String()
		require.NoError(t, err)
		require.NotContains(t, text, providerToken)
	}
	require.Equal(t, 1, calls)
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{
		{Name: "linear.getIssue", State: core.IntegrationCapabilityStateDisabled},
		{Name: "linear.listTeams", State: core.IntegrationCapabilityStateEnabled},
	})).Error)
	issue(token, http.StatusForbidden)
	discover(token, "linear_get_issue", false)
	discover(token, "linear_list_teams", true)
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{})).Error)
	require.NoError(t, db.Model(connection).Update("state", models.IntegrationStateError).Error)
	issue(token, http.StatusForbidden)
	discover(token, "linear_list_teams", false)
	require.NoError(t, db.Model(connection).Update("state", models.IntegrationStateReady).Error)
	originalSource := source.Source
	source.Source = githubToolsTestSource
	require.NoError(t, source.Save(db))
	issue(token, http.StatusForbidden)
	source.Source = originalSource
	require.NoError(t, source.Save(db))
	otherOrg := support.CreateOrganization(t, r, r.User)
	foreign := models.NewIntegration(uuid.New(), otherOrg.ID, "linear", connection.InstallationName, nil)
	foreign.State = models.IntegrationStateReady
	require.NoError(t, db.Create(foreign).Error)
	setBinding := func(id uuid.UUID) {
		for i := range version.Nodes {
			version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{
				"linear": {Uses: connection.InstallationName, ID: id},
			}}
		}
		require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	}
	setBinding(foreign.ID)
	issue(newToken(), http.StatusForbidden)
	setBinding(connection.ID)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateFinished).Error)
	issue(token, http.StatusForbidden)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	require.NoError(t, connection.SoftDeleteInTransaction(db))
	replacement := createLinearTestConnection(t, r, "replacement-linear-token")
	issue(token, http.StatusForbidden)
	setBinding(replacement.ID)
	issue(token, http.StatusForbidden)
	require.Equal(t, 1, calls)
}

func createSlackTestConnection(t *testing.T, r *support.ResourceRegistry, botToken, signingSecret string) *models.Integration {
	t.Helper()
	connectionID := uuid.New()
	config := map[string]any{}
	for key, value := range map[string]string{"botToken": botToken, "signingSecret": signingSecret} {
		ciphertext, err := r.Encryptor.Encrypt(t.Context(), []byte(value), []byte(connectionID.String()))
		require.NoError(t, err)
		config[key] = base64.StdEncoding.EncodeToString(ciphertext)
	}
	connection := models.NewIntegration(connectionID, r.Organization.ID, "slack", "engineering-slack", config)
	connection.State = models.IntegrationStateReady
	require.NoError(t, database.DB(t.Context()).Create(connection).Error)
	return connection
}

func TestRunnerSlackMessagePermalinkInterfaces(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	const botToken = "test-slack-bot-token"
	connection := createSlackTestConnection(t, r, botToken, "test-slack-signing-secret")
	publishTestIntegrationBinding(t, execution, factory.ID, connection)
	token := runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	const permalink = "https://example.slack.com/archives/C42/p1700000000000001"
	r.Registry.Integrations["slack"] = providerTestIntegration{Integration: &slack.Slack{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "Bearer "+botToken, req.Header.Get("Authorization"))
		body := fmt.Sprintf(`{"ok":true,"channel":"C42","permalink":%q}`, permalink)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	assertIntegrationInterfaces(t, server, token, "slack.getMessagePermalink", "slack_get_message_permalink",
		`{"channel":"C42","ts":"1700.000001"}`, map[string]any{"channel": "C42", "permalink": permalink})
}

func TestRunnerSlackInteractionLifecycle(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	const botToken, secret = "test-slack-bot-token", "test-slack-signing-secret"
	connection := createSlackTestConnection(t, r, botToken, secret)
	const sendPath = "/api/v1/runner/integrations/slack/actions/"
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	withoutBinding := runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	version, _ := publishTestIntegrationBinding(t, execution, factory.ID, connection)
	token := runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	var actionID string
	var providerCalls int
	postBody := `{"ok":true,"channel":"C42","ts":"1700.000001","message":{"text":"Ready"}}`
	completionBody := `{"ok":true,"files":[{"id":"F42"}]}`
	var stages []string
	// Keep the real registry definition, runner dispatch, Slack client and store.
	r.Registry.Integrations["slack"] = providerTestIntegration{Integration: &slack.Slack{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		respond := func(body string) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		switch req.URL.Path {
		case "/api/files.getUploadURLExternal":
			stages = append(stages, "allocate")
			require.Equal(t, "Bearer "+botToken, req.Header.Get("Authorization"))
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, "filename=report.txt&length=2", string(body))
			return respond(`{"ok":true,"file_id":"F42","upload_url":"https://files.slack.com/upload/v1/private-ticket"}`)
		case "/upload/v1/private-ticket":
			stages = append(stages, "bytes")
			require.Equal(t, "files.slack.com", req.URL.Host)
			require.Empty(t, req.Header.Get("Authorization"))
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, "hi", string(body))
			return respond("OK - 2")
		case "/api/files.completeUploadExternal":
			stages = append(stages, "complete")
			require.Equal(t, "Bearer "+botToken, req.Header.Get("Authorization"))
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.JSONEq(t, `{"files":[{"id":"F42"}],"channel_id":"C42","thread_ts":"1700.000001"}`, string(body))
			return respond(completionBody)
		}
		providerCalls++
		require.Equal(t, "/api/chat.postMessage", req.URL.Path)
		require.Equal(t, "Bearer "+botToken, req.Header.Get("Authorization"))
		var input struct {
			Blocks []struct {
				Elements []struct {
					ActionID string `json:"action_id"`
				}
			}
		}
		require.NoError(t, json.NewDecoder(req.Body).Decode(&input))
		if len(input.Blocks) != 0 {
			actionID = input.Blocks[1].Elements[0].ActionID
		}
		return respond(postBody)
	})}
	rawCall := func(credential, method, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		response := runnerRequest(t, server, http.MethodPost, credential, sendPath+method, body)
		require.Equal(t, status, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), botToken)
		require.NotContains(t, response.Body.String(), secret)
		require.NotContains(t, response.Body.String(), "private-ticket")
		return response
	}
	call := func(method, body string) map[string]any {
		t.Helper()
		var result map[string]any
		require.NoError(t, json.Unmarshal(rawCall(token, method, body, http.StatusOK).Body.Bytes(), &result))
		return result
	}
	const send = `{"channel":"C42","text":"Ready"}`
	rawCall(withoutBinding, "sendTextMessage", send, http.StatusForbidden)
	require.Zero(t, providerCalls)
	tools := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tools", "")
	require.Equal(t, http.StatusOK, tools.Code)
	require.Contains(t, tools.Body.String(), "slack_get_interaction")
	require.Equal(t, "1700.000001", call("sendTextMessage", send)["ts"])
	start := func(timeout int) string {
		t.Helper()
		result := call("waitForButtonClick", fmt.Sprintf(`{"channel":"C42","message":"Approve?","buttons":[{"name":"Yes","value":"yes"}],"timeout":%d}`, timeout))
		require.Equal(t, "pending", result["state"])
		require.Equal(t, "1700.000001", result["ts"])
		return fmt.Sprintf(`{"operationId":%q}`, result["operationId"])
	}
	click := func(channel, value, user, signatureSecret string, status int) {
		t.Helper()
		payload := fmt.Sprintf(`{"type":"block_actions","container":{"message_ts":"1700.000001"},"channel":{"id":%q},"user":{"id":%q},"actions":[{"type":"button","action_id":%q,"value":%q}]}`, channel, user, actionID, value)
		body := url.Values{"payload": {payload}}.Encode()
		timestamp := fmt.Sprint(time.Now().Unix())
		sign := hmac.New(sha256.New, []byte(signatureSecret))
		fmt.Fprintf(sign, "v0:%s:%s", timestamp, body)
		request := httptest.NewRequest(http.MethodPost, server.BasePath+"/integrations/"+connection.ID.String()+"/interactions", strings.NewReader(body))
		request.Header.Set("X-Slack-Request-Timestamp", timestamp)
		request.Header.Set("X-Slack-Signature", fmt.Sprintf("v0=%x", sign.Sum(nil)))
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, request)
		require.Equal(t, status, response.Code, response.Body.String())
	}
	ref := start(60)
	click("C42", "yes", "U1", "wrong-secret", http.StatusBadRequest)
	click("C42", "other", "U1", secret, http.StatusOK)
	click("C99", "yes", "U1", secret, http.StatusOK)
	require.Equal(t, "pending", call("getInteraction", ref)["state"])
	click("C42", "yes", "U1", secret, http.StatusOK)
	click("C42", "yes", "U2", secret, http.StatusOK)
	result := call("getInteraction", ref)
	require.Equal(t, "completed", result["state"])
	require.Equal(t, "U1", result["clickedBy"])
	require.Equal(t, "yes", result["value"])
	assertIntegrationInterfaces(t, server, token, "slack.getInteraction", "slack_get_interaction", ref, result)
	ref = start(60)
	require.Equal(t, "canceled", call("cancelInteraction", ref)["state"])
	click("C42", "yes", "U1", secret, http.StatusOK)
	require.Equal(t, "canceled", call("getInteraction", ref)["state"])
	ref = start(1)
	time.Sleep(time.Second)
	click("C42", "yes", "U1", secret, http.StatusOK)
	require.Equal(t, "timed_out", call("getInteraction", ref)["state"])
	postBody = `{"ok":false,"error":"missing_scope"}`
	failure := call("waitForButtonClick", `{"channel":"C42","message":"Approve?"}`)
	require.Equal(t, "failed", failure["state"])
	require.Equal(t, "slack_access_denied", failure["failure"])

	other, otherFactory, _ := mustTaskLinkedAgentRun(t, r)
	publishTestIntegrationBinding(t, other, otherFactory.ID, connection)
	otherToken := runnerTokenFrom(runner.AttachRunnerEnv(other, nil, 60))
	rawCall(otherToken, "getInteraction", ref, http.StatusNotFound)
	rawCall(otherToken, "cancelInteraction", ref, http.StatusNotFound)
	upload := func() string {
		t.Helper()
		result := call("uploadFile", `{"filename":"report.txt","length":2,"contentBase64":"aGk="}`)
		require.Equal(t, "pending", result["state"])
		require.Equal(t, "F42", result["fileId"])
		return fmt.Sprintf(`{"operationId":%q}`, result["operationId"])
	}
	completeInput := func(ref string) string {
		return strings.TrimSuffix(ref, "}") + `,"channel":"C42","threadTs":"1700.000001"}`
	}
	file := upload()
	require.Equal(t, []string{"allocate", "bytes"}, stages)
	require.Equal(t, "pending", call("getFileUpload", file)["state"])
	rawCall(otherToken, "completeFileUpload", completeInput(file), http.StatusNotFound)
	require.Equal(t, "completed", call("completeFileUpload", completeInput(file))["state"])
	rawCall(token, "completeFileUpload", completeInput(file), http.StatusConflict)
	rawCall(token, "cancelFileUpload", file, http.StatusConflict)
	require.Equal(t, []string{"allocate", "bytes", "complete"}, stages)
	file = upload()
	require.Equal(t, "canceled", call("cancelFileUpload", file)["state"])
	rawCall(token, "completeFileUpload", completeInput(file), http.StatusConflict)
	file = upload()
	completionBody = `{"ok":false,"error":"file_not_found"}`
	require.Equal(t, "failed", call("completeFileUpload", completeInput(file))["state"])
	require.Equal(t, "failed", call("getFileUpload", file)["state"])

	// Restore the durable claim left behind when the process cannot record Slack's result.
	file = upload()
	var uploadRef struct{ OperationID string }
	require.NoError(t, json.Unmarshal([]byte(file), &uploadRef))
	key := "slack-runner-operation:" + uploadRef.OperationID
	claimAt := time.Now().UTC()
	setClaim := func(startedAt time.Time) {
		t.Helper()
		require.NoError(t, models.UpdateOrderedPublication(db, connection.ID, key, func(record *core.OrderedPublication) error {
			var payload map[string]any
			if err := json.Unmarshal(record.Payload, &payload); err != nil {
				return err
			}
			payload["InFlight"] = true
			payload["completionStartedAt"] = startedAt
			encoded, err := json.Marshal(payload)
			record.Payload = encoded
			return err
		}))
	}
	setClaim(claimAt)
	stagesBeforeRecovery := len(stages)
	require.Equal(t, "pending", call("getFileUpload", file)["state"])
	rawCall(token, "completeFileUpload", completeInput(file), http.StatusConflict)
	setClaim(claimAt.Add(-3 * time.Minute))
	abandoned := call("getFileUpload", file)
	require.Equal(t, "failed", abandoned["state"])
	require.Equal(t, "upload_completion_unconfirmed", abandoned["failure"])
	rawCall(token, "completeFileUpload", completeInput(file), http.StatusConflict)
	rawCall(token, "cancelFileUpload", file, http.StatusConflict)
	require.Len(t, stages, stagesBeforeRecovery)

	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{
		{Name: "slack.sendTextMessage", State: core.IntegrationCapabilityStateDisabled},
	})).Error)
	rawCall(token, "sendTextMessage", send, http.StatusForbidden)
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{})).Error)
	for _, state := range []string{models.IntegrationStateError, models.IntegrationStateReady} {
		require.NoError(t, db.Model(connection).Update("state", state).Error)
		if state != models.IntegrationStateReady {
			rawCall(token, "sendTextMessage", send, http.StatusForbidden)
		}
	}
	require.NoError(t, connection.SoftDeleteInTransaction(db))
	rawCall(token, "sendTextMessage", send, http.StatusForbidden)
	require.NoError(t, db.Unscoped().Model(connection).Update("deleted_at", nil).Error)
	foreignOrg := support.CreateOrganization(t, r, r.User)
	foreign := models.NewIntegration(uuid.New(), foreignOrg.ID, "slack", connection.InstallationName, nil)
	foreign.State = models.IntegrationStateReady
	require.NoError(t, db.Create(foreign).Error)
	validNodes := version.Nodes
	version.Nodes = append(version.Nodes[:0:0], version.Nodes...)
	for i := range version.Nodes {
		version.Nodes[i].Metadata = map[string]any{}
		version.Nodes[i].Metadata[runner.IntegrationBindingsMetadataKey] = map[string]runner.PublishedIntegrationBinding{"slack": {Uses: connection.InstallationName, ID: foreign.ID}}
	}
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	rawCall(token, "sendTextMessage", send, http.StatusForbidden)
	rawCall(runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60)), "sendTextMessage", send, http.StatusForbidden)
	require.NoError(t, db.Model(version).Update("nodes", validNodes).Error)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", execution.RunID).Update("state", models.CanvasRunStateCancelling).Error)
	rawCall(token, "sendTextMessage", send, http.StatusForbidden)
	require.Equal(t, 5, providerCalls)
}

func assertIntegrationInterfaces(t *testing.T, server *Server, token, action, tool, input string, expected map[string]any) {
	t.Helper()
	httpServer := httptest.NewServer(server.Router)
	t.Cleanup(httpServer.Close)
	const script = `
const assert = require("node:assert/strict");
const {spawnSync} = require("node:child_process");
const {superplane} = require("./superplane_mcp/sdk");
const {createHandler} = require("./superplane_mcp/server");
(async () => {
  const [action, tool, json] = process.argv.slice(1);
  const [provider, method] = action.split(".");
  const input = JSON.parse(json);
  const sdk = await superplane[provider][method](input);
  const cli = spawnSync(process.execPath, ["task_cli.js", "integrations", "call", action, "--json", json], {encoding:"utf8"});
  assert.equal(cli.status, 0, cli.stderr);
  assert.deepEqual(JSON.parse(cli.stdout), sdk);
  const handle = createHandler();
  const transport = {sendResult: (_id,result) => assert.deepEqual(result.structuredContent,{result:sdk}), sendError: (_id,_code,message) => assert.fail(message)};
  await handle({id:1,method:"tools/call",params:{name:tool,arguments:input}},transport);
  process.stdout.write(JSON.stringify(sdk));
})().catch(error => {console.error(error.message); process.exitCode = 1;});`
	cmd := exec.CommandContext(t.Context(), "node", "-e", script, action, tool, input) // #nosec G204 -- executable and script are fixed test fixtures.
	cmd.Dir = filepath.Join("..", "components", "runner")
	cmd.Env = append(cmd.Environ(), "SUPERPLANE_BASE_URL="+httpServer.URL, "SUPERPLANE_RUNNER_TOKEN="+token,
		"SUPERPLANE_RUNNER_TOKEN_FILE=")
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
	var result map[string]any
	require.NoError(t, json.Unmarshal(output, &result))
	require.Equal(t, expected, result)
}

type pagerDutyRuntimeCase struct {
	Method, Input, Verb, Path, Response string
}

func TestRunnerPagerDutyDispatch(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	const apiToken = "test-pagerduty-token"
	newConnection := func(org uuid.UUID) *models.Integration {
		id := uuid.New()
		secret, err := r.Encryptor.Encrypt(t.Context(), []byte(apiToken), []byte(id.String()))
		require.NoError(t, err)
		connection := models.NewIntegration(id, org, "pagerduty", "on-call", map[string]any{
			"region": "us", "authType": "apiToken", "apiToken": base64.StdEncoding.EncodeToString(secret),
		})
		connection.State = models.IntegrationStateReady
		require.NoError(t, db.Create(connection).Error)
		return connection
	}
	connection := newConnection(r.Organization.ID)
	withoutBinding := runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	version, _ := publishTestIntegrationBinding(t, execution, factory.ID, connection)
	token := runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	const incident = `{"incident":{"id":"PINC","title":"Database alert","responder_requests":[{"id":"PREQ"}]}}`
	const window = `{"maintenance_window":{"id":"PMW"}}`
	const target = `{"id":"PUSER","type":"user_reference"}`
	const actor = `"fromEmail":"oncall@example.com"`
	page := func(key, item string) string {
		return fmt.Sprintf(`{%q:[%s],"limit":2,"offset":0,"more":true,"total":null}`, key, item)
	}
	start := time.Now().Add(time.Hour).UTC()
	end := start.Add(time.Hour)
	cases := []pagerDutyRuntimeCase{
		{"createIncident", `{"service":"PSVC","title":"Database alert",` + actor + `}`, "POST", "/incidents", incident},
		{"updateIncident", `{"incidentId":"PINC","title":"Database alert",` + actor + `}`, "PUT", "/incidents/PINC", incident},
		{"acknowledgeIncident", `{"incidentId":"PINC",` + actor + `}`, "PUT", "/incidents/PINC", incident},
		{"resolveIncident", `{"incidentId":"PINC",` + actor + `}`, "PUT", "/incidents/PINC", incident},
		{"escalateIncident", `{"incidentId":"PINC",` + actor + `}`, "PUT", "/incidents/PINC", incident},
		{"annotateIncident", `{"incidentId":"PINC","content":"Investigating",` + actor + `}`, "POST", "/incidents/PINC/notes", `{"note":{"id":"PNOTE"}}`},
		{"listIncidents", `{"limit":2,"offset":0,"total":false}`, "GET", "/incidents", page("incidents", `{"id":"PINC"}`)},
		{"listNotes", `{"incidentId":"PINC"}`, "GET", "/incidents/PINC/notes", `{"notes":[{"id":"PNOTE","content":"Investigating"}]}`},
		{"listLogEntries", `{"incidentId":"PINC"}`, "GET", "/incidents/PINC/log_entries", page("log_entries", `{"id":"PLOG"}`)},
		{"snoozeIncident", `{"incidentId":"PINC",` + actor + `}`, "POST", "/incidents/PINC/snooze", incident},
		{"getIncident", `{"incidentId":"PINC"}`, "GET", "/incidents/PINC", incident},
		{"assignIncident", `{"incidentId":"PINC","assignees":["PUSER"],` + actor + `}`, "PUT", "/incidents/PINC", incident},
		{"listUsers", `{"query":"On Call"}`, "GET", "/users", page("users", `{"id":"PUSER"}`)},
		{"listServices", `{}`, "GET", "/services", page("services", `{"id":"PSVC"}`)},
		{"listTeams", `{}`, "GET", "/teams", page("teams", `{"id":"PTEAM"}`)},
		{"listSchedules", `{}`, "GET", "/schedules", page("schedules", `{"id":"PSCHED"}`)},
		{"getSchedule", `{"scheduleId":"PSCHED"}`, "GET", "/schedules/PSCHED", `{"schedule":{"id":"PSCHED"}}`},
		{"listEscalationPolicies", `{}`, "GET", "/escalation_policies", page("escalation_policies", `{"id":"PPOLICY"}`)},
		{"getEscalationPolicy", `{"escalationPolicyId":"PPOLICY"}`, "GET", "/escalation_policies/PPOLICY", `{"escalation_policy":{"id":"PPOLICY"}}`},
		{"listOnCalls", `{"earliest":false}`, "GET", "/oncalls", page("oncalls", `{"user":{"id":"PUSER"},"schedule":null}`)},
		{"listMaintenanceWindows", `{"filter":"open"}`, "GET", "/maintenance_windows", page("maintenance_windows", `{"id":"PMW"}`)},
		{"getMaintenanceWindow", `{"maintenanceWindowId":"PMW"}`, "GET", "/maintenance_windows/PMW", window},
		{"createMaintenanceWindow", fmt.Sprintf(`{"startTime":%q,"endTime":%q,"services":["PSVC"],%s}`, start.Format(time.RFC3339), end.Format(time.RFC3339), actor), "POST", "/maintenance_windows", window},
		{"updateMaintenanceWindow", `{"maintenanceWindowId":"PMW","description":""}`, "PUT", "/maintenance_windows/PMW", window},
		{"deleteMaintenanceWindow", `{"maintenanceWindowId":"PMW"}`, "DELETE", "/maintenance_windows/PMW", ""},
		{"requestResponders", `{"incidentId":"PINC","requesterId":"PREPORTER","message":"Please assist","targets":[` + target + `]}`, "POST", "/incidents/PINC/responder_requests", `{"responder_request":{"id":"PREQ"}}`},
		{"getResponderRequest", `{"incidentId":"PINC","responderRequestId":"PREQ"}`, "GET", "/incidents/PINC", incident},
		{"cancelResponderRequest", `{"incidentId":"PINC","requesterId":"PREPORTER","targets":[` + target + `]}`, "PUT", "/incidents/PINC/responder_requests/cancel", `{"responder_request_targets":[{"id":"PUSER","type":"user_reference","result":"joined"}]}`},
	}
	var providerCalls atomic.Int32
	var failProvider atomic.Bool
	const privateBody = "provider-private-error-body"
	responses := map[string]string{}
	for _, tc := range cases {
		responses[tc.Verb+" "+tc.Path] = tc.Response
	}
	r.Registry.Integrations["pagerduty"] = providerTestIntegration{Integration: &pagerduty.PagerDuty{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		providerCalls.Add(1)
		if req.Header.Get("Authorization") != "Token token="+apiToken {
			return nil, fmt.Errorf("wrong provider authorization")
		}
		status, body := http.StatusOK, ""
		if failProvider.Load() {
			status, body = http.StatusTooManyRequests, privateBody
		} else {
			var ok bool
			body, ok = responses[req.Method+" "+req.URL.Path]
			if !ok {
				return nil, fmt.Errorf("unexpected PagerDuty request")
			}
			if req.Method == http.MethodDelete {
				status = http.StatusNoContent
			}
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	request := func(credential string, status int) {
		t.Helper()
		response := runnerRequest(t, server, http.MethodPost, credential, "/api/v1/runner/integrations/pagerduty/actions/getIncident", `{"incidentId":"PINC"}`)
		require.Equal(t, status, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), privateBody)
		require.NotContains(t, response.Body.String(), apiToken)
	}
	request(withoutBinding, http.StatusForbidden)
	require.Zero(t, providerCalls.Load())
	assertPagerDutyRuntimeParity(t, server, token, cases)
	// Annotation makes one additional read on each of the three surfaces.
	require.EqualValues(t, 3*(len(cases)+1), providerCalls.Load())
	beforeDenials := providerCalls.Load()
	discover := func() string {
		res := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tools", "")
		require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		return res.Body.String()
	}
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{
		{Name: "pagerduty.getIncident", State: core.IntegrationCapabilityStateDisabled},
		{Name: "pagerduty.listIncidents", State: core.IntegrationCapabilityStateEnabled},
	})).Error)
	request(token, http.StatusForbidden)
	require.NotContains(t, discover(), `"pagerduty_get_incident"`)
	require.Contains(t, discover(), `"pagerduty_list_incidents"`)
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{})).Error)
	require.NoError(t, db.Model(connection).Update("state", models.IntegrationStatePending).Error)
	request(token, http.StatusForbidden)
	require.NoError(t, db.Model(connection).Update("state", models.IntegrationStateReady).Error)
	validNodes := append(datatypes.JSONSlice[models.Node](nil), version.Nodes...)
	bind := func(newID uuid.UUID) {
		t.Helper()
		for i := range version.Nodes {
			version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{"pagerduty": {Uses: "on-call", ID: newID}}}
		}
		require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	}
	otherOrg := support.CreateOrganization(t, r, r.User)
	for _, id := range []uuid.UUID{newConnection(otherOrg.ID).ID, uuid.New()} {
		bind(id)
		// Keep the signed and live IDs identical to exercise the installation lookup.
		signer := jwt.NewSigner("test")
		scope, err := runner.ParseRunnerToken(signer, token)
		require.NoError(t, err)
		scope.IntegrationBindings["pagerduty"] = runner.PublishedIntegrationBinding{Uses: "on-call", ID: id}
		credential, err := runner.MintRunnerToken(signer, *scope, time.Minute)
		require.NoError(t, err)
		request(credential, http.StatusForbidden)
	}
	require.NoError(t, db.Model(connection).Update("installation_name", "retired").Error)
	bind(newConnection(r.Organization.ID).ID)
	request(token, http.StatusForbidden)
	require.NoError(t, db.Model(version).Update("nodes", validNodes).Error)
	require.NoError(t, connection.SoftDeleteInTransaction(db))
	request(token, http.StatusForbidden)
	require.NoError(t, db.Unscoped().Model(connection).Update("deleted_at", nil).Error)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateFinished).Error)
	request(token, http.StatusForbidden)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	var activeRun models.CanvasRun
	require.NoError(t, db.First(&activeRun, "id = ?", execution.RunID).Error)
	runState := activeRun.State
	require.NoError(t, db.Model(&activeRun).Update("state", models.CanvasRunStateCancelling).Error)
	request(token, http.StatusForbidden)
	require.NoError(t, db.Model(&activeRun).Update("state", runState).Error)
	require.Equal(t, beforeDenials, providerCalls.Load())
	previousHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(previousHooks) })
	hook := logtest.NewGlobal()
	failProvider.Store(true)
	request(token, http.StatusTooManyRequests)
	require.Equal(t, beforeDenials+1, providerCalls.Load())
	var reason any
	for _, entry := range hook.AllEntries() {
		logged, err := entry.String()
		require.NoError(t, err)
		require.NotContains(t, logged, privateBody)
		require.NotContains(t, logged, apiToken)
		if entry.Data["provider"] == "pagerduty" && entry.Data["action"] == "getIncident" {
			reason = entry.Data["reason"]
		}
	}
	require.Equal(t, "provider_rate_limited", reason)
}

func assertPagerDutyRuntimeParity(t *testing.T, server *Server, token string, cases []pagerDutyRuntimeCase) {
	t.Helper()
	httpServer := httptest.NewServer(server.Router)
	t.Cleanup(httpServer.Close)
	tokenFile := filepath.Join(t.TempDir(), "runner-token")
	require.NoError(t, os.WriteFile(tokenFile, []byte(token), 0600))
	encoded, err := json.Marshal(cases)
	require.NoError(t, err)
	const script = `
const assert = require("node:assert/strict");
const upstreamFetch = globalThis.fetch;
const dispatched = [];
globalThis.fetch = (url, options) => {
  if (options.method === "POST") dispatched.push([new URL(url).pathname, JSON.parse(options.body)]);
  return upstreamFetch(url, options);
};
const {superplane} = require("./superplane_mcp/sdk");
const {main} = require("./task_cli");
const {createHandler} = require("./superplane_mcp/server");
const handle = createHandler();
const mcp = async (method, params) => {
  let result;
  await handle({id:1,method,params},{sendResult:(_id,value)=>result=value,sendError:(_id,_code,message)=>assert.fail(message)});
  assert.ok(result);
  return result;
};
const bash = async (...argv) => {
  let output = "";
  const status = await main(["integrations",...argv],process.env,fetch,{write:value=>output+=value},{write:value=>assert.fail(value)});
  assert.equal(status,0);
  return JSON.parse(output);
};
(async () => {
  const {tools} = await mcp("tools/list");
  const definitions = tools.filter(tool=>tool.name.startsWith("pagerduty_"));
  const cases = JSON.parse(process.env.PAGERDUTY_CALLS);
  assert.equal(definitions.length,cases.length);
  const observed = {};
  for (const {Method,Input} of cases) {
    const name = "pagerduty." + Method;
    const input = JSON.parse(Input);
    const toolName = "pagerduty_" + Method.replace(/[A-Z]/g,char=>"_"+char.toLowerCase());
    const definition = definitions.find(tool=>tool.name===toolName);
    assert.ok(definition,toolName);
    const described = await bash("describe",name);
    assert.deepEqual(described.inputSchema,definition.inputSchema);
    assert.deepEqual(described.outputSchema,definition.outputSchema.properties.result);
    const start = dispatched.length;
    const sdk = await superplane.pagerduty[Method](input);
    assert.deepEqual(await bash("call",name,"--json",Input),sdk,name);
    const mcpResult = await mcp("tools/call",{name:toolName,arguments:input});
    assert.deepEqual(mcpResult.structuredContent,{result:sdk},name+JSON.stringify(mcpResult));
    const request = ["/api/v1/runner/integrations/pagerduty/actions/"+Method,input];
    assert.deepEqual(dispatched.slice(start),[request,request,request],name);
    observed[name] = {schema:described.outputSchema,result:sdk};
  }
  process.stdout.write(JSON.stringify(observed));
})().catch(error=>{console.error(error.message);process.exitCode=1;});`
	cmd := exec.CommandContext(t.Context(), "node", "-e", script) // #nosec G204 -- executable and script are fixed test fixtures.
	cmd.Dir = filepath.Join("..", "components", "runner")
	cmd.Env = append(cmd.Environ(), "SUPERPLANE_BASE_URL="+httpServer.URL, "SUPERPLANE_RUNNER_TOKEN=", "SUPERPLANE_RUNNER_TOKEN_FILE="+tokenFile, "PAGERDUTY_CALLS="+string(encoded))
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
	var observed map[string]struct{ Schema, Result any }
	require.NoError(t, json.Unmarshal(output, &observed))
	require.Len(t, observed, len(cases))
	for name, call := range observed {
		compiler := jsonschema.NewCompiler()
		require.NoError(t, compiler.AddResource("urn:pagerduty", call.Schema))
		schema, err := compiler.Compile("urn:pagerduty")
		require.NoError(t, err)
		require.NoError(t, schema.Validate(call.Result), name)
	}
}

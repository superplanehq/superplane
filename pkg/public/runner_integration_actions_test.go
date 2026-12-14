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
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/datadog"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/issues"
	"github.com/superplanehq/superplane/pkg/integrations/gitlab"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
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

func createDatadogTestConnection(t *testing.T, r *support.ResourceRegistry, apiKey, appKey string) *models.Integration {
	t.Helper()
	id := uuid.New()
	config := map[string]any{"site": "datadoghq.eu"}
	for name, secret := range map[string]string{"apiKey": apiKey, "appKey": appKey} {
		ciphertext, err := r.Encryptor.Encrypt(t.Context(), []byte(secret), []byte(id.String()))
		require.NoError(t, err)
		config[name] = base64.StdEncoding.EncodeToString(ciphertext)
	}
	connection := models.NewIntegration(id, r.Organization.ID, "datadog", "engineering-datadog", config)
	connection.State = models.IntegrationStateReady
	require.NoError(t, database.DB(t.Context()).Create(connection).Error)
	return connection
}

func TestRunnerDatadogConnectionAuthorization(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	const apiKey, appKey = "selected-datadog-api-key", "selected-datadog-app-key"
	const privateBody = "private-provider-error: " + apiKey
	connection := createDatadogTestConnection(t, r, apiKey, appKey)
	providerCalls, failureStatus := 0, 0
	stubDatadogHTTP(r, slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		providerCalls++
		require.Equal(t, apiKey, req.Header.Get("DD-API-KEY"))
		require.Equal(t, appKey, req.Header.Get("DD-APPLICATION-KEY"))
		if failureStatus != 0 {
			return &http.Response{StatusCode: failureStatus, Body: io.NopCloser(strings.NewReader(privateBody))}, nil
		}
		var body string
		status := http.StatusOK
		switch req.URL.Path {
		case "/api/v2/events":
			require.Equal(t, "event-management-intake.datadoghq.eu", req.URL.Host)
			require.Equal(t, http.MethodPost, req.Method)
			body = `{"data":{"attributes":{"attributes":{"evt":{"uid":"event-123"}}}}}`
			status = http.StatusAccepted
		case "/api/v1/monitor/42":
			require.Equal(t, "api.datadoghq.eu", req.URL.Host)
			require.Equal(t, http.MethodGet, req.Method)
			body = `{"id":42,"overall_state":"OK"}`
		default:
			t.Fatalf("unexpected Datadog request: %s", req.URL.Path)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	}))
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	withoutBinding := runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	version, _ := publishTestIntegrationBinding(t, execution, factory.ID, connection)
	newToken := func() string { return runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60)) }
	token := newToken()
	call := func(credential, action, body string, status int) string {
		t.Helper()
		response := runnerRequest(t, server, http.MethodPost, credential, "/api/v1/runner/integrations/datadog/actions/"+action, body)
		require.Equal(t, status, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), apiKey)
		require.NotContains(t, response.Body.String(), appKey)
		return response.Body.String()
	}
	discover := func(credential string, status int) string {
		t.Helper()
		response := runnerRequest(t, server, http.MethodGet, credential, "/api/v1/runner/tools", "")
		require.Equal(t, status, response.Code, response.Body.String())
		return response.Body.String()
	}
	const monitorInput, eventInput = `{"id":"42"}`, `{"title":"Deployment","text":"Complete"}`
	call(withoutBinding, "createEvent", eventInput, http.StatusForbidden)
	require.NotContains(t, discover(withoutBinding, http.StatusOK), "datadog_")
	call(token, "getMonitor", monitorInput, http.StatusForbidden)
	require.NotContains(t, discover(token, http.StatusOK), "datadog_get_monitor")
	require.Zero(t, providerCalls)
	require.Contains(t, discover(token, http.StatusOK), "datadog_create_event")
	require.JSONEq(t, `{"id":"event-123","accepted":true}`, call(token, "createEvent", eventInput, http.StatusOK))
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{{Name: "datadog.getMonitor", State: core.IntegrationCapabilityStateEnabled}})).Error)
	require.Contains(t, discover(token, http.StatusOK), "datadog_get_monitor")
	require.Contains(t, call(token, "getMonitor", monitorInput, http.StatusOK), `"overall_state":"OK"`)
	previousHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(previousHooks) })
	hook := logtest.NewGlobal()
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusTooManyRequests} {
		failureStatus = status
		call(token, "getMonitor", monitorInput, status)
	}
	for _, entry := range hook.AllEntries() {
		text, err := entry.String()
		require.NoError(t, err)
		require.NotContains(t, text, apiKey)
		require.NotContains(t, text, appKey)
	}
	failureStatus = 0
	require.Equal(t, 5, providerCalls)
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{{Name: "datadog.getMonitor", State: core.IntegrationCapabilityStateDisabled}})).Error)
	call(token, "getMonitor", monitorInput, http.StatusForbidden)
	require.NotContains(t, discover(token, http.StatusOK), "datadog_get_monitor")
	require.NoError(t, db.Model(connection).Update("state", models.IntegrationStateError).Error)
	call(token, "createEvent", eventInput, http.StatusForbidden)
	require.NoError(t, db.Model(connection).Update("state", models.IntegrationStateReady).Error)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateFinished).Error)
	call(token, "createEvent", eventInput, http.StatusForbidden)
	discover(token, http.StatusForbidden)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	name := connection.InstallationName
	require.NoError(t, db.Model(connection).Update("installation_name", "retired-datadog").Error)
	require.NoError(t, connection.SoftDeleteInTransaction(db))
	otherOrg := support.CreateOrganization(t, r, r.User)
	for _, org := range []uuid.UUID{r.Organization.ID, otherOrg.ID} {
		other := models.NewIntegration(uuid.New(), org, "datadog", name, nil)
		other.State = models.IntegrationStateReady
		require.NoError(t, db.Create(other).Error)
		call(token, "createEvent", eventInput, http.StatusForbidden)
		if org != r.Organization.ID {
			for i := range version.Nodes {
				version.Nodes[i].Metadata[runner.IntegrationBindingsMetadataKey] = map[string]runner.PublishedIntegrationBinding{
					"datadog": {Uses: other.InstallationName, ID: other.ID},
				}
			}
			require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
			call(newToken(), "createEvent", eventInput, http.StatusForbidden)
		}
	}
	require.Equal(t, 5, providerCalls)
}

func TestRunnerDatadogConcurrentMonitorUpdatesPreserveBothChanges(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	connection := createDatadogTestConnection(t, r, "api-key", "app-key")
	db := database.DB(t.Context())
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{
		{Name: "datadog.updateMonitor", State: core.IntegrationCapabilityStateEnabled},
	})).Error)
	publishTestIntegrationBinding(t, execution, factory.ID, connection)
	token := runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))

	firstPut, releaseFirstPut := make(chan struct{}), make(chan struct{})
	var putStarted atomic.Bool
	var mu sync.Mutex
	var reads int
	options := json.RawMessage(`{"include_tags":true,"new_group_delay":60,"notify_audit":true,"thresholds":{"critical":3,"warning":1},"renotify_statuses":["alert"]}`)
	stubDatadogHTTP(r, slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/v1/monitor/42" {
			return nil, fmt.Errorf("unexpected monitor path: %s", req.URL.Path)
		}
		mu.Lock()
		snapshot := options
		if req.Method == http.MethodGet {
			reads++
		}
		mu.Unlock()
		if req.Method == http.MethodPut {
			var patch struct{ Options json.RawMessage }
			if err := json.NewDecoder(req.Body).Decode(&patch); err != nil {
				return nil, err
			}
			if putStarted.CompareAndSwap(false, true) {
				close(firstPut)
				select {
				case <-releaseFirstPut:
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
			}
			mu.Lock()
			options = patch.Options
			snapshot = options
			mu.Unlock()
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"id":42,"options":` + string(snapshot) + `}`))}, nil
	}))
	firstAPI := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	secondAPI := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	const path = "/api/v1/runner/integrations/datadog/actions/updateMonitor"
	var requests sync.WaitGroup
	defer requests.Wait()
	first := make(chan *httptest.ResponseRecorder, 1)
	release := sync.OnceFunc(func() { close(releaseFirstPut) })
	defer release()
	requests.Go(func() {
		first <- runnerRequest(t, firstAPI, http.MethodPost, token, path, `{"id":"42","options":{"include_tags":false,"new_group_delay":0,"renotify_statuses":[],"thresholds":{"warning":2}}}`)
	})
	select {
	case <-firstPut:
	case response := <-first:
		t.Fatalf("first update ended before PUT: %d %s", response.Code, response.Body.String())
	case <-time.After(5 * time.Second):
		t.Fatal("first update did not reach Datadog PUT")
	}
	const secondPatch = `{"id":"42","options":{"thresholds":{"critical":4}}}`
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(secondPatch))
	req.Header.Set("Authorization", "Bearer "+token)
	blocked := httptest.NewRecorder()
	secondAPI.Router.ServeHTTP(blocked, req)
	mu.Lock()
	readsWhileBlocked := reads
	mu.Unlock()
	require.Equal(t, 1, readsWhileBlocked, "second update read the monitor before the first PUT completed")
	require.Equal(t, http.StatusGatewayTimeout, blocked.Code, blocked.Body.String())
	release()
	response := <-first
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	response = runnerRequest(t, secondAPI, http.MethodPost, token, path, secondPatch)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.JSONEq(t, `{"include_tags":false,"new_group_delay":0,"notify_audit":true,"thresholds":{"critical":4,"warning":2},"renotify_statuses":[]}`, string(options))
}

func stubDatadogHTTP(r *support.ResourceRegistry, http core.HTTPContext) {
	integration := &datadog.Datadog{}
	r.Registry.Integrations[integration.Name()] = struct {
		providerTestIntegration
		core.LegacyCapabilityProvider
	}{
		providerTestIntegration:  providerTestIntegration{Integration: integration, http: http},
		LegacyCapabilityProvider: integration,
	}
}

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
	if lock := ctx.WithResourceLock; lock != nil {
		ctx.WithResourceLock = func(key string, run func(core.HTTPContext) (any, error)) (any, error) {
			return lock(key, func(core.HTTPContext) (any, error) { return run(a.http) })
		}
	}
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

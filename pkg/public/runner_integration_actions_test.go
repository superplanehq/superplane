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
	"github.com/superplanehq/superplane/pkg/integrations/gcp"
	gcpcommon "github.com/superplanehq/superplane/pkg/integrations/gcp/common"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/issues"
	"github.com/superplanehq/superplane/pkg/integrations/slack"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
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
		{&gcpcommon.GCPAPIError{StatusCode: http.StatusForbidden, Message: providerBody}, http.StatusForbidden, "provider_response_error", false},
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

func TestRunnerGCPConnectionAuthorization(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	connection := createSDKGCPConnection(t, r)
	providerCalls := 0
	r.Registry.Integrations["gcp"] = sdkGCPIntegration{GCP: &gcp.GCP{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		providerCalls++
		require.Equal(t, "Bearer sandbox-gcp-token", req.Header.Get("Authorization"))
		return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"sandbox-gcp-token"}}`))}, nil
	})}
	call := func(token string, code int) {
		t.Helper()
		response := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/integrations/gcp/actions/cloudbuild.getBuild", `{"buildId":"sandbox"}`)
		require.Equal(t, code, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), "sandbox-gcp-token")
	}
	mint := func() string { return runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60)) }
	unselected := mint()
	call(unselected, http.StatusForbidden)
	version, source := publishTestIntegrationBinding(t, execution, factory.ID, connection)
	call(unselected, http.StatusForbidden)
	selected := mint()
	call(selected, http.StatusForbidden)
	require.Equal(t, 1, providerCalls)

	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{{Name: "gcp.cloudbuild.getBuild", State: core.IntegrationCapabilityStateDisabled}})).Error)
	call(selected, http.StatusForbidden)
	require.NoError(t, db.Model(connection).Update("capabilities", datatypes.NewJSONSlice([]models.CapabilityState{{Name: "gcp.cloudbuild.getBuild", State: core.IntegrationCapabilityStateEnabled}})).Error)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateFinished).Error)
	call(selected, http.StatusForbidden)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	otherOrg := support.CreateOrganization(t, r, r.User)
	foreign := models.NewIntegration(uuid.New(), otherOrg.ID, "gcp", connection.InstallationName, nil)
	foreign.State = models.IntegrationStateReady
	require.NoError(t, db.Create(foreign).Error)
	for i := range version.Nodes {
		version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{"gcp": {Uses: connection.InstallationName, ID: foreign.ID}}}
	}
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	call(mint(), http.StatusForbidden)
	for i := range version.Nodes {
		version.Nodes[i].Metadata = map[string]any{runner.IntegrationBindingsMetadataKey: map[string]runner.PublishedIntegrationBinding{"gcp": {Uses: connection.InstallationName, ID: connection.ID}}}
	}
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	require.NoError(t, connection.SoftDeleteInTransaction(db))
	call(selected, http.StatusForbidden)
	source.Source = githubToolsTestSource
	require.NoError(t, source.Save(db))
	call(selected, http.StatusForbidden)
	require.Equal(t, 1, providerCalls)
}

func TestRunnerGCPResizeWaitsForEachProviderOperation(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	execution, factory, _ := mustTaskLinkedAgentRun(t, r)
	db := database.DB(t.Context())
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", execution.ID).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	connection := createSDKGCPConnection(t, r)
	publishTestIntegrationBinding(t, execution, factory.ID, connection)
	var mutations []string
	stopStatus := "RUNNING"
	resizeConflict := false
	r.Registry.Integrations["gcp"] = sdkGCPIntegration{GCP: &gcp.GCP{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
		var result string
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/instances/test-vm"):
			result = `{"status":"RUNNING"}`
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/operations/stop-1"):
			result = `{"name":"stop-1","status":"` + stopStatus + `"}`
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/operations/resize-1"):
			result = `{"name":"resize-1","status":"DONE"}`
		case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/stop"):
			mutations = append(mutations, "stop")
			result = `{"name":"stop-1","status":"PENDING"}`
		case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/setMachineType"):
			mutations = append(mutations, "resize")
			var payload map[string]any
			require.NoError(t, json.NewDecoder(req.Body).Decode(&payload))
			require.Equal(t, "zones/us-central1-a/machineTypes/e2-medium", payload["machineType"])
			if resizeConflict {
				return &http.Response{StatusCode: http.StatusConflict, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"private provider detail"}}`))}, nil
			}
			result = `{"name":"resize-1","status":"PENDING"}`
		default:
			return nil, fmt.Errorf("unexpected provider request: %s %s", req.Method, req.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(result))}, nil
	})}
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(execution, nil, 60))
	call := func(action, input string) map[string]any {
		t.Helper()
		response := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/integrations/gcp/actions/"+action, input)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), "private provider detail")
		var result map[string]any
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &result))
		return result
	}
	started := call("updateVMInstanceType", `{"instance":"zones/us-central1-a/instances/test-vm","machineType":"e2-medium","restartAfterUpdate":false}`)
	require.Equal(t, "pending", started["state"])
	ref := fmt.Sprintf(`{"workflowId":%q}`, started["workflowId"])
	require.Equal(t, "pending", call("compute.advanceWorkflow", ref)["state"])
	require.Equal(t, []string{"stop"}, mutations)
	stopStatus = "DONE"
	require.Equal(t, "ready", call("compute.getWorkflow", ref)["state"])
	require.Equal(t, []string{"stop"}, mutations)
	require.Equal(t, "pending", call("compute.advanceWorkflow", ref)["state"])
	require.Equal(t, "completed", call("compute.getWorkflow", ref)["state"])
	require.Equal(t, "completed", call("compute.advanceWorkflow", ref)["state"])
	require.Equal(t, []string{"stop", "resize"}, mutations)

	resizeConflict = true
	started = call("updateVMInstanceType", `{"instance":"zones/us-central1-a/instances/test-vm","machineType":"e2-medium","restartAfterUpdate":false}`)
	ref = fmt.Sprintf(`{"workflowId":%q}`, started["workflowId"])
	failed := call("compute.advanceWorkflow", ref)
	require.Equal(t, "failed", failed["state"])
	require.Equal(t, "http_409", failed["errorCode"])
	require.Equal(t, float64(2), failed["failedStep"])
	require.Equal(t, failed, call("compute.getWorkflow", ref))
	require.Equal(t, failed, call("compute.advanceWorkflow", ref))
	require.Equal(t, []string{"stop", "resize", "stop", "resize"}, mutations)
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

type slackTestHTTP func(*http.Request) (*http.Response, error)

func (f slackTestHTTP) Do(req *http.Request) (*http.Response, error) { return f(req) }

type slackTestIntegration struct {
	*slack.Slack
	http core.HTTPContext
}

func (i slackTestIntegration) Actions() []core.Action {
	actions := i.Slack.Actions()
	for index, action := range actions {
		actions[index] = slackTestCanvasAction{action, testActionHTTP{action.(core.CallableIntegrationAction), i.http}}
	}
	return actions
}

func (i slackTestIntegration) RunnerActions() []core.CallableIntegrationAction {
	actions := i.Slack.RunnerActions()
	for index, action := range actions {
		actions[index] = testActionHTTP{action, i.http}
	}
	return actions
}

type slackTestCanvasAction struct {
	core.Action
	call testActionHTTP
}

func (a slackTestCanvasAction) CallDefinition() core.ActionCallDefinition {
	return a.call.CallDefinition()
}
func (a slackTestCanvasAction) Call(ctx core.ActionCallContext) (any, error) { return a.call.Call(ctx) }

type testActionHTTP struct {
	core.CallableIntegrationAction
	http core.HTTPContext
}

func (a testActionHTTP) Call(ctx core.ActionCallContext) (any, error) {
	ctx.HTTP = a.http
	return a.CallableIntegrationAction.Call(ctx)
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
	r.Registry.Integrations["slack"] = slackTestIntegration{Slack: &slack.Slack{}, http: slackTestHTTP(func(req *http.Request) (*http.Response, error) {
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
	assertSlackInterfacesSeeClick(t, server, token, ref, result)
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

func assertSlackInterfacesSeeClick(t *testing.T, server *Server, token, ref string, expected map[string]any) {
	t.Helper()
	httpServer := httptest.NewServer(server.Router)
	t.Cleanup(httpServer.Close)
	var input struct{ OperationID string }
	require.NoError(t, json.Unmarshal([]byte(ref), &input))
	const script = `
const assert = require("node:assert/strict");
const {superplane} = require("./superplane_mcp/sdk");
const {main} = require("./task_cli");
const {createHandler} = require("./superplane_mcp/server");
(async () => {
  const input = {operationId:process.env.SLACK_TEST_OPERATION_ID};
  const sdk = await superplane.slack.getInteraction(input);
  let output = "";
  const out = {write: value => output += value};
  const err = {write: value => assert.fail(value)};
  assert.equal(await main(["integrations", "call", "slack.getInteraction", "--json", JSON.stringify(input)], process.env, fetch, out, err),0);
  assert.deepEqual(JSON.parse(output),sdk);
  const handle = createHandler();
  const transport = {sendResult: (_id,result) => assert.deepEqual(result.structuredContent,{result:sdk}), sendError: (_id,_code,message) => assert.fail(message)};
  await handle({id:1,method:"tools/call",params:{name:"slack_get_interaction",arguments:input}},transport);
  process.stdout.write(JSON.stringify(sdk));
})().catch(error => {console.error(error.message); process.exitCode = 1;});`
	cmd := exec.CommandContext(t.Context(), "node", "-e", script) // #nosec G204 -- executable and script are fixed test fixtures.
	cmd.Dir = filepath.Join("..", "components", "runner")
	cmd.Env = append(cmd.Environ(), "SUPERPLANE_BASE_URL="+httpServer.URL, "SUPERPLANE_RUNNER_TOKEN="+token,
		"SUPERPLANE_RUNNER_TOKEN_FILE=", "SLACK_TEST_OPERATION_ID="+input.OperationID)
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, string(output))
	var result map[string]any
	require.NoError(t, json.Unmarshal(output, &result))
	require.Equal(t, expected, result)
}

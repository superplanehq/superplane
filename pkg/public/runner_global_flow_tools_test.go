package public

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/blob/filesystem"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/components/runner/claude"
	"github.com/superplanehq/superplane/pkg/components/runner/codex"
	"github.com/superplanehq/superplane/pkg/components/runner/openrouter"
	"github.com/superplanehq/superplane/pkg/components/runner/superplane"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/factories/mergeconfidence"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"gorm.io/gorm"
)

type mergeRunnerStartup struct {
	name  string
	token string
	files []runner.TaskFile
}

func TestRunnerGlobalPlanUpdate(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, factoryModel, planningToken := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	token := mustPlanningGlobalRunnerToken(t, r, session, planningToken)
	// Planning credentials keep priority when the owner also prepares assessment access.
	planningScope, err := runner.ParseRunnerToken(jwt.NewSigner("test"), token)
	require.NoError(t, err)
	require.NotNil(t, session.DraftWorkOrderID)
	mixed := core.ExecutionContext{
		ID: planningScope.NodeExecutionID, RunID: planningScope.CanvasRunID,
		WorkflowID: planningScope.CanvasID.String(), OrganizationID: planningScope.OrganizationID.String(),
		NodeID: planningScope.NodeID, BaseURL: "http://app.test",
		Configuration: map[string]any{"environment": []map[string]any{{
			"name": runner.EnvSuperplaneMergeConfidenceOrderID, "value": session.DraftWorkOrderID.String(), "valueSource": "literal",
		}}},
	}
	require.NoError(t, mergeconfidence.PrepareRunner(db, &mixed))
	require.NotEmpty(t, mixed.RunnerEnvironment[runner.EnvSuperplaneRunnerAuthorization])
	codexCtx := mixed
	codexTasks := &testcontexts.RunnerTaskContext{}
	codexCtx.RunnerTasks = codexTasks
	codexCtx.Configuration = map[string]any{
		"machineType": runner.MachineTypeE1LargeAMD64,
		"model":       "gpt-5.4",
		"credentials": map[string]any{"source": runner.CredentialsSourceSubscription},
		"steps":       []map[string]any{{"name": "Refine task", "type": "prompt", "prompt": "Review the task"}},
	}
	require.ErrorContains(t, (&codex.RunCodex{}).Execute(codexCtx), "use an API key for Codex refinement")
	require.Empty(t, codexTasks.CreatedID)

	token = runnerTokenFrom(runner.AttachRunnerEnv(mixed, []runner.TaskEnvironmentVariable{
		{Name: runner.EnvSuperplanePlanningID, Value: session.ID.String()},
		{Name: runner.EnvSuperplaneRunToken, Value: planningToken},
	}, 60))

	assert.ElementsMatch(t, globalRunnerToolsWith("propose_plan"), listRunnerTools(t, server, token))
	token = bindPlanningPublicationTask(t, r, token)

	rec := runnerRequest(t, server, http.MethodPut, token, "/api/v1/runner/task/plan", `{
		"scores": {
			"clarity": {"score": 3, "summary": "Outcome defined. fixture-provider-credential fixture-mcp+query"},
			"complexity": {"score": 2, "summary": "One agent can finish this in one run."},
			"verifiability": {"score": 3, "summary": "Existing tests cover the change."}
		},
		"spec": "# Retry refunds\n\nStop double charges. Test us-eastern and v1. Short key: \u00601\u0060. fixture-github-credential fixture-provider-credential fixture-custom-value fixture-mcp%2Bquery fixture-other-query\n\n[Notes](sp-file://10000000-0000-4000-8000-000000000001)",
		"survey": {"questions": [{"prompt":"Choose a service. fixture-mcp+query","options":["Payments fixture-provider-credential","Billing"],"recommended_option":"Payments fixture-provider-credential"}]}
	}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"status":"shown"}`, rec.Body.String())

	require.NotNil(t, session.DraftWorkOrderID)
	order, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)
	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	assert.Len(t, checks, 3)
	for _, check := range checks {
		assert.NotContains(t, check.Summary, "fixture-provider-credential")
		assert.NotContains(t, check.Summary, "fixture-mcp+query")
	}
	reloaded, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	question := reloaded.CurrentSurvey().Questions[0]
	assert.Equal(t, "Choose a service. [REDACTED]", question.Prompt)
	assert.Equal(t, "Payments [REDACTED]", question.RecommendedOption)
	assert.Contains(t, question.Options, question.RecommendedOption)
	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.NotEmpty(t, artifacts)
	assert.Contains(t, string(artifacts[0].Data), "Stop double charges.")
	assert.NotContains(t, string(artifacts[0].Data), "fixture-github-credential")
	assert.NotContains(t, string(artifacts[0].Data), "fixture-provider-credential")
	assert.NotContains(t, string(artifacts[0].Data), "fixture-custom-value")
	assert.NotContains(t, string(artifacts[0].Data), "fixture-mcp%2Bquery")
	assert.NotContains(t, string(artifacts[0].Data), "fixture-other-query")
	assert.Contains(t, artifacts[0].PublishedPlanBody(), "Test us-eastern and v1. Short key: `[REDACTED]`.")
	assert.Contains(t, artifacts[0].PublishedPlanBody(), "[Notes](sp-file://10000000-0000-4000-8000-000000000001)")

	ctx, _, _ := mustTaskLinkedAgentRun(t, r)
	taskToken := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	rec = runnerRequest(t, server, http.MethodPut, taskToken, "/api/v1/runner/task/plan", `{"spec":"# Plan"}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = runnerRequest(t, server, http.MethodPut, planningToken, "/api/v1/runner/task/plan", `{"spec":"# Plan"}`)
	assert.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
}

func TestRunnerGlobalMergeCheck(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	signer := jwt.NewSigner("test")
	server := newRunnerArtifactTestServer(t, r, signer)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &r.User, nil, nil)
	require.NoError(t, err)
	const nodeID = "assess-risk"
	const hostedModel = "anthropic/claude-sonnet-4-6"
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: nodeID, Name: "Assess risk", Type: models.NodeTypeComponent}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factoryModel.ID).Error)
	rootEvent := support.EmitCanvasEventForNode(t, canvas.ID, nodeID, "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, rootEvent)
	require.NoError(t, err)
	execution := createExecutionForCanvasRun(t, run, rootEvent.ID, nodeID)
	require.NoError(t, db.Model(execution).Update("state", models.CanvasNodeExecutionStatePending).Error)
	execution.State = models.CanvasNodeExecutionStatePending
	ctx := core.ExecutionContext{ID: execution.ID, RunID: run.ID, WorkflowID: canvas.ID.String(), OrganizationID: r.Organization.ID.String(), NodeID: nodeID, BaseURL: "http://app.test"}
	var token string
	var startups []mergeRunnerStartup
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		// NodeExecutor starts the execution in its transaction before Execute.
		// Tool requests from another connection must still see pending.
		require.NoError(t, execution.StartInTransaction(tx))
		visible, err := models.FindNodeExecutionInTransaction(db, canvas.ID, execution.ID)
		require.NoError(t, err)
		require.Equal(t, models.CanvasNodeExecutionStatePending, visible.State)
		for _, provider := range []struct {
			name      string
			component interface {
				Execute(core.ExecutionContext) error
			}
			model string
		}{
			{"Claude Code", &claude.RunClaudeCode{}, "sonnet"},
			{"Codex", &codex.RunCodex{}, "gpt-5"},
			{"OpenRouter", &openrouter.RunOpenRouter{}, "anthropic/claude-sonnet-4-6"},
			{"SuperPlane", &superplane.RunSuperPlane{}, "openrouter::" + hostedModel},
		} {
			t.Run(provider.name, func(t *testing.T) {
				tasks := &testcontexts.RunnerTaskContext{}
				providerCtx := ctx
				providerCtx.RunnerTasks = tasks
				providerCtx.Configuration = map[string]any{
					"machineType": runner.MachineTypeE1LargeAMD64,
					"model":       provider.model,
					"credentials": map[string]any{"source": "secret", "secret": map[string]any{"secret": "provider", "key": "api_key"}},
					"environment": []map[string]any{{"name": runner.EnvSuperplaneMergeConfidenceOrderID, "value": order.ID.String(), "valueSource": "literal"}},
					"steps":       []map[string]any{{"name": "API latency", "type": "prompt", "prompt": "Merge check: api-latency.\nAssess latency."}},
				}
				providerCtx.Secrets = &testcontexts.SecretsContext{Values: map[string][]byte{"provider/api_key": []byte("test-key")}}
				providerCtx.HTTP = &testcontexts.HTTPContext{}
				providerCtx.Webhook = &testcontexts.NodeWebhookContext{}
				providerCtx.ExecutionState = &testcontexts.ExecutionStateContext{KVs: map[string]string{}}
				providerCtx.Requests = &testcontexts.RequestContext{}
				if provider.name == "SuperPlane" {
					delete(providerCtx.Configuration.(map[string]any), "credentials")
					providerCtx.HostedLLM = &testcontexts.HostedLLMContext{Access: core.HostedLLMAccess{
						ManagementKey: "test-management-key",
						AllowedModels: []string{hostedModel},
					}}
					providerCtx.HTTP = &testcontexts.HTTPContext{ResponsesByPath: map[string][]*http.Response{
						"/api/v1/keys": {{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewBufferString(`{"key":"test-child-key","data":{"hash":"test-child-hash"}}`))}},
					}}
				}
				require.NoError(t, mergeconfidence.PrepareRunner(tx, &providerCtx))
				require.NoError(t, provider.component.Execute(providerCtx))
				var task struct {
					Environment   []runner.TaskEnvironmentVariable `json:"environment"`
					Authorization json.RawMessage                  `json:"authorization"`
					Files         []runner.TaskFile                `json:"files"`
				}
				require.NoError(t, json.Unmarshal(tasks.Payload, &task))
				var scope runner.RunnerScope
				require.NoError(t, json.Unmarshal(task.Authorization, &scope))
				// Exercise API authorization independently of the trusted runner issuance boundary.
				scope.RunnerTaskID = uuid.Nil
				token, err = runner.MintRunnerToken(signer, scope, time.Minute)
				require.NoError(t, err)
				assert.Equal(t, []string{"api-latency"}, scope.MergeChecks)
				assert.Equal(t, map[string]string{"api-latency": "API latency"}, scope.MergeCheckLabels)
				startups = append(startups, mergeRunnerStartup{provider.name, token, task.Files})
				assert.ErrorContains(t, runner.ValidateRunnerScope(db, &scope), "inactive")
				rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/merge-checks", `{"check":"api-latency","score":2,"summary":"Before commit."}`)
				assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
			})
		}
		return nil
	}))
	require.NotEmpty(t, token)
	active, err := models.FindNodeExecutionInTransaction(db, canvas.ID, execution.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasNodeExecutionStateStarted, active.State)

	assert.ElementsMatch(t, globalRunnerToolsWith("report_merge_check", "move_task"), listRunnerTools(t, server, token))

	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/merge-checks", `{"check":"risk","score":4,"summary":"Risk is not enabled."}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	for _, startup := range startups {
		t.Run(startup.name+" reporting", func(t *testing.T) {
			reportMergeCheckOverStdio(t, server, startup.token, startup.files)
		})
	}

	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	assert.Equal(t, "API latency", checks[0].Name)
	assert.Equal(t, float64(2), checks[0].Score)
	assert.Equal(t, "The change adds one query per request.", checks[0].Summary)
	require.NotNil(t, checks[0].RunID)
	assert.Equal(t, run.ID, *checks[0].RunID)
	scope, err := runner.ParseRunnerToken(signer, token)
	require.NoError(t, err)
	_, ok := scope.MergeConfidenceScope()
	require.True(t, ok)
	mismatchedScope := *scope
	mismatchedScope.CanvasRunID = uuid.New()
	mismatchedRun, err := runner.MintRunnerToken(signer, mismatchedScope, time.Minute)
	require.NoError(t, err)
	rec = runnerRequest(t, server, http.MethodPost, mismatchedRun, "/api/v1/runner/task/merge-checks", `{"check":"api-latency","score":2,"summary":"Wrong run."}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

	taskCtx, _, _ := mustTaskLinkedAgentRun(t, r)
	taskToken := runnerTokenFrom(runner.AttachRunnerEnv(taskCtx, nil, 60))
	rec = runnerRequest(t, server, http.MethodPost, taskToken, "/api/v1/runner/task/merge-checks", `{"check":"api-latency","score":2,"summary":"Wrong flow."}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	for _, state := range []string{models.CanvasNodeExecutionStateFinished, models.CanvasNodeExecutionStateCancelling} {
		require.NoError(t, db.Model(execution).Update("state", state).Error)
		assert.False(t, runner.HasRunnerToken(runner.AttachScopedRunnerEnv(db, ctx, nil, 60, scope)))
		rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/merge-checks", `{"check":"api-latency","score":2,"summary":"Late report."}`)
		assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	}
}

func reportMergeCheckOverStdio(t *testing.T, server *Server, token string, files []runner.TaskFile) {
	t.Helper()
	mcp := startGlobalMCP(t, server, token, files)
	require.Contains(t, mcp.toolNames(), "report_merge_check")
	result := mcp.call("report_merge_check", map[string]any{"check": "api-latency", "score": 2, "summary": "The change adds one query per request."})
	assert.Equal(t, "reported", result["status"])
}

func TestRunnerGlobalArtifactUpload(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	t.Setenv("BASE_URL", "http://files.test")
	store, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	blob.SetCurrent(store)
	t.Cleanup(func() { blob.SetCurrent(nil) })
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	startArtifactTestExecution(t, ctx)

	env := runner.AttachArtifactUploadEnv(ctx, nil, 60, true)
	require.True(t, runner.HasVisualEvidence(env))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, env, 60))
	require.NotEmpty(t, token)
	assert.ElementsMatch(t, globalRunnerToolsWith("report_visual_evidence_unavailable", "open_pull_request", "list_pull_requests", "move_task"), listRunnerTools(t, server, token))

	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 16)...)
	rec := postRunnerArtifactFile(t, server, token, png)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var uploaded runnerArtifactResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &uploaded))
	assert.Equal(t, "Checkout", uploaded.Title)
	artifacts, err := order.ListArtifacts(database.DB(t.Context()))
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	assert.Equal(t, models.FactoryWorkOrderArtifactTypeFile, artifacts[0].Type)

	links := runnerTokenFrom(runner.AttachRunnerEnv(ctx, []runner.TaskEnvironmentVariable{
		{Name: runner.EnvSuperplaneArtifactToken, Value: "artifact-token"},
		{Name: runner.EnvSuperplanePublishLinks, Value: "yes"},
	}, 60))
	rec = postRunnerArtifactFile(t, server, links, png)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	shared := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	rec = postRunnerArtifactFile(t, server, shared, png)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	withoutArtifacts := runnerTokenWithScopes(t, shared, runner.ScopeArtifactsRead)
	rec = postRunnerArtifactFile(t, server, withoutArtifacts, png)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestRunnerGlobalArtifactLink(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	signer := jwt.NewSigner("test")
	server := newRunnerArtifactTestServer(t, r, signer)
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	startArtifactTestExecution(t, ctx)
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, []runner.TaskEnvironmentVariable{
		{Name: runner.EnvSuperplaneArtifactToken, Value: "artifact-token"},
		{Name: runner.EnvSuperplanePublishLinks, Value: "yes"},
	}, 60))
	require.NotEmpty(t, token)
	assert.ElementsMatch(t, globalRunnerToolsWith("open_pull_request", "list_pull_requests", "move_task"), listRunnerTools(t, server, token))
	const secret = "fixture-opaque-artifact-value"
	token = bindPublicationTask(t, r, token, api.TaskPayload{
		Environment: []api.EnvironmentVariable{{Name: "EXAMPLE_API_KEY", Value: secret}},
	})

	body := `{"url":"https://staging.example.com/pr-42?custom=` + secret + `","title":"` + secret + `","key":"staging"}`
	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/links", body)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	artifacts, err := order.ListArtifacts(database.DB(t.Context()))
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	assert.Equal(t, models.FactoryWorkOrderArtifactTypeLink, artifacts[0].Type)
	require.NotNil(t, artifacts[0].Key)
	assert.Equal(t, order.ID.String()+":staging", *artifacts[0].Key)
	assert.NotContains(t, string(artifacts[0].Data), secret)
	assert.Contains(t, string(artifacts[0].Data), "[REDACTED]")

	markdown := `{"body":"# Note: ` + secret + `","title":"Note","key":"note"}`
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/markdown", markdown)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	note, err := order.FindArtifactByDisplayKey(database.DB(t.Context()), "note")
	require.NoError(t, err)
	assert.Contains(t, string(note.Data), "# Note: [REDACTED]")

	withoutLinks := runnerTokenWithScopes(t, token, runner.ScopeArtifactsRead)
	rec = runnerRequest(t, server, http.MethodPost, withoutLinks, "/api/v1/runner/task/links", body)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	rec = runnerRequest(t, server, http.MethodPost, withoutLinks, "/api/v1/runner/task/markdown", markdown)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func mustPlanningGlobalRunnerToken(t *testing.T, r *support.ResourceRegistry, session *models.FactoryPlanningSession, planningToken string) string {
	t.Helper()
	db := database.DB(t.Context())
	require.NotNil(t, session.CanvasID)
	run, err := models.FindUnscopedCanvasRun(db, *session.CanvasRunID)
	require.NoError(t, err)
	event := support.EmitCanvasEventForNode(t, *session.CanvasID, "start", "default", nil)
	execution := createExecutionForCanvasRun(t, run, event.ID, "start")
	ctx := core.ExecutionContext{
		ID: execution.ID, RunID: run.ID, WorkflowID: session.CanvasID.String(),
		OrganizationID: r.Organization.ID.String(), NodeID: "start", BaseURL: "http://app.test",
	}
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, []runner.TaskEnvironmentVariable{
		{Name: runner.EnvSuperplanePlanningID, Value: session.ID.String()},
		{Name: runner.EnvSuperplaneRunToken, Value: planningToken},
	}, 60))
	require.NotEmpty(t, token)
	return token
}

func bindPlanningPublicationTask(t *testing.T, r *support.ResourceRegistry, token string) string {
	t.Helper()
	return bindPublicationTask(t, r, token, api.TaskPayload{
		IsolateRefinementEnv: true,
		Environment: []api.EnvironmentVariable{
			{Name: "GITHUB_TOKEN", Value: "fixture-github-credential"},
			{Name: "OPENROUTER_API_KEY", Value: "fixture-provider-credential"},
			{Name: "DESIGN_ACCESS", Value: "fixture-custom-value"},
			{Name: "SHORT_API_KEY", Value: "1"},
			{Name: runner.EnvSecretNames, Value: `["DESIGN_ACCESS"]`},
		},
		Files: []api.TaskFile{{
			Path:    runner.WorkspaceMCPConfigPath,
			Content: `{"servers":[{"url":"https://example.com/mcp?auth=fixture-mcp%2Bquery&auth=fixture-other-query&region=us-east"}]}`,
		}},
	})
}

func bindPublicationTask(t *testing.T, r *support.ResourceRegistry, token string, spec api.TaskPayload) string {
	t.Helper()
	db := database.DB(t.Context())
	signer := jwt.NewSigner("test")
	scope, err := runner.ParseRunnerToken(signer, token)
	require.NoError(t, err)
	fleet := models.RunnerFleet{ID: uuid.New(), Slug: support.RandomName("plan-fleet"), ScopeType: models.RunnerFleetScopeInstallation, Enabled: true, RunnerVersion: "test"}
	require.NoError(t, fleet.Create(db))
	id := uuid.New()
	scope.RunnerTaskID = id
	auth, err := json.Marshal(scope)
	require.NoError(t, err)
	spec.ID, spec.Authorization, spec.ExecutionMode = id.String(), auth, "host"
	payload, err := json.Marshal(spec)
	require.NoError(t, err)
	ciphertext, err := r.Encryptor.Encrypt(t.Context(), payload, []byte(id.String()))
	require.NoError(t, err)
	now := time.Now()
	require.NoError(t, db.Create(&models.RunnerTask{
		ID: id, OrganizationID: scope.OrganizationID, FleetID: fleet.ID, Backend: models.RunnerTaskBackendIntegrated,
		State: models.RunnerTaskStateRunning, QueuedAt: now, StartedAt: &now, PayloadCiphertext: ciphertext,
	}).Error)
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, scope.CanvasID, scope.NodeID, scope.NodeExecutionID, "task_id", id.String()))
	bound, err := runner.MintRunnerToken(signer, *scope, time.Minute)
	require.NoError(t, err)
	return bound
}

func postRunnerArtifactFile(t *testing.T, server *Server, token string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/task/artifacts", bytes.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "image/png")
	request.Header.Set("Content-Disposition", `attachment; filename="checkout.png"`)
	request.Header.Set("X-SuperPlane-Artifact-Title", "Checkout")
	response := httptest.NewRecorder()
	server.Router.ServeHTTP(response, request)
	return response
}

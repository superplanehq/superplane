package public

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	testencryption "github.com/superplanehq/superplane/test/encryption"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestRunnerListsTasksByState(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, draft := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	require.NotEmpty(t, token)

	db := database.DB(t.Context())
	openOrder, err := factory.CreateWorkOrder(db, "Open task", "Stop the retry loop.", nil, nil, nil)
	require.NoError(t, err)
	_, err = openOrder.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)

	rec := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tasks?state=open", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	listed := decodeRunnerTaskList(t, rec.Body.Bytes())
	require.Len(t, listed, 1)
	assert.Equal(t, openOrder.ID.String(), listed[0].ID)
	assert.Equal(t, "open", listed[0].State)
	assert.Equal(t, factory.WorkOrderKey(openOrder.Number), listed[0].Key)
	assert.Contains(t, listed[0].URL, "/task/")

	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tasks?state=draft", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	listed = decodeRunnerTaskList(t, rec.Body.Bytes())
	require.Len(t, listed, 1)
	assert.Equal(t, draft.ID.String(), listed[0].ID)

	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tasks?state=later", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tasks?state=open&state=open&state=draft&state=closed", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tasks?limit=100000", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "Stop the retry loop.")
}

func TestRunnerListsSavedTaskOrigins(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, manual := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	require.NotEmpty(t, token)

	issueURL := "https://github.com/acme/widgets/issues/9876"
	issueLabel := "GitHub issue #9876"
	linked, err := factory.CreateWorkOrderWithOrigin(database.DB(t.Context()), "Imported issue", "", nil, nil, nil,
		models.WorkOrderOrigin{URL: issueURL, Label: issueLabel})
	require.NoError(t, err)
	require.NotEqual(t, int64(9876), linked.Number)

	rec := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/tasks", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Tasks []map[string]any `json:"tasks"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Tasks, 2)
	for _, task := range body.Tasks {
		switch task["id"] {
		case linked.ID.String():
			assert.Equal(t, map[string]any{"url": issueURL, "label": issueLabel}, task["origin"])
			assert.Equal(t, fmt.Sprintf("%s/%s/workspaces/%s/task/%d", server.BaseURL, factory.OrganizationID, factory.RouteSegment(), linked.Number), task["url"])
		case manual.ID.String():
			assert.NotContains(t, task, "origin")
		default:
			t.Fatalf("unexpected task: %v", task["id"])
		}
	}
}

func TestScheduleAutomationCreatesATaskWithoutAnExistingTask(t *testing.T) {
	r := support.Setup(t)
	enableRunnerTaskLabels(t, r.Organization.ID)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: "agent", Name: "Run automation", Type: models.NodeTypeComponent},
	}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "agent", "default", nil)
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, event)
	require.NoError(t, err)
	execution := createExecutionForCanvasRun(t, run, event.ID, "agent")
	ctx := core.ExecutionContext{
		ID: execution.ID, RunID: run.ID, WorkflowID: canvas.ID.String(),
		OrganizationID: r.Organization.ID.String(), NodeID: "agent", BaseURL: "http://app.test",
	}
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	assert.Empty(t, runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60)))

	node, err := models.FindCanvasNode(db, canvas.ID, "agent")
	require.NoError(t, err)
	node.Metadata = datatypes.NewJSONType(map[string]any{
		models.FactoryAppTemplateMetadataKey: map[string]any{
			"id":        models.FactoryAppTemplateCustomAutomationID,
			"startMode": "scheduled",
		},
	})
	require.NoError(t, db.Save(node).Error)

	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	require.NotEmpty(t, token)
	assert.Equal(t, []string{"list_tasks", "get_task", "list_task_labels", "update_task_labels", "create_task", "import_pull_request", "close_task", "move_task", "attach_task"}, listRunnerTools(t, server, token))
	token = bindPublicationTask(t, r, token, api.TaskPayload{})
	connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"credential_version": 1, "bundle_ciphertext": []byte("test-bundle"),
	}).Error)

	for _, tc := range []struct {
		name         string
		subscription bool
		owner        string
		disconnected bool
		wantStatus   int
	}{
		{name: "subscription default owner", subscription: true, owner: r.User.String(), wantStatus: http.StatusCreated},
		{name: "API key workspace", wantStatus: http.StatusCreated},
		{name: "missing subscription default", subscription: true, wantStatus: http.StatusBadRequest},
		{name: "invalid subscription default", subscription: true, owner: "invalid", wantStatus: http.StatusBadRequest},
		{name: "disconnected subscription default", subscription: true, owner: r.User.String(), disconnected: true, wantStatus: http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
				CodexSubscription: &tc.subscription, CodexDefaultOwnerID: &tc.owner,
			}))
			status := models.CodexConnectionStatusReady
			if tc.disconnected {
				status = models.CodexConnectionStatusDisconnected
			}
			require.NoError(t, db.Model(connection).Update("status", status).Error)
			var task *models.RunnerTask
			if tc.subscription && tc.wantStatus == http.StatusCreated {
				// An API key step creates the task while a Codex step holds the run's lease.
				codexExecution := createExecutionForCanvasRun(t, run, event.ID, "agent")
				runnerTask := createSessionRunnerTask(t, r)
				task = &runnerTask
				require.NoError(t, db.Model(task).Update("state", models.RunnerTaskStateRunning).Error)
				require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, canvas.ID, "agent", codexExecution.ID, "task_id", task.ID.String()))
				_, err := models.ReserveFactoryCodexConnection(db, r.Organization.ID, factory.ID, run.ID, task.ID, time.Now(), r.Encryptor)
				require.NoError(t, err)
				require.NoError(t, task.RequireSubscriptionLeaseContinuation(db))
			}
			body, err := json.Marshal(map[string]string{"title": tc.name})
			require.NoError(t, err)
			rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", string(body))
			require.Equal(t, tc.wantStatus, rec.Code, rec.Body.String())
			if tc.wantStatus != http.StatusCreated {
				var count int64
				require.NoError(t, db.Model(&models.FactoryWorkOrder{}).Where("factory_id = ? AND title = ?", factory.ID, tc.name).Count(&count).Error)
				assert.Zero(t, count, "invalid defaults must not create an ownerless task")
				return
			}
			created := decodeRunnerTask(t, rec.Body.Bytes())
			assert.Equal(t, "draft", created.State)
			order, err := factory.FindWorkOrder(db, uuid.MustParse(created.ID))
			require.NoError(t, err)
			assert.Nil(t, order.CreatedByID)
			if tc.subscription {
				require.NoError(t, task.RequireSubscriptionLeaseContinuation(db), "creating a task must preserve credential refresh")
				assert.Equal(t, []uuid.UUID{r.User}, order.AssigneeIDs())
				return
			}
			assert.Empty(t, order.AssigneeIDs())
		})
	}
	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/close", `{}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, "a run with no task must name the task: %s", rec.Body.String())

	const importPath = "/api/v1/runner/tasks/import-pull-request"
	repo := "acme/app"
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AppRepository: &repo}))
	line, err := factory.CreateLine(db, "Verify line", nil)
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Tracked PR", "", nil, nil, nil)
	require.NoError(t, err)
	pr, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/acme/app/pull/42"})
	require.NoError(t, err)
	request := fmt.Sprintf(`{"pull_request_url":%q,"line_id":%q,"owner_from_pr":true}`, pr.URL, line.ID.String())
	reused := runnerRequest(t, server, http.MethodPost, token, importPath, request)
	require.Equal(t, http.StatusOK, reused.Code, reused.Body.String())
	var imported runnerCreateTaskView
	require.NoError(t, json.Unmarshal(reused.Body.Bytes(), &imported))
	assert.False(t, imported.Created)
	assert.Equal(t, order.ID.String(), imported.ID)
	assert.Equal(t, models.FactoryWorkOrderStateDraft, imported.State)
	invalidLine := strings.Replace(request, line.ID.String(), uuid.NewString(), 1)
	require.Equal(t, http.StatusNotFound, runnerRequest(t, server, http.MethodPost, token, importPath, invalidLine).Code)
	invalidPolicy := strings.Replace(request, `"owner_from_pr":true`, `"owner_from_pr":"true"`, 1)
	require.Equal(t, http.StatusBadRequest, runnerRequest(t, server, http.MethodPost, token, importPath, invalidPolicy).Code)
	require.Equal(t, http.StatusUnauthorized, runnerRequest(t, server, http.MethodPost, "", importPath, request).Code)
	linkedCtx, linkedFactory, linkedOrder := mustTaskLinkedAgentRun(t, r)
	linkedToken, err := runner.MintRunnerToken(server.jwt, runner.RunnerScope{
		OrganizationID: linkedFactory.OrganizationID, FactoryID: linkedFactory.ID, WorkOrderID: linkedOrder.ID,
		CanvasID: uuid.MustParse(linkedCtx.WorkflowID), CanvasRunID: linkedCtx.RunID, NodeExecutionID: linkedCtx.ID, NodeID: linkedCtx.NodeID,
		Flow: runner.RunnerFlowTask, Scopes: []runner.RunnerToolScope{runner.ScopeTasksCreate},
	}, time.Minute)
	require.NoError(t, err)
	forbidden := runnerRequest(t, server, http.MethodPost, linkedToken, importPath, request)
	require.Equal(t, http.StatusForbidden, forbidden.Code)
	assert.Contains(t, forbidden.Body.String(), "Only workspace runs")
}

func TestRunnerRedactsNewTaskContentBeforePublication(t *testing.T) {
	r := support.Setup(t)
	r.Encryptor = testencryption.NewEncryptor()
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, _ := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	const secret = "fixture-opaque-task-value"
	const urlSecret = "fixture+opaque/task value"
	const bitbucketEmail = "runner@example.com"
	const bitbucketToken = "fixture-bitbucket-task-value"
	basic := base64.StdEncoding.EncodeToString([]byte(bitbucketEmail + ":" + bitbucketToken))
	token := bindPublicationTask(t, r, runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60)), api.TaskPayload{
		Environment: []api.EnvironmentVariable{
			{Name: "EXAMPLE_API_KEY", Value: secret},
			{Name: "DIAGNOSTIC_API_KEY", Value: urlSecret},
			{Name: "BITBUCKET_EMAIL", Value: bitbucketEmail},
			{Name: "BITBUCKET_TOKEN", Value: bitbucketToken},
		},
	})

	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	require.NoError(t, db.Model(factory).Updates(map[string]any{"onboarding_completed_at": time.Now(), "public": true}).Error)
	line, err := factory.CreateLine(db, "Public line", nil)
	require.NoError(t, err)

	encodedQuery := url.QueryEscape(urlSecret)
	encodedPath := url.PathEscape(urlSecret)
	body := fmt.Sprintf(`{"title":%q,"description":%q}`,
		"Check https://example.com/report?reference="+encodedQuery+" and remove Authorization: Basic "+basic+" from logs",
		"Rotate "+secret+" and "+bitbucketToken+" after checking https://example.com/report/"+encodedPath+" and https://example.com/status.")
	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", body)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	created := decodeRunnerTask(t, rec.Body.Bytes())
	const wantTitle = "Check https://example.com/report?reference=[REDACTED] and remove Authorization: Basic [REDACTED] from logs"
	assert.Equal(t, wantTitle, created.Title)
	order, err := factory.FindWorkOrder(db, uuid.MustParse(created.ID))
	require.NoError(t, err)
	assert.Equal(t, wantTitle, order.Title)
	assert.Equal(t, "Rotate [REDACTED] and [REDACTED] after checking https://example.com/report/[REDACTED] and https://example.com/status.", order.Description)

	rec = execRequest(server, requestParams{method: http.MethodGet, path: publicBoardPath(r, factory, line)})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), basic)
	assert.NotContains(t, rec.Body.String(), secret)
	assert.NotContains(t, rec.Body.String(), encodedQuery)
	var board publicBoard
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &board))
	var draftTitles []string
	for _, column := range board.Columns {
		for _, card := range column.Cards {
			if card.State == "STATE_DRAFT" {
				draftTitles = append(draftTitles, card.Title)
			}
		}
	}
	assert.Contains(t, draftTitles, wantTitle)
}

func TestRunnerRejectsCredentialsInNewTaskMetadata(t *testing.T) {
	r := support.Setup(t)
	enableRunnerTaskLabels(t, r.Organization.ID)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, source := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	const secret = "fixture-opaque-task-metadata"
	const shortSecret = "rMq8kf27"
	const derivedLabel = "example/repo#fixture-issue"
	const displayLabel = "fixture Café label"
	encoded := "%66" + secret[1:]
	token := bindPublicationTask(t, r, runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60)), api.TaskPayload{
		Environment: []api.EnvironmentVariable{
			{Name: "EXAMPLE_API_KEY", Value: secret},
			{Name: "CUSTOM_LLM_API_TYPE", Value: "openai"},
			{Name: "CUSTOM_LLM_API_KEY", Value: shortSecret},
			{Name: "EXAMPLE_LABEL_SECRET", Value: derivedLabel},
			{Name: "EXAMPLE_DISPLAY_SECRET", Value: displayLabel},
		},
	})

	for _, test := range []struct {
		name   string
		origin string
		label  string
	}{
		{name: "raw origin", origin: "https://example.com/" + secret + "/issue"},
		{name: "hyphenated origin", origin: "https://example.com/repo/openai-" + shortSecret + "-issue"},
		{name: "decoded path", origin: "https://example.com/" + encoded + "/issue"},
		{name: "decoded query", origin: "https://example.com/issue?reference=" + encoded},
		{name: "decoded query key", origin: "https://example.com/issue?%74oken=fixture-untracked-value"},
		{name: "decoded fragment", origin: "https://example.com/issue#" + encoded},
		{name: "user info", origin: "https://fixture-username@example.com/issue"},
		{name: "derived origin label", origin: "https://github.com/example/repo/issues/fixture-issue"},
		{name: "label", label: "Triage " + secret},
		{name: "hyphenated label", label: "triage-" + shortSecret + "-issue"},
		{name: "normalized label", label: "fixture  Cafe\u0301 label"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := runnerCreateTaskRequest{Title: "Follow-up", Origin: test.origin}
			if test.label != "" {
				request.Labels = []string{test.label}
			}
			body, err := json.Marshal(request)
			require.NoError(t, err)
			rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", string(body))
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.NotContains(t, rec.Body.String(), secret)
			assert.NotContains(t, rec.Body.String(), shortSecret)
			for _, value := range []string{test.origin, test.label, derivedLabel, displayLabel} {
				if value != "" {
					assert.NotContains(t, rec.Body.String(), value)
				}
			}
		})
	}
	db := database.DB(t.Context())
	orders, err := factory.ListWorkOrderSummaries(db, models.ListFactoryWorkOrdersFilters{})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, source.ID, orders[0].ID)
	labels, _, err := factory.ListTaskLabels(db, "", 20, 0)
	require.NoError(t, err)
	assert.Empty(t, labels)
}

func TestRunnerCreatedTasksLinkToTheCreatingRun(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, _ := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := bindPublicationTask(t, r, runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60)), api.TaskPayload{})

	db := database.DB(t.Context())
	var createdIDs []uuid.UUID
	for _, title := range []string{"First follow-up", "Second follow-up"} {
		rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", `{"title":"`+title+`"}`)
		require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
		created := decodeRunnerTask(t, rec.Body.Bytes())
		createdIDs = append(createdIDs, uuid.MustParse(created.ID))
	}

	for _, id := range createdIDs {
		order, err := factory.FindWorkOrder(db, id)
		require.NoError(t, err)
		require.NotNil(t, order.SourceRunID, "task %s has no source run", id)
		assert.Equal(t, ctx.RunID, *order.SourceRunID)
	}
}

func TestRunnerCreatesADraftTaskWithoutAnOwner(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, _ := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := bindPublicationTask(t, r, runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60)), api.TaskPayload{})

	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", `{"title":" Ship the fix ","description":"Stop the retry loop."}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	created := decodeRunnerTask(t, rec.Body.Bytes())
	assert.Equal(t, "Ship the fix", created.Title)
	assert.Equal(t, "draft", created.State)
	assert.NotEmpty(t, created.Key)
	assert.Contains(t, created.URL, "/task/")

	db := database.DB(t.Context())
	order, err := factory.FindWorkOrder(db, uuid.MustParse(created.ID))
	require.NoError(t, err)
	assert.Equal(t, "Stop the retry loop.", order.Description)
	assert.Nil(t, order.CreatedByID)
	assignees, err := order.ListAssignees(db)
	require.NoError(t, err)
	assert.Empty(t, assignees)

	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", `{"title":" "}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", `{"title":"`+strings.Repeat("a", 257)+`"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", `{"title":"ok","description":"`+strings.Repeat("b", 128*1024)+`"}`)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, rec.Body.String())
}

func TestRunnerRejectsNewTasksWithoutCredentialCoverage(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, source := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	const path = "/api/v1/runner/tasks"
	const body = `{"title":"Unverified title","description":"Unverified description"}`
	assertRejected := func(token, reason string) {
		rec := runnerRequest(t, server, http.MethodPost, token, path, body)
		assert.Equal(t, http.StatusForbidden, rec.Code, "%s: %s", reason, rec.Body.String())
		assert.Contains(t, rec.Body.String(), "credential protection")
		assert.NotContains(t, rec.Body.String(), "Unverified")
	}
	assertRejected(token, "no active runner task")
	bound := bindPublicationTask(t, r, token, api.TaskPayload{
		Environment: []api.EnvironmentVariable{{Name: runner.EnvCodexSubscriptionToken, Value: "fixture-subscription"}},
	})
	assertRejected(bound, "untracked subscription credentials")
	bound = bindPublicationTask(t, r, token, api.TaskPayload{
		Files: []api.TaskFile{{Path: api.AttachmentManifestPath, Content: "invalid attachment manifest"}},
	})
	assertRejected(bound, "invalid attachment manifest")
	bindPublicationTask(t, r, token, api.TaskPayload{})
	assertRejected(token, "ambiguous legacy runner task")

	orders, err := factory.ListWorkOrderSummaries(database.DB(t.Context()), models.ListFactoryWorkOrdersFilters{})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, source.ID, orders[0].ID)
}

func TestRunnerRejectsTaskContentThatExceedsLimitsAfterRedaction(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, _ := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	const secret = "demo"
	token := bindPublicationTask(t, r, runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60)), api.TaskPayload{
		Environment: []api.EnvironmentVariable{{Name: "EXAMPLE_API_KEY", Value: secret}},
	})
	for field, limit := range map[string]int{"title": runnerTaskTitleMaxRunes, "description": runnerTaskDescriptionMaxRunes} {
		t.Run(field, func(t *testing.T) {
			request := map[string]string{"title": "Follow-up"}
			request[field] = strings.Repeat("a", limit-len(secret)-1) + " " + secret
			body, err := json.Marshal(request)
			require.NoError(t, err)
			rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", string(body))
			assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), field+" must be at most")
		})
	}
}

func TestRunnerFindsAndReusesATaskByOrigin(t *testing.T) {
	r := support.Setup(t)
	enableRunnerTaskLabels(t, r.Organization.ID)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, source := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	// Keep the legacy token to exercise lookup by execution.
	const secret = "fixture-opaque-origin-task-value"
	payload := api.TaskPayload{
		Environment: []api.EnvironmentVariable{
			{Name: "CUSTOM_LLM_API_KEY", Value: secret},
			{Name: "CUSTOM_LLM_API_TYPE", Value: "openai"},
		},
	}
	bindPublicationTask(t, r, token, payload)
	origin := "https://github.com/openai/openai-python/issues/%31?view=issue%20details"
	body := fmt.Sprintf(`{"title":%q,"description":%q,"origin":%q,"labels":["alert"]}`, "Fix latency in "+secret, "Check "+secret+" first.", origin)

	invalid := strings.Replace(body, `["alert"]`, `["alert"," "]`, 1)
	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", invalid)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", body)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var first runnerCreateTaskView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &first))
	assert.Equal(t, "Fix latency in [REDACTED]", first.Title)
	require.NotNil(t, first.Origin)
	assert.Equal(t, origin, first.Origin.URL)
	require.Len(t, first.Labels, 1)
	assert.Equal(t, "alert", first.Labels[0].Name)
	uncoveredToken := noTaskRunnerToken(t, source, models.CanvasColumnKeyBacklog)
	rec = runnerRequest(t, server, http.MethodPost, uncoveredToken, "/api/v1/runner/tasks",
		fmt.Sprintf(`{"title":"Ignored title","description":"Ignored description","origin":%q,"labels":[%q]}`, origin, secret))
	require.Equal(t, http.StatusOK, rec.Code, "a task with the origin is reused: %s", rec.Body.String())
	var existing runnerCreateTaskView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &existing))
	assert.Equal(t, first.ID, existing.ID)
	assert.Equal(t, first.Title, existing.Title)
	assert.Equal(t, first.Labels, existing.Labels)
	assert.False(t, existing.Created)

	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/get?origin="+url.QueryEscape(origin), "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	found := decodeRunnerTask(t, rec.Body.Bytes())
	assert.Equal(t, first.ID, found.ID)
	assert.Equal(t, first.Labels, found.Labels)

	db := database.DB(t.Context())
	order, err := factory.FindWorkOrder(db, uuid.MustParse(first.ID))
	require.NoError(t, err)
	assert.Equal(t, "Check [REDACTED] first.", order.Description)
	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultRejected})
	require.NoError(t, err)
	// Closing the created task also ends its source run. A fresh run can create a replacement.
	rec = runnerRequest(t, server, http.MethodPost, uncoveredToken, "/api/v1/runner/tasks", body)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	token = bindPublicationTask(t, r, uncoveredToken, payload)
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", body)
	require.Equal(t, http.StatusCreated, rec.Code, "a closed task does not block a new one: %s", rec.Body.String())
	second := decodeRunnerTask(t, rec.Body.Bytes())
	assert.NotEqual(t, first.ID, second.ID)
	assert.Equal(t, first.Title, second.Title)
	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/get?origin="+url.QueryEscape(origin), "")
	assert.Equal(t, second.ID, decodeRunnerTask(t, rec.Body.Bytes()).ID, "the open task comes first")

	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", `{"title":"x","origin":"not a link"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/get?origin="+url.QueryEscape("https://example.com/none"), "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestRunnerClosesThisTaskOnce(t *testing.T) {
	r := support.Setup(t)
	enableRunnerTaskLabels(t, r.Organization.ID)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	db := database.DB(t.Context())
	_, err := order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)

	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/close", `{}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	closed := decodeRunnerTask(t, rec.Body.Bytes())
	assert.Equal(t, order.ID.String(), closed.ID)
	assert.Equal(t, "closed", closed.State)
	assert.Equal(t, "completed", closed.Result)

	reloaded, err := factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateClosed, reloaded.State)
	assert.Equal(t, models.FactoryWorkOrderResultCompleted, reloaded.Result)
	run, err := models.FindUnscopedCanvasRun(db, ctx.RunID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateStarted, run.State)

	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/close", `{}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	rec = runnerRequest(t, server, http.MethodPatch, token, "/api/v1/runner/task/labels", `{"add":["late"]}`)
	assert.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
}

func TestRunnerRemovesOneArtifactByKeyOrTitle(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	db := database.DB(t.Context())
	mustMarkdownArtifact(t, order, "plan", "PLAN.md")
	mustMarkdownArtifact(t, order, "", "NOTES.md")

	rec := runnerRequest(t, server, http.MethodDelete, token, "/api/v1/runner/task/artifacts", `{"key":"plan"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	remaining, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, remaining, 1)
	assert.Equal(t, "NOTES.md", artifactTitle(remaining[0].Data))

	rec = runnerRequest(t, server, http.MethodDelete, token, "/api/v1/runner/task/artifacts", `{"title":"NOTES.md"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	remaining, err = order.ListArtifacts(db)
	require.NoError(t, err)
	assert.Empty(t, remaining)

	rec = runnerRequest(t, server, http.MethodDelete, token, "/api/v1/runner/task/artifacts", `{"title":"NOTES.md"}`)
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	rec = runnerRequest(t, server, http.MethodDelete, token, "/api/v1/runner/task/artifacts", `{}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
}

func TestPlanningRunnerEditsTheSessionDraft(t *testing.T) {
	r := support.Setup(t)
	enableRunnerTaskLabels(t, r.Organization.ID)
	t.Setenv("JWT_SECRET", "test")
	server, session, factory, planningToken := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NotNil(t, session.CanvasID)
	require.NotNil(t, session.DraftWorkOrderID)
	run, err := models.FindUnscopedCanvasRun(db, *session.CanvasRunID)
	require.NoError(t, err)
	event := support.EmitCanvasEventForNode(t, *session.CanvasID, "start", "default", nil)
	execution := createExecutionForCanvasRun(t, run, event.ID, "start")
	ctx := core.ExecutionContext{
		ID: execution.ID, RunID: run.ID, WorkflowID: session.CanvasID.String(),
		OrganizationID: r.Organization.ID.String(), NodeID: "start", BaseURL: "http://app.test",
	}
	env := runner.AttachRunnerEnv(ctx, []runner.TaskEnvironmentVariable{
		{Name: runner.EnvSuperplanePlanningID, Value: session.ID.String()},
		{Name: runner.EnvSuperplaneRunToken, Value: planningToken},
	}, 60)
	token := runnerTokenFrom(env)
	require.NotEmpty(t, token)

	draft, err := factory.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)
	other, err := factory.CreateWorkOrder(db, "Other task", "", nil, nil, nil)
	require.NoError(t, err)
	mustMarkdownArtifact(t, draft, "", "DRAFT.md")
	mustMarkdownArtifact(t, other, "", "OTHER.md")

	restricted := runnerTokenFrom(runner.AttachRunnerEnv(ctx, append(env, runner.TaskEnvironmentVariable{Name: runner.EnvCodexSubscriptionToken, Value: "test"}), 60))
	assert.NotContains(t, listRunnerTools(t, server, restricted), "update_task_labels")
	labels := runnerRequest(t, server, http.MethodPatch, restricted, "/api/v1/runner/task/labels", `{"add":["triage"]}`)
	require.Equal(t, http.StatusForbidden, labels.Code, labels.Body.String())
	labels = runnerRequest(t, server, http.MethodPatch, token, "/api/v1/runner/task/labels", `{"add":["triage"]}`)
	require.Equal(t, http.StatusOK, labels.Code, labels.Body.String())
	assert.Equal(t, factory.WorkOrderKey(draft.Number), decodeRunnerTask(t, labels.Body.Bytes()).Key)

	rec := runnerRequest(t, server, http.MethodDelete, token, "/api/v1/runner/task/artifacts", `{"title":"DRAFT.md"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	draftArtifacts, err := draft.ListArtifacts(db)
	require.NoError(t, err)
	assert.Empty(t, draftArtifacts)
	otherArtifacts, err := other.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, otherArtifacts, 1)

	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/close", `{"result":"rejected"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	closed := decodeRunnerTask(t, rec.Body.Bytes())
	assert.Equal(t, draft.ID.String(), closed.ID)
	assert.Equal(t, "rejected", closed.Result)
	reloaded, err := factory.FindWorkOrder(db, draft.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateClosed, reloaded.State)
	assert.Equal(t, models.FactoryWorkOrderResultManualRejected, reloaded.Result)
	untouched, err := factory.FindWorkOrder(db, other.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateDraft, untouched.State)
	reloadedSession, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	assert.Equal(t, models.PlanningSessionStateEnded, reloadedSession.State)
	labels = runnerRequest(t, server, http.MethodPatch, token, "/api/v1/runner/task/labels", `{"remove":["triage"]}`)
	assert.Equal(t, http.StatusForbidden, labels.Code)
	planningRun, err := models.FindUnscopedCanvasRun(db, run.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateStarted, planningRun.State)
}

func mustMarkdownArtifact(t *testing.T, order *models.FactoryWorkOrder, key, title string) {
	t.Helper()
	_, err := order.CreateArtifact(database.DB(t.Context()), models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeMarkdown,
		Key:  key,
		Data: map[string]any{"title": title, "body": title},
	})
	require.NoError(t, err)
}

type runnerTaskJSON struct {
	Labels []models.FactoryTaskLabel `json:"labels"`
	ID     string                    `json:"id"`
	Key    string                    `json:"key"`
	Title  string                    `json:"title"`
	State  string                    `json:"state"`
	Result string                    `json:"result"`
	URL    string                    `json:"url"`
}

func decodeRunnerTask(t *testing.T, raw []byte) runnerTaskJSON {
	t.Helper()
	var task runnerTaskJSON
	require.NoError(t, json.Unmarshal(raw, &task))
	return task
}

func decodeRunnerTaskList(t *testing.T, raw []byte) []runnerTaskJSON {
	t.Helper()
	var body struct {
		Tasks []runnerTaskJSON `json:"tasks"`
	}
	require.NoError(t, json.Unmarshal(raw, &body))
	return body.Tasks
}

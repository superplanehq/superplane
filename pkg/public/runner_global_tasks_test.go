package public

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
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
				runnerTask := createSessionRunnerTask(t, r)
				task = &runnerTask
				require.NoError(t, db.Model(task).Update("state", models.RunnerTaskStateRunning).Error)
				require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, canvas.ID, "agent", execution.ID, "task_id", task.ID.String()))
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

func TestRunnerCreatedTasksLinkToTheCreatingRun(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, _ := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))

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
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))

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

func TestRunnerFindsAndReusesATaskByOrigin(t *testing.T) {
	r := support.Setup(t)
	enableRunnerTaskLabels(t, r.Organization.ID)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, _ := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	origin := "https://app.datadoghq.com/monitors/ALERT-1"
	body := `{"title":"Fix latency","origin":"` + origin + `","labels":["alert"]}`

	invalid := strings.Replace(body, `["alert"]`, `["alert"," "]`, 1)
	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", invalid)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", body)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	first := decodeRunnerTask(t, rec.Body.Bytes())
	require.Len(t, first.Labels, 1)
	assert.Equal(t, "alert", first.Labels[0].Name)
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", strings.Replace(body, "alert", "ignored", 1))
	require.Equal(t, http.StatusOK, rec.Code, "an open task with the origin is reused: %s", rec.Body.String())
	existing := decodeRunnerTask(t, rec.Body.Bytes())
	assert.Equal(t, first.ID, existing.ID)
	assert.Equal(t, first.Labels, existing.Labels)
	assert.Contains(t, rec.Body.String(), `"created":false`)

	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/get?origin="+url.QueryEscape(origin), "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	found := decodeRunnerTask(t, rec.Body.Bytes())
	assert.Equal(t, first.ID, found.ID)
	assert.Equal(t, first.Labels, found.Labels)

	db := database.DB(t.Context())
	order, err := factory.FindWorkOrder(db, uuid.MustParse(first.ID))
	require.NoError(t, err)
	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultRejected, Run: &factoryevents.RunRef{ID: ctx.RunID}})
	require.NoError(t, err)
	// Closing the created task also ends its source run. A fresh run can create a replacement.
	token = noTaskRunnerToken(t, order, models.CanvasColumnKeyBacklog)
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", body)
	require.Equal(t, http.StatusCreated, rec.Code, "a closed task does not block a new one: %s", rec.Body.String())
	second := decodeRunnerTask(t, rec.Body.Bytes())
	assert.NotEqual(t, first.ID, second.ID)
	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/get?origin="+url.QueryEscape(origin), "")
	assert.Equal(t, second.ID, decodeRunnerTask(t, rec.Body.Bytes()).ID, "the open task comes first")

	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", `{"title":"x","origin":"not a link"}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/get?origin="+url.QueryEscape("https://example.com/none"), "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

// A retained, unexpired credential must not cancel replacement work. Pausing
// body decoding also tests cancellation committed after request authorization.
func TestRunnerCloseRejectsInactiveCaller(t *testing.T) {
	for _, transition := range []string{"execution cancellation", "run cancellation", "execution completion"} {
		for _, afterAuth := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/after-auth=%t", transition, afterAuth), func(t *testing.T) {
				r := support.Setup(t)
				t.Setenv("JWT_SECRET", "test")
				ctx, factory, order := mustTaskLinkedAgentRun(t, r)
				db := database.DB(t.Context())
				_, err := order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
				require.NoError(t, err)
				token := runnerTokenFrom(runner.AttachScopedRunnerEnv(db, ctx, nil, 60, nil))
				require.NotEmpty(t, token)
				server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
				req := httptest.NewRequest(http.MethodPost, "/api/v1/runner/task/close", strings.NewReader(`{}`))
				req.Header.Set("Authorization", "Bearer "+token)
				rec := httptest.NewRecorder()
				done := make(chan struct{})
				if afterAuth {
					body := &pausedRunnerCloseBody{Reader: strings.NewReader(`{}`), entered: make(chan struct{}), resume: make(chan struct{})}
					req.Body = body
					defer close(body.resume)
					go func() { server.Router.ServeHTTP(rec, req); close(done) }()
					select {
					case <-body.entered:
					case <-time.After(5 * time.Second):
						t.Fatal("request did not reach body decoding")
					}
				}
				require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
					execution, err := models.FindNodeExecutionInTransaction(tx, uuid.MustParse(ctx.WorkflowID), ctx.ID)
					if err != nil {
						return err
					}
					switch transition {
					case "execution cancellation":
						return execution.RequestCancellation(tx, nil)
					case "execution completion":
						_, err = execution.PassInTransaction(tx, nil)
						return err
					default:
						run, err := models.FindUnscopedCanvasRun(tx, ctx.RunID)
						if err != nil {
							return err
						}
						_, err = run.RequestCancellation(tx, nil)
						return err
					}
				}))
				_, err = runner.ParseRunnerToken(jwt.NewSigner("test"), token)
				require.NoError(t, err, "denial must not be token expiry")
				_, replacementID := customAutomationRunnerToken(t, order, "implement", "manual", map[string]any{"workOrder": map[string]any{"id": order.ID.String()}})
				if afterAuth {
					req.Body.(*pausedRunnerCloseBody).resume <- struct{}{}
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						t.Fatal("close did not finish")
					}
				} else {
					server.Router.ServeHTTP(rec, req)
				}
				assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
				persisted, err := factory.FindWorkOrder(db, order.ID)
				require.NoError(t, err)
				assert.Equal(t, models.FactoryWorkOrderStateOpen, persisted.State)
				assert.Empty(t, persisted.Result)
				replacement, err := models.FindUnscopedCanvasRun(db, replacementID)
				require.NoError(t, err)
				assert.Equal(t, models.CanvasRunStateStarted, replacement.State)
				assert.Nil(t, replacement.CancelledAt)
			})
		}
	}
}

type pausedRunnerCloseBody struct {
	*strings.Reader
	entered chan struct{}
	resume  chan struct{}
	once    sync.Once
}

func (b *pausedRunnerCloseBody) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.entered); <-b.resume })
	return b.Reader.Read(p)
}

func (b *pausedRunnerCloseBody) Close() error { return nil }

func TestPendingRunnerTokenAuthorizesCloseOnlyAfterStart(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	db := database.DB(t.Context())
	execution, err := models.FindNodeExecutionInTransaction(db, uuid.MustParse(ctx.WorkflowID), ctx.ID)
	require.NoError(t, err)
	// Pending is fixture setup; starting is the lifecycle transition under test.
	require.NoError(t, db.Model(execution).Update("state", models.CanvasNodeExecutionStatePending).Error)
	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)
	token := runnerTokenFrom(runner.AttachScopedRunnerEnv(db, ctx, nil, 60, nil))
	require.NotEmpty(t, token)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/close", `{}`)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	require.NoError(t, execution.StartInTransaction(db))
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/close", `{}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestRunnerCloseRollsBackOnReplacementRunContention(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	db := database.DB(t.Context())
	_, err := order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	_, replacementID := customAutomationRunnerToken(t, order, "implement", "manual", map[string]any{"workOrder": map[string]any{"id": order.ID.String()}})
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	_, err = models.LockCanvasRunInTransaction(tx, replacementID)
	require.NoError(t, err)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/close", `{}`)
	require.Equal(t, http.StatusConflict, rec.Code, rec.Body.String())
	persisted, err := factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateOpen, persisted.State)
	assert.Empty(t, persisted.Result)
}

func TestRunnerCloseSerializesBeforeCancellation(t *testing.T) {
	for _, executionOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("execution-only=%t", executionOnly), func(t *testing.T) {
			r := support.Setup(t)
			ctx, factory, order := mustTaskLinkedAgentRun(t, r)
			db := database.DB(t.Context())
			_, err := order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
			require.NoError(t, err)
			tx := db.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			changed, err := order.CloseFromExecution(tx, models.CanvasNodeExecution{
				ID: ctx.ID, WorkflowID: uuid.MustParse(ctx.WorkflowID), RunID: ctx.RunID, NodeID: ctx.NodeID,
			}, models.FactoryWorkOrderResultCompleted)
			require.NoError(t, err)
			require.True(t, changed)
			// Another connection cannot cancel the caller before close commits.
			cancel := func(tx *gorm.DB) error {
				if executionOnly {
					execution, err := models.FindNodeExecutionInTransaction(tx, uuid.MustParse(ctx.WorkflowID), ctx.ID)
					if err != nil {
						return err
					}
					return execution.RequestCancellation(tx, nil)
				}
				run, err := models.FindUnscopedCanvasRun(tx, ctx.RunID)
				if err != nil {
					return err
				}
				_, err = run.RequestCancellation(tx, nil)
				return err
			}
			err = db.Transaction(func(other *gorm.DB) error {
				if err := other.Exec("SET LOCAL lock_timeout = '100ms'").Error; err != nil {
					return err
				}
				return cancel(other)
			})
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			require.Equal(t, "55P03", pgErr.Code)
			persisted, err := factory.FindWorkOrder(db, order.ID)
			require.NoError(t, err)
			require.Equal(t, models.FactoryWorkOrderStateOpen, persisted.State, "close has not committed")
			require.NoError(t, tx.Commit().Error)
			require.NoError(t, db.Transaction(cancel))
			persisted, err = factory.FindWorkOrder(db, order.ID)
			require.NoError(t, err)
			assert.Equal(t, models.FactoryWorkOrderStateClosed, persisted.State)
			assert.Equal(t, models.FactoryWorkOrderResultCompleted, persisted.Result)
		})
	}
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

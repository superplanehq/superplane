package runnerapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	eebilling "github.com/superplanehq/superplane/ee/billing"
	"github.com/superplanehq/superplane/ee/billing/polar"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/billing"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc"
	canvasactions "github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	actionspb "github.com/superplanehq/superplane/pkg/protos/actions"
	factoriespb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/public"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	runnerlogsfs "github.com/superplanehq/superplane/pkg/runners/logs/fs"
	"github.com/superplanehq/superplane/pkg/workers"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"go.opentelemetry.io/otel"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestCursorRunnerCredentialFollowsPersistedAssignment(t *testing.T) {
	billing.Bind(eebilling.New(polar.NewRuntime()))
	r := support.Setup(t)
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	db := database.DB(t.Context())
	org := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureCursor))
	second := support.CreateUser(t, r, org)
	firstKey, secondKey := "test-cursor-credential-first", "test-cursor-credential-second"
	first := readyCursorConnection(t, db, r, r.User, firstKey)
	readyCursorConnection(t, db, r, second.ID, secondKey)
	factory, err := models.CreateFactory(db, org, support.RandomName("cursor"), "", "")
	require.NoError(t, err)
	initialRunner, registration, fleet := createRegistrationFixture(t)
	signer := jwt.NewSigner("cursor-runner-test")
	t.Setenv("JWT_SECRET", "cursor-runner-test")
	poll := workers.NewNodeRequestExecutor(r.Encryptor, r.Registry, "", r.AuthService)
	server, err := NewServer(signer, r.Encryptor, runnerlogs.StoreFS, poll)
	require.NoError(t, err)
	server.cursorProvider.Transport = cursorTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != cursor.Exchange {
			return nil, fmt.Errorf("unexpected upstream request: %s", req.URL.Path)
		}
		return cursorTestExchange(fixtureCursorAccessToken()), nil
	})
	grant, err := MintRegistrationToken(signer, initialRunner, registration, fleet.Slug, nil)
	require.NoError(t, err)
	registered := executeRegistrationRequest(t, server, grant, initialRunner.RunnerVersion)
	require.Equal(t, http.StatusOK, registered.Code)
	var registrationResponse registerRunnerResponse
	require.NoError(t, json.Unmarshal(registered.Body.Bytes(), &registrationResponse))
	store, err := runnerlogsfs.New(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, store.Setup(runnerlogs.SetupContext{Context: t.Context(), MeterProvider: otel.GetMeterProvider()}))
	previousStore := runnerlogs.Current()
	runnerlogs.SetCurrent(store)
	t.Cleanup(func() { runnerlogs.SetCurrent(previousStore) })
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(httpServer.Close)
	runnerCapabilities := []string{api.CursorSubscriptionCapability, api.RunnerTaskReceiptCapability, api.RunnerTokenRotationCapability}
	connect := func(t *testing.T, capabilities []string) *websocket.Conn {
		t.Helper()
		socket, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http")+"/runner/v1/connect", http.Header{"Authorization": {"Bearer " + registrationResponse.AccessToken}})
		require.NoError(t, err)
		t.Cleanup(func() { _ = socket.Close() })
		require.NoError(t, socket.SetReadDeadline(time.Now().Add(5*time.Second)))
		require.NoError(t, socket.WriteJSON(helloMessage{Type: messageTypeHello, RunnerID: initialRunner.ID.String(), FleetID: fleet.Slug, Version: initialRunner.RunnerVersion,
			Capabilities: capabilities}))
		return socket
	}
	const agentNode = "agent"
	canvas, _ := support.CreateCanvas(t, org, r.User, []models.CanvasNode{
		{NodeID: "start", Type: models.NodeTypeTrigger, Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "onRun"}})},
		{NodeID: agentNode, Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: models.CursorRunnerComponent}}),
			Configuration: datatypes.NewJSONType(map[string]any{
				"machineType": fleet.Slug,
				"model":       "workspace-default-model",
				"steps":       []any{map[string]any{"type": "prompt", "name": "Assess risk", "prompt": "Merge check: risk."}},
				"environment": []any{map[string]any{"name": runneraction.EnvSuperplaneMergeConfidenceOrderID, "valueSource": "literal", "value": uuid.NewString()}},
			})},
	}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	_, err = r.Registry.GetAction(models.CursorRunnerComponent)
	require.Error(t, err)
	_, err = grpc.NewActionService(r.Registry).DescribeAction(t.Context(), &actionspb.DescribeActionRequest{Name: models.CursorRunnerComponent})
	require.Equal(t, codes.NotFound, status.Code(err))
	_, err = canvasactions.CreateCanvas(authentication.SetUserIdInMetadata(t.Context(), r.User.String()), r.Registry, r.Encryptor, r.AuthService,
		"http://app.test", org, "Untrusted Cursor", "", &factory.ID, []models.Node{{ID: "cursor", Name: "Cursor", Type: models.NodeTypeComponent,
			Ref: models.NodeRef{Component: &models.ComponentRef{Name: models.CursorRunnerComponent}}}}, nil)
	require.Error(t, err)
	require.ErrorContains(t, errors.Unwrap(err), models.CursorRunnerComponent)
	line, err := factory.CreateLine(db, "Cursor", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: canvas.ID, Entrypoint: "start"}})
	require.NoError(t, err)
	executor := workers.NewNodeExecutor(r.Encryptor, r.Registry, nil, "http://app.test", "", "", r.AuthService)

	newExecution := func(owners []uuid.UUID, linked bool, timeout int) (*models.FactoryWorkOrder, *models.CanvasNodeExecution) {
		t.Helper()
		order, err := factory.CreateWorkOrder(db, "Run Cursor", "", &r.User, []uuid.UUID{r.User}, nil)
		require.NoError(t, err)
		var runID uuid.UUID
		if linked {
			_, err := factoryactions.DispatchWorkOrder(authentication.SetUserIdInMetadata(t.Context(), r.User.String()), org.String(), &factoriespb.DispatchWorkOrderRequest{
				FactoryId: factory.ID.String(), OrderId: order.ID.String(), LineName: line.Name, Model: "native-model",
			})
			require.NoError(t, err)
			var step models.FactoryWorkOrderExecution
			require.NoError(t, db.Take(&step, "work_order_id = ?", order.ID).Error)
			require.NotNil(t, step.RunID)
			runID = *step.RunID
		} else {
			run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
			require.NoError(t, err)
			runID = run.ID
		}
		require.NoError(t, order.ReplaceAssignees(db, owners))
		event := support.EmitCanvasEventForNodeWithData(t, canvas.ID, "start", "default", nil, map[string]any{
			"type": "github.pullRequest", "data": map[string]any{"repository": map[string]any{"full_name": "acme/cursor-checkout"},
				"pull_request": map[string]any{"number": 42, "head": map[string]any{"sha": "fixture-reviewed-sha"}}},
		})
		require.NoError(t, db.Model(event).Update("run_id", runID).Error)
		execution := support.CreateCanvasNodeExecution(t, canvas.ID, agentNode, event.ID, event.ID)
		node, err := models.FindCanvasNode(db, canvas.ID, agentNode)
		require.NoError(t, err)
		config, err := contexts.NewNodeConfigurationBuilder(db, canvas.ID).WithNodeID(agentNode).WithRunID(runID).WithRootEvent(&event.ID).Build(node.Configuration.Data())
		require.NoError(t, err)
		config["executionTimeoutSeconds"] = timeout
		require.NoError(t, db.Model(execution).Updates(map[string]any{"run_id": runID, "state": models.CanvasNodeExecutionStatePending, "configuration": datatypes.NewJSONType(config)}).Error)
		require.NoError(t, executor.LockAndProcessNodeExecution(execution.ID))
		return order, execution
	}

	newTaskWithTimeout := func(owner uuid.UUID, timeout int) (*models.FactoryWorkOrder, *models.RunnerTask) {
		t.Helper()
		order, execution := newExecution([]uuid.UUID{owner}, true, timeout)
		catalog, err := factoryactions.ListFactoryLineRunnerModels(
			authentication.SetUserIdInMetadata(t.Context(), r.User.String()), org.String(),
			&factoriespb.ListFactoryLineRunnerModelsRequest{FactoryId: factory.ID.String(), LineName: line.Name, OrderId: order.ID.String()},
		)
		require.NoError(t, err)
		require.Len(t, catalog.Models, 1)
		require.Equal(t, "native-model", catalog.Models[0].Id)
		id, err := models.FindLatestNodeExecutionKVValueInTransaction(db, execution.ID, "task_id")
		if err != nil {
			updated, _ := models.FindNodeExecutionInTransaction(db, execution.WorkflowID, execution.ID)
			t.Fatalf("Cursor did not create a task: %v, execution: %+v", err, updated)
		}
		task, err := models.FindRunnerTask(db, uuid.MustParse(id))
		require.NoError(t, err)
		payload, err := r.Encryptor.Decrypt(t.Context(), task.PayloadCiphertext, []byte(id))
		require.NoError(t, err)
		require.NotContains(t, string(payload), firstKey)
		require.NotContains(t, string(payload), secondKey)
		var spec api.TaskPayload
		require.NoError(t, json.Unmarshal(payload, &spec))
		require.Contains(t, string(payload), "'native-model'")
		var scope runneraction.RunnerScope
		require.NoError(t, json.Unmarshal(spec.Authorization, &scope))
		require.Equal(t, order.ID, scope.WorkOrderID, "a spoofed environment value must not select the reporting task")
		require.Equal(t, []runneraction.RunnerToolScope{runneraction.ScopeMergeChecksWrite}, scope.Scopes)
		require.NoError(t, db.Model(task).Update("state", models.RunnerTaskStateQueued).Error)
		return order, task
	}
	newTask := func(owner uuid.UUID) (*models.FactoryWorkOrder, *models.RunnerTask) {
		t.Helper()
		return newTaskWithTimeout(owner, 0)
	}

	start := func(task *models.RunnerTask) (*models.Runner, string) {
		t.Helper()
		return startCursorTask(t, db, fleet, task)
	}
	request := func(taskID uuid.UUID, token string) *httptest.ResponseRecorder {
		return requestCursorGrant(server, taskID, token)
	}
	deny := func(taskID uuid.UUID, token string, status int) {
		t.Helper()
		response := request(taskID, token)
		require.Equal(t, status, response.Code)
		require.NotContains(t, response.Body.String(), firstKey)
		require.NotContains(t, response.Body.String(), secondKey)
	}

	for _, owners := range [][]uuid.UUID{nil, {r.User, second.ID}} {
		_, execution := newExecution(owners, true, 0)
		stored, err := models.FindNodeExecutionInTransaction(db, canvas.ID, execution.ID)
		require.NoError(t, err)
		require.Contains(t, stored.ResultMessage, "Assign one eligible owner")
	}
	_, unattended := newExecution([]uuid.UUID{r.User}, false, 0)
	stored, err := models.FindNodeExecutionInTransaction(db, canvas.ID, unattended.ID)
	require.NoError(t, err)
	require.Contains(t, stored.ResultMessage, models.ErrSubscriptionTaskAssociation.Error())
	plainContext := contexts.NewRunnerTaskContext(db, r.Encryptor, org)
	require.ErrorIs(t, plainContext.Create(uuid.NewString(), fleet.Slug, []byte(`{"cursor_subscription":true,"execution_mode":"host"}`)), models.ErrCursorRunIneligible)
	require.ErrorIs(t, plainContext.Create(uuid.NewString(), fleet.Slug, []byte(`{"environment":[{"name":"SUPERPLANE_CURSOR_CREDENTIAL_SOCKET","value":"/tmp/key"}]}`)), models.ErrCursorRunIneligible)

	_, admitted := newTask(r.User)
	_, firstToken := start(admitted)
	secondOrder, secondTask := newTask(second.ID)
	secondRunner, secondToken := start(secondTask)
	order, stale := newTask(r.User)
	require.NoError(t, stale.Reserve(db, initialRunner.ID))
	for i, missing := range runnerCapabilities {
		t.Run("runner requires "+missing, func(t *testing.T) {
			socket := connect(t, slices.Delete(slices.Clone(runnerCapabilities), i, i+1))
			var denied protocolErrorMessage
			require.NoError(t, socket.ReadJSON(&denied))
			require.Equal(t, "runner_upgrade_required", denied.Code)
			require.NoError(t, socket.Close())
		})
	}
	socket := connect(t, runnerCapabilities)
	var offered taskMessage
	require.NoError(t, socket.ReadJSON(&offered))
	require.True(t, offered.ConfirmReceipt)
	require.NotContains(t, string(offered.Task), firstKey)
	require.NoError(t, socket.Close())
	require.NoError(t, order.ReplaceAssignees(db, []uuid.UUID{second.ID}))
	socket = connect(t, runnerCapabilities)
	require.Eventually(t, func() bool {
		stored, err := models.FindRunnerTask(db, stale.ID)
		return err == nil && stored.State == models.RunnerTaskStateFailed && len(stored.PayloadCiphertext) == 0
	}, 2*time.Second, 10*time.Millisecond)
	deny(stale.ID, registrationResponse.AccessToken, http.StatusNotFound)
	require.NoError(t, socket.Close())

	deny(admitted.ID, "not-a-runner", http.StatusUnauthorized)
	deny(admitted.ID, secondToken, http.StatusNotFound)
	var claims sync.WaitGroup
	for range 2 {
		claims.Go(func() {
			response := request(admitted.ID, firstToken)
			if response.Code != http.StatusOK || strings.Contains(response.Body.String(), firstKey) || !strings.Contains(response.Body.String(), "cursor_subscription_token") || response.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("concurrent claim did not return a scoped grant (status %d)", response.Code)
			}
		})
	}
	claims.Wait()
	response := request(secondTask.ID, secondToken)
	require.Equal(t, http.StatusOK, response.Code)
	require.NotContains(t, response.Body.String(), secondKey)

	lockOrder := func(t *testing.T, order *models.FactoryWorkOrder) *gorm.DB {
		t.Helper()
		tx := db.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { _ = tx.Rollback().Error })
		require.NoError(t, tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Take(&models.FactoryWorkOrder{}, "id = ?", order.ID).Error)
		return tx
	}
	streamOrder, streamTask := newTaskWithTimeout(r.User, 25)
	streamExecution, err := streamTask.FindExecution(db)
	require.NoError(t, err)
	streamConfig := streamExecution.Configuration.Data()
	streamConfig["cursorVariant"] = " \t "
	require.NoError(t, db.Model(streamExecution).UpdateColumn("configuration", datatypes.NewJSONType(streamConfig)).Error)
	streamRunner, streamToken := start(streamTask)
	// Shorten only the opening grant so a real renewal can extend it to the execution deadline.
	openingExpiry := time.Now().Add(9 * time.Second)
	openingGrant, err := server.mintCursorGrant(db, streamTask, streamRunner.ID, openingExpiry)
	require.NoError(t, err)
	t.Run("stream ordering and renewal across replicas", func(t *testing.T) {
		checkCursorStream(t, server, api.RunnerAccessToken{CursorSubscriptionToken: openingGrant, ExpiresAt: openingExpiry}, readCursorGrant(t, response), func(delay time.Duration) <-chan error {
			tx := lockOrder(t, streamOrder)
			released := make(chan error, 1)
			time.AfterFunc(delay, func() { released <- tx.Commit().Error })
			return released
		}, func(replica *Server) *httptest.ResponseRecorder {
			return requestCursorGrant(replica, streamTask.ID, streamToken)
		}, func() {
			require.NoError(t, streamOrder.ReplaceAssignees(db, []uuid.UUID{second.ID}))
		})
	})
	t.Run("stream grant expires without renewal", func(t *testing.T) {
		expires := time.Now().Add(3 * time.Second)
		grant, err := server.mintCursorGrant(db, secondTask, secondRunner.ID, expires)
		require.NoError(t, err)
		stream := openCursorTestStream(t, server, grant, uuid.New())
		canceled := stream.requireCanceled(t, expires)
		require.False(t, canceled.Before(expires), "stream closed before the grant expired")
	})
	t.Run("stream recovers after authorization and cleanup are blocked", func(t *testing.T) {
		grant := readCursorGrant(t, request(secondTask.ID, secondToken))
		stream := openCursorTestStream(t, server, grant.CursorSubscriptionToken, uuid.New())
		duplicate := httptest.NewRecorder()
		server.Handler().ServeHTTP(duplicate, cursorTestStreamRequest(t.Context(), t, "", grant.CursorSubscriptionToken, uuid.New()))
		require.Equal(t, http.StatusForbidden, duplicate.Code, "a live stream must keep its reservation")
		// Hold the work order to block authorization and the lease to block cleanup.
		tx := lockOrder(t, secondOrder)
		require.NoError(t, tx.Model(&models.FactoryCursorRunLease{TaskID: secondTask.ID}).UpdateColumn("upstream_id", stream.upstream).Error)
		require.Greater(t, time.Until(grant.ExpiresAt), 3*time.Second)
		stream.requireCanceled(t, time.Now())
		require.NoError(t, tx.Commit().Error)
		require.Eventually(t, func() bool {
			lease, err := models.FindCursorRunLease(db, secondTask.ID)
			return err == nil && lease != nil && lease.StreamID == nil
		}, 5*time.Second, 50*time.Millisecond, "the canceled reservation was not released after the database recovered")
		renewed := readCursorGrant(t, request(secondTask.ID, secondToken))
		replacement := openCursorTestStream(t, server, renewed.CursorSubscriptionToken, uuid.New())
		require.NotEqual(t, stream.upstream, replacement.upstream)
	})
	t.Run("reassignment interrupts a blocked response flush", func(t *testing.T) {
		order, task := newTask(r.User)
		_, runnerToken := start(task)
		grant := readCursorGrant(t, request(task.ID, runnerToken))
		checkBlockedCursorStream(t, server, grant.CursorSubscriptionToken, func() {
			require.NoError(t, order.ReplaceAssignees(db, []uuid.UUID{second.ID}))
		})
	})

	// Exercise a real delivery, scoped Merge confidence call and completion.
	mergeOrder, finished := newTask(r.User)
	mergeExecution, err := finished.FindExecution(db)
	require.NoError(t, err)
	pr := models.FactoryPullRequest{ID: uuid.New(), OrganizationID: org, FactoryID: factory.ID, WorkOrderID: mergeOrder.ID,
		Provider: models.ProviderGitHub, Repository: "acme/cursor-checkout", Number: 42, URL: "https://github.com/acme/cursor-checkout/pull/42", State: models.FactoryPullRequestStateOpen}
	require.NoError(t, db.Create(&pr).Error)
	_, err = pr.CreateActivity(db, models.FactoryPullRequestActivityParams{RunID: mergeExecution.RunID, Title: "Merge confidence", Access: models.FactoryPullRequestAccessConcurrent})
	require.NoError(t, err)
	socket = connect(t, runnerCapabilities)
	require.NoError(t, socket.ReadJSON(&offered))
	require.True(t, offered.ConfirmReceipt)
	deny(finished.ID, registrationResponse.AccessToken, http.StatusForbidden)
	require.NoError(t, socket.WriteJSON(taskControlMessage{Type: messageTypeTaskReceived, TaskID: finished.ID.String()}))
	var started taskControlMessage
	require.NoError(t, socket.ReadJSON(&started))
	require.Equal(t, messageTypeTaskStarted, started.Type)
	response = request(finished.ID, registrationResponse.AccessToken)
	require.Equal(t, http.StatusOK, response.Code)
	require.NotContains(t, response.Body.String(), firstKey)
	credential := readCursorGrant(t, response)
	assertUploadStatus(t, httpServer.URL+"/runner/v1/tasks/"+finished.ID.String()+"/logs/chunks/0", registrationResponse.AccessToken,
		`{"type":"line","text":"Cursor grant `+credential.CursorSubscriptionToken+`"}`+"\n", http.StatusNoContent)
	logged, err := store.ReadAfter(t.Context(), finished.ID, "")
	require.NoError(t, err)
	defer logged.Content.Close()
	var entry struct{ Text string }
	require.NoError(t, json.NewDecoder(logged.Content).Decode(&entry))
	if entry.Text != "Cursor grant [REDACTED]" {
		t.Fatal("stored log did not mask the Cursor proxy grant")
	}
	toolRequest := httptest.NewRequest(http.MethodPost, "/runner/v1/tasks/"+finished.ID.String()+"/access-token", nil)
	toolRequest.Header.Set("Authorization", "Bearer "+registrationResponse.AccessToken)
	toolResponse := httptest.NewRecorder()
	server.Handler().ServeHTTP(toolResponse, toolRequest)
	require.Equal(t, http.StatusOK, toolResponse.Code)
	var toolCredential api.RunnerAccessToken
	require.NoError(t, json.Unmarshal(toolResponse.Body.Bytes(), &toolCredential))
	publicServer, err := public.NewServer(r.Encryptor, r.Registry, signer, support.NewOIDCProvider(), "/api/v1", "http://app.test", "http://app.test", "test", "", r.AuthService, false, nil)
	require.NoError(t, err)
	require.NoError(t, publicServer.RegisterGRPCGateway(&grpc.Services{}))
	toolCall := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+toolCredential.Token)
		out := httptest.NewRecorder()
		publicServer.Router.ServeHTTP(out, req)
		require.Equal(t, want, out.Code, out.Body.String())
		return out
	}
	require.JSONEq(t, `{"tools":["report_merge_check"]}`, toolCall(http.MethodGet, "/api/v1/runner/tools", "", http.StatusOK).Body.String())
	toolCall(http.MethodPost, "/api/v1/runner/task/merge-checks", `{"check":"risk","score":4,"summary":"Fixture risk"}`, http.StatusOK)
	checks, err := mergeOrder.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	require.Equal(t, 4.0, checks[0].Score)
	// Time the completion acknowledgement independently of the tool calls.
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, socket.WriteJSON(completeMessage{Type: messageTypeComplete, RequestID: uuid.NewString(), TaskID: finished.ID.String(),
		Result: json.RawMessage(`{"type":"result","model":"native-model","result":"Done","usage":{"input_tokens":3}}`)}))
	var ack ackMessage
	require.NoError(t, socket.ReadJSON(&ack))
	require.Equal(t, messageTypeAck, ack.Type)
	finishedTask, err := models.FindRunnerTask(db, finished.ID)
	require.NoError(t, err)
	require.Equal(t, models.RunnerTaskStateSucceeded, finishedTask.State)
	require.NoError(t, models.ReleaseFinishedCursorRunLeases(db, 100))
	lease, err := models.FindCursorRunLease(db, finished.ID)
	require.NoError(t, err)
	require.Nil(t, lease)
	finishedExecution, err := finishedTask.FindExecution(db)
	require.NoError(t, err)
	require.Equal(t, r.User.String(), finishedExecution.Metadata.Data()[models.CursorFundingOwnerKey])
	require.Equal(t, map[string]any{
		"model": "native-model", "usageMeasured": true, "totalTokens": float64(3),
	}, finishedExecution.Metadata.Data()[models.CursorResultKey])
	events, err := models.FindCanvasEventsForExecutions(db, []string{finishedExecution.ID.String()})
	require.NoError(t, err)
	require.Len(t, events, 1)
	encoded, err := events[0].Data.MarshalJSON()
	require.NoError(t, err)
	require.Contains(t, string(encoded), "runnerCursor.finished")
	require.Contains(t, string(encoded), `"input_tokens":3`)
	deny(finished.ID, registrationResponse.AccessToken, http.StatusForbidden)
	_, notAdmitted := newTask(r.User)
	_, queuedToken := start(notAdmitted)
	_, queued := newTask(r.User)
	wrongImage := &models.Runner{ID: uuid.New(), FleetID: fleet.ID, RunnerVersion: "different-image", State: models.RunnerStateIdle, Ephemeral: true}
	require.NoError(t, db.Create(wrongImage).Error)
	require.ErrorIs(t, queued.Reserve(db, wrongImage.ID), models.ErrCursorRunIneligible)
	queuedRunner := &models.Runner{ID: uuid.New(), FleetID: fleet.ID, RunnerVersion: fleet.RunnerVersion, State: models.RunnerStateIdle, Ephemeral: true}
	require.NoError(t, db.Create(queuedRunner).Error)
	t.Run("fleet upgrade preserves admitted grants", func(t *testing.T) {
		pinnedVersion := fleet.RunnerVersion
		require.NoError(t, fleet.PinRunnerVersion(db, wrongImage.RunnerVersion))
		t.Cleanup(func() { require.NoError(t, fleet.PinRunnerVersion(db, pinnedVersion)) })
		require.ErrorIs(t, queued.Reserve(db, queuedRunner.ID), models.ErrCursorRunIneligible)
		deny(notAdmitted.ID, queuedToken, http.StatusForbidden)

		renewed := readCursorGrant(t, request(admitted.ID, firstToken))
		proxy := httptest.NewRequest(http.MethodPost, api.CursorSubscriptionPath+cursor.Exchange, strings.NewReader("{}"))
		proxy.Header.Set("Authorization", "Bearer "+renewed.CursorSubscriptionToken)
		proxy.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		server.Handler().ServeHTTP(out, proxy)
		require.Equal(t, http.StatusNoContent, out.Code)
	})
	support.SetHostedDefaultModel(t, "hosted-model")
	require.NoError(t, models.DisableExperimentalFeature(org, features.FeatureCursor))
	deny(notAdmitted.ID, queuedToken, http.StatusForbidden)
	require.ErrorIs(t, queued.Reserve(db, queuedRunner.ID), models.ErrCursorFeatureDisabled)
	response = request(admitted.ID, firstToken)
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), "cursor_subscription_token")
	orderForDeniedDispatch, err := factory.CreateWorkOrder(db, "Denied Cursor dispatch", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	_, err = factoryactions.DispatchWorkOrder(authentication.SetUserIdInMetadata(t.Context(), r.User.String()), org.String(), &factoriespb.DispatchWorkOrderRequest{
		FactoryId: factory.ID.String(), OrderId: orderForDeniedDispatch.ID.String(), LineName: line.Name,
	})
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
	require.Contains(t, err.Error(), models.ErrCursorFeatureDisabled.Error())
	t.Run("disconnect cancels an open stream", func(t *testing.T) {
		grant := readCursorGrant(t, request(admitted.ID, firstToken))
		stream := openCursorTestStream(t, server, grant.CursorSubscriptionToken, uuid.New())
		revoking := time.Now()
		require.NoError(t, first.Disconnect(db, time.Now()))
		revoked := time.Now()
		require.Greater(t, grant.ExpiresAt.Sub(revoked), 3*time.Second)
		require.False(t, stream.requireCanceled(t, revoked).Before(revoking), "stream closed before disconnect")
		deny(admitted.ID, firstToken, http.StatusForbidden)
	})
	require.NoError(t, second.SoftDelete(db, time.Now(), ""))
	deny(secondTask.ID, secondToken, http.StatusForbidden)
}

func startCursorTask(t *testing.T, db *gorm.DB, fleet *models.RunnerFleet, task *models.RunnerTask) (*models.Runner, string) {
	t.Helper()
	now := time.Now()
	runner := &models.Runner{ID: uuid.New(), FleetID: fleet.ID, RunnerVersion: fleet.RunnerVersion,
		State: models.RunnerStateIdle, Ephemeral: true, CurrentConnectionID: new(uuid.New()), RegisteredAt: &now}
	require.NoError(t, db.Create(runner).Error)
	token := uuid.NewString()
	require.NoError(t, db.Create(&models.RunnerCredential{RunnerID: runner.ID, AccessTokenHash: crypto.HashToken(token)}).Error)
	require.NoError(t, task.Reserve(db, runner.ID))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return task.Start(tx, runner, runnerlogs.StoreFS, now) }))
	return runner, token
}

func requestCursorGrant(s *Server, taskID uuid.UUID, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/runner/v1/tasks/"+taskID.String()+"/access-token", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	s.Handler().ServeHTTP(recorder, req)
	return recorder
}

func readyCursorConnection(t *testing.T, db *gorm.DB, r *support.ResourceRegistry, member uuid.UUID, key string) *models.CursorConnection {
	t.Helper()
	now := time.Now()
	connection, started, err := models.BeginCursorLogin(db, r.Organization.ID, member, now)
	require.NoError(t, err)
	require.True(t, started)
	sealed, err := r.Encryptor.Encrypt(t.Context(), []byte(key), []byte(connection.ID.String()))
	require.NoError(t, err)
	require.NoError(t, connection.CompleteLogin(db, sealed, now.Add(time.Hour), now))
	claim, started, err := models.ClaimCursorCatalogRefresh(db, r.Organization.ID, member)
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, claim.FinishCatalogRefresh(db, []cursor.Model{{ID: "native-model", Default: true}}, nil))
	return connection
}

func TestCursorRunnerCannotReceiveCredentials(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	runner, registration, fleet := createRegistrationFixture(t)
	signer := jwt.NewSigner("cursor-runner-test")
	server, err := NewServer(signer, r.Encryptor, runnerlogs.StoreFS, nil)
	require.NoError(t, err)
	grant, err := MintRegistrationToken(signer, runner, registration, fleet.Slug, nil)
	require.NoError(t, err)
	registered := executeRegistrationRequest(t, server, grant, runner.RunnerVersion)
	require.Equal(t, http.StatusOK, registered.Code)
	var credentials registerRunnerResponse
	require.NoError(t, json.Unmarshal(registered.Body.Bytes(), &credentials))

	taskID := uuid.New()
	payload, err := json.Marshal(api.TaskPayload{ID: taskID.String(), CursorSubscription: true, Authorization: json.RawMessage(`{}`)})
	require.NoError(t, err)
	sealed, err := r.Encryptor.Encrypt(t.Context(), payload, []byte(taskID.String()))
	require.NoError(t, err)
	now := time.Now()
	require.NoError(t, db.Create(&models.RunnerTask{
		ID: taskID, OrganizationID: r.Organization.ID, RunnerID: &runner.ID, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateRunning,
		PayloadCiphertext: sealed, QueuedAt: now, StartedAt: &now,
	}).Error)

	for suffix, want := range map[string]int{"/cursor-credential": http.StatusNotFound, "/access-token": http.StatusForbidden} {
		request := httptest.NewRequest(http.MethodPost, "/runner/v1/tasks/"+taskID.String()+suffix, nil)
		request.Header.Set("Authorization", "Bearer "+credentials.AccessToken)
		response := httptest.NewRecorder()
		server.Handler().ServeHTTP(response, request)
		require.Equal(t, want, response.Code, "%s: %s", suffix, response.Body.String())
	}
}

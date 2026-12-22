package runnerapi

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	runnerlogsfs "github.com/superplanehq/superplane/pkg/runners/logs/fs"
	"github.com/superplanehq/superplane/pkg/runners/protocol"
	"github.com/superplanehq/superplane/test/support"
	"go.opentelemetry.io/otel"
	"gorm.io/gorm"
)

func TestTaskAccessTokenRequiresItsActiveAssignedRunner(t *testing.T) {
	resource := support.Setup(t)
	db := database.DB(t.Context())
	signer := jwt.NewSigner("test-runner-access")
	runner, registration, fleet := createRegistrationFixture(t)
	server, err := NewServer(signer, crypto.NewNoOpEncryptor(), runnerlogs.StoreFS, nil)
	require.NoError(t, err)
	grant, err := MintRegistrationToken(signer, runner, registration, fleet.Slug, nil)
	require.NoError(t, err)
	registered := executeRegistrationRequest(t, server, grant, runner.RunnerVersion)
	require.Equal(t, http.StatusOK, registered.Code)
	var identity registerRunnerResponse
	require.NoError(t, json.Unmarshal(registered.Body.Bytes(), &identity))
	factory, err := models.CreateFactory(db, resource.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, resource, factory.ID, "Schedule", "start")
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, entrypoint, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	event := support.EmitCanvasEventForNode(t, canvas.ID, entrypoint, "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, entrypoint, event.ID, event.ID)
	require.NoError(t, db.Model(execution).Updates(map[string]any{"run_id": run.ID, "state": models.CanvasNodeExecutionStateStarted}).Error)
	id := uuid.New()
	scope := runneraction.RunnerScope{
		RunnerTaskID: id, OrganizationID: resource.Organization.ID, FactoryID: factory.ID,
		CanvasID: canvas.ID, CanvasRunID: run.ID, NodeExecutionID: execution.ID, NodeID: entrypoint,
		Flow: runneraction.RunnerFlowSchedule, Scopes: []runneraction.RunnerToolScope{runneraction.ScopeTasksRead},
	}
	authorization, err := json.Marshal(scope)
	require.NoError(t, err)
	payload, err := json.Marshal(api.TaskPayload{ID: id.String(), Authorization: authorization, ExecutionTimeoutSeconds: new(3600)})
	require.NoError(t, err)
	now := time.Now()
	task := &models.RunnerTask{ID: id, OrganizationID: resource.Organization.ID, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued, QueuedAt: now, PayloadCiphertext: payload}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, task.Reserve(db, runner.ID))
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, canvas.ID, entrypoint, execution.ID, "task_id", id.String()))
	store, err := runnerlogsfs.New(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, store.Setup(runnerlogs.SetupContext{Context: t.Context(), MeterProvider: otel.GetMeterProvider()}))
	previous := runnerlogs.Current()
	runnerlogs.SetCurrent(store)
	t.Cleanup(func() { _ = store.Delete(context.Background(), task.ID); runnerlogs.SetCurrent(previous) })
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	socket, response, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http")+"/runner/v1/connect", http.Header{"Authorization": []string{"Bearer " + identity.AccessToken}})
	require.NoError(t, err)
	if response != nil {
		defer response.Body.Close()
	}
	defer socket.Close()
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, socket.WriteJSON(helloMessage{Type: messageTypeHello, RunnerID: runner.ID.String(), FleetID: fleet.Slug, Version: runner.RunnerVersion, Capabilities: []string{api.RunnerTokenRotationCapability, api.RunnerTaskReceiptCapability}}))
	var delivered taskMessage
	require.NoError(t, socket.ReadJSON(&delivered))
	require.Equal(t, messageTypeTask, delivered.Type)
	requestWithContext := func(ctx context.Context, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/runner/v1/tasks/"+id.String()+"/access-token", strings.NewReader(`{"scopes":["integrations:call","tasks:create"]}`))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req.WithContext(ctx))
		return rec
	}
	request := func(token string) *httptest.ResponseRecorder {
		return requestWithContext(t.Context(), token)
	}
	// Drop the first delivery without confirming it. A reconnect with no
	// current task must redeliver it, and only then may the runner get a token.
	require.NoError(t, socket.Close())
	require.Equal(t, http.StatusForbidden, request(identity.AccessToken).Code)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	session, err := protocol.NewSession(protocol.SessionConfig{
		BaseURL: httpServer.URL, Version: runner.RunnerVersion,
		Registration: protocol.Registration{RunnerID: runner.ID.String(), FleetID: fleet.Slug, AccessToken: identity.AccessToken},
	})
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- session.Run(ctx) }()
	select {
	case raw := <-session.Tasks():
		var received api.TaskPayload
		require.NoError(t, json.Unmarshal(raw, &received))
		require.Equal(t, task.ID.String(), received.ID)
	case err := <-done:
		t.Fatalf("runner stopped before redelivery: %v", err)
	case <-ctx.Done():
		t.Fatal("runner did not receive the reserved task")
	}
	issued := request(identity.AccessToken)
	require.Equal(t, http.StatusOK, issued.Code, issued.Body.String())
	require.Equal(t, "no-store", issued.Header().Get("Cache-Control"))
	var credential api.RunnerAccessToken
	require.NoError(t, json.Unmarshal(issued.Body.Bytes(), &credential))
	parsed, err := runneraction.ParseRunnerToken(signer, credential.Token)
	require.NoError(t, err)
	require.Equal(t, scope, *parsed, "request input must never extend stored grants")
	require.WithinDuration(t, time.Now().Add(5*time.Minute), credential.ExpiresAt, 2*time.Second)
	for _, table := range []string{"runner_tasks", "workflow_node_executions"} {
		t.Run("retryable lookup failure in "+table, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			const callback = "test:fail-access-token-lookup"
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(query *gorm.DB) {
				if query.Statement.Context.Done() == ctx.Done() && query.Statement.Table == table {
					_ = query.AddError(driver.ErrBadConn)
				}
			}))
			t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })
			failed := requestWithContext(ctx, identity.AccessToken)
			require.Equal(t, http.StatusInternalServerError, failed.Code, failed.Body.String())
			require.Equal(t, http.StatusOK, request(identity.AccessToken).Code)
		})
	}
	require.Equal(t, http.StatusUnauthorized, request(credential.Token).Code, "a stolen access token cannot renew itself")
	otherRunner := &models.Runner{ID: uuid.New(), FleetID: fleet.ID, State: models.RunnerStateIdle, RunnerVersion: fleet.RunnerVersion}
	require.NoError(t, db.Create(otherRunner).Error)
	other := otherRunner.ID
	require.NoError(t, db.Model(task).Update("runner_id", other).Error)
	require.Equal(t, http.StatusNotFound, request(identity.AccessToken).Code)
	require.NoError(t, db.Model(task).Update("runner_id", runner.ID).Error)
	for _, changes := range []map[string]any{
		{"cancel_requested_at": time.Now()},
		{"state": models.RunnerTaskStateSucceeded},
		{"state": models.RunnerTaskStateLost},
		{"state": models.RunnerTaskStateRunning, "started_at": time.Now().Add(-2 * time.Hour)},
	} {
		require.NoError(t, db.Model(task).Updates(changes).Error)
		require.Equal(t, http.StatusForbidden, request(identity.AccessToken).Code)
		require.NoError(t, db.Model(task).Updates(map[string]any{"state": models.RunnerTaskStateRunning, "cancel_requested_at": nil, "started_at": now}).Error)
	}
	require.NoError(t, db.Model(execution).Update("state", models.CanvasNodeExecutionStateFinished).Error)
	require.Equal(t, http.StatusForbidden, request(identity.AccessToken).Code)
}

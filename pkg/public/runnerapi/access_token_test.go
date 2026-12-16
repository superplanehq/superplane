package runnerapi

import (
	"context"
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
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	runnerlogsfs "github.com/superplanehq/superplane/pkg/runners/logs/fs"
	"github.com/superplanehq/superplane/pkg/runners/protocol"
	"github.com/superplanehq/superplane/test/support"
	"go.opentelemetry.io/otel"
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
	payload, err := json.Marshal(api.TaskPayload{
		ID: id.String(), Authorization: authorization, ExecutionTimeoutSeconds: new(3600),
		Environment: []api.EnvironmentVariable{{Name: "FIXTURE_API_KEY", Value: "fixture-api-key"}},
	})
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
	request := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/runner/v1/tasks/"+id.String()+"/access-token", strings.NewReader(`{"scopes":["integrations:call","tasks:create"]}`))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		return rec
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
	started, err := models.FindRunnerTask(db, task.ID)
	require.NoError(t, err)
	require.False(t, started.HasUnclassifiedLogs(), "a delivered task with credentials must be eligible for canvas log access")
	require.Equal(t, "no-store", issued.Header().Get("Cache-Control"))
	var credential api.RunnerAccessToken
	require.NoError(t, json.Unmarshal(issued.Body.Bytes(), &credential))
	parsed, err := runneraction.ParseRunnerToken(signer, credential.Token)
	require.NoError(t, err)
	require.Equal(t, scope, *parsed, "request input must never extend stored grants")
	require.WithinDuration(t, time.Now().Add(5*time.Minute), credential.ExpiresAt, 2*time.Second)
	require.Equal(t, http.StatusUnauthorized, request(credential.Token).Code, "a stolen access token cannot renew itself")
	t.Run("all issued tool tokens and payload credentials are masked in stored logs", func(t *testing.T) {
		// Move the deadline inside the renewal window to obtain a distinct token.
		require.NoError(t, db.Model(task).Update("started_at", time.Now().Add(-59*time.Minute)).Error)
		renewed := request(identity.AccessToken)
		require.Equal(t, http.StatusOK, renewed.Code)
		var renewal api.RunnerAccessToken
		require.NoError(t, json.Unmarshal(renewed.Body.Bytes(), &renewal))
		if renewal.Token == "" || renewal.Token == credential.Token {
			t.Fatal("expected a distinct renewal token")
		}
		url := httpServer.URL + "/runner/v1/tasks/" + id.String() + "/logs/chunks/0"
		line := `{"type":"line","text":"tool ` + credential.Token + ` renewed ` + renewal.Token + ` key fixture-api-key"}` + "\n"
		assertUploadStatus(t, url, identity.AccessToken, line, http.StatusNoContent)
		read, err := store.ReadAfter(t.Context(), id, "")
		require.NoError(t, err)
		defer read.Content.Close()
		var entry struct {
			Text string `json:"text"`
		}
		require.NoError(t, json.NewDecoder(read.Content).Decode(&entry))
		// Do not include token material in failure output.
		if entry.Text != "tool [REDACTED] renewed [REDACTED] key [REDACTED]" {
			t.Fatal("stored log did not mask all credentials")
		}
	})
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

func TestClaudeGrantCanOnlyBeRenewedByItsRunnerWhileTheLeaseIsActive(t *testing.T) {
	resource := support.Setup(t)
	db := database.DB(t.Context())
	signer := jwt.NewSigner("test-claude-runner-access")
	runner, registration, fleet := createRegistrationFixture(t)
	server, err := NewServer(signer, crypto.NewNoOpEncryptor(), runnerlogs.StoreFS, nil)
	require.NoError(t, err)
	grant, err := MintRegistrationToken(signer, runner, registration, fleet.Slug, nil)
	require.NoError(t, err)
	registered := executeRegistrationRequest(t, server, grant, runner.RunnerVersion)
	require.Equal(t, http.StatusOK, registered.Code)
	var identity registerRunnerResponse
	require.NoError(t, json.Unmarshal(registered.Body.Bytes(), &identity))

	now := time.Now()
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: resource.Organization.ID, FleetID: fleet.ID, RunnerID: &runner.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateRunning, QueuedAt: now, StartedAt: &now,
		PayloadCiphertext: []byte(`{"claude_subscription":true,"execution_timeout_seconds":3600}`),
	}
	require.NoError(t, db.Create(task).Error)
	store, err := runnerlogsfs.New(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, store.Setup(runnerlogs.SetupContext{Context: t.Context(), MeterProvider: otel.GetMeterProvider()}))
	previous := runnerlogs.Current()
	runnerlogs.SetCurrent(store)
	t.Cleanup(func() { runnerlogs.SetCurrent(previous) })
	require.NoError(t, store.Initialize(t.Context(), task.ID))
	require.NoError(t, db.Create(&models.RunnerTaskLogLifecycle{
		TaskID: task.ID, ActiveStore: runnerlogs.StoreFS, State: models.RunnerTaskLogStateActive,
	}).Error)
	require.NoError(t, models.EnableExperimentalFeature(task.OrganizationID, features.FeatureClaudeCodeBYOS))
	connection, err := models.FindOrCreateClaudeConnection(db, task.OrganizationID, resource.User, now)
	require.NoError(t, err)
	loginTaskID := uuid.New()
	_, err = connection.BeginLogin(db, loginTaskID, now)
	require.NoError(t, err)
	require.NoError(t, connection.StoreToken(db, loginTaskID, connection.LoginGeneration, []byte("provider-credential"), "", now))
	factory, err := models.CreateFactory(db, task.OrganizationID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	runID := support.CreateSubscriptionOwnedRunInWorkspace(t, db, task.OrganizationID, resource.User, factory.ID, task.ID)

	request := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/runner/v1/tasks/"+task.ID.String()+"/access-token", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, req)
		return rec
	}
	require.Equal(t, http.StatusForbidden, request(identity.AccessToken).Code)
	lease, err := models.ReserveClaudeRunLease(db, task.OrganizationID, factory.ID, runID, task.ID, "", now)
	require.NoError(t, err)
	issued := request(identity.AccessToken)
	require.Equal(t, http.StatusOK, issued.Code, issued.Body.String())
	require.NotContains(t, issued.Body.String(), "provider-credential")
	var credential api.RunnerAccessToken
	require.NoError(t, json.Unmarshal(issued.Body.Bytes(), &credential))
	parsed, err := runneraction.ParseClaudeSubscriptionToken(signer, credential.ClaudeSubscriptionToken, runneraction.ClaudeSubscriptionRunPurpose)
	require.NoError(t, err)
	require.Equal(t, task.ID, parsed.TaskID)
	require.Equal(t, lease.ConnectionID, parsed.ConnectionID)
	require.Equal(t, lease.CredentialVersion, parsed.Generation)
	claims, err := signer.ValidateAndGetClaims(credential.ClaudeSubscriptionToken)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(runneraction.RunnerAccessTokenTTL), time.Unix(int64(claims["exp"].(float64)), 0), 2*time.Second)
	require.Equal(t, http.StatusUnauthorized, request(credential.ClaudeSubscriptionToken).Code)
	require.Equal(t, http.StatusOK, request(identity.AccessToken).Code)
	req := httptest.NewRequest(http.MethodPut, "/runner/v1/tasks/"+task.ID.String()+"/logs/chunks/0",
		strings.NewReader(`{"type":"line","text":"grant `+credential.ClaudeSubscriptionToken+`"}`+"\n"))
	req.Header.Set("Authorization", "Bearer "+identity.AccessToken)
	logged := httptest.NewRecorder()
	server.Handler().ServeHTTP(logged, req)
	require.Equal(t, http.StatusNoContent, logged.Code)
	read, err := store.ReadAfter(t.Context(), task.ID, "")
	require.NoError(t, err)
	defer read.Content.Close()
	var entry struct{ Text string }
	require.NoError(t, json.NewDecoder(read.Content).Decode(&entry))
	if entry.Text != "grant [REDACTED]" {
		t.Fatal("stored log did not mask the Claude proxy credential")
	}

	require.NoError(t, db.Model(connection).Update("credential_version", connection.CredentialVersion+1).Error)
	require.Equal(t, http.StatusForbidden, request(identity.AccessToken).Code)
}

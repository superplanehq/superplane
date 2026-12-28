package runnerapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	amqp "github.com/rabbitmq/amqp091-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	runnerlogsfs "github.com/superplanehq/superplane/pkg/runners/logs/fs"
	"github.com/superplanehq/superplane/pkg/workers"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"go.opentelemetry.io/otel"
	"google.golang.org/protobuf/proto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type failedTaskDeliveryListener struct {
	net.Listener
	failed atomic.Bool
}

func (l *failedTaskDeliveryListener) Accept() (net.Conn, error) {
	connection, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &failedTaskDeliveryConnection{Conn: connection, failed: &l.failed}, nil
}

type failedTaskDeliveryConnection struct {
	net.Conn
	failed *atomic.Bool
}

func (c *failedTaskDeliveryConnection) Write(frame []byte) (int, error) {
	if bytes.Contains(frame, []byte(`"type":"task"`)) && c.failed.CompareAndSwap(false, true) {
		_ = c.Conn.Close()
		return 0, io.ErrClosedPipe
	}
	return c.Conn.Write(frame)
}

func TestRunnerWebSocketDeliversAndCompletesTask(t *testing.T) {
	for _, scenario := range []string{"complete", "cancel", "queued subscription", "legacy queued subscription", "Codex sign-in", "managed Codex Implement", "managed Codex Implement restore failure", "managed legacy Implement", "runner upgrade required", "managed redelivery", "managed early cancellation", "managed early failure", "Claude sign-in", "Claude sign-in runner upgrade required"} {
		t.Run(scenario, func(t *testing.T) {
			cancelOnHeartbeat := scenario == "cancel" || scenario == "managed early cancellation"
			managed := strings.HasPrefix(scenario, "managed")
			claudeSignIn := strings.HasPrefix(scenario, "Claude sign-in")
			codexSignIn := scenario == "Codex sign-in"
			restoreFailed := scenario == "managed Codex Implement restore failure"
			implement := scenario == "managed Codex Implement" || restoreFailed
			legacy := scenario == "managed legacy Implement"
			codexReceipt := scenario == "queued subscription" || implement || legacy
			upgradeRequired := strings.HasSuffix(scenario, "runner upgrade required")
			resource := support.Setup(t)
			signer := jwt.NewSigner("registration-secret")
			runner, registration, fleet := createRegistrationFixture(t)
			db := database.DB(t.Context())

			taskID := uuid.New()
			var subscription *models.FactoryCodexConnection
			document := map[string]any{
				"id":             taskID.String(),
				"run_mode":       "bash_script",
				"script":         "echo hello",
				"execution_mode": "host",
			}
			if codexReceipt || scenario == "legacy queued subscription" {
				factory, err := models.CreateFactory(db, resource.Organization.ID, support.RandomName("factory"), "", "")
				require.NoError(t, err)
				subscription, err = models.CreateCodexConnection(db, resource.Organization.ID, resource.User, time.Now().Add(-time.Hour))
				require.NoError(t, err)
				require.NoError(t, db.Model(subscription).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
				runID := support.CreateCodexOwnedRun(t, db, subscription, taskID)
				run, err := models.FindUnscopedCanvasRun(db, runID)
				require.NoError(t, err)
				if legacy || implement {
					version, err := models.FindCanvasVersionInTransaction(db, run.WorkflowID, run.VersionID)
					require.NoError(t, err)
					version.Nodes[0].Metadata = models.FactoryAppTemplateMetadata("line-implementation", 1)
					require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
				}
				subscription, err = models.ReserveFactoryCodexConnection(db, resource.Organization.ID, factory.ID, runID, taskID, time.Now().Add(-time.Hour), resource.Encryptor)
				require.NoError(t, err)
				expired, err := signer.GenerateWithClaims(-time.Minute, map[string]string{"purpose": runneraction.CodexSubscriptionTokenPurpose})
				require.NoError(t, err)
				document["environment"] = []runneraction.TaskEnvironmentVariable{{Name: runneraction.EnvCodexSubscriptionToken, Value: expired}}
				document["execution_timeout_seconds"] = 30
				if implement {
					document["authorization"] = runneraction.RunnerScope{RunnerTaskID: taskID, OrganizationID: resource.Organization.ID, FactoryID: factory.ID, CanvasID: run.WorkflowID, CanvasRunID: runID, NodeID: "agent", NodeExecutionID: uuid.New(), WorkOrderID: uuid.New(), Flow: runneraction.RunnerFlowTask, Scopes: []runneraction.RunnerToolScope{runneraction.ScopePullRequestsWrite}}
					document["codex_implement"] = runneraction.CodexImplementCoverage{Version: 1, Scope: runneraction.CodexSubscriptionScope{TaskID: taskID, OrganizationID: resource.Organization.ID, FactoryID: factory.ID, ConnectionID: subscription.ID, Generation: subscription.ReservationGeneration}, Offers: []string{"previous-offer"}}
				}
			}
			if codexSignIn {
				login, err := models.CreateCodexConnection(db, resource.Organization.ID, resource.User, time.Now())
				require.NoError(t, err)
				require.NoError(t, login.BeginLogin(db, taskID, time.Now()))
				token, err := runneraction.MintCodexSubscriptionToken(signer, runneraction.CodexSubscriptionScope{
					OrganizationID: resource.Organization.ID, ConnectionID: login.ID, TaskID: taskID, Generation: login.ReservationGeneration,
				}, time.Hour)
				require.NoError(t, err)
				document["environment"] = []runneraction.TaskEnvironmentVariable{{Name: runneraction.EnvCodexSubscriptionToken, Value: token}}
			}
			if scenario == "runner upgrade required" || (managed && !implement) {
				document["authorization"] = map[string]any{"RunnerTaskID": taskID.String()}
			}
			if claudeSignIn {
				support.SetHostedDefaultModel(t, "")
				login, err := models.FindOrCreateClaudeConnection(db, resource.Organization.ID, resource.User, time.Now())
				require.NoError(t, err)
				_, err = login.BeginLogin(db, taskID, time.Now())
				require.NoError(t, err)
				document["environment"] = []runneraction.TaskEnvironmentVariable{{Name: runneraction.EnvClaudeSubscriptionToken, Value: "sign-in"}}
			}
			payload, err := json.Marshal(document)
			require.NoError(t, err)
			task := &models.RunnerTask{
				ID:                taskID,
				OrganizationID:    resource.Organization.ID,
				FleetID:           fleet.ID,
				Backend:           models.RunnerTaskBackendIntegrated,
				State:             models.RunnerTaskStateQueued,
				PayloadCiphertext: payload,
				QueuedAt:          time.Now(),
				CreatedAt:         time.Now(),
				UpdatedAt:         time.Now(),
			}
			require.NoError(t, db.Create(task).Error)
			require.NoError(t, task.Reserve(db, runner.ID))

			activeStore, err := runnerlogsfs.New(t.TempDir())
			require.NoError(t, err)
			require.NoError(t, activeStore.Setup(runnerlogs.SetupContext{
				Context:       t.Context(),
				MeterProvider: otel.GetMeterProvider(),
			}))
			previousStore := runnerlogs.Current()
			runnerlogs.SetCurrent(activeStore)
			t.Cleanup(func() {
				require.NoError(t, activeStore.Delete(context.Background(), task.ID))
				runnerlogs.SetCurrent(previousStore)
			})

			registrationToken, err := MintRegistrationToken(
				signer,
				runner,
				registration,
				fleet.Slug,
				&task.ID,
			)
			require.NoError(t, err)
			server, err := NewServer(signer, crypto.NewNoOpEncryptor(), runnerlogs.StoreFS, nil)
			require.NoError(t, err)
			httpServer := httptest.NewUnstartedServer(server.Handler())
			if scenario == "managed redelivery" {
				httpServer.Listener = &failedTaskDeliveryListener{Listener: httpServer.Listener}
			}
			httpServer.Start()
			defer httpServer.Close()

			registerResponse := executeRegistrationRequest(
				t,
				server,
				registrationToken,
				runner.RunnerVersion,
			)
			require.Equal(t, http.StatusOK, registerResponse.Code, registerResponse.Body.String())
			var registered registerRunnerResponse
			require.NoError(t, json.Unmarshal(registerResponse.Body.Bytes(), &registered))

			headers := http.Header{"Authorization": []string{"Bearer " + registered.AccessToken}}
			socketURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/runner/v1/connect"
			socket, response, err := websocket.DefaultDialer.Dial(socketURL, headers)
			require.NoError(t, err)
			if response != nil {
				defer response.Body.Close()
			}
			defer socket.Close()

			hello := helloMessage{
				Type:     messageTypeHello,
				RunnerID: runner.ID.String(),
				FleetID:  fleet.Slug,
				Version:  runner.RunnerVersion,
			}
			if managed {
				hello.Capabilities = []string{api.RunnerTokenRotationCapability, api.RunnerTaskReceiptCapability}
			}
			if claudeSignIn && !upgradeRequired {
				hello.Capabilities = []string{api.RunnerTaskReceiptCapability}
			}
			if codexReceipt || codexSignIn {
				if !managed {
					hello.Capabilities = append(hello.Capabilities, api.RunnerTaskReceiptCapability)
				}
				hello.Capabilities = append(hello.Capabilities, api.RunnerWholeLogLinesCapability)
			}
			require.NoError(t, socket.SetReadDeadline(time.Now().Add(5*time.Second)))
			require.NoError(t, socket.WriteJSON(hello))
			if scenario == "managed redelivery" {
				_, _, err := socket.ReadMessage()
				require.Error(t, err)
				stored, err := models.FindRunnerTask(db, task.ID)
				require.NoError(t, err)
				require.Equal(t, models.RunnerTaskStateReserved, stored.State, "a failed send must remain recoverable")
				socket, response, err = websocket.DefaultDialer.Dial(socketURL, headers)
				require.NoError(t, err)
				if response != nil {
					defer response.Body.Close()
				}
				defer socket.Close()
				require.NoError(t, socket.SetReadDeadline(time.Now().Add(3*time.Second)))
				require.NoError(t, socket.WriteJSON(hello))
				var retried taskMessage
				require.NoError(t, socket.ReadJSON(&retried))
				require.Equal(t, messageTypeTask, retried.Type)
				return
			}

			if upgradeRequired {
				var denied protocolErrorMessage
				require.NoError(t, socket.ReadJSON(&denied))
				require.Equal(t, "runner_upgrade_required", denied.Code)
				return
			}
			var delivered taskMessage
			require.NoError(t, socket.ReadJSON(&delivered))
			assert.Equal(t, messageTypeTask, delivered.Type)
			if managed || claudeSignIn || codexReceipt || codexSignIn {
				require.True(t, delivered.ConfirmReceipt, "the runner must wait for start confirmation")
				stored, err := models.FindRunnerTask(db, task.ID)
				require.NoError(t, err)
				require.Equal(t, models.RunnerTaskStateReserved, stored.State)
				require.NoError(t, socket.WriteJSON(taskControlMessage{Type: messageTypeTaskReceived, TaskID: task.ID.String()}))
				var started taskControlMessage
				require.NoError(t, socket.ReadJSON(&started))
				require.Equal(t, messageTypeTaskStarted, started.Type)
				require.Equal(t, task.ID.String(), started.TaskID)
				stored, err = models.FindRunnerTask(db, task.ID)
				require.NoError(t, err)
				require.Equal(t, models.RunnerTaskStateRunning, stored.State)
			}
			result := json.RawMessage(`{"value":"ok"}`)
			const reconnect = "SuperPlane could not refresh your ChatGPT connection. Reconnect ChatGPT to continue."
			failure := ""
			if subscription != nil {
				var received struct {
					Environment []runneraction.TaskEnvironmentVariable `json:"environment"`
				}
				require.NoError(t, json.Unmarshal(delivered.Task, &received))
				require.Len(t, received.Environment, 1)
				scope, err := runneraction.ParseCodexSubscriptionToken(signer, received.Environment[0].Value)
				require.NoError(t, err)
				assert.Equal(t, task.ID, scope.TaskID)
				assert.Equal(t, subscription.ID, scope.ConnectionID)
				if restoreFailed {
					failure = reconnect + " " + received.Environment[0].Value
					result, err = json.Marshal(map[string]string{"error": failure, "detail": "previous-offer"})
					require.NoError(t, err)
				} else if implement {
					require.NotContains(t, string(delivered.Task), "codex_implement")
					require.NotContains(t, string(delivered.Task), "previous-offer")
					current, err := models.FindRunnerTask(db, task.ID)
					require.NoError(t, err)
					var saved runneraction.StoredRunnerTaskPayload
					require.NoError(t, json.Unmarshal(current.PayloadCiphertext, &saved))
					require.NoError(t, saved.CodexImplement.RecordCredentials([]string{"initial-credential", "identity-credential", "lease-secret"}, received.Environment[0].Value))
					require.NoError(t, saved.CodexImplement.RecordCredentials([]string{"rotated-credential"}, ""))
					encoded, err := json.Marshal(saved)
					require.NoError(t, err)
					require.NoError(t, current.UpdateRunningPayload(db, encoded))
					result, err = json.Marshal(map[string]string{"value": "ok previous-offer " + received.Environment[0].Value + " initial-credential rotated-credential"})
					require.NoError(t, err)
				}
				claims, err := signer.ValidateAndGetClaims(received.Environment[0].Value)
				require.NoError(t, err)
				assert.GreaterOrEqual(t, int64(claims["exp"].(float64)), time.Now().Add(29*time.Second).Unix())
				require.EventuallyWithT(t, func(c *assert.CollectT) {
					stored, err := models.FindRunnerTask(db, task.ID)
					if assert.NoError(c, err) {
						assert.Equal(c, models.RunnerTaskStateRunning, stored.State)
						assert.Equal(c, !codexReceipt, stored.HasUnclassifiedLogs())
					}
				}, time.Second, 10*time.Millisecond)
				chunkURL := httpServer.URL + "/runner/v1/tasks/" + task.ID.String() + "/logs/chunks/0"
				assertUploadStatus(t, chunkURL, registered.AccessToken, `{"type":"line","text":"`+received.Environment[0].Value+`"}`+"\n", http.StatusNoContent)
				stored, err := activeStore.ReadAfter(t.Context(), task.ID, "")
				require.NoError(t, err)
				defer stored.Content.Close()
				content, err := io.ReadAll(stored.Content)
				require.NoError(t, err)
				assert.JSONEq(t, `{"type":"line","text":"[REDACTED]"}`, string(content))
			}

			if cancelOnHeartbeat {
				require.NoError(t, task.RequestCancel(db, time.Now()))
				require.NoError(t, socket.WriteJSON(typedMessage{Type: messageTypePong}))
				require.NoError(t, socket.SetReadDeadline(time.Now().Add(2*time.Second)))
				var cancel taskControlMessage
				require.NoError(t, socket.ReadJSON(&cancel))
				if managed && cancel.Type == messageTypeTask {
					require.NoError(t, socket.ReadJSON(&cancel))
				}
				assert.Equal(t, messageTypeCancel, cancel.Type)
				assert.Equal(t, task.ID.String(), cancel.TaskID)
			}

			requestID := uuid.New()
			exitCode := int32(0)
			if restoreFailed {
				exitCode = 1
			}
			if legacy {
				failure = "untracked-credential"
			}
			if scenario == "managed early failure" {
				exitCode = 1
				failure = "credentials unavailable"
			}
			require.NoError(t, socket.WriteJSON(completeMessage{
				Type:      messageTypeComplete,
				RequestID: requestID.String(),
				TaskID:    task.ID.String(),
				ExitCode:  exitCode,
				Error:     failure,
				Canceled:  cancelOnHeartbeat,
				Result:    result,
			}))

			var ack ackMessage
			require.NoError(t, socket.ReadJSON(&ack))
			assert.Equal(t, messageTypeAck, ack.Type)
			assert.Equal(t, requestID.String(), ack.RequestID)
			var shutdown typedMessage
			require.NoError(t, socket.ReadJSON(&shutdown))
			assert.Equal(t, messageTypeShutdown, shutdown.Type)

			reloadedTask, err := models.FindRunnerTask(db, task.ID)
			require.NoError(t, err)
			expectedState := models.RunnerTaskStateSucceeded
			if scenario == "managed early failure" || legacy || restoreFailed {
				expectedState = models.RunnerTaskStateFailed
			}
			if cancelOnHeartbeat {
				expectedState = models.RunnerTaskStateCanceled
			}
			assert.Equal(t, expectedState, reloadedTask.State)
			if codexSignIn {
				assert.True(t, reloadedTask.HasUnclassifiedLogs(), "sign-in can obtain credentials outside the proxy")
			}
			if restoreFailed {
				assert.JSONEq(t, `{"error":"`+reconnect+` [REDACTED]","detail":"[REDACTED]"}`, string(reloadedTask.Result))
				require.NotNil(t, reloadedTask.ErrorMessage)
				assert.Equal(t, reconnect+" [REDACTED]", *reloadedTask.ErrorMessage)
			} else if implement {
				assert.JSONEq(t, `{"value":"ok [REDACTED] [REDACTED] [REDACTED] [REDACTED]"}`, string(reloadedTask.Result))
			} else if legacy {
				assert.Empty(t, reloadedTask.Result)
				require.NotNil(t, reloadedTask.ErrorMessage)
				assert.NotContains(t, *reloadedTask.ErrorMessage, "untracked-credential")
			} else {
				assert.JSONEq(t, `{"value":"ok"}`, string(reloadedTask.Result))
			}
			lifecycle, err := reloadedTask.FindLifecycle(db)
			require.NoError(t, err)
			assert.Equal(t, runnerlogs.StoreFS, lifecycle.ActiveStore)
			assert.Equal(t, models.RunnerTaskLogStateArchivable, lifecycle.State)

			reloadedRunner, err := models.FindRunner(db, runner.ID)
			require.NoError(t, err)
			assert.Equal(t, models.RunnerStateTerminated, reloadedRunner.State)
			assert.Equal(t, models.RunnerTerminationTaskCompleted, *reloadedRunner.TerminationReason)
			_, err = models.FindRunnerByAccessTokenHash(db, crypto.HashToken(registered.AccessToken))
			require.NoError(t, err, "credential must remain valid for completion acknowledgement retries")

		})
	}
	resource := support.Setup(t)
	signer := jwt.NewSigner("registration-secret")
	runner, registration, fleet := createRegistrationFixture(t)
	db := database.DB(t.Context())

	taskID := uuid.New()
	payload, err := json.Marshal(map[string]any{
		"id":             taskID.String(),
		"run_mode":       "bash_script",
		"script":         "echo hello",
		"execution_mode": "host",
	})
	require.NoError(t, err)
	task := &models.RunnerTask{
		ID:                taskID,
		OrganizationID:    resource.Organization.ID,
		FleetID:           fleet.ID,
		Backend:           models.RunnerTaskBackendIntegrated,
		State:             models.RunnerTaskStateQueued,
		PayloadCiphertext: payload,
		QueuedAt:          time.Now(),
		CreatedAt:         time.Now(),
		UpdatedAt:         time.Now(),
	}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, task.Reserve(db, runner.ID))
	execution, poll := createRunnerTaskPoll(t, resource, task)

	activeStore, err := runnerlogsfs.New(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, activeStore.Setup(runnerlogs.SetupContext{
		Context:       t.Context(),
		MeterProvider: otel.GetMeterProvider(),
	}))
	previousStore := runnerlogs.Current()
	runnerlogs.SetCurrent(activeStore)
	t.Cleanup(func() {
		require.NoError(t, activeStore.Delete(context.Background(), task.ID))
		runnerlogs.SetCurrent(previousStore)
	})

	registrationToken, err := MintRegistrationToken(
		signer,
		runner,
		registration,
		fleet.Slug,
		&task.ID,
	)
	require.NoError(t, err)
	server, err := NewServer(signer, resource.Encryptor, runnerlogs.StoreFS, workers.NewNodeRequestExecutor(resource.Encryptor, resource.Registry, "", resource.AuthService))
	require.NoError(t, err)
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()

	registerResponse := executeRegistrationRequest(
		t,
		server,
		registrationToken,
		runner.RunnerVersion,
	)
	require.Equal(t, http.StatusOK, registerResponse.Code, registerResponse.Body.String())
	var registered registerRunnerResponse
	require.NoError(t, json.Unmarshal(registerResponse.Body.Bytes(), &registered))

	headers := http.Header{"Authorization": []string{"Bearer " + registered.AccessToken}}
	socketURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/runner/v1/connect"
	socket, response, err := websocket.DefaultDialer.Dial(socketURL, headers)
	require.NoError(t, err)
	if response != nil {
		defer response.Body.Close()
	}
	defer socket.Close()

	require.NoError(t, socket.WriteJSON(helloMessage{
		Type:     messageTypeHello,
		RunnerID: runner.ID.String(),
		FleetID:  fleet.Slug,
		Version:  runner.RunnerVersion,
	}))

	var delivered taskMessage
	require.NoError(t, socket.ReadJSON(&delivered))
	assert.Equal(t, messageTypeTask, delivered.Type)

	requestID := uuid.New()
	require.NoError(t, socket.WriteJSON(completeMessage{
		Type:      messageTypeComplete,
		RequestID: requestID.String(),
		TaskID:    task.ID.String(),
		ExitCode:  0,
		Result:    json.RawMessage(`{"value":"ok"}`),
	}))

	var ack ackMessage
	require.NoError(t, socket.ReadJSON(&ack))
	assert.Equal(t, messageTypeAck, ack.Type)
	assert.Equal(t, requestID.String(), ack.RequestID)
	require.NoError(t, db.First(execution, "id = ?", execution.ID).Error)
	assert.Equal(t, models.CanvasNodeExecutionStateFinished, execution.State, "execution must finish before completion is acknowledged")
	assert.Equal(t, models.CanvasNodeExecutionResultPassed, execution.Result)
	require.NoError(t, db.First(poll, "id = ?", poll.ID).Error)
	assert.Equal(t, models.NodeExecutionRequestStateCompleted, poll.State)

	var shutdown typedMessage
	require.NoError(t, socket.ReadJSON(&shutdown))
	assert.Equal(t, messageTypeShutdown, shutdown.Type)

	reloadedTask, err := models.FindRunnerTask(db, task.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerTaskStateSucceeded, reloadedTask.State)
	assert.JSONEq(t, `{"value":"ok"}`, string(reloadedTask.Result))
	lifecycle, err := reloadedTask.FindLifecycle(db)
	require.NoError(t, err)
	assert.Equal(t, runnerlogs.StoreFS, lifecycle.ActiveStore)
	assert.Equal(t, models.RunnerTaskLogStateArchivable, lifecycle.State)

	reloadedRunner, err := models.FindRunner(db, runner.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerStateTerminated, reloadedRunner.State)
	assert.Equal(t, models.RunnerTerminationTaskCompleted, *reloadedRunner.TerminationReason)
	_, err = models.FindRunnerByAccessTokenHash(db, crypto.HashToken(registered.AccessToken))
	require.NoError(t, err, "credential must remain valid for completion acknowledgement retries")
}

func TestRunnerWebSocketShutdownRequestCancelsBusyEphemeralRunner(t *testing.T) {
	resource := support.Setup(t)
	signer := jwt.NewSigner("registration-secret")
	runner, registration, fleet := createRegistrationFixture(t)
	db := database.DB(t.Context())

	taskID := uuid.New()
	payload, err := json.Marshal(map[string]any{
		"id":             taskID.String(),
		"run_mode":       "bash_script",
		"script":         "sleep 30",
		"execution_mode": "host",
	})
	require.NoError(t, err)
	task := &models.RunnerTask{
		ID:                taskID,
		OrganizationID:    resource.Organization.ID,
		FleetID:           fleet.ID,
		Backend:           models.RunnerTaskBackendIntegrated,
		State:             models.RunnerTaskStateQueued,
		PayloadCiphertext: payload,
		QueuedAt:          time.Now(),
		CreatedAt:         time.Now(),
		UpdatedAt:         time.Now(),
	}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, task.Reserve(db, runner.ID))

	activeStore, err := runnerlogsfs.New(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, activeStore.Setup(runnerlogs.SetupContext{
		Context:       t.Context(),
		MeterProvider: otel.GetMeterProvider(),
	}))
	previousStore := runnerlogs.Current()
	runnerlogs.SetCurrent(activeStore)
	t.Cleanup(func() {
		require.NoError(t, activeStore.Delete(context.Background(), task.ID))
		runnerlogs.SetCurrent(previousStore)
	})

	registrationToken, err := MintRegistrationToken(
		signer,
		runner,
		registration,
		fleet.Slug,
		&task.ID,
	)
	require.NoError(t, err)
	server, err := NewServer(signer, crypto.NewNoOpEncryptor(), runnerlogs.StoreFS, nil)
	require.NoError(t, err)
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()

	registerResponse := executeRegistrationRequest(t, server, registrationToken, runner.RunnerVersion)
	require.Equal(t, http.StatusOK, registerResponse.Code, registerResponse.Body.String())
	var registered registerRunnerResponse
	require.NoError(t, json.Unmarshal(registerResponse.Body.Bytes(), &registered))

	headers := http.Header{"Authorization": []string{"Bearer " + registered.AccessToken}}
	socketURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/runner/v1/connect"
	socket, response, err := websocket.DefaultDialer.Dial(socketURL, headers)
	require.NoError(t, err)
	if response != nil {
		defer response.Body.Close()
	}
	defer socket.Close()

	require.NoError(t, socket.WriteJSON(helloMessage{
		Type:     messageTypeHello,
		RunnerID: runner.ID.String(),
		FleetID:  fleet.Slug,
		Version:  runner.RunnerVersion,
	}))
	var delivered taskMessage
	require.NoError(t, socket.ReadJSON(&delivered))
	require.Equal(t, messageTypeTask, delivered.Type)

	shutdownRequestID := uuid.NewString()
	require.NoError(t, socket.WriteJSON(shutdownRequestMessage{
		Type:          messageTypeShutdownRequest,
		RequestID:     shutdownRequestID,
		Reason:        shutdownReasonSignal,
		CurrentTaskID: task.ID.String(),
	}))
	var cancel taskControlMessage
	require.NoError(t, socket.ReadJSON(&cancel))
	assert.Equal(t, messageTypeCancel, cancel.Type)
	assert.Equal(t, task.ID.String(), cancel.TaskID)
	assert.Equal(t, shutdownRequestID, cancel.RequestID)
	assert.Equal(t, shutdownReasonSignal, cancel.Reason)

	reloadedTask, err := models.FindRunnerTask(db, task.ID)
	require.NoError(t, err)
	require.NotNil(t, reloadedTask.CancelRequestedAt)

	completionRequestID := uuid.NewString()
	require.NoError(t, socket.WriteJSON(completeMessage{
		Type:      messageTypeComplete,
		RequestID: completionRequestID,
		TaskID:    task.ID.String(),
		ExitCode:  130,
		Canceled:  true,
	}))
	var ack ackMessage
	require.NoError(t, socket.ReadJSON(&ack))
	assert.Equal(t, completionRequestID, ack.RequestID)
	var shutdown typedMessage
	require.NoError(t, socket.ReadJSON(&shutdown))
	assert.Equal(t, messageTypeShutdown, shutdown.Type)

	reloadedTask, err = models.FindRunnerTask(db, task.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerTaskStateCanceled, reloadedTask.State)
	reloadedRunner, err := models.FindRunner(db, runner.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerStateTerminated, reloadedRunner.State)
}

func TestRunnerWebSocketShutdownRequestTerminatesIdleRunner(t *testing.T) {
	support.Setup(t)
	signer := jwt.NewSigner("registration-secret")
	runner, registration, fleet := createRegistrationFixture(t)
	registrationToken, err := MintRegistrationToken(
		signer,
		runner,
		registration,
		fleet.Slug,
		nil,
	)
	require.NoError(t, err)
	server, err := NewServer(signer, crypto.NewNoOpEncryptor(), runnerlogs.StoreFS, nil)
	require.NoError(t, err)
	httpServer := httptest.NewServer(http.HandlerFunc(server.serveStandalone))
	defer httpServer.Close()

	body, err := json.Marshal(registerRunnerRequest{Version: runner.RunnerVersion})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, httpServer.URL+"/runner/v1/register", bytes.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer "+registrationToken)
	registerResponse, err := httpServer.Client().Do(request)
	require.NoError(t, err)
	defer registerResponse.Body.Close()
	require.Equal(t, http.StatusOK, registerResponse.StatusCode)
	var registered registerRunnerResponse
	require.NoError(t, json.NewDecoder(registerResponse.Body).Decode(&registered))
	require.NotEmpty(t, registered.AccessToken)

	headers := http.Header{"Authorization": []string{"Bearer " + registered.AccessToken}}
	socketURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/runner/v1/connect"
	socket, response, err := websocket.DefaultDialer.Dial(socketURL, headers)
	require.NoError(t, err)
	if response != nil {
		defer response.Body.Close()
	}
	defer socket.Close()

	require.NoError(t, socket.SetReadDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, socket.WriteJSON(helloMessage{
		Type:     messageTypeHello,
		RunnerID: runner.ID.String(),
		FleetID:  fleet.Slug,
		Version:  runner.RunnerVersion,
	}))
	require.NoError(t, socket.WriteJSON(shutdownRequestMessage{
		Type:      messageTypeShutdownRequest,
		RequestID: uuid.NewString(),
		Reason:    shutdownReasonSignal,
	}))
	var shutdown typedMessage
	require.NoError(t, socket.ReadJSON(&shutdown))
	assert.Equal(t, messageTypeShutdown, shutdown.Type)

	reloadedRunner, err := models.FindRunner(database.DB(t.Context()), runner.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerStateTerminated, reloadedRunner.State)
	assert.Equal(t, models.RunnerTerminationInterrupted, *reloadedRunner.TerminationReason)
}

func TestCompleteRunnerTaskRetriesPendingRequest(t *testing.T) {
	for _, name := range []string{"hook failure", "request locked"} {
		t.Run(name, func(t *testing.T) {
			resource := support.Setup(t)
			defer resource.Close()
			db := database.DB(t.Context())
			runner, task, fleet, connectionID := createRunningRunnerTask(t, resource)
			execution, request := createRunnerTaskPoll(t, resource, task)
			// Completion must use the component's pending request without depending
			// on its action name or parameter schema.
			componentName := "taskCompletionTest"
			resource.Registry.Actions[componentName] = impl.NewDummyAction(impl.DummyActionOptions{
				Name:  componentName,
				Hooks: []core.Hook{{Name: "completeTask", Type: core.HookTypeInternal}},
				HandleHookFunc: func(ctx core.ActionHookContext) error {
					return ctx.ExecutionState.Emit("passed", "task.finished", []any{map[string]any{"value": "ok"}})
				},
			})
			node, err := models.FindCanvasNode(db, execution.WorkflowID, execution.NodeID)
			require.NoError(t, err)
			require.NoError(t, db.Model(node).Update("ref", datatypes.NewJSONType(models.NodeRef{
				Component: &models.ComponentRef{Name: componentName},
			})).Error)
			require.NoError(t, db.Model(request).Update("spec", datatypes.NewJSONType(models.NodeExecutionRequestSpec{
				InvokeAction: &models.InvokeAction{ActionName: "completeTask", Parameters: map[string]any{}},
			})).Error)

			if name == "hook failure" {
				node, err := models.FindCanvasNode(db, execution.WorkflowID, execution.NodeID)
				require.NoError(t, err)
				require.NoError(t, db.Model(node).Update("ref", datatypes.NewJSONType(models.NodeRef{
					Component: &models.ComponentRef{Name: "missing"},
				})).Error)
			}
			releaseLock := func() {}
			if name == "request locked" {
				tx := db.Begin()
				require.NoError(t, tx.Error)
				defer tx.Rollback()
				_, err := models.LockNodeRequestNow(tx, request.ID)
				require.NoError(t, err)
				releaseLock = func() { require.NoError(t, tx.Rollback().Error) }
			}
			executor := workers.NewNodeRequestExecutor(resource.Encryptor, resource.Registry, "", resource.AuthService)
			server, err := NewServer(jwt.NewSigner("secret"), resource.Encryptor, runnerlogs.StoreFS, executor)
			require.NoError(t, err)
			completion := completeMessage{RequestID: uuid.NewString(), TaskID: task.ID.String(), Result: json.RawMessage(`{"value":"ok"}`)}
			require.NoError(t, server.completeRunnerTask(t.Context(), runner, connectionID, completion, fleet.Slug, fleet.ScopeType))
			reloadedTask, err := models.FindRunnerTask(db, task.ID)
			require.NoError(t, err)
			assert.Equal(t, models.RunnerTaskStateSucceeded, reloadedTask.State)
			require.NoError(t, db.First(request, "id = ?", request.ID).Error)
			assert.Equal(t, models.NodeExecutionRequestStatePending, request.State, "request must remain available after a failed or skipped attempt")

			releaseLock()
			node, err = models.FindCanvasNode(db, execution.WorkflowID, execution.NodeID)
			require.NoError(t, err)
			require.NoError(t, db.Model(node).Update("ref", datatypes.NewJSONType(models.NodeRef{
				Component: &models.ComponentRef{Name: componentName},
			})).Error)
			for range 2 {
				completion.RequestID = uuid.NewString()
				require.NoError(t, server.completeRunnerTask(t.Context(), runner, connectionID, completion, fleet.Slug, fleet.ScopeType))
			}
			require.NoError(t, db.First(execution, "id = ?", execution.ID).Error)
			assert.Equal(t, models.CanvasNodeExecutionStateFinished, execution.State)
			events, err := models.FindCanvasEventsForExecutions(db, []string{execution.ID.String()})
			require.NoError(t, err)
			require.Len(t, events, 1, "repeated completion must not emit duplicate outputs")
			assert.Equal(t, "passed", events[0].Channel)
		})
	}
}

func TestCompleteRunnerTaskDoesNotWaitForSlowExecutionRequest(t *testing.T) {
	resource := support.Setup(t)
	defer resource.Close()
	db := database.DB(t.Context())
	runner, task, fleet, connectionID := createRunningRunnerTask(t, resource)
	execution, request := createRunnerTaskPoll(t, resource, task)

	started := make(chan struct{})
	release := make(chan struct{})
	componentName := "slowTaskCompletionTest"
	resource.Registry.Actions[componentName] = impl.NewDummyAction(impl.DummyActionOptions{
		Name:  componentName,
		Hooks: []core.Hook{{Name: "poll", Type: core.HookTypeInternal}},
		HandleHookFunc: func(ctx core.ActionHookContext) error {
			if err := ctx.ExecutionState.Emit("passed", "task.finished", []any{map[string]any{"value": "ok"}}); err != nil {
				return err
			}
			close(started)
			<-release
			return nil
		},
	})
	node, err := models.FindCanvasNode(db, execution.WorkflowID, execution.NodeID)
	require.NoError(t, err)
	require.NoError(t, db.Model(node).Update("ref", datatypes.NewJSONType(models.NodeRef{
		Component: &models.ComponentRef{Name: componentName},
	})).Error)
	executor := workers.NewNodeRequestExecutor(resource.Encryptor, resource.Registry, "", resource.AuthService)
	server, err := NewServer(jwt.NewSigner("secret"), resource.Encryptor, runnerlogs.StoreFS, executor)
	require.NoError(t, err)
	completion := completeMessage{RequestID: uuid.NewString(), TaskID: task.ID.String(), Result: json.RawMessage(`{"value":"ok"}`)}
	completed := make(chan error, 1)
	defer func() {
		close(release)
		require.Eventually(t, func() bool {
			updated, err := models.FindCanvasNodeRequest(db, request.ID)
			return err == nil && updated.State == models.NodeExecutionRequestStateCompleted
		}, 5*time.Second, 10*time.Millisecond, "the slow request must finish after the runner is released")
	}()
	go func() {
		completed <- server.completeRunnerTask(t.Context(), runner, connectionID, completion, fleet.Slug, fleet.ScopeType)
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the execution hook did not start")
	}
	select {
	case err := <-completed:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("slow cleanup must not block the runner completion reply")
	}
	reloadedTask, err := models.FindRunnerTask(db, task.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerTaskStateSucceeded, reloadedTask.State)
	pending, err := models.FindCanvasNodeRequest(db, request.ID)
	require.NoError(t, err)
	assert.Equal(t, models.NodeExecutionRequestStatePending, pending.State, "slow cleanup must still hold the request until its transaction commits")
}

func TestCompleteRunnerTaskRedactsCredentialsBeforeDownstreamPublication(t *testing.T) {
	const secret = "fixture-opaque-credential"
	secretEnvironment := []api.EnvironmentVariable{
		{Name: "DESIGN_ACCESS", Value: secret},
		{Name: runneraction.EnvSecretNames, Value: `["DESIGN_ACCESS"]`},
	}
	for _, tc := range []struct {
		name          string
		authorization json.RawMessage
		environment   []api.EnvironmentVariable
		comment       string
		errorMessage  string
		wantComment   string
		wantError     string
	}{
		{
			name:          "with tool authorization",
			authorization: json.RawMessage(`{"flow":"task"}`),
			environment:   secretEnvironment,
			comment:       `Ready: fixture-opaque-\u0063redential`,
			wantComment:   "Ready: [REDACTED]",
		},
		{
			name:         "Run Bash with a secret and no tool authorization",
			environment:  secretEnvironment,
			comment:      "Ready: " + secret,
			errorMessage: "Step failed: " + secret,
			wantComment:  "Ready: [REDACTED]",
			wantError:    "Step failed: [REDACTED]",
		},
		{
			name:         "Run Bash without credentials",
			comment:      "Ready: report saved",
			errorMessage: "Step failed: report incomplete",
			wantComment:  "Ready: report saved",
			wantError:    "Step failed: report incomplete",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resource := support.Setup(t)
			db := database.DB(t.Context())
			runner, task, fleet, socketID := createRunningRunnerTask(t, resource)
			execution, request := createRunnerTaskPoll(t, resource, task)
			payload, err := json.Marshal(api.TaskPayload{
				ID:            task.ID.String(),
				RunMode:       runneraction.RunModeBash,
				Authorization: tc.authorization,
				Environment:   tc.environment,
			})
			require.NoError(t, err)
			ciphertext, err := resource.Encryptor.Encrypt(t.Context(), payload, []byte(task.ID.String()))
			require.NoError(t, err)
			require.NoError(t, db.Model(task).Update("payload_ciphertext", ciphertext).Error)
			executor := workers.NewNodeRequestExecutor(resource.Encryptor, resource.Registry, "", resource.AuthService)
			server, err := NewServer(jwt.NewSigner("secret"), resource.Encryptor, runnerlogs.StoreFS, executor)
			require.NoError(t, err)

			const resultJSON = `{"comment":"%s","items":[true,2,null],"label":"unchanged"}`
			completion := completeMessage{
				RequestID: uuid.NewString(), TaskID: task.ID.String(),
				Result: json.RawMessage(fmt.Sprintf(resultJSON, tc.comment)),
				Error:  tc.errorMessage,
			}
			for range 2 {
				require.NoError(t, server.completeRunnerTask(t.Context(), runner, socketID, completion, fleet.Slug, fleet.ScopeType))
			}
			wantResult := fmt.Sprintf(resultJSON, tc.wantComment)
			stored, err := models.FindRunnerTask(db, task.ID)
			require.NoError(t, err)
			assert.JSONEq(t, wantResult, string(stored.Result))
			if tc.wantError != "" && assert.NotNil(t, stored.ErrorMessage) {
				assert.Equal(t, tc.wantError, *stored.ErrorMessage)
			}
			assert.Empty(t, stored.PayloadCiphertext)
			if len(tc.authorization) > 0 {
				assert.True(t, stored.HasUnclassifiedLogs())
				assertRetainedLogRedaction(t, stored, resource.Encryptor, secret)
			}

			require.Eventually(t, func() bool {
				updated, err := models.FindCanvasNodeRequest(db, request.ID)
				return err == nil && updated.State == models.NodeExecutionRequestStateCompleted
			}, 5*time.Second, 10*time.Millisecond)
			events, err := models.FindCanvasEventsForExecutions(db, []string{execution.ID.String()})
			require.NoError(t, err)
			require.Len(t, events, 1)
			eventJSON, err := events[0].Data.MarshalJSON()
			require.NoError(t, err)
			var event struct {
				Data struct {
					Result json.RawMessage
					Error  string
				}
			}
			require.NoError(t, json.Unmarshal(eventJSON, &event))
			assert.JSONEq(t, wantResult, string(event.Data.Result))
			assert.Equal(t, tc.wantError, event.Data.Error)
		})
	}
}

func createRunningRunnerTask(t *testing.T, resource *support.ResourceRegistry) (*models.Runner, *models.RunnerTask, *models.RunnerFleet, uuid.UUID) {
	t.Helper()
	db := database.DB(t.Context())
	runner, _, fleet := createRegistrationFixture(t)
	connectionID := uuid.New()
	require.NoError(t, db.Model(runner).Updates(map[string]any{
		"state": models.RunnerStateIdle, "current_connection_id": connectionID,
	}).Error)
	task := &models.RunnerTask{
		ID: uuid.New(), OrganizationID: resource.Organization.ID, FleetID: fleet.ID,
		Backend: models.RunnerTaskBackendIntegrated, State: models.RunnerTaskStateQueued,
		QueuedAt: time.Now(), PayloadCiphertext: []byte(`{}`),
	}
	require.NoError(t, db.Create(task).Error)
	require.NoError(t, task.Reserve(db, runner.ID))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		return task.Start(tx, runner, runnerlogs.StoreFS, time.Now())
	}))
	return runner, task, fleet, connectionID
}

func createRunnerTaskPoll(t *testing.T, resource *support.ResourceRegistry, task *models.RunnerTask) (*models.CanvasNodeExecution, *models.CanvasNodeRequest) {
	t.Helper()
	db := database.DB(t.Context())
	canvas, _ := support.CreateCanvas(t, resource.Organization.ID, resource.User, []models.CanvasNode{{
		NodeID: "runner", Type: models.NodeTypeComponent,
		Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "runnerBash"}}),
	}}, nil)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "runner", "default", nil)
	execution := support.CreateCanvasNodeExecution(t, canvas.ID, "runner", event.ID, event.ID)
	require.NoError(t, db.Model(execution).Update("state", models.CanvasNodeExecutionStateStarted).Error)
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, canvas.ID, "runner", execution.ID, "task_id", task.ID.String()))
	poll := models.CanvasNodeRequest{
		ID: uuid.New(), WorkflowID: canvas.ID, NodeID: "runner", ExecutionID: &execution.ID,
		State: models.NodeExecutionRequestStatePending, Type: models.NodeRequestTypeInvokeAction,
		RunAt: time.Now().Add(time.Hour),
		Spec: datatypes.NewJSONType(models.NodeExecutionRequestSpec{InvokeAction: &models.InvokeAction{
			ActionName: "poll", Parameters: map[string]any{"task_id": task.ID.String(), "organization_id": resource.Organization.ID.String()},
		}}),
	}
	require.NoError(t, db.Create(&poll).Error)

	return execution, &poll
}

func TestCompleteRunnerTaskPublishesReleasedCodexConnection(t *testing.T) {
	resource := support.Setup(t)
	defer resource.Close()
	db := database.DB(t.Context())
	runner, task, fleet, socketID := createRunningRunnerTask(t, resource)
	factory, err := models.CreateFactory(db, resource.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	connection, err := models.CreateCodexConnection(db, resource.Organization.ID, resource.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, connection.BeginLogin(db, task.ID, time.Now()))
	require.NoError(t, connection.StoreBundle(db, task.ID, connection.ReservationGeneration, 1, []byte("saved"), "ada@example.com", true, time.Now()))
	url, err := config.RabbitMQURL()
	require.NoError(t, err)
	broker, err := amqp.Dial(url)
	require.NoError(t, err)
	defer broker.Close()
	channel, err := broker.Channel()
	require.NoError(t, err)
	require.NoError(t, channel.ExchangeDeclare(messages.CanvasExchange, "direct", true, false, false, false, nil))
	queue, err := channel.QueueDeclare("", false, true, true, false, nil)
	require.NoError(t, err)
	require.NoError(t, channel.QueueBind(queue.Name, messages.FactoryWorkOrderUpdatedRoutingKey, messages.CanvasExchange, false, nil))
	server, err := NewServer(jwt.NewSigner("secret"), resource.Encryptor, runnerlogs.StoreFS, nil)
	require.NoError(t, err)
	completion := completeMessage{RequestID: uuid.NewString(), TaskID: task.ID.String(), Result: json.RawMessage(`{"codexSubscriptionSetupCleaned":true}`)}
	require.NoError(t, server.completeRunnerTask(t.Context(), runner, socketID, completion, fleet.Slug, fleet.ScopeType))
	require.Eventually(t, func() bool {
		delivery, found, err := channel.Get(queue.Name, true)
		require.NoError(t, err)
		if !found {
			return false
		}
		var update pb.FactoryWorkOrderUpdatedMessage
		require.NoError(t, proto.Unmarshal(delivery.Body, &update))
		if update.FactoryId != factory.ID.String() || update.Reason != "codex_connection" {
			return false
		}
		stored, err := models.FindFactoryCodexConnectionByID(db, connection.ID)
		require.NoError(t, err)
		assert.Equal(t, models.CodexConnectionStatusReady, stored.Status, "notification must follow commit")
		return true
	}, 5*time.Second, 10*time.Millisecond)
	assert.Nil(t, runner.ProviderDeletedAt)
	assert.Equal(t, models.RunnerStateTerminated, runner.State)
}

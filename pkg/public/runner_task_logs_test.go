package public

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/blob/filesystem"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	runnerlogsfs "github.com/superplanehq/superplane/pkg/runners/logs/fs"
	"github.com/superplanehq/superplane/test/support"
	sentrytest "github.com/superplanehq/superplane/test/support/sentry"
	"go.opentelemetry.io/otel"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestHandleRunnerTaskLogsReadsLiveAndFinalLogs(t *testing.T) {
	resource := support.Setup(t)
	defer resource.Close()
	server, signer := mustRunnerLiveLogServer(t, resource)
	provider, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	previousProvider := blob.Current()
	blob.SetCurrent(provider)
	t.Cleanup(func() { blob.SetCurrent(previousProvider) })
	activeStore, err := runnerlogsfs.New(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, activeStore.Setup(runnerlogs.SetupContext{
		Context:       t.Context(),
		MeterProvider: otel.GetMeterProvider(),
	}))
	previousActiveStore := runnerlogs.Current()
	runnerlogs.SetCurrent(activeStore)
	t.Cleanup(func() { runnerlogs.SetCurrent(previousActiveStore) })

	fleet := models.RunnerFleet{
		ID:            uuid.New(),
		Slug:          "task-log-test",
		ScopeType:     models.RunnerFleetScopeInstallation,
		Enabled:       true,
		Spec:          datatypes.NewJSONType(models.RunnerFleetSpec{}),
		RunnerVersion: "0.1.0",
	}
	require.NoError(t, fleet.Create(database.Conn()))
	task := models.RunnerTask{
		ID:                uuid.New(),
		OrganizationID:    resource.Organization.ID,
		FleetID:           fleet.ID,
		Backend:           models.RunnerTaskBackendIntegrated,
		State:             models.RunnerTaskStateRunning,
		PayloadCiphertext: []byte("{}"),
		QueuedAt:          time.Now(),
		CreatedAt:         time.Now(),
		UpdatedAt:         time.Now(),
	}
	require.NoError(t, database.Conn().Create(&task).Error)
	require.NoError(t, database.Conn().Create(&models.RunnerTaskLogLifecycle{
		TaskID:      task.ID,
		ActiveStore: runnerlogs.StoreFS,
		State:       models.RunnerTaskLogStateActive,
		CreatedAt:   time.Now(),
		UpdatedAt:   time.Now(),
	}).Error)
	require.NoError(t, activeStore.Initialize(t.Context(), task.ID))
	_, err = activeStore.Append(t.Context(), task.ID, 0, []byte("first\n"))
	require.NoError(t, err)
	_, err = activeStore.Append(t.Context(), task.ID, 1, []byte("second\n"))
	require.NoError(t, err)

	canvasID, executionID := createCanvasWithComponentExecution(
		t,
		resource,
		runneraction.ComponentName,
		"runner-logs",
		map[string]any{
			runneraction.ExecutionMetadataBrokerTaskID: task.ID.String(),
			runneraction.ExecutionMetadataTaskBackend:  "integrated",
		},
	)

	t.Run("log reads do not depend on hosted pricing", func(t *testing.T) {
		require.NoError(t, database.Conn().Model(&models.CanvasNodeExecution{}).Where("id = ?", executionID).
			Update("configuration", datatypes.NewJSONType(map[string]any{
				"model": "gpt-4o", "hostedProvider": "openai", "credentials": map[string]any{"source": "hosted"},
			})).Error)
		const callback = "test:unavailable_hosted_pricing"
		require.NoError(t, database.Conn().Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Table == "organization_llm_settings" || tx.Statement.Table == "installation_llm_settings" {
				tx.AddError(errors.New("pricing settings unavailable"))
			}
		}))
		t.Cleanup(func() { _ = database.Conn().Callback().Query().Remove(callback) })
		response := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.Equal(t, "first\nsecond\n", response.Body.String())
	})

	live := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
	require.Equal(t, http.StatusOK, live.Code)
	assert.Equal(t, models.RunnerTaskLogStateActive, live.Header().Get(runnerlogs.HeaderState))
	assert.Equal(t, "13", live.Header().Get(runnerlogs.HeaderCursor))
	assert.Equal(t, "first\nsecond\n", live.Body.String())

	incremental := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "6")
	require.Equal(t, http.StatusOK, incremental.Code)
	assert.Equal(t, "second\n", incremental.Body.String())

	operatorAccountID := createRunnerLogReader(t, resource, resource.Organization.ID, models.RoleOrgOperator)
	operatorLogs := func(t *testing.T) *httptest.ResponseRecorder {
		t.Helper()
		return runnerTaskLogsGETAs(t, server, signer, operatorAccountID, resource.Organization.ID, canvasID, executionID, "")
	}
	t.Run("operator cannot read live logs", func(t *testing.T) {
		response := operatorLogs(t)
		assert.Equal(t, http.StatusForbidden, response.Code)
		assert.NotContains(t, response.Body.String(), "first")
	})

	t.Run("does not return logs across organizations", func(t *testing.T) {
		otherOrganization := support.CreateOrganization(t, resource, resource.UserModel.ID)
		otherAccountID := createRunnerLogReader(t, resource, otherOrganization.ID, models.RoleOrgAdmin)

		response := runnerTaskLogsGETAs(
			t,
			server,
			signer,
			otherAccountID,
			otherOrganization.ID,
			canvasID,
			executionID,
			"",
		)

		require.Equal(t, http.StatusNotFound, response.Code)
		require.NotContains(t, response.Body.String(), "first")
	})

	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	_, err = gzipWriter.Write([]byte("final\n"))
	require.NoError(t, err)
	require.NoError(t, gzipWriter.Close())
	installationID, err := models.GetInstallationID(database.Conn())
	require.NoError(t, err)
	finalKey := runnerlogs.FinalKey(installationID, task.OrganizationID, task.ID)
	require.NoError(t, provider.Put(
		t.Context(),
		finalKey,
		bytes.NewReader(compressed.Bytes()),
		blob.PutOptions{
			ContentType:     "application/x-ndjson",
			ContentEncoding: "gzip",
		},
	))
	finalCursor := "13"
	require.NoError(t, database.Conn().Model(&models.RunnerTaskLogLifecycle{}).
		Where("task_id = ?", task.ID).
		Updates(map[string]any{
			"state":            models.RunnerTaskLogStateArchived,
			"final_object_key": finalKey,
			"final_cursor":     finalCursor,
		}).
		Error)

	caughtUp := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, finalCursor)
	require.Equal(t, http.StatusNoContent, caughtUp.Code)
	assert.Equal(t, models.RunnerTaskLogStateArchived, caughtUp.Header().Get(runnerlogs.HeaderState))

	require.NoError(t, activeStore.Delete(t.Context(), task.ID))

	stale := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "6")
	require.Equal(t, http.StatusConflict, stale.Code)
	assert.Equal(t, "true", stale.Header().Get(runnerlogs.HeaderReset))

	final := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
	require.Equal(t, http.StatusOK, final.Code)
	assert.Equal(t, "gzip", final.Header().Get("Content-Encoding"))
	assert.Equal(t, models.RunnerTaskLogStateArchived, final.Header().Get(runnerlogs.HeaderState))
	assert.Equal(t, finalCursor, final.Header().Get(runnerlogs.HeaderCursor))
	gzipReader, err := gzip.NewReader(final.Body)
	require.NoError(t, err)
	content, err := io.ReadAll(gzipReader)
	require.NoError(t, err)
	require.NoError(t, gzipReader.Close())
	assert.Equal(t, "final\n", string(content))

	t.Run("operator cannot stream an archive", func(t *testing.T) {
		response := operatorLogs(t)
		assert.Equal(t, http.StatusForbidden, response.Code)
		assert.Empty(t, response.Header().Get("Content-Encoding"))
	})

	t.Run("operator can stream a classified archive that used secrets", func(t *testing.T) {
		db := database.DB(t.Context())
		require.NoError(t, db.Model(&task).Update("log_contains_secrets", true).Error)
		defer func() { require.NoError(t, db.Model(&task).Update("log_contains_secrets", nil).Error) }()
		response := operatorLogs(t)
		require.Equal(t, http.StatusOK, response.Code)
		assert.Equal(t, compressed.Bytes(), response.Body.Bytes())
	})

	t.Run("records a final log read error for the error tracker", func(t *testing.T) {
		const forcedError = "blob head refused the log object"
		transport := sentrytest.BindHub(t)
		previous := blob.Current()
		blob.SetCurrent(headErrorBlob{Provider: previous, err: errors.New(forcedError)})
		t.Cleanup(func() { blob.SetCurrent(previous) })

		response := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")

		require.Equal(t, http.StatusInternalServerError, response.Code)
		assert.Equal(t, "Could not read task logs\n", response.Body.String())
		assert.NotContains(t, response.Body.String(), forcedError)

		events := transport.Events()
		require.Len(t, events, 1)
		assert.Equal(t, forcedError, sentrytest.ExceptionText(events[0]))
		assert.NotContains(t, events[0].Message, "HTTP 500")
	})

	const signedURL = "https://storage.example/logs"
	blob.SetCurrent(signingBlobProvider{Provider: provider, signedURL: signedURL})
	historical := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
	require.Equal(t, http.StatusOK, historical.Code)
	assert.Empty(t, historical.Header().Get(runnerlogs.HeaderURL))
	assert.Equal(t, "gzip", historical.Header().Get("Content-Encoding"))

	require.NoError(t, database.DB(t.Context()).Model(&task).Update("log_contains_secrets", false).Error)
	signed := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
	require.Equal(t, http.StatusNoContent, signed.Code)
	assert.Equal(t, signedURL, signed.Header().Get(runnerlogs.HeaderURL))
	assert.Equal(t, models.RunnerTaskLogStateArchived, signed.Header().Get(runnerlogs.HeaderState))
	assert.Equal(t, finalCursor, signed.Header().Get(runnerlogs.HeaderCursor))
	assert.Empty(t, signed.Body.String())

	t.Run("records a signed URL error for the error tracker", func(t *testing.T) {
		const forcedError = "signed url mint refused"
		transport := sentrytest.BindHub(t)
		blob.SetCurrent(signingErrorBlob{Provider: provider, err: errors.New(forcedError)})
		t.Cleanup(func() { blob.SetCurrent(provider) })

		response := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")

		require.Equal(t, http.StatusInternalServerError, response.Code)
		assert.Equal(t, "Could not read task logs\n", response.Body.String())
		assert.NotContains(t, response.Body.String(), forcedError)

		events := transport.Events()
		require.Len(t, events, 1)
		assert.Equal(t, forcedError, sentrytest.ExceptionText(events[0]))
		assert.NotContains(t, events[0].Message, "HTTP 500")
	})
}

func createRunnerLogReader(t *testing.T, resource *support.ResourceRegistry, organizationID uuid.UUID, role string) uuid.UUID {
	t.Helper()
	account, err := models.CreateAccount("Runner log reader", "runner-log-reader-"+uuid.NewString()+"@example.com")
	require.NoError(t, err)
	user, err := models.CreateUser(organizationID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	require.NoError(t, resource.AuthService.AssignRole(user.ID.String(), role, organizationID.String(), models.DomainTypeOrganization))
	return account.ID
}

func TestHandleRunnerTaskLogsWaitsUntilTheTaskStarts(t *testing.T) {
	resource := support.Setup(t)
	defer resource.Close()
	server, signer := mustRunnerLiveLogServer(t, resource)
	provider, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	previousProvider := blob.Current()
	blob.SetCurrent(provider)
	t.Cleanup(func() { blob.SetCurrent(previousProvider) })

	fleet := models.RunnerFleet{
		ID:            uuid.New(),
		Slug:          "task-log-not-ready",
		ScopeType:     models.RunnerFleetScopeInstallation,
		Enabled:       true,
		Spec:          datatypes.NewJSONType(models.RunnerFleetSpec{}),
		RunnerVersion: "0.1.0",
	}
	require.NoError(t, fleet.Create(database.Conn()))

	queued := createRunnerTaskForLogTest(t, resource, fleet.ID, models.RunnerTaskStateQueued)
	canvasID, executionID := createCanvasWithComponentExecution(
		t,
		resource,
		runneraction.ComponentName,
		"runner-logs-queued",
		map[string]any{
			runneraction.ExecutionMetadataBrokerTaskID: queued.ID.String(),
			runneraction.ExecutionMetadataTaskBackend:  "integrated",
		},
	)

	waiting := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
	require.Equal(t, http.StatusNotFound, waiting.Code)
	assert.Equal(t, "no-store", waiting.Header().Get("Cache-Control"))
	assert.Equal(t, runneraction.LiveLogSessionNotReadyErrorCode, waiting.Header().Get(runneraction.LiveLogErrorCodeHeader))
	assert.Contains(t, waiting.Body.String(), "Logs are not available for this execution yet")
	operator := createRunnerLogReader(t, resource, resource.Organization.ID, models.RoleOrgOperator)
	waiting = runnerTaskLogsGETAs(t, server, signer, operator, resource.Organization.ID, canvasID, executionID, "")
	require.Equal(t, http.StatusNotFound, waiting.Code)
	assert.Equal(t, runneraction.LiveLogSessionNotReadyErrorCode, waiting.Header().Get(runneraction.LiveLogErrorCodeHeader))

	finished := createRunnerTaskForLogTest(t, resource, fleet.ID, models.RunnerTaskStateSucceeded)
	require.NoError(t, database.Conn().Model(&finished).Update("started_at", time.Now()).Error)
	finishedCanvasID, finishedExecutionID := createCanvasWithComponentExecution(
		t,
		resource,
		runneraction.ComponentName,
		"runner-logs-finished",
		map[string]any{
			runneraction.ExecutionMetadataBrokerTaskID: finished.ID.String(),
			runneraction.ExecutionMetadataTaskBackend:  "integrated",
		},
	)
	missing := runnerTaskLogsGET(t, server, signer, resource, finishedCanvasID, finishedExecutionID, "")
	require.Equal(t, http.StatusNotFound, missing.Code)
	assert.Empty(t, missing.Header().Get(runneraction.LiveLogErrorCodeHeader))
	assert.Contains(t, missing.Body.String(), "Task logs not found")

	for _, state := range []string{models.RunnerTaskStateFailed, models.RunnerTaskStateCanceled} {
		t.Run(state+" before start", func(t *testing.T) {
			task := createRunnerTaskForLogTest(t, resource, fleet.ID, state)
			canvasID, executionID := createCanvasWithComponentExecution(t, resource,
				runneraction.ComponentName, "runner-not-started", map[string]any{
					runneraction.ExecutionMetadataBrokerTaskID: task.ID.String(),
				})
			response := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
			require.Equal(t, http.StatusNoContent, response.Code, response.Body.String())
			assert.Equal(t, models.RunnerTaskLogStateArchived, response.Header().Get(runnerlogs.HeaderState))
			assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
			assert.Empty(t, response.Body.String())
			assert.Empty(t, response.Header().Get(runnerlogs.HeaderURL))
		})
	}
}

func TestHandleRunnerTaskLogsRecordsUnexpectedLookupFailure(t *testing.T) {
	resource := support.Setup(t)
	defer resource.Close()
	server, signer := mustRunnerLiveLogServer(t, resource)
	canvasID, executionID := createCanvasWithComponentExecution(
		t,
		resource,
		runneraction.ComponentName,
		"runner-logs-lookup",
		nil,
	)

	const forcedError = "canvas lookup connection refused"
	transport := sentrytest.BindHub(t)
	db := database.Conn()
	const callbackName = "test:runner-log-canvas-lookup-failure"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callbackName, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*models.Canvas); !ok {
			return
		}
		tx.AddError(errors.New(forcedError))
	}))
	t.Cleanup(func() {
		require.NoError(t, db.Callback().Query().Remove(callbackName))
	})

	response := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")

	require.Equal(t, http.StatusInternalServerError, response.Code)
	assert.Equal(t, "Lookup failed\n", response.Body.String())
	assert.NotContains(t, response.Body.String(), forcedError)

	events := transport.Events()
	require.Len(t, events, 1)
	assert.Contains(t, sentrytest.ExceptionText(events[0]), forcedError)
	assert.NotContains(t, events[0].Message, "HTTP 500")
}

func createRunnerTaskForLogTest(
	t *testing.T,
	resource *support.ResourceRegistry,
	fleetID uuid.UUID,
	state string,
) models.RunnerTask {
	t.Helper()
	task := models.RunnerTask{
		ID:                uuid.New(),
		OrganizationID:    resource.Organization.ID,
		FleetID:           fleetID,
		Backend:           models.RunnerTaskBackendIntegrated,
		State:             state,
		PayloadCiphertext: []byte("{}"),
		QueuedAt:          time.Now(),
		CreatedAt:         time.Now(),
		UpdatedAt:         time.Now(),
	}
	require.NoError(t, database.Conn().Create(&task).Error)
	return task
}

type signingBlobProvider struct {
	blob.Provider
	signedURL string
}

func (p signingBlobProvider) SignedGetURL(context.Context, string, time.Duration) (string, error) {
	return p.signedURL, nil
}

type signingErrorBlob struct {
	blob.Provider
	err error
}

func (p signingErrorBlob) SignedGetURL(context.Context, string, time.Duration) (string, error) {
	return "", p.err
}

type headErrorBlob struct {
	blob.Provider
	err error
}

func (p headErrorBlob) Head(context.Context, string) (*blob.ObjectInfo, error) {
	return nil, p.err
}

func TestHandleImportedRunnerTaskLogs(t *testing.T) {
	resource := support.Setup(t)
	defer resource.Close()
	server, signer := mustRunnerLiveLogServer(t, resource)
	provider, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	previous := blob.Current()
	blob.SetCurrent(provider)
	t.Cleanup(func() { blob.SetCurrent(previous) })
	fleet := models.RunnerFleet{
		ID: uuid.New(), Slug: "imported-logs", ScopeType: models.RunnerFleetScopeInstallation,
		Enabled: true, Spec: datatypes.NewJSONType(models.RunnerFleetSpec{}), RunnerVersion: "0.1.0",
	}
	require.NoError(t, fleet.Create(database.DB(t.Context())))
	installationID, err := models.GetInstallationID(database.DB(t.Context()))
	require.NoError(t, err)
	const records = "{\"type\":\"cmd_start\",\"index\":0,\"text\":\"Run\"}\n{\"type\":\"turn\",\"turn\":1,\"usage\":{\"input_tokens\":10}}\n{\"type\":\"line\",\"text\":\"historical output\"}\n"
	for _, state := range []string{models.RunnerTaskStateSucceeded, models.RunnerTaskStateFailed, models.RunnerTaskStateCanceled} {
		t.Run(state, func(t *testing.T) {
			task := createRunnerTaskForLogTest(t, resource, fleet.ID, state)
			require.NoError(t, database.DB(t.Context()).Model(&task).Update("backend", models.RunnerTaskBackendLegacy).Error)
			canvasID, executionID := createCanvasWithComponentExecution(t, resource, "runnerBash", "historical", map[string]any{
				runneraction.ExecutionMetadataBrokerTaskID: task.ID.String(),
			})
			missing := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
			require.Equal(t, http.StatusNotFound, missing.Code)
			assert.Empty(t, missing.Header().Get(runnerlogs.HeaderURL))

			var compressed bytes.Buffer
			writer := gzip.NewWriter(&compressed)
			_, err := writer.Write([]byte(records))
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			key := runnerlogs.FinalKey(installationID, task.OrganizationID, task.ID)
			require.NoError(t, provider.Put(t.Context(), key, &compressed, blob.PutOptions{
				ContentType: "application/x-ndjson", ContentEncoding: "gzip",
			}))
			response := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			reader, err := gzip.NewReader(response.Body)
			require.NoError(t, err)
			content, err := io.ReadAll(reader)
			require.NoError(t, err)
			require.NoError(t, reader.Close())
			assert.Equal(t, records, string(content))
			assert.Equal(t, models.RunnerTaskLogStateArchived, response.Header().Get(runnerlogs.HeaderState))
			reset := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "old-cursor")
			assert.Equal(t, http.StatusConflict, reset.Code)
			assert.Equal(t, "true", reset.Header().Get(runnerlogs.HeaderReset))

			session := runnerLiveLogSessionGET(t, server, signer, resource, canvasID.String(), executionID.String())
			require.Equal(t, http.StatusOK, session.Code, session.Body.String())
			assert.Contains(t, session.Body.String(), "\"backend\":\"legacy\"")
			assert.Contains(t, session.Body.String(), "/runner-logs")
			assert.NotContains(t, session.Body.String(), "\"token\"")

			blob.SetCurrent(signingBlobProvider{Provider: provider, signedURL: "https://storage.example/historical"})
			signed := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
			require.Equal(t, http.StatusOK, signed.Code)
			assert.Empty(t, signed.Header().Get(runnerlogs.HeaderURL))
			blob.SetCurrent(provider)

			// Some historical executions only retained the task_id KV.
			require.NoError(t, models.CreateNodeExecutionKVInTransaction(database.DB(t.Context()),
				canvasID, "historical", executionID, "task_id", task.ID.String()))
			require.NoError(t, database.DB(t.Context()).Model(&models.CanvasNodeExecution{}).Where("id = ?", executionID).
				Update("metadata", datatypes.NewJSONType(map[string]any{})).Error)
			fromKV := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
			require.Equal(t, http.StatusOK, fromKV.Code)

			require.NoError(t, provider.Put(t.Context(), key, bytes.NewReader(nil), blob.PutOptions{}))
			empty := runnerTaskLogsGET(t, server, signer, resource, canvasID, executionID, "")
			assert.Equal(t, http.StatusNoContent, empty.Code)
			assert.Equal(t, models.RunnerTaskLogStateArchived, empty.Header().Get(runnerlogs.HeaderState))
			assert.Empty(t, empty.Body.String())
			assert.Empty(t, empty.Header().Get(runnerlogs.HeaderURL))
		})
	}
}

func TestRunnerLogsAuthorizeCanvasExecutionAndTask(t *testing.T) {
	resource := support.Setup(t)
	defer resource.Close()
	server, signer := mustRunnerLiveLogServer(t, resource)
	provider, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	previous := blob.Current()
	blob.SetCurrent(signingBlobProvider{Provider: provider, signedURL: "https://storage.example/private"})
	t.Cleanup(func() { blob.SetCurrent(previous) })
	task := createSessionRunnerTask(t, resource)
	require.NoError(t, database.DB(t.Context()).Model(&task).Updates(map[string]any{
		"backend": models.RunnerTaskBackendLegacy, "payload_ciphertext": nil,
	}).Error)
	canvasID, executionID := createCanvasWithComponentExecution(t, resource, "runner", "authorized", map[string]any{
		runneraction.ExecutionMetadataBrokerTaskID: task.ID.String(),
	})
	otherCanvasID, otherExecutionID := createCanvasWithComponentExecution(t, resource, "runner", "other", map[string]any{
		runneraction.ExecutionMetadataBrokerTaskID: task.ID.String(),
	})
	otherOrg := support.CreateOrganization(t, resource, resource.UserModel.ID)
	foreignCanvas, _ := support.CreateCanvas(t, otherOrg.ID, resource.User, nil, nil)
	foreignTask := createSessionRunnerTask(t, resource)
	require.NoError(t, database.DB(t.Context()).Model(&foreignTask).Update("organization_id", otherOrg.ID).Error)
	foreignTask.OrganizationID = otherOrg.ID
	installationID, err := models.GetInstallationID(database.DB(t.Context()))
	require.NoError(t, err)
	for _, row := range []models.RunnerTask{task, foreignTask} {
		require.NoError(t, provider.Put(t.Context(), runnerlogs.FinalKey(installationID, row.OrganizationID, row.ID),
			bytes.NewBufferString("private log content"), blob.PutOptions{}))
	}
	account, err := models.CreateAccount("restricted-log-reader@example.com", "Restricted log reader")
	require.NoError(t, err)
	_, err = models.CreateUser(resource.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	operatorAccountID := createRunnerLogReader(t, resource, resource.Organization.ID, models.RoleOrgOperator)
	for _, endpoint := range []string{"runner-live-logs/session", "runner-logs"} {
		t.Run(endpoint, func(t *testing.T) {
			request := func(accountID, canvasID, executionID uuid.UUID) *httptest.ResponseRecorder {
				return runnerLogEndpointGETAs(t, server, signer, accountID, resource.Organization.ID,
					fmt.Sprintf("/api/v1/canvases/%s/node-executions/%s/%s", canvasID, executionID, endpoint))
			}
			allowed := request(resource.Account.ID, canvasID, executionID)
			if endpoint == "runner-logs" {
				require.Equal(t, http.StatusOK, allowed.Code, allowed.Body.String())
				assert.Equal(t, "private log content", allowed.Body.String())
			} else {
				require.Equal(t, http.StatusOK, allowed.Code, allowed.Body.String())
				assert.Contains(t, allowed.Body.String(), "stream_url")
			}
			for _, item := range []struct {
				name                             string
				accountID, canvasID, executionID uuid.UUID
				status                           int
			}{
				{"no canvas permission", account.ID, canvasID, executionID, http.StatusForbidden},
				{"operator cannot access historical logs", operatorAccountID, canvasID, executionID, http.StatusForbidden},
				{"foreign canvas", resource.Account.ID, foreignCanvas.ID, executionID, http.StatusNotFound},
				{"mixed execution", resource.Account.ID, canvasID, otherExecutionID, http.StatusNotFound},
				{"mixed canvas", resource.Account.ID, otherCanvasID, executionID, http.StatusNotFound},
			} {
				t.Run(item.name, func(t *testing.T) {
					response := request(item.accountID, item.canvasID, item.executionID)
					require.Equal(t, item.status, response.Code, response.Body.String())
					assert.Empty(t, response.Header().Get(runnerlogs.HeaderURL))
					assert.NotContains(t, response.Body.String(), "private")
					assert.NotContains(t, response.Body.String(), "stream_url")
				})
			}
			require.NoError(t, database.DB(t.Context()).Model(&models.CanvasNodeExecution{}).Where("id = ?", executionID).
				Update("metadata", datatypes.NewJSONType(map[string]any{
					runneraction.ExecutionMetadataBrokerTaskID: foreignTask.ID.String(),
				})).Error)
			response := request(resource.Account.ID, canvasID, executionID)
			assert.Equal(t, http.StatusNotFound, response.Code)
			assert.Empty(t, response.Header().Get(runnerlogs.HeaderURL))
			assert.NotContains(t, response.Body.String(), "private")
			assert.NotContains(t, response.Body.String(), "stream_url")
			require.NoError(t, database.DB(t.Context()).Model(&models.CanvasNodeExecution{}).Where("id = ?", executionID).
				Update("metadata", datatypes.NewJSONType(map[string]any{
					runneraction.ExecutionMetadataBrokerTaskID: task.ID.String(),
				})).Error)
		})
	}
}

func TestRunnerLogReadsCanvasScopes(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, signer := mustRunnerLiveLogServer(t, r)
	task := createSessionRunnerTask(t, r)
	db := database.DB(t.Context())
	require.NoError(t, db.Model(&task).Update("log_contains_secrets", false).Error)
	metadata := map[string]any{runneraction.ExecutionMetadataBrokerTaskID: task.ID.String()}
	canvasA, executionA := createCanvasWithComponentExecution(t, r, "runner", "scope-a", metadata)
	canvasB, executionB := createCanvasWithComponentExecution(t, r, "runner", "scope-b", metadata)
	credentials := canvasReadCredentials(t, r, signer, canvasA)
	legacyReaderToken, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: r.User.String(),
		OrgID:   r.Organization.ID.String(),
		Purpose: "canvas-read-test",
		Scopes:  []string{"canvases:read:" + canvasA.String(), "secrets:read"},
	}, time.Hour)
	require.NoError(t, err)
	active := &observedCanvasLogStore{}
	archived := &observedCanvasLogBlob{}
	previousActive, previousBlob := runnerlogs.Current(), blob.Current()
	runnerlogs.SetCurrent(active)
	blob.SetCurrent(archived)
	t.Cleanup(func() { runnerlogs.SetCurrent(previousActive); blob.SetCurrent(previousBlob) })
	require.NoError(t, db.Create(&models.RunnerTaskLogLifecycle{
		TaskID: task.ID, ActiveStore: runnerlogs.StoreFS, State: models.RunnerTaskLogStateActive,
		CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}).Error)
	for _, state := range []string{models.RunnerTaskLogStateActive, models.RunnerTaskLogStateArchived, "archived bytes", "never started", "lost before start", "lost after start", "historical"} {
		t.Run(state, func(t *testing.T) {
			historical := state == "historical"
			neverStarted := state == "never started" || state == "lost before start"
			readers := credentials
			archived.signUnsupported = state == "archived bytes"
			if state == "lost after start" {
				require.NoError(t, db.Model(&task).Updates(map[string]any{
					"state": models.RunnerTaskStateLost, "started_at": time.Now(), "log_contains_secrets": nil,
				}).Error)
			} else if neverStarted {
				taskState := models.RunnerTaskStateCanceled
				if state == "lost before start" {
					taskState = models.RunnerTaskStateLost
				}
				require.NoError(t, db.Where("task_id = ?", task.ID).Delete(&models.RunnerTaskLogLifecycle{}).Error)
				require.NoError(t, db.Model(&task).Updates(map[string]any{
					"state": taskState, "started_at": nil, "log_contains_secrets": nil,
				}).Error)
			} else if historical {
				require.NoError(t, database.DB(t.Context()).Where("task_id = ?", task.ID).Delete(&models.RunnerTaskLogLifecycle{}).Error)
				require.NoError(t, database.DB(t.Context()).Model(&task).Updates(map[string]any{
					"backend": models.RunnerTaskBackendLegacy, "state": models.RunnerTaskStateSucceeded, "log_contains_secrets": nil,
				}).Error)
				readers = append(readers, canvasReadCredential{name: "canvas-scoped token with secret read", token: legacyReaderToken, allowedA: true})
			} else {
				lifecycleState := state
				if state == "archived bytes" {
					lifecycleState = models.RunnerTaskLogStateArchived
				}
				require.NoError(t, database.DB(t.Context()).Model(&models.RunnerTaskLogLifecycle{}).Where("task_id = ?", task.ID).Update("state", lifecycleState).Error)
			}
			for _, credential := range readers {
				t.Run(credential.name, func(t *testing.T) {
					queries := observeCanvasReadQueries(t)
					for _, item := range []struct {
						canvas, execution uuid.UUID
						allowed           bool
					}{{canvasA, executionA, credential.allowedA}, {canvasB, executionB, credential.allowedB}} {
						for _, endpoint := range []string{"runner-live-logs/session", "runner-logs"} {
							*queries = nil
							active.reads, archived.heads, archived.gets, archived.signs = 0, 0, 0, 0
							response := canvasReadGET(server, credential.token, fmt.Sprintf("/api/v1/canvases/%s/node-executions/%s/%s", item.canvas, item.execution, endpoint))
							if !item.allowed || state == "lost after start" || (historical && credential.token != legacyReaderToken) {
								require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
								if !item.allowed {
									require.Empty(t, *queries, "canvas denial must precede execution, task, lifecycle, and pricing reads")
								}
								require.Zero(t, active.reads)
								require.Zero(t, archived.heads)
								require.Zero(t, archived.gets)
								require.Zero(t, archived.signs)
								require.Empty(t, response.Header().Get(runnerlogs.HeaderURL))
								continue
							}
							require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, response.Code, response.Body.String())
							require.NotEmpty(t, *queries)
							if endpoint == "runner-live-logs/session" {
								require.Contains(t, response.Body.String(), "/runner-logs")
								continue
							}
							if neverStarted {
								require.Equal(t, http.StatusNoContent, response.Code)
								require.Equal(t, models.RunnerTaskLogStateArchived, response.Header().Get(runnerlogs.HeaderState))
								require.Zero(t, active.reads+archived.heads+archived.gets+archived.signs)
								continue
							}
							if state == models.RunnerTaskLogStateActive {
								require.Equal(t, "dummy retained log\n", response.Body.String())
								require.Equal(t, 1, active.reads)
								continue
							}
							if archived.signUnsupported || historical {
								require.Equal(t, "dummy retained log\n", response.Body.String())
								require.Equal(t, 1, archived.gets)
							} else {
								require.Equal(t, "https://storage.example/dummy-log", response.Header().Get(runnerlogs.HeaderURL))
							}
							require.Equal(t, 1, archived.heads)
							if historical {
								require.Zero(t, archived.signs)
								require.Empty(t, response.Header().Get(runnerlogs.HeaderURL))
								continue
							}
							require.Equal(t, 1, archived.signs)
						}
					}
				})
			}
		})
	}
}

type observedCanvasLogStore struct {
	runnerlogs.Store
	reads int
}

func (*observedCanvasLogStore) Name() string { return runnerlogs.StoreFS }

func (s *observedCanvasLogStore) ReadAfter(context.Context, uuid.UUID, string) (*runnerlogs.ReadResult, error) {
	s.reads++
	return &runnerlogs.ReadResult{Content: io.NopCloser(strings.NewReader("dummy retained log\n")), Cursor: "19"}, nil
}

type observedCanvasLogBlob struct {
	blob.Provider
	heads, gets, signs int
	signUnsupported    bool
}

func (p *observedCanvasLogBlob) Head(context.Context, string) (*blob.ObjectInfo, error) {
	p.heads++
	return &blob.ObjectInfo{Size: 19}, nil
}

func (p *observedCanvasLogBlob) Get(context.Context, string) (io.ReadCloser, error) {
	p.gets++
	return io.NopCloser(strings.NewReader("dummy retained log\n")), nil
}

func (p *observedCanvasLogBlob) SignedGetURL(context.Context, string, time.Duration) (string, error) {
	p.signs++
	if p.signUnsupported {
		return "", blob.ErrSignedURLUnsupported
	}
	return "https://storage.example/dummy-log", nil
}

package public

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
	"gorm.io/gorm"
)

func TestCodexImplementPullRequest(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	_, err := order.AssignOwner(db, models.TaskOwnerAssignment{UserID: r.User})
	require.NoError(t, err)
	repository, provider, integration := "acme/api", models.ProviderGitHub, uuid.NewString()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AppRepository: &repository, VCSProvider: &provider, VCSIntegrationID: &integration}))
	run, err := models.FindUnscopedCanvasRun(db, ctx.RunID)
	require.NoError(t, err)
	version, err := models.FindCanvasVersionInTransaction(db, run.WorkflowID, run.VersionID)
	require.NoError(t, err)
	version.Nodes[0].Metadata = models.FactoryAppTemplateMetadata("line-implementation", 1)
	require.NoError(t, db.Model(version).Update("nodes", version.Nodes).Error)
	_, fleet := readyCodexConnection(t, r)
	id := uuid.New()
	connection, err := models.ReserveFactoryCodexConnection(db, r.Organization.ID, factory.ID, ctx.RunID, id, time.Now(), r.Encryptor)
	require.NoError(t, err)
	signer := jwt.NewSigner("test")
	codex, err := runner.MintCodexSubscriptionToken(signer, runner.CodexSubscriptionScope{OrganizationID: r.Organization.ID, FactoryID: factory.ID, TaskID: id, ConnectionID: connection.ID, Generation: connection.ReservationGeneration}, time.Hour)
	require.NoError(t, err)
	publishRunnerGitHubTools(t, run.WorkflowID, factory.ID, r.Organization.ID, "[add_pull_request_comment]")
	env := runner.AttachArtifactUploadEnv(ctx, nil, 60, true)
	scope, err := runner.ParseRunnerToken(signer, runnerTokenFrom(runner.AttachRunnerEnv(ctx, env, 60)))
	require.NoError(t, err)
	scope.RunnerTaskID = id
	token, err := runner.MintRunnerToken(signer, *scope, time.Hour)
	require.NoError(t, err)
	auth, err := json.Marshal(scope)
	require.NoError(t, err)
	payload, err := json.Marshal(api.TaskPayload{ID: id.String(), Authorization: auth, Environment: []api.EnvironmentVariable{{Name: runner.EnvCodexSubscriptionToken, Value: codex}}})
	require.NoError(t, err)
	tasks := contexts.NewRunnerTaskContext(db, r.Encryptor, r.Organization.ID).WithRun(ctx.RunID)
	const flag = "SUPERPLANE_CODEX_SUBSCRIPTION_IMPLEMENT"
	t.Setenv(flag, "no")
	require.Error(t, tasks.Create(id.String(), fleet.Slug, payload))
	t.Setenv(flag, "yes")
	require.NoError(t, tasks.Create(id.String(), fleet.Slug, payload))
	t.Setenv(flag, "no")
	require.NoError(t, models.CreateNodeExecutionKVInTransaction(db, scope.CanvasID, scope.NodeID, scope.NodeExecutionID, "task_id", id.String()))
	task, err := models.FindRunnerTask(db, id)
	require.NoError(t, err)
	var stored runner.StoredRunnerTaskPayload
	require.NoError(t, json.Unmarshal(task.PayloadCiphertext, &stored))
	require.NotNil(t, stored.CodexPublication)
	require.NoError(t, stored.CodexPublication.RecordOffer(codex))
	save := func() {
		encoded, err := json.Marshal(stored)
		require.NoError(t, err)
		require.NoError(t, db.Model(task).Updates(map[string]any{"payload_ciphertext": encoded, "state": models.RunnerTaskStateRunning, "started_at": time.Now()}).Error)
	}
	save()
	require.NoError(t, db.Create(&models.RunnerTaskLogLifecycle{
		TaskID: task.ID, ActiveStore: runnerlogs.StoreFS, State: models.RunnerTaskLogStateActive,
	}).Error)
	server := newRunnerArtifactTestServer(t, r, signer)
	const remote = `{"id":11,"number":7,"html_url":"https://github.com/acme/api/pull/7","title":"Safe change","head":{"ref":"feature"},"base":{"ref":"main"}}`
	transport := &testcontexts.HTTPContext{Responses: []*http.Response{mocks.GitHubResponse(200, "[]"), mocks.GitHubResponse(201, remote), mocks.GitHubResponse(200, "["+remote+"]"), mocks.GitHubResponse(200, remote)}}
	server.pullRequestPublisher.GitHub = func(*gorm.DB, factoryactions.IntakeDependencies, *models.Factory) (factoryactions.TaskPullRequestGitHubAPI, error) {
		return common.NewClient(mocks.IntegrationContextForNewSetupFlow(), transport)
	}
	var rotations atomic.Int32
	server.codexTokenRefresh = func(context.Context, string) (runner.CodexTokenSet, error) {
		n := rotations.Add(1)
		lifetime := time.Hour
		if n < 3 {
			lifetime = time.Duration(n) * time.Second
		}
		return runner.CodexTokenSet{AccessToken: codexTestAccessToken(time.Now().Add(lifetime)), IDToken: fmt.Sprintf("identity-value-%d", n), RefreshToken: fmt.Sprintf("provider-refresh-%d", n)}, nil
	}
	const path = "/api/v1/runner/task/pull-requests"
	open := func(text string) *httptest.ResponseRecorder {
		body, err := json.Marshal(runnerOpenPullRequestRequest{Repository: repository, Head: "feature", Base: "main", Title: "Safe " + text, Body: "Details " + text})
		require.NoError(t, err)
		return runnerRequest(t, server, http.MethodPost, token, path, string(body))
	}
	beforeRestore := open("before restore")
	require.Equal(t, http.StatusForbidden, beforeRestore.Code)
	require.Contains(t, beforeRestore.Body.String(), "credential protection")
	createTask := func(text string) *httptest.ResponseRecorder {
		body, err := json.Marshal(runnerCreateTaskRequest{Title: "Follow-up " + text, Description: "Details " + text})
		require.NoError(t, err)
		return runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/tasks", string(body))
	}
	require.Equal(t, http.StatusForbidden, createTask("before restore").Code)
	restore := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/codex-subscription/credentials", nil)
		req.Header.Set("Authorization", "Bearer "+codex)
		rec := httptest.NewRecorder()
		server.handleRunnerCodexSubscriptionCredentials(rec, req)
		return rec
	}
	initial := restore()
	require.Equal(t, 200, initial.Code, initial.Body.String())
	var restored struct{ Bundle map[string]string }
	require.NoError(t, json.Unmarshal(initial.Body.Bytes(), &restored))
	require.NotContains(t, initial.Body.String(), "provider-refresh")
	refresh := func(bundle map[string]string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"refresh_token": bundle["refresh_token"], "rejected_access_token": bundle["access_token"]})
		rec := newCodexRefreshRecorder()
		server.handleRunnerCodexSubscriptionRefresh(rec, httptest.NewRequest(http.MethodPost, "/refresh", bytes.NewReader(body)))
		return rec.ResponseRecorder
	}
	// Both requests renew short-lived credentials. Each response must be
	// covered even if the second provider exchange finishes first.
	responses := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() { responses <- refresh(map[string]string{"refresh_token": restored.Bundle["refresh_token"]}) }()
	}
	values := []string{restored.Bundle["access_token"], restored.Bundle["id_token"], restored.Bundle["refresh_token"], codex}
	var next map[string]string
	for range 2 {
		rotated := <-responses
		require.Equal(t, 200, rotated.Code, rotated.Body.String())
		require.NotContains(t, rotated.Body.String(), "provider-refresh")
		var bundle map[string]string
		require.NoError(t, json.Unmarshal(rotated.Body.Bytes(), &bundle))
		values = append(values, bundle["access_token"], bundle["id_token"])
		if bundle["id_token"] == "identity-value-3" {
			next = bundle
		}
	}
	require.NotNil(t, next)
	created := createTask(next["id_token"])
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())
	createdTask := decodeRunnerTask(t, created.Body.Bytes())
	assert.Equal(t, "Follow-up [REDACTED]", createdTask.Title)
	storedTask, err := factory.FindWorkOrder(db, uuid.MustParse(createdTask.ID))
	require.NoError(t, err)
	assert.Equal(t, "Details [REDACTED]", storedTask.Description)
	lifecycle, err := task.FindLifecycle(db)
	require.NoError(t, err)
	logRedactor, err := runnerlogs.OpenRedaction(t.Context(), r.Encryptor, task.ID, lifecycle.RedactionCiphertext)
	require.NoError(t, err)
	line, err := json.Marshal(map[string]string{"type": "line", "text": strings.Join(values, " ")})
	require.NoError(t, err)
	var redactedLog bytes.Buffer
	_, err = logRedactor.WriteNDJSON(&redactedLog, bytes.NewReader(line))
	require.NoError(t, err)
	require.JSONEq(t, `{"type":"line","text":"[REDACTED] [REDACTED] [REDACTED] [REDACTED] [REDACTED] [REDACTED] [REDACTED] [REDACTED]"}`, redactedLog.String())
	for _, method := range []string{http.MethodPost, http.MethodPatch} {
		rec := open(strings.Join(values, " "))
		require.Equal(t, 200, rec.Code, rec.Body.String())
		request := transport.Requests[len(transport.Requests)-1]
		require.Equal(t, method, request.Method)
		var sent struct{ Title, Body string }
		require.NoError(t, json.NewDecoder(request.Body).Decode(&sent))
		for _, value := range values {
			assert.NotContains(t, sent.Title+sent.Body, value)
		}
		assert.Contains(t, sent.Title, "Safe [REDACTED]")
		assert.Contains(t, sent.Body, "Details [REDACTED]")
	}
	listed := runnerRequest(t, server, http.MethodGet, token, path, "")
	var result struct {
		Requests []runnerPullRequestView `json:"pull_requests"`
	}
	require.NoError(t, json.Unmarshal(listed.Body.Bytes(), &result))
	require.Len(t, result.Requests, 1)
	assert.EqualValues(t, 7, result.Requests[0].Number)
	comment := runnerRequest(t, server, http.MethodPost, token, path+"/comments", `{"body":"identity-value-3"}`)
	require.Equal(t, 403, comment.Code, comment.Body.String())
	require.Contains(t, comment.Body.String(), "credential protection")
	file := postRunnerArtifactFile(t, server, token, []byte("\x89PNG\r\n\x1a\nidentity-value-3"))
	require.Equal(t, 403, file.Code, file.Body.String())
	require.Contains(t, file.Body.String(), "credential protection")

	// The shared bundle commits before the task's history write fails.
	var writes int
	server.encryptor = &codexRefreshEncryptor{Encryptor: r.Encryptor, beforeEncrypt: func(context.Context) error {
		writes++
		if writes == 3 {
			return errors.New("task history unavailable")
		}
		return nil
	}}
	failed := refresh(next)
	server.encryptor = r.Encryptor
	require.NotEqual(t, 200, failed.Code)
	require.NotContains(t, failed.Body.String(), "identity-value-4")
	require.NotContains(t, failed.Body.String(), "access_token")
	recovered := restore()
	require.Equal(t, 200, recovered.Code, recovered.Body.String())
	require.Contains(t, recovered.Body.String(), "identity-value-4")
	require.NoError(t, db.First(task, "id = ?", id).Error)
	require.NoError(t, json.Unmarshal(task.PayloadCiphertext, &stored))
	stored.CodexPublication.Scope.Generation++
	save()
	require.Equal(t, 403, open("wrong generation").Code)
	require.Equal(t, http.StatusForbidden, createTask("wrong generation").Code)
	stored.CodexPublication = nil
	save()
	legacy := refresh(next)
	require.Equal(t, 200, legacy.Code, legacy.Body.String())
	require.Equal(t, 403, open("legacy").Code)
	require.Len(t, transport.Requests, 4)
}

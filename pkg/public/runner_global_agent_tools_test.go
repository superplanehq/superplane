package public

import (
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
	"github.com/superplanehq/superplane/pkg/blob"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
)

func TestRunnerListMembers(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, _ := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	member := mustTaskOwnerMember(t, r, "members-dev")

	rec := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/members", "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Members []struct {
			UserID      string   `json:"user_id"`
			Name        string   `json:"name"`
			GitHubLogin string   `json:"github_login"`
			Roles       []string `json:"roles"`
			OpenTasks   int      `json:"open_tasks"`
		} `json:"members"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	names := []string{}
	var found bool
	for _, listed := range body.Members {
		names = append(names, listed.Name)
		if listed.UserID == member.ID.String() {
			found = true
			assert.Equal(t, "members-dev", listed.GitHubLogin)
		}
	}
	assert.True(t, found, rec.Body.String())
	assert.IsNonDecreasing(t, lowerAll(names))

	rec = runnerRequest(t, server, http.MethodGet, runnerTokenWithScopes(t, token, runner.ScopeOwnerRead), "/api/v1/runner/members", "")
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestRunnerChecks(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	db := database.DB(t.Context())
	_, err := order.ReportCheck(db, models.FactoryWorkOrderCheckParams{Key: "coverage", Name: "Coverage", Score: 5, MaxScore: 5})
	require.NoError(t, err)
	check := func(key string) string {
		return `{"key":"` + key + `","name":"API latency","score":2,"max_score":5,"level":"caution","reason":"p99 grew."}`
	}

	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/checks", `{"checks":[`+check("api-latency")+`]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"checks":[{"key":"api-latency","name":"API latency","score":2,"max_score":5,"level":"caution","reason":"p99 grew."}]}`, rec.Body.String())

	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/checks?task="+url.QueryEscape(factory.WorkOrderKey(order.Number)), "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.ElementsMatch(t, []string{"coverage", "api-latency"}, runnerCheckKeys(t, rec.Body.Bytes()))

	for _, key := range []string{"coverage", models.PlanningClarityCheckKey, "risk-review"} {
		rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/checks", `{"checks":[`+check(key)+`]}`)
		assert.Equal(t, http.StatusConflict, rec.Code, key)
		assert.Contains(t, rec.Body.String(), "check key belongs to SuperPlane")
	}
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/checks", `{"checks":[{"key":"x","name":"X","score":1,"max_score":5,"level":"warning","reason":"r"}]}`)
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	rec = runnerRequest(t, server, http.MethodDelete, token, "/api/v1/runner/task/checks", `{"keys":["api-latency","coverage"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"removed":["api-latency"]}`, rec.Body.String())
	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	assert.Equal(t, "coverage", checks[0].Key)

	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/checks?task=missing", "")
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	readOnly := runnerTokenWithScopes(t, token, runner.ScopeChecksRead)
	rec = runnerRequest(t, server, http.MethodPost, readOnly, "/api/v1/runner/task/checks", `{"checks":[`+check("other")+`]}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestRunnerArtifactsByKey(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))

	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/links", `{"url":"https://preview.example","title":"Preview","key":"preview"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var added struct {
		ArtifactID string `json:"artifact_id"`
		Type       string `json:"type"`
		Key        string `json:"key"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &added))
	assert.Equal(t, "link", added.Type)
	assert.Equal(t, "preview", added.Key)
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/markdown", `{"body":"# Notes","title":"Notes"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/artifacts?type=link", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var listed struct {
		Artifacts []runnerArtifactView `json:"artifacts"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listed))
	require.Len(t, listed.Artifacts, 1)
	assert.Equal(t, added.ArtifactID, listed.Artifacts[0].ID)
	assert.Equal(t, "preview", listed.Artifacts[0].Key)
	assert.Equal(t, "https://preview.example", listed.Artifacts[0].URL)

	for _, query := range []string{"key=preview", "id=" + added.ArtifactID} {
		rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/artifact?"+query, "")
		require.Equal(t, http.StatusOK, rec.Code, query)
		assert.Contains(t, rec.Body.String(), `"title":"Preview"`)
	}
	db := database.DB(t.Context())
	planKey := models.PlanningSpecArtifactKey + ":" + order.ID.String()
	historical := models.FactoryWorkOrderArtifact{
		ID: uuid.New(), OrganizationID: order.OrganizationID, FactoryID: order.FactoryID, WorkOrderID: order.ID,
		Type: models.FactoryWorkOrderArtifactTypeMarkdown, Key: &planKey,
		Data: []byte(`{"title":"plan.md","body":"Historical plan body"}`),
	}
	require.NoError(t, db.Create(&historical).Error)
	for _, query := range []string{"key=" + planKey, "id=" + historical.ID.String()} {
		rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/artifact?"+query, "")
		require.Equal(t, http.StatusOK, rec.Code, query)
		assert.NotContains(t, rec.Body.String(), "Historical plan body")
	}
	require.NoError(t, db.Delete(&historical).Error)
	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/artifacts?type=video", "")
	assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())

	rec = runnerRequest(t, server, http.MethodDelete, token, "/api/v1/runner/task/artifacts", `{"key":"preview"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	artifacts, err := order.ListArtifacts(database.DB(t.Context()))
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	assert.Equal(t, models.FactoryWorkOrderArtifactTypeMarkdown, artifacts[0].Type)
}

func TestRunnerRevisesTheSamePlanItRead(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := bindPublicationTask(t, r, runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60)), api.TaskPayload{})
	db := database.DB(t.Context())
	key := models.PlanningSpecArtifactKey + ":" + order.ID.String()
	legacyKey := order.ID.String() + ":" + key
	legacy := models.FactoryWorkOrderArtifact{
		ID: uuid.New(), OrganizationID: order.OrganizationID, FactoryID: order.FactoryID, WorkOrderID: order.ID,
		Type: models.FactoryWorkOrderArtifactTypeMarkdown, Key: &legacyKey, CreatedByID: &r.User, Data: []byte(`{"body":"# Legacy plan"}`),
	}
	require.NoError(t, db.Create(&legacy).Error)
	read := func() runnerArtifactView {
		t.Helper()
		rec := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/artifact?key="+key, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var view runnerArtifactView
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &view))
		return view
	}
	before := read()
	require.Equal(t, legacy.ID.String(), before.ID)
	require.Equal(t, "# Legacy plan", before.Body)
	require.NotNil(t, before.Version)
	require.Zero(t, *before.Version)
	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/markdown",
		fmt.Sprintf(`{"key":%q,"body":"# Updated plan","base_version":%d}`, key, *before.Version))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	after := read()
	assert.Equal(t, before.ID, after.ID)
	require.NotNil(t, after.Version)
	assert.Equal(t, *before.Version+1, *after.Version)
	assert.Equal(t, "# Updated plan", after.Body)

	_, err := order.CreateArtifact(db, models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeMarkdown, Key: key,
		Data: map[string]any{"body": "# Canonical plan"}, CreatedBy: &r.User,
	})
	require.NoError(t, err)
	canonical := read()
	assert.NotEqual(t, legacy.ID.String(), canonical.ID)
	assert.Equal(t, "# Canonical plan", canonical.Body)
}

func TestClosedTaskListsArtifactsUntilItIsArchived(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	db := database.DB(t.Context())
	_, err := order.Close(db, models.FactoryWorkOrderResultManualRejected, &r.User)
	require.NoError(t, err)
	// Close cancels the task's runs, and a cancelled run loses its token. A
	// run that the closed task starts later, such as a Done automation, still
	// reads the artifacts.
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", ctx.RunID).
		Update("state", models.CanvasRunStateStarted).Error)
	require.NoError(t, db.Model(&models.CanvasNodeExecution{}).Where("id = ?", ctx.ID).
		Update("state", models.CanvasNodeExecutionStateStarted).Error)

	listed := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/artifacts", "")
	require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())

	require.NoError(t, db.Model(order).Update("result", models.FactoryWorkOrderResultArchived).Error)
	archived := runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/task/artifacts", "")
	assert.Equal(t, http.StatusConflict, archived.Code, archived.Body.String())
	assert.Contains(t, archived.Body.String(), "Task is archived")
}

func TestRunnerMarkdownSpecKeyStoresPlanName(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))

	stored := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/markdown", `{"body":"# Plan","key":"spec:build"}`)
	require.Equal(t, http.StatusCreated, stored.Code, stored.Body.String())
	assert.Contains(t, stored.Body.String(), `"title":"plan.md"`)

	artifacts, err := order.ListArtifacts(database.DB(t.Context()))
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	assert.Contains(t, string(artifacts[0].Data), "plan.md")
}

func TestRunnerMarkdownSpecKeyPublishesPlanReady(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	db := database.DB(t.Context())
	chat, err := models.EnsureTaskChat(db, order)
	require.NoError(t, err)
	request, _, err := chat.BeginRunRequest(db, models.TaskChatRunRequestInput{
		RequestID: "plan-actor", PayloadHash: "hash", Status: "accepted", ActingUserID: &r.User,
	})
	require.NoError(t, err)
	require.NoError(t, request.BindRun(db, ctx.RunID, "accepted", nil))

	var notice messages.FactoryWorkOrderNotificationMessage
	published := 0
	key := models.PlanningSpecArtifactKey + ":" + order.ID.String()
	restore := messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		if message.EventType == factoryevents.EventTypeOrderPlanReady {
			published++
			notice = message
		}
		return nil
	})
	t.Cleanup(restore)

	stored := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/markdown", `{"body":"# Plan","key":"`+key+`"}`)
	require.Equal(t, http.StatusCreated, stored.Code, stored.Body.String())
	assert.Equal(t, 1, published)
	assert.Equal(t, factoryevents.EventTypeOrderPlanReady, notice.EventType)
	assert.Equal(t, order.ID.String(), notice.OrderID)
	assert.Equal(t, r.User.String(), notice.SessionStarterUserID)

	again := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/markdown", `{"body":"# Plan again","key":"`+key+`"}`)
	require.Equal(t, http.StatusOK, again.Code, again.Body.String())
	assert.Equal(t, 1, published)

	require.NoError(t, db.Model(&models.FactoryWorkOrderArtifactVersion{}).
		Where("work_order_id = ?", order.ID).
		Update("run_id", uuid.New()).Error)
	revised := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/markdown", `{"body":"# Revised plan","key":"`+key+`"}`)
	require.Equal(t, http.StatusOK, revised.Code, revised.Body.String())
	assert.Equal(t, 2, published)
}

func TestRunnerMarkdownSpecKeyResolvesTaskSpec(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	db := database.DB(t.Context())
	key := models.PlanningSpecArtifactKey + ":" + order.ID.String()
	body := "# Retry refunds. Stop double charges."
	stored := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/markdown", `{"body":"`+body+`","key":"`+key+`"}`)
	require.Equal(t, http.StatusCreated, stored.Code, stored.Body.String())

	artifact, err := order.FindArtifactByKey(db, key)
	require.NoError(t, err)
	require.NotNil(t, artifact.Key)
	assert.Equal(t, key, *artifact.Key)

	root, err := models.FindRootEventForRun(db, ctx.RunID)
	require.NoError(t, err)
	canvasID, err := uuid.Parse(ctx.WorkflowID)
	require.NoError(t, err)
	spec, err := contexts.NewNodeConfigurationBuilder(db, canvasID).
		WithRootEvent(&root.ID).
		ResolveExpression(`task().spec`)
	require.NoError(t, err)
	assert.Equal(t, body, spec)
}

func TestRunnerMarkdownConflictWithholdsUnverifiedPlan(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	token := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	db := database.DB(t.Context())
	key := models.PlanningSpecArtifactKey + ":" + order.ID.String()
	artifact, _, err := order.UpsertArtifact(db, models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeMarkdown, Key: key, Data: map[string]any{"body": "unverified historical plan"},
	})
	require.NoError(t, err)
	response := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/markdown", `{"body":"# New plan","key":"`+key+`","base_version":0}`)
	require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), artifact.ID.String())
	assert.Contains(t, response.Body.String(), `"version":`)
	assert.NotContains(t, response.Body.String(), "unverified historical plan")
}

func TestRunnerPlanKeepsOnlyAuthorizedAttachmentReferences(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	t.Setenv("BASE_URL", "http://files.test")
	ctx, factory, order := mustTaskLinkedAgentRun(t, r)
	db := database.DB(t.Context())
	createFile := func(orderID uuid.UUID, name string) uuid.UUID {
		file, err := models.CreatePendingFile(db, models.CreateFileParams{
			Scope: blob.ScopeTask, OrganizationID: r.Organization.ID, FactoryID: factory.ID, WorkOrderID: orderID,
			CreatedByID: r.User, Filename: name, ContentType: "image/png",
		})
		require.NoError(t, err)
		require.NoError(t, file.MarkReady(db, 100, ""))
		return file.ID
	}
	descriptionFile := createFile(order.ID, "description.png")
	inlineFile := createFile(order.ID, "inline.png")
	other, err := factory.CreateWorkOrder(db, "Other task", "", nil, nil, nil)
	require.NoError(t, err)
	foreign := createFile(other.ID, "foreign.png")
	require.NoError(t, db.Model(order).Update("description", fmt.Sprintf("![Description](%s)", blob.FileRef(descriptionFile))).Error)
	inlineURL, err := blob.FileAccessURL(inlineFile, time.Minute, []byte("test"))
	require.NoError(t, err)
	foreignURL, err := blob.FileAccessURL(foreign, time.Minute, []byte("test"))
	require.NoError(t, err)
	key := models.PlanningSpecArtifactKey + ":" + order.ID.String()
	input, err := json.Marshal(map[string]string{"key": key, "body": fmt.Sprintf("# Plan\n\n![Inline](%s)\n\n![Foreign](%s)", inlineURL, foreignURL)})
	require.NoError(t, err)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	response := runnerRequest(t, server, http.MethodPost, runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60)), "/api/v1/runner/task/markdown", string(input))
	require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
	plan, err := order.PlanningSpecBody(db)
	require.NoError(t, err)
	assert.Contains(t, plan, blob.FileRef(inlineFile))
	assert.Contains(t, plan, blob.FileRef(descriptionFile))
	assert.NotContains(t, plan, foreign.String())
	assert.NotContains(t, plan, "sp_file=1")
}

func TestRunnerPlanningRunAttachesArtifactsToTheDraft(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, factoryModel, planningToken := mustPlanningRunnerSession(t, r)
	token := bindPlanningPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, planningToken))

	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/links", `{"url":"https://design.example","title":"Design","key":"design"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/checks",
		`{"checks":[{"key":"scope","name":"Scope","score":3,"max_score":5,"level":"caution","reason":"Two services use fixture-provider-credential."}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	draft, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)
	_, err = findRunnerArtifactByKey(db, draft, "design")
	require.NoError(t, err)
	checks, err := draft.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	assert.Equal(t, models.FactoryWorkOrderCheckSourceAgent, checks[0].Source)
	assert.Contains(t, checks[0].Summary, "[REDACTED]")
	assert.NotContains(t, checks[0].Summary, "fixture-provider-credential")

	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactoryTaskLabels))
	labeler := runnerTokenWithScopes(t, token, runner.ScopeTaskLabelsWrite)
	rec = runnerRequest(t, server, http.MethodPatch, labeler, "/api/v1/runner/task/labels", `{"add":["fixture-provider-credential"]}`)
	assert.NotContains(t, rec.Body.String(), "fixture-provider-credential")
	draft, err = factoryModel.FindWorkOrder(db, draft.ID)
	require.NoError(t, err)
	for _, label := range draft.Labels {
		assert.NotContains(t, label.Name, "fixture-provider-credential")
	}
	rec = runnerRequest(t, server, http.MethodPatch, labeler, "/api/v1/runner/task/labels", `{"add":["Security"]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func runnerTokenWithScopes(t *testing.T, token string, scopes ...runner.RunnerToolScope) string {
	t.Helper()
	scope, err := runner.ParseRunnerToken(jwt.NewSigner("test"), token)
	require.NoError(t, err)
	scope.Scopes = scopes
	limited, err := runner.MintRunnerToken(jwt.NewSigner("test"), *scope, time.Minute)
	require.NoError(t, err)
	return limited
}

func runnerCheckKeys(t *testing.T, body []byte) []string {
	t.Helper()
	var response struct {
		Checks []runnerCheckView `json:"checks"`
	}
	require.NoError(t, json.Unmarshal(body, &response))
	keys := []string{}
	for _, check := range response.Checks {
		keys = append(keys, check.Key)
	}
	return keys
}

func lowerAll(values []string) []string {
	lowered := make([]string, 0, len(values))
	for _, value := range values {
		lowered = append(lowered, strings.ToLower(value))
	}
	return lowered
}

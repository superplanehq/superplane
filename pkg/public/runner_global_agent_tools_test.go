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
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	factorypb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/encoding/protojson"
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
	legacyToken := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	db := database.DB(t.Context())
	check := func(key string) string {
		return `{"key":"` + key + `","name":"API latency","score":2,"max_score":5,"level":"caution","reason":"p99 grew."}`
	}

	body := `{"checks":[` + check("api-latency") + `]}`
	rec := runnerRequest(t, server, http.MethodPost, legacyToken, "/api/v1/runner/task/checks", body)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	require.Empty(t, checks)

	token := bindPublicationTask(t, r, legacyToken, api.TaskPayload{})
	_, err = order.ReportCheck(db, models.FactoryWorkOrderCheckParams{Key: "coverage", Name: "Coverage", Score: 5, MaxScore: 5})
	require.NoError(t, err)
	rec = runnerRequest(t, server, http.MethodPost, legacyToken, "/api/v1/runner/task/checks", body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"checks":[{"key":"api-latency","name":"API latency","score":2,"max_score":5,"level":"caution","reason":"p99 grew."}]}`, rec.Body.String())

	bindPublicationTask(t, r, legacyToken, api.TaskPayload{})
	rec = runnerRequest(t, server, http.MethodPost, legacyToken, "/api/v1/runner/task/checks", `{"checks":[`+check("ambiguous")+`]}`)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())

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
	checks, err = order.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	assert.Equal(t, "coverage", checks[0].Key)

	rec = runnerRequest(t, server, http.MethodGet, token, "/api/v1/runner/checks?task=missing", "")
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	readOnly := runnerTokenWithScopes(t, token, runner.ScopeChecksRead)
	rec = runnerRequest(t, server, http.MethodPost, readOnly, "/api/v1/runner/task/checks", `{"checks":[`+check("other")+`]}`)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
}

func TestRunnerChecksUseTaskLogSecrets(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	ctx, _, order := mustTaskLinkedAgentRun(t, r)
	server := newRunnerArtifactTestServer(t, r, jwt.NewSigner("test"))
	legacyToken := runnerTokenFrom(runner.AttachRunnerEnv(ctx, nil, 60))
	const email, token = "runner@example.test", "fixture-bitbucket-token"
	basic := base64.StdEncoding.EncodeToString([]byte(email + ":" + token))
	const path = "/api/v1/runner/task/checks"
	body := `{"checks":[{"key":"checkout","name":"Checkout","score":1,"max_score":1,"level":"positive","reason":"Basic ` + basic + `"}]}`
	caller := bindPublicationTask(t, r, legacyToken, api.TaskPayload{
		Files: []api.TaskFile{{Path: api.AttachmentManifestPath, Content: `{`}},
	})
	rec := runnerRequest(t, server, http.MethodPost, caller, path, body)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	db := database.DB(t.Context())
	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	assert.Empty(t, checks)

	caller = bindPublicationTask(t, r, legacyToken, api.TaskPayload{Environment: []api.EnvironmentVariable{
		{Name: "BITBUCKET_EMAIL", Value: email},
		{Name: "BITBUCKET_TOKEN", Value: token},
	}})
	rec = runnerRequest(t, server, http.MethodPost, caller, path, strings.Replace(body, `"checkout"`, `"`+basic+`"`, 1))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.NotContains(t, rec.Body.String(), basic)
	rec = runnerRequest(t, server, http.MethodPost, caller, path, body)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), basic)
	checks, err = order.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	assert.Equal(t, "Basic [REDACTED]", checks[0].Summary)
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

func TestRunnerPlanningRunPublishesToTheDraft(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, factoryModel, planningToken := mustPlanningRunnerSession(t, r)
	token := bindPlanningPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, planningToken))

	rec := runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/task/links", `{"url":"https://design.example","title":"Design","key":"design"}`)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	draft, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)
	_, err = findRunnerArtifactByKey(db, draft, "design")
	require.NoError(t, err)

	const credential = "fixture-provider-credential"
	const checkPath = "/api/v1/runner/task/checks"
	const check = `{"key":"scope","name":"Scope (` + credential + `)","score":3,"max_score":5,"level":"caution","reason":"Two services change. (` + credential + `)"}`
	badKey := `{"key":"` + credential + `","name":"Risk","score":2,"max_score":5,"level":"caution","reason":"Confirm service dependencies."}`
	rec = runnerRequest(t, server, http.MethodPost, token, checkPath, `{"checks":[`+check+`,`+badKey+`]}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.NotContains(t, rec.Body.String(), credential)
	checks, err := draft.ListChecks(db)
	require.NoError(t, err)
	require.Empty(t, checks)

	rec = runnerRequest(t, server, http.MethodPost, token, checkPath,
		`{"checks":[{"key":"scope","name":"Scope","score":4,"max_score":5,"level":"positive","reason":"One service changes."}]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	checks, err = draft.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	checkID := checks[0].ID

	rec = runnerRequest(t, server, http.MethodPost, token, checkPath, `{"checks":[`+check+`]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"checks":[{"key":"scope","name":"Scope ([REDACTED])","score":3,"max_score":5,"level":"caution","reason":"Two services change. ([REDACTED])"}]}`, rec.Body.String())
	checks, err = draft.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	stored := checks[0]
	assert.Equal(t, checkID, stored.ID)
	assert.Equal(t, models.FactoryWorkOrderCheckSourceAgent, stored.Source)
	assert.Equal(t, session.CanvasRunID, stored.RunID)
	assert.Equal(t, "Scope ([REDACTED])", stored.Name)
	assert.Equal(t, "Two services change. ([REDACTED])", stored.Summary)
	assert.Equal(t, 3.0, stored.Score)
	assert.Equal(t, 5.0, stored.MaxScore)
	assert.Equal(t, models.FactoryWorkOrderCheckLevelCaution, stored.Level)

	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	orgID := r.Organization.ID.String()
	reader, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: r.User.String(), OrgID: orgID, Purpose: "check-read-test", Scopes: []string{"work_orders:read"},
	}, time.Hour)
	require.NoError(t, err)
	resp := execRequest(server, requestParams{
		method: http.MethodGet, path: fmt.Sprintf("/api/v1/factories/%s/orders/%s", factoryModel.ID, draft.ID),
		authToken: reader, headers: map[string]string{"x-organization-id": orgID},
	})
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	assert.NotContains(t, resp.Body.String(), credential)
	var detail factorypb.DescribeWorkOrderResponse
	require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), &detail))
	require.Len(t, detail.GetOrder().GetChecks(), 1)
	published := detail.GetOrder().GetChecks()[0]
	assert.Equal(t, "scope", published.GetKey())
	assert.Equal(t, "Scope ([REDACTED])", published.GetName())
	assert.Equal(t, "Two services change. ([REDACTED])", published.GetSummary())
	assert.Equal(t, 3.0, published.GetScore())
	assert.Equal(t, 5.0, published.GetMaxScore())
	assert.Equal(t, factorypb.WorkOrderCheck_LEVEL_CAUTION, published.GetLevel())
}

func TestRunnerPlanningChecksFitAfterRedaction(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, factoryModel, planningToken := mustPlanningRunnerSession(t, r)
	token := bindPlanningPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, planningToken))
	const path = "/api/v1/runner/task/checks"
	name := "1 " + strings.Repeat("界", 84) + "."               // 255 bytes before redaction.
	reason := "1 " + strings.Repeat("界", 986) + " 1 finishing" // 1,000 characters before redaction.
	body := func(name, reason string) string {
		return fmt.Sprintf(`{"checks":[{"key":"scope","name":%q,"score":1,"max_score":1,"level":"positive","reason":%q}]}`, name, reason)
	}
	const longCredential = "fixture-provider-credential "
	for _, oversized := range []string{
		body(longCredential+strings.Repeat("a", 256-len(longCredential)), "Valid reason"),
		body("Valid name", longCredential+strings.Repeat("a", 1001-len(longCredential))),
	} {
		rec := runnerRequest(t, server, http.MethodPost, token, path, oversized)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	}
	rec := runnerRequest(t, server, http.MethodPost, token, path, body(name, reason))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	draft, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)
	checks, err := draft.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 1)
	assert.Equal(t, "[REDACTED] "+strings.Repeat("界", 81), checks[0].Name)
	assert.Equal(t, "[REDACTED] "+strings.Repeat("界", 986), checks[0].Summary)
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

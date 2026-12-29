package workers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	canvasactions "github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases/changesets"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/pulls"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"github.com/superplanehq/superplane/test/support/impl"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type reviewCheckIntegration struct {
	core.IntegrationContext
	store core.PublicationStore
}

func (c reviewCheckIntegration) Publications() core.PublicationStore { return c.store }

type reviewCheckHTTP struct {
	checkPermission    string
	t                  *testing.T
	mu                 sync.Mutex
	head               string
	closed             bool
	reviews            []map[string]any
	directReviews      map[string]map[string]any
	requestedReviewers []pulls.ReviewerIdentity
	permissions        map[string]string
	failPermission     bool
	failReviews        bool
	failWrite          bool
	writeStatus        int
	checkRuns          []*github.CheckRun
	checkWrites        []github.CheckRun
	loseCheckResponse  bool
	checkRunPageSize   int
	failPR             bool
	requestCount       int
	writes             []struct {
		SHA    string
		Status github.RepoStatus
	}
	onRead  func()
	onWrite func()
}

func (h *reviewCheckHTTP) Do(request *http.Request) (*http.Response, error) {
	if request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/pulls/42") && h.onRead != nil {
		h.onRead()
	}
	if (request.Method == http.MethodPost || request.Method == http.MethodPatch) && (strings.Contains(request.URL.Path, "/statuses/") || strings.Contains(request.URL.Path, "/check-runs")) && h.onWrite != nil {
		h.onWrite()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	path := request.URL.Path
	if strings.HasSuffix(path, "/access_tokens") && h.checkPermission == "unavailable" {
		return mocks.GitHubResponse(503, `{"message":"unavailable"}`), nil
	}
	if strings.HasSuffix(path, "/access_tokens") && h.checkPermission != "" {
		return mocks.GitHubResponse(201, fmt.Sprintf(`{"token":"test-token","expires_at":%q,"permissions":{"checks":%q,"pull_requests":"read"}}`, time.Now().Add(time.Hour).Format(time.RFC3339), h.checkPermission)), nil
	}
	if strings.Contains(path, "/check-runs") {
		return h.checkRequest(request)
	}
	if request.Method == http.MethodPost && strings.Contains(path, "/statuses/") {
		if h.writeStatus > 0 {
			return mocks.GitHubResponse(h.writeStatus, `{"message":"Resource not accessible by integration"}`), nil
		}
		if h.failWrite {
			return mocks.GitHubResponse(503, `{"message":"unavailable"}`), nil
		}
		var status github.RepoStatus
		require.NoError(h.t, json.NewDecoder(request.Body).Decode(&status))
		h.writes = append(h.writes, struct {
			SHA    string
			Status github.RepoStatus
		}{SHA: path[strings.LastIndex(path, "/")+1:], Status: status})
		return mocks.GitHubResponse(201, `{}`), nil
	}
	if request.Method == http.MethodPost && strings.HasSuffix(path, "/requested_reviewers") {
		h.requestCount++
		return mocks.GitHubResponse(201, `{}`), nil
	}
	if strings.HasSuffix(path, "/reviews") {
		if h.failReviews {
			return mocks.GitHubResponse(503, `{"message":"unavailable"}`), nil
		}
		// Split on two pages even for small histories to exercise pagination.
		reviews := h.reviews
		if request.URL.Query().Get("page") == "2" {
			reviews = reviews[min(1, len(reviews)):]
		} else {
			reviews = reviews[:min(1, len(reviews))]
		}
		body, _ := json.Marshal(reviews)
		if reviews == nil {
			body = []byte("[]")
		}
		response := mocks.GitHubResponse(200, string(body))
		if len(h.reviews) > 1 && request.URL.Query().Get("page") != "2" {
			response.Header.Set("Link", `<https://api.github.com/repos/testhq/hello/pulls/42/reviews?page=2>; rel="next"`)
		}
		return response, nil
	}
	if _, id, ok := strings.Cut(path, "/pulls/42/reviews/"); ok {
		review, ok := h.directReviews[id]
		if !ok {
			return mocks.GitHubResponse(http.StatusNotFound, `{"message":"Not Found"}`), nil
		}
		body, err := json.Marshal(review)
		require.NoError(h.t, err)
		return mocks.GitHubResponse(http.StatusOK, string(body)), nil
	}
	if strings.HasSuffix(path, "/collaborators") {
		return mocks.GitHubResponse(200, `[{"id":1,"login":"author","type":"User","permissions":{"push":true}},{"id":4,"login":"robot","type":"Bot","permissions":{"push":true}},{"id":5,"login":"reader","type":"User","permissions":{"pull":true}},{"id":2,"login":"first","type":"User","permissions":{"push":true}},{"id":3,"login":"second","type":"User","permissions":{"push":true}}]`), nil
	}
	if strings.HasSuffix(path, "/permission") {
		if h.failPermission {
			return mocks.GitHubResponse(503, `{"message":"unavailable"}`), nil
		}
		permission := "write"
		for login, access := range h.permissions {
			if strings.Contains(path, "/"+login+"/permission") {
				permission = access
			}
		}
		return mocks.GitHubResponse(200, fmt.Sprintf(`{"permission":%q}`, permission)), nil
	}
	if strings.HasSuffix(path, "/pulls/42") {
		if h.failPR {
			return mocks.GitHubResponse(503, `{"message":"unavailable"}`), nil
		}
		state := "open"
		if h.closed {
			state = "closed"
		}
		requestedUsers := []map[string]any{}
		for _, reviewer := range h.requestedReviewers {
			requestedUsers = append(requestedUsers, map[string]any{"id": reviewer.ID, "login": reviewer.Login, "type": "User"})
		}
		requested, err := json.Marshal(requestedUsers)
		require.NoError(h.t, err)
		return mocks.GitHubResponse(200, fmt.Sprintf(`{"state":%q,"user":{"id":1,"login":"author"},"head":{"sha":%q},"base":{"sha":"main-tip"},"requested_reviewers":%s}`, state, h.head, requested)), nil
	}
	return nil, fmt.Errorf("unexpected GitHub request: %s %s", request.Method, request.URL)
}

type reviewCheckFixture struct {
	activationNode string
	checkContext   string
	t              *testing.T
	r              *support.ResourceRegistry
	db             *gorm.DB
	canvas         *models.Canvas
	nodes          []models.CanvasNode
	root           *models.CanvasEvent
	installation   *models.Integration
	integration    reviewCheckIntegration
	http           *reviewCheckHTTP
	ctx            core.ExecutionContext
}

func newReviewCheckFixture(t *testing.T) *reviewCheckFixture {
	return newPullRequestCheckFixture(t, "github.setPullRequestReviewCheck")
}

func newPullRequestCheckFixture(t *testing.T, component string) *reviewCheckFixture {
	t.Helper()
	r := support.Setup(t)
	t.Cleanup(r.Close)
	db := database.DB(t.Context())
	installation, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "github", support.RandomName("github"), nil)
	require.NoError(t, err)
	canvas, nodes := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{NodeID: "trigger", Type: models.NodeTypeTrigger, Ref: datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "onBroadcast"}})},
		{NodeID: "ensure", Type: models.NodeTypeComponent, AppInstallationID: &installation.ID, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "github.ensurePullRequestReviewers"}})},
		{NodeID: "check", Type: models.NodeTypeComponent, AppInstallationID: &installation.ID, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: component}})},
	}, nil)
	for i := 1; i < len(nodes); i++ {
		nodes[i].AppInstallationID = &installation.ID
		require.NoError(t, db.Model(&nodes[i]).Update("app_installation_id", installation.ID).Error)
	}
	store := contexts.NewIntegrationContext(db, nil, installation, r.Encryptor, r.Registry, nil).Publications()
	f := &reviewCheckFixture{t: t, checkContext: "team/review", r: r, db: db, canvas: canvas, nodes: nodes, installation: installation, http: &reviewCheckHTTP{t: t, head: "abc"}, integration: reviewCheckIntegration{IntegrationContext: mocks.IntegrationContextForNewSetupFlow(), store: store}}
	f.root = support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)
	f.attempt(f.root)
	return f
}
func (f *reviewCheckFixture) attempt(root *models.CanvasEvent) {
	f.root = root
	execution := support.CreateCanvasNodeExecution(f.t, f.canvas.ID, "check", root.ID, root.ID)
	f.ctx = f.executionContext(execution, &f.nodes[2])
}

func (f *reviewCheckFixture) finishAction() *models.CanvasNodeExecution {
	var request models.CanvasNodeRequest
	require.NoError(f.t, f.db.Where("execution_id = ? AND state = ?", f.ctx.ID, models.NodeExecutionRequestStatePending).First(&request).Error)
	worker := NewNodeRequestExecutor(f.r.Encryptor, f.r.Registry, "", nil)
	require.NoError(f.t, worker.RunNow(request))
	var execution models.CanvasNodeExecution
	require.NoError(f.t, f.db.First(&execution, "id = ?", f.ctx.ID).Error)
	require.Equal(f.t, models.CanvasNodeExecutionResultPassed, execution.Result)
	return &execution
}

func (f *reviewCheckFixture) processDue() error {
	provider, err := f.r.Registry.GetIntegration("github")
	require.NoError(f.t, err)
	f.r.Registry.Integrations["github"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		Actions: provider.Actions(),
		Hooks:   provider.Hooks(),
		HandleHook: func(ctx core.IntegrationHookContext) error {
			ctx.HTTP, ctx.Integration = f.http, f.integration
			return provider.HandleHook(ctx)
		},
	})
	defer func() { f.r.Registry.Integrations["github"] = provider }()
	requests := pendingActionRequests(f.t, f.installation.ID, pulls.ReviewCheckHook)
	require.Len(f.t, requests, 1)
	require.NoError(f.t, f.db.Model(&requests[0]).Update("run_at", time.Now().Add(-time.Second)).Error)
	worker := NewIntegrationRequestWorker(f.r.Encryptor, f.r.Registry, nil, "", "")
	return worker.LockAndProcessRequest(requests[0])
}
func (f *reviewCheckFixture) executionContext(execution *models.CanvasNodeExecution, node *models.CanvasNode) core.ExecutionContext {
	execution.State = models.CanvasNodeExecutionStateStarted
	require.NoError(f.t, f.db.Save(execution).Error)
	return core.ExecutionContext{ID: execution.ID, RunID: execution.RunID, WorkflowID: f.canvas.ID.String(), OrganizationID: f.r.Organization.ID.String(), NodeID: node.NodeID, Integration: f.integration, HTTP: f.http,
		Publications: contexts.NewPublicationContext(f.db, f.r.Organization.ID, node, execution), Metadata: contexts.NewExecutionMetadataContext(f.db, execution), ExecutionState: contexts.NewExecutionStateContext(f.db, execution, nil), Requests: contexts.NewExecutionRequestContext(f.db, execution)}
}
func (f *reviewCheckFixture) apply(phase string, reviewers []pulls.ReviewerIdentity, outcome string) error {
	f.ctx.Configuration = map[string]any{"repository": "hello", "pullNumber": 42, "assessedSha": "abc", "context": f.checkContext, "phase": phase, "reason": "Review decision", "reviewers": reviewers, "reviewerRequestExecutionId": outcome}
	if f.activationNode != "" {
		f.ctx.Configuration.(map[string]any)["activationNodeId"] = f.activationNode
	}
	return (&pulls.SetPullRequestReviewCheck{}).Execute(f.ctx)
}

func (f *reviewCheckFixture) ensure(reviewers []pulls.ReviewerIdentity) string {
	execution := support.CreateCanvasNodeExecution(f.t, f.canvas.ID, "ensure", f.root.ID, f.root.ID)
	execution.Configuration = datatypes.NewJSONType(map[string]any{"repository": "hello", "pullNumber": 42, "expectedHeadSha": "abc", "reviewers": reviewers})
	require.NoError(f.t, f.db.Save(execution).Error)
	ctx := f.executionContext(execution, &f.nodes[1])
	ctx.Configuration = execution.Configuration.Data()
	require.NoError(f.t, (&pulls.EnsurePullRequestReviewers{}).Execute(ctx))
	return execution.ID.String()
}
func (f *reviewCheckFixture) refresh() error {
	integration, err := f.r.Registry.GetIntegration("github")
	require.NoError(f.t, err)
	return integration.HandleHook(core.IntegrationHookContext{Name: pulls.ReviewCheckHook, Parameters: map[string]any{"key": f.publicationKey()}, Integration: f.integration, HTTP: f.http})
}
func (f *reviewCheckFixture) webhook(eventType, action string, evidence ...map[string]any) {
	f.t.Helper()
	payload := map[string]any{"action": action, "repository": map[string]any{"full_name": "testhq/hello"}, "pull_request": map[string]any{"number": 42, "head": map[string]any{"sha": "abc"}}}
	if len(evidence) > 0 {
		for key, value := range evidence[0] {
			if key == "review" {
				// GitHub webhook states are lowercase; REST review states are uppercase.
				review := maps.Clone(value.(map[string]any))
				review["state"] = strings.ToLower(review["state"].(string))
				value = review
			}
			payload[key] = value
		}
	}
	body, err := json.Marshal(payload)
	require.NoError(f.t, err)
	signature := hmac.New(sha256.New, []byte("review-hook-secret"))
	_, err = signature.Write(body)
	require.NoError(f.t, err)
	headers := http.Header{"X-Github-Event": {eventType}, "X-Hub-Signature-256": {"sha256=" + hex.EncodeToString(signature.Sum(nil))}}
	code, _, err := (&pulls.SetPullRequestReviewCheck{}).HandleWebhook(core.WebhookRequestContext{Headers: headers, Body: body, Integration: f.integration, Webhook: &testcontexts.NodeWebhookContext{Secret: "review-hook-secret"}})
	require.NoError(f.t, err)
	require.Equal(f.t, http.StatusOK, code)
}
func (f *reviewCheckFixture) record() *core.OrderedPublication {
	record, err := f.integration.store.Get(f.publicationKey())
	require.NoError(f.t, err)
	require.NotNil(f.t, record)
	return record
}

func (f *reviewCheckFixture) publicationKey() string {
	return "github.review-check/testhq/hello/42/" + f.checkContext
}
func (f *reviewCheckFixture) state() string {
	f.t.Helper()
	require.NotEmpty(f.t, f.http.writes)
	return f.http.writes[len(f.http.writes)-1].Status.GetState()
}
func reviewDecision(id int, user int64, login, state, sha string) map[string]any {
	return map[string]any{"id": id, "user": map[string]any{"id": user, "login": login}, "state": state, "commit_id": sha, "submitted_at": time.Now().Add(time.Duration(id) * time.Second).UTC().Format(time.RFC3339)}
}

// The provider history and writes are real component operations; the fixture
// replaces only HTTP, not approval evaluation, persistence, or request scheduling.
func TestReviewCheckTracksCurrentApprovals(t *testing.T) {
	f := newReviewCheckFixture(t)
	reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}, {ID: 3, Login: "second"}}
	f.http.reviews = []map[string]any{reviewDecision(1, 2, "first", "CHANGES_REQUESTED", "abc"), reviewDecision(2, 3, "second", "APPROVED", "abc")}
	outcome := f.ensure(reviewers)
	require.Equal(t, 1, f.http.requestCount)
	f.http.requestedReviewers = reviewers
	require.NoError(t, f.apply("required_reviewers", reviewers, outcome))
	require.NoError(t, f.refresh())
	require.Equal(t, "success", f.state())
	f.finishAction()
	require.NotNil(t, f.record().WakeAt, "success must continue monitoring")

	for _, step := range []struct{ state, sha, want string }{
		{"COMMENTED", "abc", "success"}, {"CHANGES_REQUESTED", "abc", "failure"}, {"APPROVED", "abc", "success"}, {"DISMISSED", "abc", "failure"}, {"APPROVED", "old", "failure"}, {"APPROVED", "abc", "success"},
	} {
		id := 10 + len(f.http.reviews)
		decision := reviewDecision(id, 3, "second", step.state, step.sha)
		// Dismissal replaces the latest review, rather than creating a new review.
		if step.state == "DISMISSED" {
			f.http.reviews[len(f.http.reviews)-1]["state"] = "DISMISSED"
		} else {
			f.http.reviews = append(f.http.reviews, decision)
		}
		f.webhook("pull_request_review", "submitted")
		require.NoError(t, f.processDue())
		require.Equal(t, step.want, f.state(), step.state)
	}
	var executions int64
	require.NoError(t, f.db.Model(&models.CanvasNodeExecution{}).Where("workflow_id = ?", f.canvas.ID).Count(&executions).Error)
	require.EqualValues(t, 2, executions, "review events must not start new executions")
	require.Equal(t, 1, f.http.requestCount, "tracking must not request reviews a second time")
	f.http.head = "new-head"
	require.NoError(t, f.refresh())
	require.Equal(t, "pending", f.state())
	require.Equal(t, "new-head", f.http.writes[len(f.http.writes)-1].SHA)
	f.http.closed = true
	require.NoError(t, f.refresh())
	require.Nil(t, f.record().WakeAt)
	f.http.closed = false
	require.NoError(t, pulls.WakeReviewChecks(f.integration, "pull_request", []byte(`{"repository":{"full_name":"testhq/hello"},"pull_request":{"number":42}}`)))
	require.NotNil(t, f.record().WakeAt)
}

func TestReviewCheckFollowsHumanAssignmentsWithoutWaivingReview(t *testing.T) {
	f := newReviewCheckFixture(t)
	reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}, {ID: 3, Login: "second"}}
	outcome := f.ensure(reviewers)
	f.http.requestedReviewers = reviewers
	require.NoError(t, f.apply("required_reviewers", reviewers, outcome))
	require.NoError(t, f.processDue())
	require.Equal(t, "pending", f.state())
	f.finishAction()

	// A renamed account still owns its outstanding request.
	f.http.requestedReviewers = []pulls.ReviewerIdentity{{ID: 3, Login: "renamed-second"}}
	f.webhook("pull_request", "review_request_removed")
	require.NoError(t, f.processDue())
	require.Equal(t, "pending", f.state())

	// One selected request still blocks, including a login with different casing.
	f.http.requestedReviewers = []pulls.ReviewerIdentity{{ID: 3, Login: "SECOND"}}
	f.webhook("pull_request", "review_request_removed")
	require.NoError(t, f.processDue())
	require.Equal(t, "pending", f.state())

	f.http.requestedReviewers = nil
	f.webhook("pull_request", "review_request_removed")
	require.NoError(t, f.processDue())
	require.Equal(t, "failure", f.state())
	require.Contains(t, f.http.writes[len(f.http.writes)-1].Status.GetDescription(), "Review decision")
	require.NotNil(t, f.record().WakeAt, "a selected reviewer can be requested again")

	f.http.requestedReviewers = reviewers[:1]
	f.webhook("pull_request", "review_requested")
	require.NoError(t, f.processDue())
	require.Equal(t, "pending", f.state())

	// Reconciliation follows a human replacement, including an identity outside
	// the original suggested selection.
	f.http.requestedReviewers = []pulls.ReviewerIdentity{{ID: 99, Login: "first"}}
	require.NoError(t, f.processDue())
	require.Equal(t, "pending", f.state())
	f.http.requestedReviewers = []pulls.ReviewerIdentity{{ID: 3, Login: "second"}}
	require.NoError(t, f.refresh())
	require.Equal(t, "pending", f.state())
	f.http.reviews = []map[string]any{reviewDecision(1, 3, "second", "APPROVED", "abc")}
	f.http.requestedReviewers = nil
	require.NoError(t, f.refresh())
	require.Equal(t, "success", f.state(), "an eligible replacement can approve")
	var executions int64
	require.NoError(t, f.db.Model(&models.CanvasNodeExecution{}).Where("workflow_id = ?", f.canvas.ID).Count(&executions).Error)
	require.EqualValues(t, 2, executions, "removal and reconciliation must not start new executions")
	require.Equal(t, 1, f.http.requestCount, "tracking must not request reviewers again")
}

func TestReviewCheckRequiresApprovalDespiteClearedRequests(t *testing.T) {
	for _, decision := range []string{"CHANGES_REQUESTED", "COMMENTED", "DISMISSED"} {
		t.Run(decision, func(t *testing.T) {
			f := newReviewCheckFixture(t)
			reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
			outcome := f.ensure(reviewers)
			f.http.reviews = []map[string]any{reviewDecision(1, 2, "first", decision, "abc")}
			f.http.requestedReviewers = []pulls.ReviewerIdentity{{ID: 3, Login: "second"}}
			require.NoError(t, f.apply("required_reviewers", reviewers, outcome))
			require.NoError(t, f.processDue())
			want := "pending"
			if decision == "CHANGES_REQUESTED" {
				want = "failure"
			}
			require.Equal(t, want, f.state())

			f.http.requestedReviewers = reviewers
			f.webhook("pull_request", "review_requested")
			require.NoError(t, f.processDue())
			want = "pending"
			if decision == "CHANGES_REQUESTED" {
				want = "failure"
			}
			require.Equal(t, want, f.state(), "a new selected request resumes approval evaluation")
		})
	}
}

func TestReviewCheckUsesFinalPullRequestForRemoval(t *testing.T) {
	for _, test := range []struct {
		name           string
		initialRequest bool
		finalRequest   bool
		pushOnRead     int
		failFinalRead  bool
		want           string
	}{
		{name: "removed during reads", initialRequest: true, want: "failure"},
		{name: "requested during reads", finalRequest: true, want: "pending"},
		{name: "push before reads", pushOnRead: 1, want: "pending"},
		{name: "push during reads", pushOnRead: 2, want: "pending"},
		{name: "final read fails", failFinalRead: true, want: "error"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newReviewCheckFixture(t)
			reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
			outcome := f.ensure(reviewers)
			require.NoError(t, f.apply("required_reviewers", reviewers, outcome))
			if test.initialRequest {
				f.http.requestedReviewers = reviewers
			}
			reads := 0
			f.http.onRead = func() {
				reads++
				if reads == test.pushOnRead {
					f.http.head = "new-head"
				}
				if reads != 2 {
					return
				}
				f.http.requestedReviewers = nil
				if test.finalRequest {
					f.http.requestedReviewers = reviewers
				}
				f.http.failPR = test.failFinalRead
			}
			err := f.refresh()
			if test.failFinalRead {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, test.want, f.state())
			require.NotNil(t, f.record().WakeAt)
			if test.pushOnRead > 0 {
				require.Equal(t, "new-head", f.http.writes[len(f.http.writes)-1].SHA)
			}
			if test.failFinalRead {
				f.http.onRead, f.http.failPR = nil, false
				require.NoError(t, f.processDue())
				require.Equal(t, "failure", f.state())
			}
		})
	}
}

func TestReviewCheckPersistsDeliveryAndRecoversWithoutWebhooks(t *testing.T) {
	f := newReviewCheckFixture(t)
	reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
	outcome := f.ensure(reviewers)
	require.Equal(t, 1, f.http.requestCount)
	f.http.requestedReviewers = reviewers
	require.NoError(t, f.apply("required_reviewers", reviewers, outcome))
	f.http.failWrite = true
	require.ErrorContains(t, f.refresh(), "publish review check")
	require.NotNil(t, f.record().WakeAt)
	var desired map[string]any
	require.NoError(t, json.Unmarshal(f.record().Payload, &desired))
	require.Equal(t, "pending", desired["state"])
	require.Empty(t, desired["delivered"])
	f.http.failWrite = false
	require.NoError(t, f.refresh())
	require.Equal(t, "pending", f.state())
	f.http.failReviews = true
	require.Error(t, f.refresh())
	require.Equal(t, "error", f.state())
	f.http.failReviews = false
	f.http.reviews = []map[string]any{reviewDecision(1, 2, "first", "APPROVED", "abc")}
	// A due integration request recovers the state without a webhook or new run.
	require.Len(t, pendingActionRequests(t, f.installation.ID, pulls.ReviewCheckHook), 1)
	require.NoError(t, f.processDue())
	require.Equal(t, "success", f.state())
	writes := len(f.http.writes)
	require.NoError(t, f.apply("required_reviewers", reviewers, outcome))
	require.NoError(t, f.refresh())
	require.Len(t, f.http.writes, writes, "duplicate application must not publish again")
	require.Len(t, pendingActionRequests(t, f.installation.ID, pulls.ReviewCheckHook), 1)
	require.Equal(t, 1, f.http.requestCount)
}

func TestReviewCheckReapplyRestartsExhaustedDelivery(t *testing.T) {
	f := newReviewCheckFixture(t)
	f.http.failPR = true
	require.NoError(t, f.apply("disabled", nil, ""))
	generation := f.record().Generation
	for i := 0; i < 10; i++ {
		require.Error(t, f.processDue())
	}
	require.Empty(t, pendingActionRequests(t, f.installation.ID, pulls.ReviewCheckHook))
	f.http.failPR = false
	f.attempt(f.root)
	require.NoError(t, f.apply("disabled", nil, ""))
	require.Equal(t, generation, f.record().Generation)
	require.Len(t, pendingActionRequests(t, f.installation.ID, pulls.ReviewCheckHook), 1)
	require.NoError(t, f.processDue())
	require.Equal(t, "success", f.state())
	require.Nil(t, f.record().WakeAt)
}

func TestReviewCheckContextUsesOneCaseInsensitiveRequirement(t *testing.T) {
	f := newReviewCheckFixture(t)
	require.NoError(t, f.apply("no_review", nil, ""))
	require.NoError(t, f.refresh())
	generation := f.record().Generation
	f.ctx.Configuration.(map[string]any)["context"] = "TEAM/REVIEW"
	require.NoError(t, (&pulls.SetPullRequestReviewCheck{}).Execute(f.ctx))
	records, err := f.integration.store.List("github.review-check/testhq/hello/42/")
	require.NoError(t, err)
	require.Len(t, records, 1)
	require.Equal(t, generation, records[0].Generation)
}

func TestReviewCheckRejectsUnrecordedOrForeignReviewerOutcome(t *testing.T) {
	f := newReviewCheckFixture(t)
	reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
	require.Error(t, f.apply("required_reviewers", reviewers, uuid.NewString()))
	outcome := f.ensure(reviewers)
	require.ErrorContains(t, f.apply("required_reviewers", []pulls.ReviewerIdentity{{ID: 3, Login: "second"}}, outcome), "missing from the recorded outcome")
	f.attempt(support.EmitCanvasEventForNode(t, f.canvas.ID, "trigger", "default", nil))
	require.Error(t, f.apply("required_reviewers", reviewers, outcome))
}

func TestReviewCheckSelectionFailureAndDisableFence(t *testing.T) {
	f := newReviewCheckFixture(t)
	require.NoError(t, f.apply("pending_selection", nil, ""))
	require.NoError(t, f.refresh())
	require.Equal(t, "pending", f.state())
	// No failed-channel event is needed for cancellation to fail selection.
	require.NoError(t, f.db.Model(&models.CanvasRun{}).Where("id = ?", f.ctx.RunID).Update("state", models.CanvasRunStateCancelling).Error)
	require.NoError(t, f.refresh())
	require.Equal(t, "error", f.state())
	require.NoError(t, f.apply("disabled", nil, ""))
	f.http.failWrite = true
	require.Error(t, f.refresh())
	require.True(t, f.record().Disabled)
	require.NotNil(t, f.record().WakeAt)
	f.http.failWrite = false
	require.NoError(t, f.refresh())
	require.Equal(t, "success", f.state())
	require.Equal(t, "Review request check disabled", f.http.writes[len(f.http.writes)-1].Status.GetDescription())
	require.Nil(t, f.record().WakeAt)
	require.Empty(t, pendingActionRequests(t, f.installation.ID, pulls.ReviewCheckHook))
	require.NoError(t, f.apply("no_review", nil, ""))
	require.True(t, f.record().Disabled)
	// A newer source still belongs to the disabled activation unless explicitly enabled.
	f.attempt(support.EmitCanvasEventForNode(t, f.canvas.ID, "trigger", "default", nil))
	require.NoError(t, f.apply("no_review", nil, ""))
	require.True(t, f.record().Disabled)
	f.attempt(support.EmitCanvasEventForNode(t, f.canvas.ID, "trigger", "default", nil))
	require.NoError(t, f.apply("no_review", nil, ""))
	f.ctx.Configuration.(map[string]any)["activationGeneration"] = 2
	require.NoError(t, (&pulls.SetPullRequestReviewCheck{}).Execute(f.ctx))
	require.NoError(t, f.refresh())
	require.False(t, f.record().Disabled)
	require.Equal(t, int64(2), f.record().ActivationGeneration)
}

func TestReviewCheckRechecksGenerationAfterLookup(t *testing.T) {
	f := newReviewCheckFixture(t)
	require.NoError(t, f.apply("no_review", nil, ""))
	entered, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.http.onRead = func() { once.Do(func() { close(entered); <-resume }) }
	done := make(chan error, 1)
	go func() { done <- f.refresh() }()
	<-entered
	require.NoError(t, f.apply("disabled", nil, ""))
	close(resume)
	require.NoError(t, <-done)
	require.Empty(t, f.http.writes, "an in-flight lookup cannot publish over disable")
	f.http.onRead = nil
	require.NoError(t, f.refresh())
	require.Equal(t, "success", f.state())
	require.True(t, f.record().Disabled)
}

func TestReviewCheckDeliveryDoesNotBlockReplacement(t *testing.T) {
	f := newReviewCheckFixture(t)
	require.NoError(t, f.apply("selection_error", nil, ""))
	entered, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.http.onWrite = func() { once.Do(func() { close(entered); <-resume }) }
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		done <- f.refresh()
	}()
	<-entered
	var release sync.Once
	t.Cleanup(func() {
		release.Do(func() { close(resume) })
		<-finished
	})

	replaced := make(chan error, 1)
	go func() { replaced <- f.apply("disabled", nil, "") }()
	select {
	case err := <-replaced:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		release.Do(func() { close(resume) })
		<-done
		<-replaced
		t.Fatal("a GitHub status request must not block a newer decision")
	}
	require.NoError(t, f.refresh())
	require.Empty(t, f.http.writes, "concurrent refresh must wait for the active delivery")
	release.Do(func() { close(resume) })
	require.NoError(t, <-done)
	f.http.onWrite = nil
	var state map[string]any
	require.NoError(t, json.Unmarshal(f.record().Payload, &state))
	require.Empty(t, state["delivered"], "an old delivery cannot acknowledge the replacement")
	require.NotNil(t, f.record().WakeAt)
	require.NoError(t, f.processDue())
	require.Len(t, f.http.writes, 2)
	require.Equal(t, "success", f.state())
	require.Equal(t, "Review request check disabled", f.http.writes[1].Status.GetDescription())
	require.Nil(t, f.record().WakeAt)
}

func TestReviewCheckRecoversInterruptedDelivery(t *testing.T) {
	f := newReviewCheckFixture(t)
	require.NoError(t, f.apply("selection_error", nil, ""))
	key := f.record().Key
	expiresAt := time.Now().Add(time.Minute)
	setLease := func(expiry time.Time) {
		require.NoError(t, f.integration.store.Update(key, func(record *core.OrderedPublication) error {
			var state map[string]any
			if err := json.Unmarshal(record.Payload, &state); err != nil {
				return err
			}
			state["delivery"] = map[string]any{"id": uuid.NewString(), "expiresAt": expiry}
			var err error
			record.Payload, err = json.Marshal(state)
			return err
		}))
	}
	setLease(expiresAt)
	require.NoError(t, f.processDue())
	require.Empty(t, f.http.writes, "a live lease prevents overlapping status writes")
	requests := pendingActionRequests(t, f.installation.ID, pulls.ReviewCheckHook)
	require.Len(t, requests, 1, "skipping an active delivery must retain recovery work")
	require.WithinDuration(t, expiresAt, requests[0].RunAt, time.Second)

	setLease(time.Now().Add(-time.Second))
	require.NoError(t, f.processDue())
	require.Equal(t, "error", f.state())
	var state map[string]any
	require.NoError(t, json.Unmarshal(f.record().Payload, &state))
	require.NotEmpty(t, state["delivered"])
	require.Empty(t, state["delivery"], "the recovered delivery must release its lease")
}

func TestReviewCheckFencesLateDeliveryCompletion(t *testing.T) {
	for _, recoveryInFlight := range []bool{true, false} {
		t.Run(fmt.Sprintf("recovery_in_flight=%t", recoveryInFlight), func(t *testing.T) {
			f := newReviewCheckFixture(t)
			require.NoError(t, f.apply("selection_error", nil, ""))
			entered, resume := make(chan struct{}), make(chan struct{})
			recovering, finishRecovery := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			f.http.onWrite = func() {
				call := calls.Add(1)
				if call == 1 {
					close(entered)
					<-resume
				}
				if call == 2 && recoveryInFlight {
					close(recovering)
					<-finishRecovery
				}
			}
			done := make(chan error, 1)
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				done <- f.refresh()
			}()
			var release, releaseRecovery sync.Once
			t.Cleanup(func() {
				release.Do(func() { close(resume) })
				releaseRecovery.Do(func() { close(finishRecovery) })
				<-finished
			})
			<-entered
			require.NoError(t, f.apply("disabled", nil, ""))
			// Simulate lease expiry while the old provider response is delayed.
			require.NoError(t, f.integration.store.Update(f.record().Key, func(record *core.OrderedPublication) error {
				var state map[string]any
				if err := json.Unmarshal(record.Payload, &state); err != nil {
					return err
				}
				state["delivery"].(map[string]any)["expiresAt"] = time.Now().Add(-time.Second)
				var err error
				record.Payload, err = json.Marshal(state)
				return err
			}))

			recovered := make(chan error, 1)
			go func() { recovered <- f.refresh() }()
			if recoveryInFlight {
				<-recovering
			} else {
				require.NoError(t, <-recovered)
			}
			release.Do(func() { close(resume) })
			require.NoError(t, <-done)
			if recoveryInFlight {
				require.NoError(t, f.refresh())
				require.Len(t, f.http.writes, 1, "an expired owner cannot release the new delivery lease")
				releaseRecovery.Do(func() { close(finishRecovery) })
				require.NoError(t, <-recovered)
			}
			f.http.onWrite = nil
			require.NoError(t, f.processDue())
			require.Equal(t, "success", f.state(), "late responses must not leave an obsolete status on GitHub")
			require.Nil(t, f.record().WakeAt)
		})
	}
}

func TestReviewCheckDetectsAttemptFailureWithoutFailedChannel(t *testing.T) {
	f := newReviewCheckFixture(t)
	require.NoError(t, f.apply("pending_selection", nil, ""))
	failed := support.CreateCanvasNodeExecution(t, f.canvas.ID, "ensure", f.root.ID, f.root.ID)
	require.NoError(t, contexts.NewExecutionStateContext(f.db, failed, nil).Fail(models.CanvasNodeExecutionResultReasonError, "selection failed"))
	var count int64
	require.NoError(t, f.db.Model(&models.CanvasEvent{}).Where("run_id = ? AND channel = ?", f.ctx.RunID, "failed").Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, f.refresh())
	require.Equal(t, "error", f.state())
}

func TestReviewCheckPreservesSourceAcrossOrdinaryTriggerRetries(t *testing.T) {
	f := newReviewCheckFixture(t)
	old := f.root
	newer := support.EmitCanvasEventForNode(t, f.canvas.ID, "trigger", "default", nil)
	f.attempt(newer)
	require.NoError(t, f.apply("no_review", nil, ""))
	require.NoError(t, f.refresh())
	current := f.record().Generation

	// Retrying an old event, including a retry of that retry, keeps its source.
	for range 2 {
		retry, err := canvasactions.ReemitTriggerEvent(t.Context(), f.db, f.canvas, "trigger", old.ID)
		require.NoError(t, err)
		old, err = models.FindCanvasEventInTransaction(f.db, uuid.MustParse(retry.EventId))
		require.NoError(t, err)
		f.attempt(old)
		require.NoError(t, f.apply("pending_selection", nil, ""))
		require.Equal(t, current, f.record().Generation, "an older source cannot replace the current decision")
	}

	// A retry of the current source can still replace its earlier attempt.
	retry, err := canvasactions.ReemitTriggerEvent(t.Context(), f.db, f.canvas, "trigger", newer.ID)
	require.NoError(t, err)
	retried, err := models.FindCanvasEventInTransaction(f.db, uuid.MustParse(retry.EventId))
	require.NoError(t, err)
	f.attempt(retried)
	require.NoError(t, f.apply("selection_error", nil, ""))
	require.NoError(t, f.refresh())
	require.Greater(t, f.record().Generation, current)
	require.Equal(t, "error", f.state())
}

func TestPublicationOrderingUsesBroadcastProvenanceAndOriginalRetry(t *testing.T) {
	f := newReviewCheckFixture(t)
	source, nodes := support.CreateCanvas(t, f.r.Organization.ID, f.r.User, []models.CanvasNode{{NodeID: "start", Type: models.NodeTypeTrigger}, {NodeID: "broadcast", Type: models.NodeTypeComponent, Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "broadcastMessage"}})}}, nil)
	require.NoError(t, f.db.Create(&models.CanvasSubscription{SourceCanvasID: source.ID, TargetCanvasID: f.canvas.ID, TargetNodeID: "trigger"}).Error)
	broadcast := func() *models.CanvasEvent {
		root := support.EmitCanvasEventForNode(t, source.ID, "start", "default", nil)
		execution := support.CreateCanvasNodeExecution(t, source.ID, "broadcast", root.ID, root.ID)
		require.NoError(t, contexts.NewAppExecutionContext(f.db, source, &nodes[1], execution).Broadcast(map[string]any{"timestamp": "2099-01-01", "text": "original report"}))
		messages, err := models.ListAppMessages(f.db)
		require.NoError(t, err)
		require.Len(t, messages, 1)
		require.NoError(t, NewAppMessageWorker(f.r.Registry).LockAndProcessMessage(messages[0]))
		var delivered models.CanvasEvent
		require.NoError(t, f.db.Where("workflow_id = ? AND source_run_id = ?", f.canvas.ID, execution.RunID).First(&delivered).Error)
		return &delivered
	}
	old := broadcast()
	newer := broadcast()
	f.attempt(newer)
	// The ordering capability works without creating a status or approval monitor.
	order, err := f.ctx.Publications.ResolveOrder(uuid.Nil, uuid.Nil)
	require.NoError(t, err)
	require.Equal(t, *newer.SourceRunID, order.SourceRunID)
	require.Empty(t, f.http.writes)
	require.Empty(t, pendingActionRequests(t, f.installation.ID, pulls.ReviewCheckHook))
	require.NoError(t, f.apply("no_review", nil, ""))
	require.NoError(t, f.refresh())
	require.Equal(t, "success", f.state())
	current := f.record().Generation
	retry, err := canvasactions.ReemitTriggerEvent(t.Context(), f.db, f.canvas, "trigger", old.ID)
	require.NoError(t, err)
	retried, err := models.FindCanvasEventInTransaction(f.db, uuid.MustParse(retry.EventId))
	require.NoError(t, err)
	require.Equal(t, old.Data.Data(), retried.Data.Data())
	f.attempt(retried)
	require.NoError(t, f.apply("pending_selection", nil, ""))
	require.Equal(t, current, f.record().Generation, "a newer retry cannot make an older source current")
	_, err = f.ctx.Publications.ResolveOrder(uuid.New(), uuid.Nil)
	require.ErrorContains(t, err, "authorized broadcast")
	_, err = f.ctx.Publications.ResolveOrder(f.ctx.RunID, uuid.Nil)
	require.ErrorContains(t, err, "authorized broadcast", "the consumer run cannot replace persisted source provenance")
	_, err = f.ctx.Publications.ResolveOrder(uuid.Nil, newer.ID)
	require.ErrorContains(t, err, "current execution root")
	// A retry of the current source supersedes its original attempt on the same SHA.
	retry, err = canvasactions.ReemitTriggerEvent(t.Context(), f.db, f.canvas, "trigger", newer.ID)
	require.NoError(t, err)
	retried, err = models.FindCanvasEventInTransaction(f.db, uuid.MustParse(retry.EventId))
	require.NoError(t, err)
	f.attempt(retried)
	require.NoError(t, f.apply("selection_error", nil, ""))
	require.NoError(t, f.refresh())
	require.Equal(t, "error", f.state())
	require.Greater(t, f.record().Generation, current)
	current = f.record().Generation
	f.attempt(newer)
	require.NoError(t, f.apply("no_review", nil, ""))
	f.ctx.Configuration.(map[string]any)["sourceCreatedAt"] = "2099-01-01T00:00:00Z"
	require.NoError(t, (&pulls.SetPullRequestReviewCheck{}).Execute(f.ctx))
	require.Equal(t, current, f.record().Generation)
	f.attempt(newer)
	require.NoError(t, f.apply("disabled", nil, ""))
	require.False(t, f.record().Disabled, "a stale attempt cannot disable a newer requirement")
	require.Equal(t, current, f.record().Generation)
}

// Publish actual versions so the attempt owner, rather than the test, supplies
// participation snapshots. Setup and durable integration requests stay real.
type reviewCheckSetupAction struct {
	core.Action
	integration core.IntegrationContext
	http        core.HTTPContext
}

func (a reviewCheckSetupAction) Setup(ctx core.SetupContext) error {
	ctx.Integration, ctx.HTTP = a.integration, a.http
	return a.Action.Setup(ctx)
}

func (f *reviewCheckFixture) saveActivation(enabled bool, generation int, pause ...bool) {
	component := f.nodes[2].Ref.Data().Component.Name
	var action core.Action = &pulls.SetPullRequestReviewCheck{}
	if component == "github.setPullRequestCheckRun" {
		action = &pulls.SetPullRequestCheckRun{}
	}
	f.r.Registry.Actions[component] = reviewCheckSetupAction{Action: action, integration: f.integration, http: f.http}
	version, err := models.FindLiveCanvasVersionInTransaction(f.db, f.canvas.ID)
	require.NoError(f.t, err)
	for i := range version.Nodes {
		node := &version.Nodes[i]
		node.ErrorMessage = nil
		if node.ID == "trigger" && len(pause) > 0 {
			node.Configuration = map[string]any{"enabled": !pause[0]}
		}
		if node.ID != "check" {
			continue
		}
		integrationID := f.installation.ID.String()
		node.IntegrationID = &integrationID
		node.Configuration = map[string]any{"repository": "{{ root().data.repository }}", "pullNumber": "{{ root().data.pullNumber }}", "enabled": enabled, "activationGeneration": generation, "activationNodeId": "check", "assessedSha": "abc", "context": "team/review", "phase": "pending_selection", "reason": "Select required reviewers"}
		if component == "github.setPullRequestCheckRun" {
			delete(node.Configuration, "phase")
			node.Configuration["state"] = "pending"
		}
	}
	require.NoError(f.t, canvasactions.PublishGeneratedCanvasNodesWithOwner(f.t.Context(), f.db, f.canvas, nil, "Save publication settings", version.Nodes, version.Edges, changesets.CanvasPublisherOptions{Registry: f.r.Registry, OrgID: f.r.Organization.ID, Encryptor: f.r.Encryptor, AuthService: f.r.AuthService, WebhookBaseURL: "http://localhost:8000"}))
	current, err := models.FindCanvasNode(f.db, f.canvas.ID, "check")
	require.NoError(f.t, err)
	if current.StateReason != nil {
		f.t.Fatalf("check setup failed: %s", *current.StateReason)
	}
	require.Equal(f.t, models.CanvasNodeStateReady, current.State)
	require.Equal(f.t, enabled, current.Configuration.Data()["enabled"])

}

func TestReviewCheckSavedActivationFencesInFlightAttempts(t *testing.T) {
	f := newReviewCheckFixture(t)
	f.activationNode = "check"
	f.saveActivation(false, 1)
	f.attempt(support.EmitCanvasEventForNode(t, f.canvas.ID, "trigger", "default", nil))
	disabledAttempt := f.root
	f.saveActivation(true, 2)
	require.NoError(t, f.apply("pending_selection", nil, ""))
	require.Empty(t, pendingActionRequests(t, f.installation.ID, pulls.ReviewCheckHook), "enabling cannot attach checks to admitted attempts")
	f.attempt(support.EmitCanvasEventForNode(t, f.canvas.ID, "trigger", "default", nil))
	enabledAttempt := f.root
	require.NoError(t, f.apply("pending_selection", nil, ""))
	require.NoError(t, f.processDue())
	require.Equal(t, "pending", f.state())
	// Pausing selection does not invalidate approval tracking.
	f.saveActivation(true, 2, true)
	require.False(t, f.record().Disabled)
	f.saveActivation(false, 2)
	require.True(t, f.record().Disabled)
	f.http.failWrite = true
	require.Error(t, f.processDue())
	f.http.failWrite = false
	require.NoError(t, f.processDue())
	require.Equal(t, "success", f.state())
	require.Nil(t, f.record().WakeAt)
	f.saveActivation(true, 5, false) // PRs can miss intervening activation generations.
	generation := f.record().Generation
	for _, old := range []*models.CanvasEvent{disabledAttempt, enabledAttempt} {
		f.attempt(old)
		require.NoError(t, f.apply("no_review", nil, ""))
		require.Equal(t, generation, f.record().Generation)
		require.True(t, f.record().Disabled)
	}
	retry, err := canvasactions.ReemitTriggerEvent(t.Context(), f.db, f.canvas, "trigger", enabledAttempt.ID)
	require.NoError(t, err)
	retried, err := models.FindCanvasEventInTransaction(f.db, uuid.MustParse(retry.EventId))
	require.NoError(t, err)
	f.attempt(retried)
	require.NoError(t, f.apply("no_review", nil, ""))
	require.NoError(t, f.processDue())
	require.False(t, f.record().Disabled)
	require.Equal(t, int64(5), f.record().ActivationGeneration)
}

func TestReviewCheckRemovalReleasesDormantChecks(t *testing.T) {
	for _, removeNode := range []bool{false, true} {
		t.Run(fmt.Sprintf("remove_node=%t", removeNode), func(t *testing.T) {
			f := newReviewCheckFixture(t)
			f.activationNode = "check"
			f.saveActivation(true, 4)
			f.attempt(support.EmitCanvasEventForNode(t, f.canvas.ID, "trigger", "default", nil))
			require.NoError(t, f.apply("pending_selection", nil, ""))
			f.http.closed = true
			require.NoError(t, f.processDue())
			require.Nil(t, f.record().WakeAt)
			if removeNode {
				_, err := models.DeleteCanvasNodeWithResult(f.db, f.nodes[2])
				require.NoError(t, err)
			} else {
				_, err := canvasactions.DeleteCanvas(t.Context(), f.db, f.canvas)
				require.NoError(t, err)
				deleted, err := models.FindUnscopedCanvas(f.canvas.ID)
				require.NoError(t, err)
				require.Empty(t, pendingActionRequests(t, f.installation.ID, pulls.ReviewCheckHook), "deletion must defer publication work")
				require.NoError(t, NewCanvasCleanupWorker().LockAndProcessCanvas(*deleted))
			}
			require.NoError(t, f.processDue()) // Persist the disabled decision.
			require.True(t, f.record().Disabled)
			require.NoError(t, f.processDue()) // Deliver the release.
			require.Equal(t, "success", f.state())
			require.Equal(t, "Review request check disabled", f.http.writes[len(f.http.writes)-1].Status.GetDescription())
			require.Nil(t, f.record().WakeAt)
		})
	}
}

func TestReviewCheckTracksApprovalsAfterRunRetention(t *testing.T) {
	f := newReviewCheckFixture(t)
	f.activationNode = "check"
	f.saveActivation(true, 2)
	f.attempt(support.EmitCanvasEventForNode(t, f.canvas.ID, "trigger", "default", nil))
	reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
	outcome := f.ensure(reviewers)
	f.http.requestedReviewers = reviewers
	require.NoError(t, f.apply("required_reviewers", reviewers, outcome))
	require.NoError(t, f.refresh())
	f.finishAction()
	var run models.CanvasRun
	require.NoError(t, f.db.First(&run, "id = ?", f.ctx.RunID).Error)
	_, err := run.DeleteChain(f.db)
	require.NoError(t, err)
	for _, step := range []struct{ decision, want string }{{"APPROVED", "success"}, {"DISMISSED", "pending"}} {
		f.http.reviews = []map[string]any{reviewDecision(1, 2, "first", step.decision, "abc")}
		require.NoError(t, pulls.WakeReviewChecks(f.integration, "pull_request_review", []byte(`{"repository":{"full_name":"testhq/hello"},"pull_request":{"number":42}}`)))
		require.NoError(t, f.processDue())
		require.Equal(t, step.want, f.state())
	}
	f.saveActivation(false, 2)
	require.NoError(t, f.processDue())
	require.True(t, f.record().Disabled)
	require.Equal(t, "Review request check disabled", f.http.writes[len(f.http.writes)-1].Status.GetDescription())
}

// PublicationStore forbids database reads while its update lock is held.
type reviewCheckReadGuard struct {
	core.PublicationContext
	updating bool
}

func (s *reviewCheckReadGuard) NodeSnapshot(canvas uuid.UUID, node string, attempt uuid.UUID) (*core.PublicationNode, error) {
	if s.updating {
		return nil, fmt.Errorf("activation read inside publication update")
	}
	return s.PublicationContext.NodeSnapshot(canvas, node, attempt)
}

func (s *reviewCheckReadGuard) Update(key string, apply func(*core.OrderedPublication) error) error {
	return s.PublicationContext.Update(key, func(record *core.OrderedPublication) error {
		s.updating = true
		defer func() { s.updating = false }()
		return apply(record)
	})
}

func TestReviewCheckReadsActivationOutsidePublicationUpdate(t *testing.T) {
	for _, phase := range []string{"registration", "delivery"} {
		t.Run(phase, func(t *testing.T) {
			f := newReviewCheckFixture(t)
			f.activationNode = "check"
			f.saveActivation(true, 2)
			f.attempt(support.EmitCanvasEventForNode(t, f.canvas.ID, "trigger", "default", nil))
			guard := &reviewCheckReadGuard{PublicationContext: f.ctx.Publications}
			if phase == "registration" {
				f.ctx.Publications = guard
			} else {
				f.integration.store = guard
			}
			require.NoError(t, f.apply("no_review", nil, ""))
			require.NoError(t, f.refresh())
			require.Equal(t, "success", f.state())
		})
	}
}

func TestReviewCheckRechecksActivationAfterProviderLookup(t *testing.T) {
	f := newReviewCheckFixture(t)
	f.activationNode = "check"
	f.saveActivation(true, 2)
	f.attempt(support.EmitCanvasEventForNode(t, f.canvas.ID, "trigger", "default", nil))
	require.NoError(t, f.apply("no_review", nil, ""))
	f.http.onRead = func() {
		// Change the live fence without changing the publication revision.
		require.NoError(t, f.db.Model(&models.CanvasNode{}).
			Where("workflow_id = ? AND node_id = ?", f.canvas.ID, "check").
			Update("configuration", datatypes.NewJSONType(map[string]any{"enabled": true, "activationGeneration": 3})).Error)
	}
	require.NoError(t, f.refresh())
	require.True(t, f.record().Disabled)
	require.Empty(t, f.http.writes, "an obsolete activation cannot claim delivery")
	f.http.onRead = nil
	require.NoError(t, f.refresh())
	require.Equal(t, "Review request check disabled", f.http.writes[0].Status.GetDescription())
}

func TestReviewCheckAcceptsOnlyQualifyingHumanApproval(t *testing.T) {
	for _, test := range []struct {
		name                                      string
		id                                        int64
		login, permission, commit, decision, want string
	}{
		{"unrequested writer", 3, "second", "write", "abc", "APPROVED", "success"},
		{"maintainer", 3, "second", "maintain", "abc", "APPROVED", "success"},
		{"admin", 3, "second", "admin", "abc", "APPROVED", "success"},
		{"lost write access", 3, "second", "read", "abc", "APPROVED", "pending"},
		{"bot", 4, "robot", "write", "abc", "APPROVED", "pending"},
		{"author", 1, "author", "write", "abc", "APPROVED", "pending"},
		{"reader", 5, "reader", "read", "abc", "APPROVED", "pending"},
		{"old commit", 3, "second", "write", "old", "APPROVED", "pending"},
		{"dismissed", 3, "second", "write", "abc", "DISMISSED", "pending"},
		{"comment only", 3, "second", "write", "abc", "COMMENTED", "pending"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newReviewCheckFixture(t)
			suggested := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
			outcome := f.ensure(suggested)
			f.http.permissions = map[string]string{test.login: test.permission}
			f.http.reviews = []map[string]any{reviewDecision(1, test.id, test.login, test.decision, test.commit)}
			f.http.requestedReviewers = suggested
			require.NoError(t, f.apply("required_reviewers", suggested, outcome))
			require.NoError(t, f.refresh())
			require.Equal(t, test.want, f.state())
			if test.want == "success" {
				f.http.reviews = append(f.http.reviews, reviewDecision(2, 2, "first", "CHANGES_REQUESTED", "abc"))
				require.NoError(t, f.refresh())
				require.Equal(t, "success", f.state(), "another human's changes request does not override an approval")
				f.http.failPermission = true
				require.Error(t, f.refresh())
				require.Equal(t, "error", f.state(), "lookup failure cannot release review")
			}
		})
	}
}

func TestReviewCheckDistinguishesSubmissionFromManualRemoval(t *testing.T) {
	f := newReviewCheckFixture(t)
	reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
	outcome := f.ensure(reviewers)
	f.http.requestedReviewers = reviewers
	require.NoError(t, f.apply("required_reviewers", reviewers, outcome))
	require.NoError(t, f.refresh())
	f.http.reviews = []map[string]any{reviewDecision(1, 2, "first", "COMMENTED", "abc")}
	f.http.requestedReviewers = nil
	for range 2 {
		f.webhook("pull_request_review", "submitted")
		f.webhook("pull_request", "review_request_removed", map[string]any{
			"requested_reviewer": map[string]any{"id": 2, "login": "first", "type": "User"},
			"pull_request":       map[string]any{"number": 42, "head": map[string]any{"sha": "abc"}, "updated_at": time.Now().Add(2 * time.Second).UTC()},
		})
		require.NoError(t, f.processDue())
		require.Equal(t, "pending", f.state(), "submission clears the request without approval")
	}
	f.http.requestedReviewers = reviewers
	require.NoError(t, f.refresh())
	f.http.requestedReviewers = nil
	require.NoError(t, f.processDue())
	require.Equal(t, "failure", f.state(), "an earlier comment cannot excuse later manual removal")
	f.http.reviews = append(f.http.reviews, reviewDecision(2, 2, "first", "COMMENTED", "abc"))
	require.NoError(t, f.refresh())
	require.Equal(t, "pending", f.state(), "a delayed provider submission resolves inferred removal")
	require.Equal(t, 1, f.http.requestCount)
}

func TestReviewCheckDetectsRemovalBeforeFirstRefresh(t *testing.T) {
	f := newReviewCheckFixture(t)
	reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
	outcome := f.ensure(reviewers)
	require.NoError(t, f.apply("required_reviewers", reviewers, outcome))
	require.NoError(t, f.refresh())
	require.Equal(t, "failure", f.state(), "the recorded request cannot disappear before monitoring starts")
}

func TestReviewCheckCorroboratesVerifiedReviewActivity(t *testing.T) {
	f := newReviewCheckFixture(t)
	reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
	outcome := f.ensure(reviewers)
	f.http.requestedReviewers = reviewers
	require.NoError(t, f.apply("required_reviewers", reviewers, outcome))
	require.NoError(t, f.refresh())
	review := reviewDecision(1, 2, "first", "COMMENTED", "abc")
	f.http.requestedReviewers = nil
	f.webhook("pull_request_review", "submitted", map[string]any{"review": review})
	require.Error(t, f.refresh(), "an unpropagated review must remain unresolved")
	require.NotEqual(t, "success", f.state())
	f.http.reviews = []map[string]any{review}
	require.NoError(t, f.processDue())
	require.Equal(t, "pending", f.state())
	review = reviewDecision(2, 2, "first", "APPROVED", "abc")
	f.http.reviews = append(f.http.reviews, review)
	f.webhook("pull_request_review", "submitted", map[string]any{"review": review})
	require.NoError(t, f.refresh())
	require.Equal(t, "success", f.state())
	dismissed := reviewDecision(2, 2, "first", "DISMISSED", "abc")
	f.webhook("pull_request_review", "dismissed", map[string]any{"review": dismissed})
	require.Error(t, f.refresh(), "a stale provider approval cannot override a verified dismissal")
	f.http.reviews[len(f.http.reviews)-1] = dismissed
	for range 2 {
		f.webhook("pull_request_review", "submitted", map[string]any{"review": review})
		require.NoError(t, f.processDue())
		require.Equal(t, "pending", f.state(), "a delayed submitted event cannot undo dismissal")
	}
	f.http.reviews = append(f.http.reviews, reviewDecision(3, 3, "second", "APPROVED", "abc"))
	require.NoError(t, f.refresh())
	require.Equal(t, "success", f.state())
	f.webhook("pull_request_review", "submitted", map[string]any{"review": reviewDecision(4, 2, "first", "COMMENTED", "abc")})
	require.NoError(t, f.refresh(), "another person's unpropagated review cannot override a qualifying approval")
	require.Equal(t, "success", f.state())
}

func TestReviewCheckRecoversSupersededReviewActivity(t *testing.T) {
	f := newReviewCheckFixture(t)
	f.checkContext = "superplane/review-request"
	// The broadcast source owns the report; the review request owns the activity.
	report := support.EmitCanvasEventForNode(t, f.canvas.ID, "trigger", "default", nil)
	require.NoError(t, f.db.Model(f.root).Update("source_run_id", report.RunID).Error)
	workspace, err := models.CreateFactory(f.db, f.r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := workspace.CreateWorkOrder(f.db, "Review", "", &f.r.User, nil, nil)
	require.NoError(t, err)
	pr, err := order.CreatePullRequest(f.db, models.FactoryPullRequestParams{URL: "https://github.com/testhq/hello/pull/42"})
	require.NoError(t, err)
	activity, err := pr.CreateActivity(f.db, models.FactoryPullRequestActivityParams{RunID: f.root.RunID, Title: "Selecting reviewers"})
	require.NoError(t, err)
	reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
	require.NoError(t, f.apply("required_reviewers", reviewers, f.ensure(reviewers)))
	older := reviewDecision(20, 2, "first", "CHANGES_REQUESTED", "abc")
	later := reviewDecision(10, 2, "first", "APPROVED", "abc")
	older["submitted_at"], later["submitted_at"] = later["submitted_at"], older["submitted_at"]
	f.webhook("pull_request_review", "submitted", map[string]any{"review": later})
	f.webhook("pull_request_review", "submitted", map[string]any{"review": older})
	require.Error(t, f.refresh(), "signed events alone do not establish approval")
	require.Equal(t, "error", f.state())
	failed := f.record()
	require.NotNil(t, failed.WakeAt)
	require.Equal(t, report.RunID, failed.Order.SourceRunID)
	// Selection can finish after the first background refresh.
	title, rationale := "Review already covered", "The selected reviewer owns the changed code."
	require.NoError(t, activity.Activity.UpdateContent(f.db, &title, &rationale))
	reloaded, err := models.FindPullRequestActivityByRunID(f.db, f.root.RunID)
	require.NoError(t, err)
	require.Contains(t, reloaded.Description, "GitHub review verification: error")
	require.Contains(t, reloaded.Description, rationale)
	execution := f.finishAction()
	var output models.CanvasEvent
	require.NoError(t, f.db.First(&output, "execution_id = ? AND channel = ?", execution.ID, "default").Error)
	data := output.Data.Data().(map[string]any)["data"].(map[string]any)
	require.Equal(t, "applied", data["status"], "GitHub accepted the error status")
	require.Equal(t, "error", data["verification"].(map[string]any)["result"])
	require.NoError(t, f.db.Model(&models.CanvasRun{}).Where("id = ?", f.root.RunID).Updates(map[string]any{"state": models.CanvasRunStateFinished, "result": models.CanvasRunResultPassed, "finished_at": time.Now()}).Error)
	require.NoError(t, reloaded.Finalize(f.db, &models.CanvasRun{ID: f.root.RunID}))

	// The older event is absent from both pages. Neither ID nor delivery order
	// gives the submission order: GitHub assigned the later submission a lower ID.
	f.http.reviews = []map[string]any{reviewDecision(1, 3, "second", "COMMENTED", "abc"), later}
	require.NoError(t, f.processDue())
	require.Equal(t, "success", f.state())
	require.Equal(t, failed.Generation, f.record().Generation)
	writes := len(f.http.writes)
	require.NoError(t, f.processDue())
	require.Len(t, f.http.writes, writes)
	// An older refresh cannot overwrite the activity after a newer result commits.
	syncer := f.integration.store.(core.PublicationPullRequestActivity)
	require.NoError(t, syncer.SyncPullRequestActivity(failed.Key, failed.Revision, core.PullRequestVerification{
		Repository: "testhq/hello", Number: 42, Result: "error", Reason: "Stale verification",
	}))
	reloaded, err = models.FindPullRequestActivityByRunID(f.db, f.root.RunID)
	require.NoError(t, err)
	require.Equal(t, title, reloaded.Title)
	require.Contains(t, reloaded.Description, rationale)
	require.Contains(t, reloaded.Description, "GitHub review verification: success")
	require.Equal(t, 1, strings.Count(reloaded.Description, "GitHub review verification:"))
}

func TestReviewCheckRetriesLegacyReviewWithoutSubmissionOrder(t *testing.T) {
	f := newReviewCheckFixture(t)
	reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
	require.NoError(t, f.apply("required_reviewers", reviewers, f.ensure(reviewers)))
	older := reviewDecision(1, 2, "first", "CHANGES_REQUESTED", "abc")
	legacy := maps.Clone(older)
	delete(legacy, "submitted_at")
	f.webhook("pull_request_review", "submitted", map[string]any{"review": legacy})
	f.http.reviews = []map[string]any{reviewDecision(2, 2, "first", "APPROVED", "abc")}
	require.ErrorContains(t, f.refresh(), "has not confirmed verified review activity 1")
	require.Equal(t, "error", f.state(), "a 404 and a larger ID do not establish order")

	// Reload the legacy publication. A matching direct read can date the old
	// event, but the qualifying approval still comes from the complete list.
	require.NotNil(t, f.record().WakeAt)
	f.http.directReviews = map[string]map[string]any{"1": older}
	require.NoError(t, f.processDue())
	require.Equal(t, "success", f.state())
	f.http.directReviews = nil
	require.NoError(t, f.processDue(), "the verified timestamp survives another reload")
	require.Equal(t, "success", f.state())
}

func TestReviewCheckDoesNotSupersedeUnconfirmedRevocations(t *testing.T) {
	for _, test := range []struct{ name, state string }{
		{"newer change request", "CHANGES_REQUESTED"},
		{"change request in the same second", "CHANGES_REQUESTED"},
		{"dismissal of an earlier submission", "DISMISSED"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newReviewCheckFixture(t)
			reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
			require.NoError(t, f.apply("required_reviewers", reviewers, f.ensure(reviewers)))
			approval := reviewDecision(1, 2, "first", "APPROVED", "abc")
			revocation := reviewDecision(2, 2, "first", test.state, "abc")
			action := "submitted"
			switch test.name {
			case "change request in the same second":
				revocation["submitted_at"] = approval["submitted_at"]
			case "dismissal of an earlier submission":
				// A dismissal uses the original submission time, which can be
				// earlier than the approval it might affect.
				revocation["submitted_at"] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
				action = "dismissed"
			}
			f.webhook("pull_request_review", action, map[string]any{"review": revocation})
			f.webhook("pull_request_review", "submitted", map[string]any{"review": approval})
			f.http.reviews = []map[string]any{approval}
			require.ErrorContains(t, f.refresh(), "has not confirmed verified review activity 2")
			require.Equal(t, "error", f.state())
		})
	}
}

func TestReviewCheckUsesVerifiedAssignmentHistory(t *testing.T) {
	f := newReviewCheckFixture(t)
	reviewers := []pulls.ReviewerIdentity{{ID: 2, Login: "first"}}
	outcome := f.ensure(reviewers)
	require.NoError(t, f.apply("required_reviewers", reviewers, outcome))
	// The original reviewer comments. A person requests and removes a
	// replacement before the first refresh. Delivery order is reversed.
	f.http.reviews = []map[string]any{reviewDecision(1, 2, "first", "COMMENTED", "abc")}
	at := time.Now().UTC()
	activity := func(updated time.Time) map[string]any {
		return map[string]any{
			"requested_reviewer": map[string]any{"id": 3, "login": "second", "type": "User"},
			"pull_request":       map[string]any{"number": 42, "head": map[string]any{"sha": "abc"}, "updated_at": updated},
		}
	}
	f.webhook("pull_request", "review_request_removed", activity(at))
	for range 2 {
		f.webhook("pull_request", "review_requested", activity(at.Add(-time.Second)))
		require.NoError(t, f.processDue())
		require.Equal(t, "failure", f.state(), "an older assignment event cannot undo the last removal")
	}
	f.http.reviews = append(f.http.reviews, reviewDecision(2, 3, "second", "COMMENTED", "abc"))
	require.NoError(t, f.processDue())
	require.Equal(t, "pending", f.state(), "a later submission resolves the removed assignment without approving")
}

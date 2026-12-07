package factories

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// This boundary covers manual import ownership and atomic Verify creation;
// MCP handoff tests retain ownership of checks and stage selection behavior.
func TestImportFactoryPullRequest(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(ctx)
	factory := seedHandOffFactory(t, r, db)
	require.NoError(t, factory.UpdatePlanning(db, models.FactoryPlanning{Enabled: true, Clarity: true, Confidence: true}))
	backlog := createOnWorkOrderCanvas(t, r, factory.ID)
	app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry}})
	require.NoError(t, err)
	pr := forkHandOffPullRequest("acme/app", "contributor/app", 42, "feature")
	contributor := support.CreateUser(t, r, r.Organization.ID)
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(*contributor.AccountID, models.ProviderGitHub, "101", "contributor", "", "")))
	pr.User = &github.User{ID: github.Ptr(int64(101)), Login: github.Ptr("contributor")}
	pr.Body = github.Ptr("Current description")
	pr.Head.SHA = github.Ptr("0123456789abcdef0123456789abcdef01234567")
	pr.Base.Ref = github.Ptr("main")
	pr.CreatedAt = &github.Timestamp{Time: time.Now().Add(-20 * time.Minute)}
	checks := createChecksStartupCanvas(t, r, factory, "acme/app")
	mergeConfidence := createMergeConfidenceStartupCanvas(t, r, factory, "acme/app")
	useGitHub(t, pr)
	req := &pb.ImportFactoryPullRequestRequest{FactoryId: factory.ID.String(), LineId: line.ID.String(), PullRequestUrl: pr.GetHTMLURL()}
	result, err := ImportFactoryPullRequest(ctx, IntakeDependencies{}, r.Organization.ID.String(), req)
	require.NoError(t, err)
	require.True(t, result.GetCreated())
	assert.Equal(t, "Ready", result.Order.GetTitle())
	assert.Equal(t, "Current description", result.Order.GetDescription())
	assert.Zero(t, countCanvasEvents(t, backlog.ID), "PR imports must not start refinement")
	var runs int64
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("workflow_id = ?", app.ID).Count(&runs).Error)
	assert.Zero(t, runs, "PR imports must not start implementation")
	assert.Nil(t, result.Order.GetMcpClient())
	require.Len(t, result.Order.GetLineDispatches(), 1)
	assert.Equal(t, pb.WorkOrderLineDispatch_RESULT_PASSED, result.Order.GetLineDispatches()[0].GetResult())
	order, err := factory.FindWorkOrder(db, uuid.MustParse(result.Order.GetId()))
	require.NoError(t, err)
	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	assert.True(t, hasBranchArtifact(artifacts, "feature", "contributor/app"))
	_, err = order.FindArtifactByKey(db, models.PlanningSpecArtifactKey+":"+order.ID.String())
	require.Error(t, err)
	pr.Title = github.Ptr("Changed upstream")
	req.PullRequestUrl = "https://github.com/ACME/App/pull/42?diff=split#files"
	again, err := ImportFactoryPullRequest(ctx, IntakeDependencies{}, r.Organization.ID.String(), req)
	require.NoError(t, err)
	assert.False(t, again.GetCreated())
	assert.Equal(t, result.Order.GetId(), again.Order.GetId())
	assert.Equal(t, "Ready", again.Order.GetTitle())
	assert.EqualValues(t, 1, countCanvasEvents(t, checks.ID), "only a new import starts checks")
	assert.EqualValues(t, 1, countCanvasEvents(t, mergeConfidence.ID), "only a new import starts merge confidence")
	owners, err := order.ListAssignees(db)
	require.NoError(t, err)
	require.Len(t, owners, 1)
	assert.Equal(t, r.User, owners[0].UserID)
	candidates, err := SearchFactoryPullRequestImportItems(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SearchFactoryPullRequestImportItemsRequest{FactoryId: factory.ID.String(), Query: "42"})
	require.NoError(t, err)
	require.Len(t, candidates.Items, 1)
	assert.Equal(t, order.ID.String(), candidates.Items[0].GetExistingTask().GetId())

	for _, scenario := range []struct{ name, url, state, branch, line string }{
		{"closed", "https://github.com/acme/app/pull/43", "closed", "feature", line.ID.String()},
		{"wrong repository", "https://github.com/other/app/pull/43", "open", "feature", line.ID.String()},
		{"wrong provider", "https://bitbucket.org/acme/app/pull-requests/43", "open", "feature", line.ID.String()},
		{"missing branch", "https://github.com/acme/app/pull/43", "open", "", line.ID.String()},
		{"invalid line", "https://github.com/acme/app/pull/43", "open", "feature", uuid.NewString()},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			current := openHandOffPullRequest("acme/app", 43, scenario.branch)
			current.State = github.Ptr(scenario.state)
			useGitHub(t, current)
			_, err := ImportFactoryPullRequest(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.ImportFactoryPullRequestRequest{FactoryId: factory.ID.String(), LineId: scenario.line, PullRequestUrl: scenario.url})
			require.Error(t, err)
			orders, err := factory.ListWorkOrders(db, models.ListFactoryWorkOrdersFilters{})
			require.NoError(t, err)
			assert.Len(t, orders, 1)
		})
	}

	// An archived task keeps ownership of its pull request.
	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultArchived, Actor: &r.User})
	require.NoError(t, err)
	useGitHub(t, pr)
	available, err := SearchFactoryPullRequestImportItems(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SearchFactoryPullRequestImportItemsRequest{FactoryId: factory.ID.String(), Query: "42"})
	require.NoError(t, err)
	require.Len(t, available.Items, 1)
	assert.Equal(t, order.ID.String(), available.Items[0].GetExistingTask().GetId())
	reused, err := ImportFactoryPullRequest(ctx, IntakeDependencies{}, r.Organization.ID.String(), req)
	require.NoError(t, err)
	assert.False(t, reused.Created)
	assert.Equal(t, order.ID.String(), reused.Order.GetId())
	archived, err := factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.True(t, archived.IsArchived())
	tracked, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{Provider: "github", Repository: "acme/app", Number: 42})
	require.NoError(t, err)
	assert.Equal(t, order.ID, tracked.WorkOrderID)
	history, err := models.ListPullRequestsByWorkOrderIDs(db, []uuid.UUID{order.ID})
	require.NoError(t, err)
	assert.Len(t, history[order.ID], 1)
	assert.EqualValues(t, 1, countCanvasEvents(t, checks.ID))
	assert.EqualValues(t, 1, countCanvasEvents(t, mergeConfidence.ID))
}

// Search tests inspect provider requests as well as results: a local filter
// cannot protect repository isolation when the provider query is unscoped.
type importSearchGitHub struct {
	*fakeFactoryGitHub
	t            *testing.T
	query        string
	searchCalls  int
	pullRequests []*github.PullRequest
}

func (f *importSearchGitHub) ListPullRequests(_ context.Context, repository string, opts *github.PullRequestListOptions) ([]*github.PullRequest, *github.Response, error) {
	assert.Equal(f.t, "acme/app", repository)
	assert.Equal(f.t, "open", opts.State)
	assert.Equal(f.t, 5, opts.PerPage)
	if f.pullRequests != nil {
		return f.pullRequests, nil, nil
	}
	return []*github.PullRequest{f.pullRequest, openHandOffPullRequest("other/app", 43, "branch")}, nil, nil
}
func (f *importSearchGitHub) SearchIssues(_ context.Context, query string, opts *github.SearchOptions) (*github.IssuesSearchResult, *github.Response, error) {
	f.searchCalls++
	assert.LessOrEqual(f.t, utf8.RuneCountInString(query), 256, "GitHub rejects longer decoded searches")
	assert.Equal(f.t, f.query, query)
	assert.Equal(f.t, 50, opts.PerPage)
	return &github.IssuesSearchResult{Issues: []*github.Issue{
		{Number: github.Ptr(42), Title: github.Ptr("Ready"), State: github.Ptr("open"), HTMLURL: f.pullRequest.HTMLURL, Draft: github.Ptr(true), PullRequestLinks: &github.PullRequestLinks{}},
		{Number: github.Ptr(43), Title: github.Ptr("Wrong repository"), State: github.Ptr("open"), HTMLURL: github.Ptr("https://github.com/other/app/pull/43"), PullRequestLinks: &github.PullRequestLinks{}},
	}}, nil, nil
}

func TestSearchFactoryPullRequestImportItemsGitHub(t *testing.T) {
	for _, host := range []string{"github.com", "acme.ghe.com"} {
		t.Run(host, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			factory := seedHandOffFactory(t, r, db)
			integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "github", support.RandomName("github"), map[string]any{"host": host})
			require.NoError(t, err)
			vcsID := integration.ID.String()
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
			pr := openHandOffPullRequest("acme/app", 42, "branch")
			pr.HTMLURL = github.Ptr("https://" + host + "/ACME/App/pull/42?diff=split#files")
			pr.Draft = github.Ptr(true)
			fake := &importSearchGitHub{fakeFactoryGitHub: &fakeFactoryGitHub{pullRequest: pr}, t: t, query: `repo:acme/app is:pr is:open in:title "fix \" repo:other/app"`}
			original := newFactoryGitHubAPI
			newFactoryGitHubAPI = func(*gorm.DB, IntakeDependencies, *models.Factory) (factoryGitHubAPI, error) { return fake, nil }
			t.Cleanup(func() { newFactoryGitHubAPI = original })
			for _, query := range []string{"", "42", "#42", pr.GetHTMLURL(), pr.GetHTMLURL() + strings.Repeat("a", 256), `fix " repo:other/app`} {
				t.Run(query, func(t *testing.T) {
					limit := int32(0)
					if strings.HasPrefix(query, "fix") {
						limit = 100
					}
					result, err := SearchFactoryPullRequestImportItems(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.SearchFactoryPullRequestImportItemsRequest{FactoryId: factory.ID.String(), Query: query, Limit: limit})
					require.NoError(t, err)
					require.Len(t, result.Items, 1)
					assert.True(t, result.Items[0].Draft)
					assert.Equal(t, pr.GetHTMLURL(), result.Items[0].Url)
				})
			}
			const prefix = `repo:acme/app is:pr is:open in:title "`
			// The literal qualifiers and closing quote consume the title budget.
			budget := 256 - len(prefix) - 1
			for _, scenario := range []struct {
				name, query, escaped string
				invalid              bool
			}{
				{"ASCII at bound", strings.Repeat("a", budget), strings.Repeat("a", budget), false},
				{"ASCII beyond bound", strings.Repeat("a", budget+1), "", true},
				{"Unicode at bound", strings.Repeat("é", budget), strings.Repeat("é", budget), false},
				{"Unicode beyond bound", strings.Repeat("é", budget+1), "", true},
				{"quote at bound", strings.Repeat("a", budget-2) + `"`, strings.Repeat("a", budget-2) + `\"`, false},
				{"quote beyond bound", strings.Repeat("a", budget-1) + `"`, "", true},
				{"backslash at bound", strings.Repeat("a", budget-2) + `\`, strings.Repeat("a", budget-2) + `\\`, false},
				{"backslash beyond bound", strings.Repeat("a", budget-1) + `\`, "", true},
				{"Portuguese incident", "Uma coisa que acho meio estranha nessa história da factory é que a maior parte do meu trabalho agora é encontrar alguém pra revisar o PR e passar a tarefa pra frente.  Eu criei a tarefa, mas só descrevi o que precisava ser feito. Quem implementou tudo foi a IA kkk", "", true},
			} {
				t.Run(scenario.name, func(t *testing.T) {
					fake.t = t
					fake.query = prefix + scenario.escaped + `"`
					calls := fake.searchCalls
					result, err := SearchFactoryPullRequestImportItems(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.SearchFactoryPullRequestImportItemsRequest{FactoryId: factory.ID.String(), Query: "  " + scenario.query + "  ", Limit: 100})
					if scenario.invalid {
						assert.Equal(t, calls, fake.searchCalls, "invalid searches must not reach GitHub")
						code, message, ok := grpcerrors.HandlerStatus(err)
						require.True(t, ok)
						assert.Equal(t, codes.InvalidArgument, code)
						assert.Contains(t, message, "Shorten the search or enter a pull request URL.")
						return
					}
					require.NoError(t, err)
					assert.Equal(t, calls+1, fake.searchCalls)
					require.Len(t, result.Items, 1)
					assert.Equal(t, pr.GetHTMLURL(), result.Items[0].Url)
				})
			}
			t.Run("import without experimental flag", func(t *testing.T) {
				app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "implement", "start")
				line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry}})
				require.NoError(t, err)
				ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
				result, err := ImportFactoryPullRequest(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.ImportFactoryPullRequestRequest{
					FactoryId: factory.ID.String(), LineId: line.ID.String(), PullRequestUrl: pr.GetHTMLURL(),
				})
				require.NoError(t, err)
				assert.True(t, result.Created)
				assert.Equal(t, pr.GetTitle(), result.Order.GetTitle())
			})
			for _, rawURL := range []string{"https://" + host + "/other/app/pull/42", "https://other.ghe.com/acme/app/pull/42"} {
				t.Run("reject "+rawURL, func(t *testing.T) {
					_, err := SearchFactoryPullRequestImportItems(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.SearchFactoryPullRequestImportItemsRequest{FactoryId: factory.ID.String(), Query: rawURL})
					code, _, ok := grpcerrors.HandlerStatus(err)
					require.True(t, ok)
					assert.Equal(t, codes.InvalidArgument, code)
				})
			}
		})
	}
}

func TestSearchFactoryPullRequestImportItemsBatchesExistingTasks(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	orders := make([]*models.FactoryWorkOrder, 5)
	prs := make([]*github.PullRequest, len(orders))
	for i := range orders {
		order, err := factory.CreateWorkOrder(db, fmt.Sprintf("Imported task %d", i), "", &r.User, nil, nil)
		require.NoError(t, err)
		orders[i] = order
		prs[i] = openHandOffPullRequest("acme/app", 100+i, "branch")
		_, err = order.CreatePullRequest(db, models.FactoryPullRequestParams{URL: prs[i].GetHTMLURL()})
		require.NoError(t, err)
	}
	// Provider identities must match even when repository casing differs.
	require.NoError(t, db.Model(&models.FactoryPullRequest{}).Where("factory_id = ?", factory.ID).Update("repository", "ACME/App").Error)
	fake := &importSearchGitHub{fakeFactoryGitHub: &fakeFactoryGitHub{}, t: t}
	original := newFactoryGitHubAPI
	newFactoryGitHubAPI = func(*gorm.DB, IntakeDependencies, *models.Factory) (factoryGitHubAPI, error) { return fake, nil }
	t.Cleanup(func() { newFactoryGitHubAPI = original })

	// Count only SQL in this request, including queries in serialization goroutines.
	type queryCountKey struct{}
	const callback = "test:pull_request_import_query_count"
	require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
		if count, ok := tx.Statement.Context.Value(queryCountKey{}).(*atomic.Int64); ok {
			count.Add(1)
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })
	search := func(prs []*github.PullRequest) (*pb.SearchFactoryPullRequestImportItemsResponse, int64) {
		t.Helper()
		fake.pullRequests = prs
		var count atomic.Int64
		ctx := context.WithValue(t.Context(), queryCountKey{}, &count)
		result, err := SearchFactoryPullRequestImportItems(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SearchFactoryPullRequestImportItemsRequest{FactoryId: factory.ID.String()})
		require.NoError(t, err)
		require.Len(t, result.Items, len(prs))
		return result, count.Load()
	}
	_, singleQueries := search(prs[:1])
	result, batchQueries := search(prs)
	t.Logf("Database queries: one task = %d, five tasks = %d", singleQueries, batchQueries)
	require.Positive(t, singleQueries)
	assert.Equal(t, singleQueries, batchQueries, "database queries must not grow with matching imported tasks")
	for i, item := range result.Items {
		assert.Equal(t, orders[i].ID.String(), item.GetExistingTask().GetId())
		assert.Equal(t, factory.WorkOrderKey(orders[i].Number), item.GetExistingTask().GetKey())
	}
	otherFactory := seedHandOffFactory(t, r, db)
	for i, scenario := range []struct {
		name     string
		factory  *models.Factory
		provider string
		url      string
	}{
		{"another factory", otherFactory, models.ProviderGitHub, "https://github.com/acme/app/pull/200"},
		{"another repository", factory, models.ProviderGitHub, "https://github.com/other/app/pull/201"},
		{"another provider", factory, models.ProviderBitbucket, "https://bitbucket.org/acme/app/pull-requests/202"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			order, err := scenario.factory.CreateWorkOrder(db, "Unrelated task", "", &r.User, nil, nil)
			require.NoError(t, err)
			_, err = order.CreatePullRequest(db, models.FactoryPullRequestParams{Provider: scenario.provider, URL: scenario.url})
			require.NoError(t, err)
			result, _ := search([]*github.PullRequest{openHandOffPullRequest("acme/app", 200+i, "branch")})
			assert.Nil(t, result.Items[0].ExistingTask)
		})
	}
}

func TestImportPullRequestFromRunContributor(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)
	factory := seedHandOffFactory(t, r, db)
	app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry}})
	require.NoError(t, err)
	source, trigger := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "PR opened", "opened")
	run, err := models.CreateCanvasRunInTransaction(db, source.ID, trigger, models.CanvasRunStateStarted, "")
	require.NoError(t, err)

	author := support.CreateUser(t, r, r.Organization.ID)
	assignee := support.CreateUser(t, r, r.Organization.ID)
	foreignOrg := support.CreateOrganization(t, r, r.User)
	outsider := support.CreateUser(t, r, foreignOrg.ID)
	link := func(account uuid.UUID, id, login string) {
		t.Helper()
		require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(account, models.ProviderGitHub, id, login, "", "")))
	}
	link(*author.AccountID, "101", "old-login")
	link(*assignee.AccountID, "102", "assignee")
	link(r.Account.ID, "103", "workspace-owner")
	link(*outsider.AccountID, "104", "outsider")
	for _, user := range []uuid.UUID{r.User, assignee.ID} {
		connection, err := models.CreateCodexConnection(db, r.Organization.ID, user, time.Now())
		require.NoError(t, err)
		require.NoError(t, db.Model(connection).Updates(map[string]any{
			"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("test-bundle"),
		}).Error)
	}

	renamed := &github.User{ID: github.Ptr(int64(101)), Login: github.Ptr("renamed")}
	bot := &github.User{ID: renamed.ID, Type: github.Ptr("Bot")}
	loginOnly := &github.User{ID: github.Ptr(int64(999)), Login: github.Ptr("old-login")}
	eligible := &github.User{ID: github.Ptr(int64(102))}
	workspaceOwner := &github.User{ID: github.Ptr(int64(103))}
	foreign := &github.User{ID: github.Ptr(int64(104))}
	defaultOwner := r.User.String()
	number := 100
	createdCount := 0
	importPR := func(t *testing.T, author *github.User, assignees []*github.User, host string, enabled bool, want []uuid.UUID, wantErr error) {
		t.Helper()
		number++
		pr := openHandOffPullRequest("acme/app", number, "branch")
		pr.User, pr.Assignees, pr.RequestedReviewers = author, assignees, []*github.User{eligible}
		useGitHub(t, pr)
		// The API URL stays on github.com even for the enterprise fixture.
		rawURL := strings.Replace(pr.GetHTMLURL(), "github.com", host, 1)
		order, created, err := ImportPullRequestFromRun(ctx, IntakeDependencies{}, factory, rawURL, line.ID, run.ID, enabled)
		if wantErr != nil {
			require.ErrorIs(t, err, wantErr)
			assert.Nil(t, order)
			assert.False(t, created)
			orders, err := factory.ListWorkOrders(db, models.ListFactoryWorkOrdersFilters{})
			require.NoError(t, err)
			assert.Len(t, orders, createdCount)
			return
		}
		require.NoError(t, err)
		require.True(t, created)
		createdCount++
		stored, err := factory.FindWorkOrder(db, order.ID)
		require.NoError(t, err)
		assert.ElementsMatch(t, want, stored.AssigneeIDs())
	}
	for _, tc := range []struct {
		name     string
		author   *github.User
		assigned []*github.User
		disabled bool
		want     []uuid.UUID
	}{
		{name: "renamed author before assignees", author: renamed, assigned: []*github.User{eligible}, want: []uuid.UUID{author.ID}},
		{name: "bot skipped", author: bot, assigned: []*github.User{eligible}, want: []uuid.UUID{assignee.ID}},
		{name: "first eligible assignee after invalid entries", author: loginOnly, assigned: []*github.User{nil, {}, loginOnly, bot, foreign, eligible, workspaceOwner}, want: []uuid.UUID{assignee.ID}},
		{name: "matching login does not count", author: loginOnly},
		{name: "outside organization", author: foreign},
		{name: "reviewer only"},
		{name: "option disabled", author: renamed, disabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			importPR(t, tc.author, tc.assigned, "github.com", !tc.disabled, tc.want, nil)
		})
	}

	subscription := true
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription, CodexDefaultOwnerID: &defaultOwner}))
	t.Run("ineligible author yields to assignee before default", func(t *testing.T) {
		importPR(t, renamed, []*github.User{eligible, workspaceOwner}, "github.com", true, []uuid.UUID{assignee.ID}, nil)
	})
	t.Run("no eligible participant uses default", func(t *testing.T) {
		importPR(t, renamed, nil, "github.com", true, []uuid.UUID{r.User}, nil)
	})
	t.Run("enterprise collision uses default", func(t *testing.T) {
		integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "github", support.RandomName("github"), map[string]any{"host": "acme.ghe.com"})
		require.NoError(t, err)
		id, empty := integration.ID.String(), ""
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &id}))
		t.Cleanup(func() {
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &empty}))
		})
		importPR(t, eligible, nil, "acme.ghe.com", true, []uuid.UUID{r.User}, nil)
	})
	t.Run("direct match preserves reserved and round robin turns", func(t *testing.T) {
		mode := models.FactoryCodexAssignmentModeRoundRobin
		members := []string{r.User.String(), assignee.ID.String()}
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexAssignmentMode: &mode, CodexAssignmentMemberIDs: &members}))
		reserved, err := models.RequireSubscriptionRunOwner(db, factory.OrganizationID, factory.ID, run.ID)
		require.NoError(t, err)
		require.Equal(t, r.User, reserved)
		importPR(t, eligible, nil, "github.com", true, []uuid.UUID{assignee.ID}, nil)
		importPR(t, nil, nil, "github.com", true, []uuid.UUID{r.User}, nil)
		importPR(t, nil, nil, "github.com", true, []uuid.UUID{assignee.ID}, nil)
	})
	t.Run("fallback preserves missing default error", func(t *testing.T) {
		empty := ""
		require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexAssignmentMode: &empty, CodexDefaultOwnerID: &empty}))
		importPR(t, nil, nil, "github.com", true, nil, models.ErrSubscriptionOwnerRequired)
	})
	t.Run("candidate query failure rolls back import", func(t *testing.T) {
		const callback = "test:import_owner_query_failure"
		lookupErr := errors.New("cannot load linked accounts")
		require.NoError(t, db.Callback().Row().Before("gorm:row").Register(callback, func(tx *gorm.DB) {
			if strings.Contains(tx.Statement.SQL.String(), "account_linked_accounts") {
				_ = tx.AddError(lookupErr)
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.Callback().Row().Remove(callback)) })
		importPR(t, eligible, nil, "github.com", true, nil, lookupErr)
	})
	t.Run("provider failure leaves no task", func(t *testing.T) {
		fetchErr := errors.New("cannot load GitHub pull request")
		stubFactoryGitHub(t, &fakeFactoryGitHub{getPullErr: fetchErr})
		before, err := factory.ListWorkOrders(db, models.ListFactoryWorkOrdersFilters{})
		require.NoError(t, err)
		order, created, err := ImportPullRequestFromRun(ctx, IntakeDependencies{}, factory, "https://github.com/acme/app/pull/999", line.ID, run.ID, true)
		require.ErrorIs(t, err, fetchErr)
		assert.Nil(t, order)
		assert.False(t, created)
		after, err := factory.ListWorkOrders(db, models.ListFactoryWorkOrdersFilters{})
		require.NoError(t, err)
		assert.Len(t, after, len(before))
	})
}

func TestImportFactoryPullRequestConcurrent(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)
	factory := seedHandOffFactory(t, r, db)
	app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry}})
	require.NoError(t, err)
	source, trigger := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "PR opened", "opened")
	run, err := models.CreateCanvasRunInTransaction(db, source.ID, trigger, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	arrivals := make(chan struct{}, 2)
	release := make(chan struct{})
	pr := openHandOffPullRequest("acme/app", 42, "branch")
	pr.User = &github.User{ID: github.Ptr(int64(101))}
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(r.Account.ID, models.ProviderGitHub, "101", "contributor", "", "")))
	fake := &concurrentImportGitHub{fakeFactoryGitHub: &fakeFactoryGitHub{pullRequest: pr}, arrivals: arrivals, release: release}
	original := newFactoryGitHubAPI
	newFactoryGitHubAPI = func(*gorm.DB, IntakeDependencies, *models.Factory) (factoryGitHubAPI, error) { return fake, nil }
	t.Cleanup(func() { newFactoryGitHubAPI = original })
	req := &pb.ImportFactoryPullRequestRequest{FactoryId: factory.ID.String(), LineId: line.ID.String(), PullRequestUrl: "https://github.com/acme/app/pull/42"}
	type outcome struct {
		order   *models.FactoryWorkOrder
		created bool
		err     error
	}
	outcomes := make(chan outcome, 2)
	for range 2 {
		go func() {
			order, created, err := ImportPullRequestFromRun(ctx, IntakeDependencies{}, factory, req.PullRequestUrl, line.ID, run.ID, true)
			outcomes <- outcome{order, created, err}
		}()
	}
	for range 2 {
		select {
		case <-arrivals:
		case <-time.After(10 * time.Second):
			t.Fatal("concurrent imports did not reach provider lookup")
		}
	}
	close(release)
	first, second := <-outcomes, <-outcomes
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	assert.Equal(t, first.order.ID, second.order.ID)
	assert.NotEqual(t, first.created, second.created)
	assert.Equal(t, &run.ID, first.order.SourceRunID)
	assert.Nil(t, first.order.CreatedByID)
	stage, err := models.WorkOrderBoardColumn(db, first.order)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasColumnKeyVerify, stage)
	prs, err := models.ListPullRequestsByWorkOrderIDs(db, []uuid.UUID{first.order.ID})
	require.NoError(t, err)
	require.Len(t, prs[first.order.ID], 1)
	artifacts, err := first.order.ListArtifacts(db)
	require.NoError(t, err)
	assert.True(t, hasBranchArtifact(artifacts, "branch", "acme/app"))
	orders, err := factory.ListWorkOrders(db, models.ListFactoryWorkOrdersFilters{})
	require.NoError(t, err)
	assert.Len(t, orders, 1)
	assert.Equal(t, []uuid.UUID{r.User}, first.order.AssigneeIDs())
	assert.Equal(t, first.order.AssigneeIDs(), second.order.AssigneeIDs())
	newFactoryGitHubAPI = func(*gorm.DB, IntakeDependencies, *models.Factory) (factoryGitHubAPI, error) {
		return nil, errors.New("re-import must not fetch the pull request")
	}
	duplicate, created, err := ImportPullRequestFromRun(ctx, IntakeDependencies{}, factory, req.PullRequestUrl, line.ID, run.ID, true)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, first.order.ID, duplicate.ID)
	assert.Equal(t, []uuid.UUID{r.User}, duplicate.AssigneeIDs())
	duplicateStage, err := models.WorkOrderBoardColumn(db, duplicate)
	require.NoError(t, err)
	assert.Equal(t, stage, duplicateStage)
	_, err = first.order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultArchived})
	require.NoError(t, err)
	archivedStage, err := models.WorkOrderBoardColumn(db, first.order)
	require.NoError(t, err)
	archived, created, err := ImportPullRequestFromRun(ctx, IntakeDependencies{}, factory, req.PullRequestUrl, line.ID, run.ID, true)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, first.order.ID, archived.ID)
	assert.True(t, archived.IsArchived())
	assert.Equal(t, []uuid.UUID{r.User}, archived.AssigneeIDs())
	stage, err = models.WorkOrderBoardColumn(db, archived)
	require.NoError(t, err)
	assert.Equal(t, archivedStage, stage)
}

type concurrentImportGitHub struct {
	*fakeFactoryGitHub
	arrivals chan struct{}
	release  chan struct{}
}

func (f *concurrentImportGitHub) GetPullRequest(ctx context.Context, repository string, number int) (*github.PullRequest, *github.Response, error) {
	f.arrivals <- struct{}{}
	select {
	case <-f.release:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	return f.fakeFactoryGitHub.GetPullRequest(ctx, repository, number)
}

func TestPullRequestImportRequiresConnections(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	db := database.DB(ctx)
	factory := seedHandOffFactory(t, r, db)
	search := &pb.SearchFactoryPullRequestImportItemsRequest{FactoryId: factory.ID.String()}
	request := &pb.ImportFactoryPullRequestRequest{FactoryId: factory.ID.String(), LineId: uuid.NewString(), PullRequestUrl: "https://github.com/acme/app/pull/42"}
	_, err := SearchFactoryPullRequestImportItems(ctx, IntakeDependencies{}, r.Organization.ID.String(), search)
	require.ErrorIs(t, err, errFactoryGitHubNotConnected)
	_, err = ImportFactoryPullRequest(ctx, IntakeDependencies{}, r.Organization.ID.String(), request)
	require.ErrorIs(t, err, errFactoryGitHubNotConnected)
	useGitHub(t, openHandOffPullRequest("acme/app", 42, "branch"))
	subscription := true
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))
	_, err = ImportFactoryPullRequest(ctx, IntakeDependencies{}, r.Organization.ID.String(), request)
	require.Equal(t, codes.FailedPrecondition, status.Code(err))
	require.Equal(t, "CODEX_CONNECTION_REQUIRED", status.Convert(err).Details()[0].(*errdetails.ErrorInfo).Reason)
	orders, err := factory.ListWorkOrders(db, models.ListFactoryWorkOrdersFilters{})
	require.NoError(t, err)
	assert.Empty(t, orders)
}

func TestPullRequestImportBitbucket(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)
	factory := seedBitbucketHandOffFactory(t, r, db)
	app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "implement", "start")
	line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry}})
	require.NoError(t, err)
	body := `{"id":42,"title":"Current title","description":"Current body","state":"OPEN","draft":true,"links":{"html":{"href":"https://bitbucket.org/acme/app/pull-requests/42"}},"source":{"branch":{"name":"feature"},"repository":{"full_name":"contributor/app"}},"destination":{"repository":{"full_name":"acme/app"}}}`
	for _, query := range []string{"", `fix " OR state="MERGED`, "42", "#42", "https://bitbucket.org/acme/app/pull-requests/42"} {
		t.Run(query, func(t *testing.T) {
			httpCtx := stubBitbucketMergeAPI(t, map[string][]*http.Response{
				"/2.0/repositories/acme/app/pullrequests":    {okBitbucketResponse(`{"values":[` + body + `]}`)},
				"/2.0/repositories/acme/app/pullrequests/42": {okBitbucketResponse(body)},
			})
			result, err := SearchFactoryPullRequestImportItems(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.SearchFactoryPullRequestImportItemsRequest{FactoryId: factory.ID.String(), Query: query})
			require.NoError(t, err)
			require.Len(t, result.Items, 1)
			assert.True(t, result.Items[0].Draft)
			assert.Equal(t, "Current body", result.Items[0].Description)
			if strings.HasPrefix(query, "fix") {
				require.Len(t, httpCtx.Requests, 1)
				assert.Equal(t, `title ~ "fix \" OR state=\"MERGED"`, httpCtx.Requests[0].URL.Query().Get("q"))
				assert.Equal(t, "OPEN", httpCtx.Requests[0].URL.Query().Get("state"))
			}
		})
	}
	stubBitbucketMergeAPI(t, map[string][]*http.Response{"/2.0/repositories/acme/app/pullrequests/42": {okBitbucketResponse(body)}})
	run, err := models.CreateCanvasRunInTransaction(db, app.ID, entry, models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	imported, created, err := ImportPullRequestFromRun(ctx, IntakeDependencies{}, factory, "https://bitbucket.org/acme/app/pull-requests/42", line.ID, run.ID, true)
	require.NoError(t, err)
	assert.True(t, created)
	order, err := factory.FindWorkOrder(db, imported.ID)
	require.NoError(t, err)
	assert.Equal(t, "Current title", order.Title)
	assert.Equal(t, "Current body", order.Description)
	assert.Empty(t, order.AssigneeIDs())
	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	assert.True(t, hasBranchArtifact(artifacts, "feature", "contributor/app"))
}

// Imported Bitbucket PRs have no new provider event to start Merge confidence.
func TestBitbucketImportStartsMergeConfidence(t *testing.T) {
	for _, scenario := range []string{"open", "retry", "draft", "closed", "missing revision", "legacy webhook", "keyed legacy webhook"} {
		t.Run(scenario, func(t *testing.T) {
			r := support.Setup(t)
			ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
			db := database.DB(ctx)
			factory := seedBitbucketHandOffFactory(t, r, db)
			app, entry := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "implement", "start")
			line, err := factory.CreateLine(db, "ship", []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entry}})
			require.NoError(t, err)
			canvas := createMergeConfidenceStartupCanvas(t, r, factory, "acme/app")
			// A same-repository GitHub automation must not receive this import.
			githubCanvas := createMergeConfidenceStartupCanvas(t, r, factory, "acme/app")
			otherRepository := createMergeConfidenceStartupCanvas(t, r, factory, "other/app")
			for _, bitbucketCanvas := range []*models.Canvas{canvas, otherRepository} {
				version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, bitbucketCanvas)
				require.NoError(t, err)
				version.Nodes[0].Ref.Trigger.Name = "bitbucket.onPullRequest"
				require.NoError(t, db.Save(version).Error)
				require.NoError(t, db.Model(&models.CanvasNode{}).Where("workflow_id = ?", bitbucketCanvas.ID).
					Update("ref", datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "bitbucket.onPullRequest"}})).Error)
			}
			body := `{"id":42,"title":"Review refunds","description":"Fix refunds","state":"OPEN","author":{"nickname":"contributor"},"links":{"html":{"href":"https://bitbucket.org/acme/app/pull-requests/42"}},"source":{"branch":{"name":"feature"},"commit":{"hash":"abc123"},"repository":{"full_name":"contributor/app"}},"destination":{"branch":{"name":"main"},"repository":{"full_name":"acme/app"}}}`
			updatedAt := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
			body = strings.Replace(body, `"state":"OPEN"`, `"state":"OPEN","updated_on":"`+updatedAt.Format(time.RFC3339)+`"`, 1)
			current := strings.ReplaceAll(body, "abc123", "def456")
			startup := okBitbucketResponse(current)
			switch scenario {
			case "retry":
				startup = &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}
			case "draft":
				startup = okBitbucketResponse(strings.Replace(current, `"state":"OPEN"`, `"state":"OPEN","draft":true`, 1))
			case "closed":
				startup = okBitbucketResponse(strings.Replace(current, `"state":"OPEN"`, `"state":"MERGED"`, 1))
			case "missing revision":
				startup = okBitbucketResponse(strings.ReplaceAll(current, "def456", ""))
			}
			stubBitbucketMergeAPI(t, map[string][]*http.Response{
				"/2.0/repositories/acme/app/pullrequests/42": {okBitbucketResponse(body), startup, okBitbucketResponse(current)},
			})
			req := &pb.ImportFactoryPullRequestRequest{FactoryId: factory.ID.String(), LineId: line.ID.String(), PullRequestUrl: "https://bitbucket.org/acme/app/pull-requests/42"}
			result, err := ImportFactoryPullRequest(ctx, IntakeDependencies{}, r.Organization.ID.String(), req)
			require.NoError(t, err)
			require.True(t, result.Created)
			pr, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{Provider: "bitbucket", Repository: "acme/app", Number: 42})
			require.NoError(t, err)
			if scenario == "retry" || scenario == "missing revision" {
				assert.Zero(t, countCanvasEvents(t, canvas.ID))
				requests, err := models.ListPullRequestChecksStartRequests(db, pr.ID)
				require.NoError(t, err)
				require.Len(t, requests, 1, "a failed initial start must remain recoverable")
				require.NoError(t, requests[0].Reschedule(db, time.Now().Add(-time.Second)))
				events, err := ProcessPullRequestChecksStartRequest(ctx, IntakeDependencies{}, requests[0].ID)
				require.NoError(t, err)
				require.Len(t, events, 1)
			}
			assert.Zero(t, countCanvasEvents(t, githubCanvas.ID))
			assert.Zero(t, countCanvasEvents(t, otherRepository.ID))
			if scenario == "draft" || scenario == "closed" {
				assert.Zero(t, countCanvasEvents(t, canvas.ID))
				requests, err := models.ListPullRequestChecksStartRequests(db, pr.ID)
				require.NoError(t, err)
				assert.Empty(t, requests)
				return
			}
			var events []models.CanvasEvent
			require.NoError(t, db.Where("workflow_id = ?", canvas.ID).Find(&events).Error)
			require.Len(t, events, 1)
			payload := models.RootEventSourcePayload(events[0].Data.Data()).(map[string]any)
			assert.Equal(t, result.Order.GetId(), payload["workOrder"].(map[string]any)["id"])
			view := payload["pull_request"].(map[string]any)
			assert.Equal(t, "def456", view["head"].(map[string]any)["sha"])
			assert.Equal(t, "main", view["base"].(map[string]any)["ref"])
			assert.Equal(t, "contributor", view["user"].(map[string]any)["login"])
			source := payload["pullrequest"].(map[string]any)["source"].(map[string]any)
			assert.Equal(t, "contributor/app", source["repository"].(map[string]any)["full_name"])
			if scenario == "legacy webhook" || scenario == "keyed legacy webhook" {
				// Older events keep the timestamp only in pullrequest.updated_on.
				delete(view, "updated_at")
				if scenario == "legacy webhook" {
					events[0].DedupKey = nil
				}
				events[0].State = models.CanvasEventStateRouted
				require.NoError(t, db.Save(&events[0]).Error)
				require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", events[0].RunID).
					Update("state", models.CanvasRunStateFinished).Error)
			}
			// Delayed provider delivery and repeated import must not start a second run.
			node, err := models.FindCanvasNode(db, canvas.ID, "renamed-pr-trigger")
			require.NoError(t, err)
			emitWebhook := func(action, snapshot string) {
				t.Helper()
				webhook, err := json.Marshal(map[string]any{"pullrequest": json.RawMessage(snapshot), "repository": map[string]any{"full_name": "acme/app"}})
				require.NoError(t, err)
				mac := hmac.New(sha256.New, []byte("test-secret"))
				mac.Write(webhook)
				code, _, err := (&bitbucket.OnPullRequest{}).HandleWebhook(core.WebhookRequestContext{
					NodeID: node.NodeID, Body: webhook, Headers: http.Header{"X-Event-Key": {"pullrequest:" + action}, "X-Hub-Signature": {"sha256=" + fmt.Sprintf("%x", mac.Sum(nil))}},
					Configuration: bitbucket.OnPullRequestConfiguration{Repository: "acme/app", Actions: []string{"created", "updated"}, OnlyFactoryPullRequests: true},
					Webhook:       &testcontexts.NodeWebhookContext{Secret: "test-secret"},
					Events:        contexts.NewEventContext(db, node, nil, nil), Factory: contexts.NewFactoryContext(db, canvas, nil),
				})
				require.NoError(t, err)
				assert.Equal(t, http.StatusOK, code)
			}
			emitWebhook("created", current)
			again, err := ImportFactoryPullRequest(ctx, IntakeDependencies{}, r.Organization.ID.String(), req)
			require.NoError(t, err)
			assert.False(t, again.Created)
			assert.EqualValues(t, 1, countCanvasEvents(t, canvas.ID))
			if scenario == "open" || scenario == "legacy webhook" || scenario == "keyed legacy webhook" {
				// Merge confidence publication edits the description and Bitbucket
				// sends an update. An update at the same head must not start a loop.
				updated := strings.Replace(current, updatedAt.Format(time.RFC3339), updatedAt.Add(time.Minute).Format(time.RFC3339), 1)
				updated = strings.Replace(updated, "Review refunds", "Review updated refunds", 1)
				emitWebhook("updated", updated)
				assert.EqualValues(t, 1, countCanvasEvents(t, canvas.ID))
				emitWebhook("updated", current)
				assert.EqualValues(t, 1, countCanvasEvents(t, canvas.ID), "an older snapshot must remain a duplicate")
				newHead := strings.ReplaceAll(updated, "def456", "fedcba")
				emitWebhook("updated", newHead)
				assert.EqualValues(t, 2, countCanvasEvents(t, canvas.ID))
				emitWebhook("updated", newHead)
				assert.EqualValues(t, 2, countCanvasEvents(t, canvas.ID))
			}
		})
	}
}

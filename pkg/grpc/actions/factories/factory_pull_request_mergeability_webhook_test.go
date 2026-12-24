package factories

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	"github.com/getsentry/sentry-go"
	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestGitHubMergeabilityWebhookRef(t *testing.T) {
	t.Run("reads a pull request synchronize event", func(t *testing.T) {
		repository, numbers, sha := githubMergeabilityWebhookRef("pull_request", []byte(`{
			"action": "synchronize",
			"repository": {"full_name": "acme/app"},
			"pull_request": {"number": 42, "head": {"sha": "abc123"}}
		}`))
		assert.Equal(t, "acme/app", repository)
		assert.Equal(t, []int64{42}, numbers)
		assert.Equal(t, "abc123", sha)
	})

	t.Run("reads a completed check run", func(t *testing.T) {
		repository, numbers, sha := githubMergeabilityWebhookRef("check_run", []byte(`{
			"repository": {"full_name": "acme/app"},
			"check_run": {
				"head_sha": "def456",
				"pull_requests": [{"number": 7}, {"number": 7}]
			}
		}`))
		assert.Equal(t, "acme/app", repository)
		assert.Equal(t, []int64{7}, numbers)
		assert.Equal(t, "def456", sha)
	})

	t.Run("reads a commit status", func(t *testing.T) {
		repository, numbers, sha := githubMergeabilityWebhookRef("status", []byte(`{
			"sha": "fff999",
			"repository": {"full_name": "acme/app"}
		}`))
		assert.Equal(t, "acme/app", repository)
		assert.Empty(t, numbers)
		assert.Equal(t, "fff999", sha)
	})

	t.Run("ignores unrelated events", func(t *testing.T) {
		repository, numbers, sha := githubMergeabilityWebhookRef("issues", []byte(`{"repository":{"full_name":"acme/app"}}`))
		assert.Equal(t, "", repository)
		assert.Nil(t, numbers)
		assert.Equal(t, "", sha)
	})
}

func TestIsGitHubFactoryMergeabilityEvent(t *testing.T) {
	assert.True(t, IsGitHubFactoryMergeabilityEvent("check_run"))
	assert.True(t, IsGitHubFactoryMergeabilityEvent("ping"))
	assert.True(t, IsGitHubFactoryMergeabilityEvent("PULL_REQUEST"))
	assert.False(t, IsGitHubFactoryMergeabilityEvent("issues"))
	assert.False(t, IsGitHubFactoryMergeabilityEvent(""))
}

func TestEnsureGitHubFactoryMergeabilityWebhook(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	integration, err := models.CreateIntegration(
		uuid.New(),
		r.Organization.ID,
		"github",
		support.RandomName("github"),
		map[string]any{},
	)
	require.NoError(t, err)
	require.NoError(t, db.Model(integration).Update("state", models.IntegrationStateReady).Error)

	require.NoError(t, ensureGitHubFactoryMergeabilityWebhook(t.Context(), db, r.Encryptor, integration, "acme/app"))

	webhooks, err := models.ListIntegrationWebhooks(db, integration.ID)
	require.NoError(t, err)
	require.Len(t, webhooks, 1)
	assert.Equal(t, models.WebhookStatePending, webhooks[0].State)
	assert.True(t, isFactoryMergeabilityWebhook(webhooks[0].Configuration.Data()))
	assert.Equal(t, "acme/app", factoryMergeabilityWebhookRepository(webhooks[0].Configuration.Data()))

	firstID := webhooks[0].ID
	require.NoError(t, ensureGitHubFactoryMergeabilityWebhook(t.Context(), db, r.Encryptor, integration, "acme/app"))
	webhooks, err = models.ListIntegrationWebhooks(db, integration.ID)
	require.NoError(t, err)
	require.Len(t, webhooks, 1)
	assert.Equal(t, firstID, webhooks[0].ID)

	require.NoError(t, db.Model(&webhooks[0]).Update("state", models.WebhookStateFailed).Error)
	require.NoError(t, ensureGitHubFactoryMergeabilityWebhook(t.Context(), db, r.Encryptor, integration, "acme/app"))
	webhooks, err = models.ListIntegrationWebhooks(db, integration.ID)
	require.NoError(t, err)
	require.Len(t, webhooks, 1)
	assert.Equal(t, firstID, webhooks[0].ID)
	assert.Equal(t, models.WebhookStatePending, webhooks[0].State)
	assert.Equal(t, "acme/app", factoryMergeabilityWebhookRepository(webhooks[0].Configuration.Data()))

	require.NoError(t, ensureGitHubFactoryMergeabilityWebhook(t.Context(), db, r.Encryptor, integration, "acme/other"))
	webhooks, err = models.ListIntegrationWebhooks(db, integration.ID)
	require.NoError(t, err)
	require.Len(t, webhooks, 2)
	repositories := map[string]struct{}{}
	for _, hook := range webhooks {
		assert.True(t, isFactoryMergeabilityWebhook(hook.Configuration.Data()))
		repositories[factoryMergeabilityWebhookRepository(hook.Configuration.Data())] = struct{}{}
	}
	assert.Equal(t, map[string]struct{}{"acme/app": {}, "acme/other": {}}, repositories)
}

func TestVerifyGitHubFactoryMergeabilitySignature(t *testing.T) {
	r := support.Setup(t)
	webhookID := uuid.New()
	secret := []byte("webhook-secret")
	encrypted, err := r.Encryptor.Encrypt(t.Context(), secret, []byte(webhookID.String()))
	require.NoError(t, err)
	webhook := &models.Webhook{ID: webhookID, Secret: encrypted}
	body := []byte(`{"ok":true}`)

	t.Run("accepts a matching GitHub signature", func(t *testing.T) {
		headers := http.Header{}
		headers.Set("X-Hub-Signature-256", "sha256="+crypto.Sign(secret, body))
		code, err := VerifyGitHubFactoryMergeabilitySignature(t.Context(), r.Encryptor, webhook, headers, body)
		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, code)
	})

	t.Run("rejects a missing signature", func(t *testing.T) {
		code, err := VerifyGitHubFactoryMergeabilitySignature(t.Context(), r.Encryptor, webhook, http.Header{}, body)
		require.Error(t, err)
		assert.Equal(t, http.StatusForbidden, code)
	})

	t.Run("rejects a mismatched signature", func(t *testing.T) {
		headers := http.Header{}
		headers.Set("X-Hub-Signature-256", "sha256=deadbeef")
		code, err := VerifyGitHubFactoryMergeabilitySignature(t.Context(), r.Encryptor, webhook, headers, body)
		require.Error(t, err)
		assert.Equal(t, http.StatusForbidden, code)
	})
}

func TestRefreshFactoryPullRequestMergeabilityPreservesNewerHead(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, pullRequest := createOpenGitHubFactoryPullRequest(t, db, r, "acme/app", 96)
	require.Nil(t, pullRequest.CurrentRevisionID)
	require.NoError(t, pullRequest.SetMergeability(db, models.FactoryPullRequestMergeabilitySnapshot{
		Mergeable: true, HeadSHA: "initial-head", AllowedMethods: "SQUASH",
	}))
	older := mergeableGitHubPullRequest("older-head")
	older.State = github.Ptr("open")
	older.UpdatedAt = &github.Timestamp{Time: time.Now().UTC().Truncate(time.Second)}
	older.Mergeable = github.Ptr(false)
	older.MergeableState = github.Ptr("dirty")
	api := &delayedPullRequestGitHub{
		factoryGitHubAPI: mergeableFactoryGitHub("newer-head"),
		older:            older,
		started:          make(chan struct{}),
		release:          make(chan struct{}),
	}
	stubFactoryGitHub(t, api)
	original := publishFactoryWorkOrderUpdated
	publishFactoryWorkOrderUpdated = func(string, string, string) error { return nil }
	t.Cleanup(func() { publishFactoryWorkOrderUpdated = original })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	finished := make(chan struct{})
	var refreshErr error
	go func() {
		defer close(finished)
		refreshErr = refreshFactoryPullRequestMergeability(ctx, db, IntakeDependencies{}, factory, pullRequest)
	}()
	t.Cleanup(func() { cancel(); <-finished })
	select {
	case <-api.started:
	case <-ctx.Done():
		t.Fatal("older refresh did not start")
	}
	newer, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
	require.NoError(t, err)
	require.NoError(t, refreshFactoryPullRequestMergeability(ctx, db, IntakeDependencies{}, factory, newer))
	close(api.release)
	select {
	case <-finished:
		require.NoError(t, refreshErr)
	case <-ctx.Done():
		t.Fatal("older refresh did not finish")
	}
	stored, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
	require.NoError(t, err)
	assert.Equal(t, "newer-head", stored.MergeableHeadSHA)
	assert.True(t, stored.Mergeable)
	assert.Empty(t, stored.MergeBlockedReason)
}

type delayedPullRequestGitHub struct {
	factoryGitHubAPI
	once    sync.Once
	older   *github.PullRequest
	started chan struct{}
	release chan struct{}
}

func (f *delayedPullRequestGitHub) GetPullRequest(ctx context.Context, repository string, number int) (*github.PullRequest, *github.Response, error) {
	delayed := false
	f.once.Do(func() { delayed = true })
	if !delayed {
		return f.factoryGitHubAPI.GetPullRequest(ctx, repository, number)
	}
	close(f.started)
	select {
	case <-f.release:
		return f.older, nil, nil
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

func TestRefreshFactoryPullRequestMergeabilityReportsUnavailable(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factory, pullRequest := createOpenGitHubFactoryPullRequest(t, db, r, "acme/app", 96)
	const headSHA = "abc123def456"
	require.NoError(t, pullRequest.SetMergeability(db, models.FactoryPullRequestMergeabilitySnapshot{
		Mergeable:      true,
		HeadSHA:        headSHA,
		AllowedMethods: "SQUASH",
	}))
	pullRequest, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
	require.NoError(t, err)
	stubFactoryGitHub(t, &fakeFactoryGitHub{
		getPullErr: &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusBadGateway}},
	})

	err = refreshFactoryPullRequestMergeability(t.Context(), db, IntakeDependencies{}, factory, pullRequest)
	require.ErrorIs(t, err, errFactoryPullRequestMergeabilityUnavailable)

	stored, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
	require.NoError(t, err)
	assert.True(t, stored.Mergeable)
	assert.Empty(t, stored.MergeBlockedReason)
	assert.Equal(t, headSHA, stored.MergeableHeadSHA)
}

func TestRefreshFactoryPullRequestMergeabilitySkipsTemporarySentryReport(t *testing.T) {
	for _, test := range []struct {
		name       string
		err        error
		wantReport bool
	}{
		{
			name: "bad gateway",
			err:  &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusBadGateway}},
		},
		{
			name:       "forbidden",
			err:        &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusForbidden}},
			wantReport: true,
		},
		{
			name:       "installation forbidden",
			err:        fmt.Errorf("refresh token: %w", &ghinstallation.HTTPError{Response: &http.Response{StatusCode: http.StatusForbidden}}),
			wantReport: true,
		},
		{
			name: "wrapped primary rate limit",
			err:  fmt.Errorf("lookup: %w", &github.RateLimitError{Response: githubRateLimitedResponse(), Message: "rate limit exceeded"}),
		},
		{
			name: "wrapped secondary rate limit",
			err:  fmt.Errorf("lookup: %w", &github.AbuseRateLimitError{Response: githubRateLimitedResponse(), Message: "secondary rate limit"}),
		},
		{
			name: "GitHub too many requests",
			err:  fmt.Errorf("lookup: %w", &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusTooManyRequests}}),
		},
		{
			name: "GitHub forbidden with retry after",
			err: fmt.Errorf("lookup: %w", &github.ErrorResponse{Response: &http.Response{
				StatusCode: http.StatusForbidden, Header: http.Header{"Retry-After": {"60"}},
			}}),
		},
		{
			name: "GitHub forbidden with exhausted quota",
			err: fmt.Errorf("lookup: %w", &github.ErrorResponse{Response: &http.Response{
				StatusCode: http.StatusForbidden, Header: http.Header{"X-Ratelimit-Remaining": {"0"}},
			}}),
		},
		{
			name: "installation too many requests",
			err:  fmt.Errorf("refresh token: %w", &ghinstallation.HTTPError{Response: &http.Response{StatusCode: http.StatusTooManyRequests}}),
		},
		{
			name: "installation forbidden with retry after",
			err: fmt.Errorf("refresh token: %w", &ghinstallation.HTTPError{Response: &http.Response{
				StatusCode: http.StatusForbidden, Header: http.Header{"Retry-After": {"60"}},
			}}),
		},
		{
			name: "installation forbidden with exhausted quota",
			err: fmt.Errorf("refresh token: %w", &ghinstallation.HTTPError{Response: &http.Response{
				StatusCode: http.StatusForbidden, Header: http.Header{"X-Ratelimit-Remaining": {"0"}},
			}}),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.Conn()
			factory, pullRequest := createOpenGitHubFactoryPullRequest(t, db, r, "acme/app", 96)
			const headSHA = "abc123def456"
			require.NoError(t, pullRequest.SetMergeability(db, models.FactoryPullRequestMergeabilitySnapshot{
				Mergeable:      true,
				HeadSHA:        headSHA,
				AllowedMethods: "SQUASH",
			}))
			pullRequest, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
			require.NoError(t, err)
			stubFactoryGitHub(t, &fakeFactoryGitHub{getPullErr: test.err})
			hook := captureGlobalLogEntries(t)
			transport := bindFactoryMergeabilitySentryHub(t)

			err = refreshFactoryPullRequestMergeability(t.Context(), db, IntakeDependencies{}, factory, pullRequest)
			require.ErrorIs(t, err, errFactoryPullRequestMergeabilityUnavailable)

			stored, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
			require.NoError(t, err)
			assert.True(t, stored.Mergeable)
			assert.Empty(t, stored.MergeBlockedReason)
			assert.Equal(t, headSHA, stored.MergeableHeadSHA)
			requireFactoryMergeabilityLookupWarning(t, hook, factory.ID.String(), pullRequest.ID.String(), pullRequest.Repository)

			events := transport.Events()
			if !test.wantReport {
				assert.Empty(t, events)
				return
			}
			require.Len(t, events, 1)
			assert.Equal(t, factory.ID.String(), events[0].Tags["factory_id"])
			assert.Equal(t, pullRequest.ID.String(), events[0].Tags["pull_request_id"])
			assert.Equal(t, pullRequest.Repository, events[0].Tags["repository"])
		})
	}
}

func TestRefreshFactoryPullRequestMergeabilityFromGitHubEventRetriesUnavailableLookup(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factory, pullRequest := createOpenGitHubFactoryPullRequest(t, db, r, "acme/app", 97)
	const headSHA = "abc123def456"
	require.NoError(t, pullRequest.SetMergeability(db, models.FactoryPullRequestMergeabilitySnapshot{
		Mergeable:      true,
		HeadSHA:        headSHA,
		AllowedMethods: "SQUASH,MERGE,REBASE",
	}))
	integration, err := models.CreateIntegration(
		uuid.New(),
		r.Organization.ID,
		"github",
		support.RandomName("github"),
		map[string]any{},
	)
	require.NoError(t, err)

	combined, _ := successChecks()
	githubAPI := &failingThenReadyGitHub{
		factoryGitHubAPI: &fakeFactoryGitHub{
			pullRequest: mergeableGitHubPullRequest(headSHA),
			combined:    combined,
			checkRuns: &github.ListCheckRunsResults{CheckRuns: []*github.CheckRun{{
				Status:     github.Ptr("completed"),
				Conclusion: github.Ptr("failure"),
			}}},
			repository: allMethodsRepository(),
		},
		failures: 1,
		err:      &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusBadGateway}},
	}
	stubFactoryGitHub(t, githubAPI)
	original := publishFactoryWorkOrderUpdated
	publishFactoryWorkOrderUpdated = func(string, string, string) error { return nil }
	t.Cleanup(func() { publishFactoryWorkOrderUpdated = original })

	RefreshFactoryPullRequestMergeabilityFromGitHubEvent(
		t.Context(),
		IntakeDependencies{},
		&models.Webhook{AppInstallationID: &integration.ID},
		"check_run",
		[]byte(`{
			"repository": {"full_name": "acme/app"},
			"check_run": {"head_sha": "abc123def456", "pull_requests": [{"number": 97}]}
		}`),
	)

	stored, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
	require.NoError(t, err)
	assert.False(t, stored.Mergeable)
	assert.Equal(t, "CHECK_FAILED", stored.MergeBlockedReason)
	assert.Equal(t, "A check failed.", stored.MergeBlockedMessage)
	assert.Greater(t, githubAPI.calls, 1)
}

func TestRefreshFactoryPullRequestMergeabilityWithRetryStopsWhenLookupCannotClear(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
	}{
		{
			name: "forbidden",
			err:  &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusForbidden}},
		},
		{
			name: "installation unauthorized",
			err:  &ghinstallation.HTTPError{Response: &http.Response{StatusCode: http.StatusUnauthorized}},
		},
		{
			name: "primary rate limit",
			err:  &github.RateLimitError{Response: githubRateLimitedResponse(), Message: "rate limit exceeded"},
		},
		{
			name: "secondary rate limit",
			err:  &github.AbuseRateLimitError{Response: githubRateLimitedResponse(), Message: "secondary rate limit"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.Conn()
			factory, pullRequest := createOpenGitHubFactoryPullRequest(t, db, r, "acme/app", 98)
			githubAPI := &failingThenReadyGitHub{
				factoryGitHubAPI: &fakeFactoryGitHub{},
				failures:         factoryMergeabilityRefreshAttempts,
				err:              test.err,
			}
			stubFactoryGitHub(t, githubAPI)

			err := refreshFactoryPullRequestMergeabilityWithRetry(
				t.Context(),
				db,
				IntakeDependencies{},
				factory,
				pullRequest,
			)
			require.ErrorIs(t, err, errFactoryPullRequestMergeabilityUnavailable)
			assert.NotErrorIs(t, err, errFactoryPullRequestMergeabilityTemporary)
			assert.Equal(t, 1, githubAPI.calls)
		})
	}
}

type failingThenReadyGitHub struct {
	factoryGitHubAPI
	failures int
	calls    int
	err      error
}

func (f *failingThenReadyGitHub) GetPullRequest(ctx context.Context, repository string, number int) (*github.PullRequest, *github.Response, error) {
	f.calls++
	if f.calls <= f.failures {
		return nil, nil, f.err
	}
	return f.factoryGitHubAPI.GetPullRequest(ctx, repository, number)
}

func TestRefreshFactoryPullRequestMergeabilityAtRecordTime(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factory, pullRequest := createOpenGitHubFactoryPullRequest(t, db, r, "acme/other", 91)
	integration, err := models.CreateIntegration(
		uuid.New(),
		r.Organization.ID,
		"github",
		support.RandomName("github"),
		map[string]any{},
	)
	require.NoError(t, err)
	require.NoError(t, db.Model(integration).Update("state", models.IntegrationStateReady).Error)
	vcsID := integration.ID.String()
	appRepo := "acme/app"
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{
		VCSIntegrationID: &vcsID,
		AppRepository:    &appRepo,
	}))

	const headSHA = "abc123def456"
	stubFactoryGitHub(t, mergeableFactoryGitHub(headSHA))

	require.NoError(t, refreshFactoryPullRequestMergeabilityByID(
		t.Context(),
		IntakeDependencies{Encryptor: r.Encryptor},
		factory.OrganizationID,
		factory.ID,
		pullRequest.ID,
	))

	stored, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
	require.NoError(t, err)
	assert.True(t, stored.Mergeable)
	assert.Equal(t, headSHA, stored.MergeableHeadSHA)
	assert.Empty(t, stored.MergeBlockedReason)

	webhooks, err := models.ListIntegrationWebhooks(db, integration.ID)
	require.NoError(t, err)
	repositories := map[string]struct{}{}
	for _, hook := range webhooks {
		repositories[factoryMergeabilityWebhookRepository(hook.Configuration.Data())] = struct{}{}
	}
	assert.Contains(t, repositories, "acme/other")
}

func TestRefreshFactoryPullRequestMergeabilityAfterRunFinishes(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factory, pullRequest := createOpenGitHubFactoryPullRequest(t, db, r, "acme/app", 92)
	const headSHA = "abc123def456"
	stubFactoryGitHub(t, mergeableFactoryGitHub(headSHA))
	require.NoError(t, pullRequest.SetMergeability(db, models.FactoryPullRequestMergeabilitySnapshot{
		Mergeable:      true,
		HeadSHA:        headSHA,
		AllowedMethods: "SQUASH,MERGE,REBASE",
	}))

	grantExclusivePullRequestAccess(t, db, r, factory, &pb.FactoryPullRequest{Id: pullRequest.ID.String()})
	pullRequest, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
	require.NoError(t, err)
	require.NotNil(t, pullRequest.ActiveMutationRunID)
	assert.True(t, pullRequest.Mergeable)
	assert.False(t, serializeFactoryPullRequest(pullRequest, 1, nil, nil, nil).GetMergeable())

	require.NoError(t, refreshFactoryPullRequestMergeability(t.Context(), db, IntakeDependencies{}, factory, pullRequest))
	blocked, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
	require.NoError(t, err)
	assert.True(t, blocked.Mergeable)
	assert.Equal(t, headSHA, blocked.MergeableHeadSHA)
	assert.False(t, serializeFactoryPullRequest(blocked, 1, nil, nil, nil).GetMergeable())

	require.NoError(t, db.Model(pullRequest).Update("active_mutation_run_id", nil).Error)
	pullRequest.ActiveMutationRunID = nil

	require.NoError(t, refreshFactoryPullRequestMergeability(t.Context(), db, IntakeDependencies{}, factory, pullRequest))
	stored, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
	require.NoError(t, err)
	assert.True(t, stored.Mergeable)
	assert.Equal(t, headSHA, stored.MergeableHeadSHA)
	assert.True(t, serializeFactoryPullRequest(stored, 1, nil, nil, nil).GetMergeable())
}

func TestListOpenGitHubFactoryPullRequestsForWebhookMatching(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factory, pullRequest := createOpenGitHubFactoryPullRequest(t, db, r, "acme/app", 93)
	const headSHA = "headcommitsha"
	require.NoError(t, pullRequest.SetMergeability(db, models.FactoryPullRequestMergeabilitySnapshot{
		Mergeable: true,
		HeadSHA:   headSHA,
	}))

	closedOrder, err := factory.CreateWorkOrder(db, "Closed", "", &r.User, nil, nil)
	require.NoError(t, err)
	closed, err := closedOrder.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL:   "https://github.com/acme/app/pull/94",
		State: models.FactoryPullRequestStateClosed,
	})
	require.NoError(t, err)
	require.NoError(t, closed.SetMergeability(db, models.FactoryPullRequestMergeabilitySnapshot{
		HeadSHA: headSHA,
	}))

	otherRepoOrder, err := factory.CreateWorkOrder(db, "Other repo", "", &r.User, nil, nil)
	require.NoError(t, err)
	otherRepo, err := otherRepoOrder.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL: "https://github.com/acme/other/pull/93",
	})
	require.NoError(t, err)
	require.NoError(t, otherRepo.SetMergeability(db, models.FactoryPullRequestMergeabilitySnapshot{
		HeadSHA: headSHA,
	}))

	otherOrg, err := models.CreateOrganization(support.RandomName("org"), "")
	require.NoError(t, err)

	tests := []struct {
		name           string
		organizationID uuid.UUID
		repository     string
		numbers        []int64
		sha            string
		wantIDs        []uuid.UUID
	}{
		{
			name:           "matches a head commit with no revision row",
			organizationID: r.Organization.ID,
			repository:     "acme/app",
			sha:            headSHA,
			wantIDs:        []uuid.UUID{pullRequest.ID},
		},
		{
			name:           "matches by number or head sha",
			organizationID: r.Organization.ID,
			repository:     "acme/app",
			numbers:        []int64{93},
			sha:            "missingsha",
			wantIDs:        []uuid.UUID{pullRequest.ID},
		},
		{
			name:           "ignores a closed pull request with the same head sha",
			organizationID: r.Organization.ID,
			repository:     "acme/app",
			sha:            headSHA,
			wantIDs:        []uuid.UUID{pullRequest.ID},
		},
		{
			name:           "ignores another repository",
			organizationID: r.Organization.ID,
			repository:     "acme/other",
			sha:            headSHA,
			wantIDs:        []uuid.UUID{otherRepo.ID},
		},
		{
			name:           "ignores another organization",
			organizationID: otherOrg.ID,
			repository:     "acme/app",
			numbers:        []int64{93},
			sha:            headSHA,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			matched, err := models.ListOpenGitHubFactoryPullRequestsForWebhook(
				db,
				tc.organizationID,
				tc.repository,
				tc.numbers,
				tc.sha,
			)
			require.NoError(t, err)
			gotIDs := make([]uuid.UUID, 0, len(matched))
			for _, item := range matched {
				gotIDs = append(gotIDs, item.ID)
			}
			assert.ElementsMatch(t, tc.wantIDs, gotIDs)
		})
	}
}

func TestRefreshFactoryPullRequestMergeabilityPublishesOnlyOnStoredChange(t *testing.T) {
	r := support.Setup(t)
	db := database.Conn()
	factory, pullRequest := createOpenGitHubFactoryPullRequest(t, db, r, "acme/app", 95)
	const headSHA = "abc123def456"
	stubFactoryGitHub(t, mergeableFactoryGitHub(headSHA))

	published := 0
	original := publishFactoryWorkOrderUpdated
	publishFactoryWorkOrderUpdated = func(string, string, string) error {
		published++
		return nil
	}
	t.Cleanup(func() { publishFactoryWorkOrderUpdated = original })

	grantExclusivePullRequestAccess(t, db, r, factory, &pb.FactoryPullRequest{Id: pullRequest.ID.String()})
	pullRequest, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
	require.NoError(t, err)
	require.NoError(t, refreshFactoryPullRequestMergeability(t.Context(), db, IntakeDependencies{}, factory, pullRequest))
	assert.Equal(t, 0, published)

	require.NoError(t, db.Model(pullRequest).Update("active_mutation_run_id", nil).Error)
	pullRequest.ActiveMutationRunID = nil
	require.NoError(t, refreshFactoryPullRequestMergeability(t.Context(), db, IntakeDependencies{}, factory, pullRequest))
	assert.Equal(t, 1, published)

	require.NoError(t, refreshFactoryPullRequestMergeability(t.Context(), db, IntakeDependencies{}, factory, pullRequest))
	assert.Equal(t, 1, published)
}

func TestGitHubPullRequestDraftStateSynchronization(t *testing.T) {
	for _, tc := range []struct {
		name, initial, action, draft, repository, eventType string
		active, failed, unchanged, ignore                   bool
		otherOrganization, bitbucket                        bool
		number                                              int64
	}{
		{name: "ready with unchanged mergeability", initial: "draft", action: "ready_for_review", draft: "false", unchanged: true},
		{name: "converted to draft", initial: "open", action: "converted_to_draft", draft: "true"},
		{name: "ready during active automation", initial: "draft", action: "ready_for_review", draft: "false", active: true},
		{name: "ready when lookup fails", initial: "draft", action: "ready_for_review", draft: "false", failed: true},
		{name: "missing draft", initial: "draft", action: "ready_for_review", draft: "null", ignore: true},
		{name: "unrelated action", initial: "draft", action: "synchronize", draft: "false", ignore: true},
		{name: "unrelated event", initial: "draft", action: "ready_for_review", draft: "false", eventType: "check_run", ignore: true},
		{name: "other repository", initial: "draft", action: "ready_for_review", draft: "false", repository: "acme/other", ignore: true},
		{name: "other organization", initial: "draft", action: "ready_for_review", draft: "false", otherOrganization: true, ignore: true},
		{name: "Bitbucket record", initial: "draft", action: "ready_for_review", draft: "false", bitbucket: true, ignore: true},
		{name: "other number with same sha", initial: "draft", action: "ready_for_review", draft: "false", number: 999, ignore: true},
		{name: "closed record", initial: "closed", action: "converted_to_draft", draft: "true", ignore: true},
		{name: "merged record", initial: "merged", action: "ready_for_review", draft: "false", ignore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			factory, pr := createOpenGitHubFactoryPullRequest(t, db, r, "acme/app", 101)
			require.NoError(t, pr.Update(db, models.FactoryPullRequestPatch{State: &tc.initial}))
			if tc.bitbucket {
				require.NoError(t, db.Model(pr).Updates(map[string]any{"provider": models.FactoryPullRequestProviderBitbucket, "url": "https://bitbucket.org/acme/app/pull-requests/101"}).Error)
			}
			api := mergeableFactoryGitHub("abc123")
			if tc.failed || tc.ignore {
				api.getPullErr = &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusForbidden}}
			}
			stubFactoryGitHub(t, api)
			if tc.unchanged || tc.number != 0 {
				require.NoError(t, pr.SetMergeability(db, models.FactoryPullRequestMergeabilitySnapshot{Mergeable: true, HeadSHA: "abc123", AllowedMethods: "SQUASH,MERGE,REBASE"}))
			}
			if tc.active {
				grantExclusivePullRequestAccess(t, db, r, factory, &pb.FactoryPullRequest{Id: pr.ID.String()})
			}
			organizationID := r.Organization.ID
			if tc.otherOrganization {
				other, err := models.CreateOrganization(support.RandomName("org"), "")
				require.NoError(t, err)
				organizationID = other.ID
			}
			integration, err := models.CreateIntegration(uuid.New(), organizationID, "github", support.RandomName("github"), map[string]any{})
			require.NoError(t, err)
			published := 0
			original := publishFactoryWorkOrderUpdated
			publishFactoryWorkOrderUpdated = func(factoryID, orderID, reason string) error {
				assert.Equal(t, factory.ID.String(), factoryID)
				assert.Equal(t, pr.WorkOrderID.String(), orderID)
				assert.Equal(t, factoryevents.EventTypeOrderPullRequestUpdated, reason)
				published++
				return nil
			}
			t.Cleanup(func() { publishFactoryWorkOrderUpdated = original })
			order, err := factory.FindWorkOrder(db, pr.WorkOrderID)
			require.NoError(t, err)
			countUpdates := func() int {
				events, err := order.ListEvents(db, 0, nil)
				require.NoError(t, err)
				count := 0
				for _, event := range events {
					if event.Type == factoryevents.EventTypeOrderPullRequestUpdated {
						count++
					}
				}
				return count
			}
			before := countUpdates()
			repository, number, eventType := tc.repository, tc.number, tc.eventType
			if repository == "" {
				repository = "acme/app"
			}
			if number == 0 {
				number = 101
			}
			if eventType == "" {
				eventType = "pull_request"
			}
			updatedAt := time.Now().UTC().Format(time.RFC3339)
			body := []byte(fmt.Sprintf(`{"action":%q,"repository":{"full_name":%q},"pull_request":{"number":%d,"draft":%s,"updated_at":%q,"head":{"sha":"abc123"}}}`, tc.action, repository, number, tc.draft, updatedAt))
			deliver := func() {
				RefreshFactoryPullRequestMergeabilityFromGitHubEvent(t.Context(), IntakeDependencies{}, &models.Webhook{AppInstallationID: &integration.ID}, eventType, body)
			}
			if tc.unchanged {
				var deliveries sync.WaitGroup
				deliveries.Add(2)
				for range 2 {
					go func() { defer deliveries.Done(); deliver() }()
				}
				deliveries.Wait()
			} else {
				deliver()
			}
			stored, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pr.ID})
			require.NoError(t, err)
			if tc.ignore {
				assert.Equal(t, tc.initial, stored.State)
				assert.Equal(t, before, countUpdates())
				assert.Zero(t, published)
				return
			}
			want := models.FactoryPullRequestStateOpen
			if tc.draft == "true" {
				want = models.FactoryPullRequestStateDraft
			}
			assert.Equal(t, want, stored.State)
			assert.Equal(t, before+1, countUpdates())
			assert.Positive(t, published)
			if tc.unchanged {
				assert.Equal(t, 1, published)
				assert.True(t, stored.Mergeable)
			}
			after := published
			deliver()
			assert.Equal(t, before+1, countUpdates())
			assert.Equal(t, after, published)
		})
	}
}

func TestGitHubDraftStateIgnoresOlderEventsAndReconcilesLookups(t *testing.T) {
	for _, tc := range []struct {
		name                                                           string
		failed, active, lookup, sameTimestamp, staleLookup, checksFail bool
	}{
		{name: "older event after ready event when lookup fails", failed: true},
		{name: "older event after ready event during automation", active: true},
		{name: "equal timestamp event cannot replace known state", failed: true, sameTimestamp: true},
		{name: "lookup corrects stale draft state", lookup: true},
		{name: "lookup corrects stale draft state during automation", lookup: true, active: true},
		{name: "live lookup wins equal timestamp", lookup: true, sameTimestamp: true},
		{name: "older lookup cannot replace newer event", staleLookup: true},
		{name: "lookup updates state even when check lookup fails", lookup: true, checksFail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			factory, pr := createOpenGitHubFactoryPullRequest(t, db, r, "acme/app", 101)
			api := mergeableFactoryGitHub("abc123")
			if tc.failed {
				api.getPullErr = &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusForbidden}}
			}
			if tc.checksFail {
				api.combinedErr = &github.ErrorResponse{Response: &http.Response{StatusCode: http.StatusForbidden}}
			}
			stubFactoryGitHub(t, api)
			if tc.active {
				grantExclusivePullRequestAccess(t, db, r, factory, &pb.FactoryPullRequest{Id: pr.ID.String()})
			}
			integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "github", support.RandomName("github"), map[string]any{})
			require.NoError(t, err)
			original := publishFactoryWorkOrderUpdated
			published := 0
			publishFactoryWorkOrderUpdated = func(string, string, string) error {
				published++
				return nil
			}
			t.Cleanup(func() { publishFactoryWorkOrderUpdated = original })
			newer := time.Now().UTC().Truncate(time.Second)
			older := newer.Add(-time.Minute)
			if tc.sameTimestamp {
				older = newer
			}
			if tc.staleLookup {
				api.pullRequest.Draft = github.Ptr(true)
				api.pullRequest.State = github.Ptr("open")
				api.pullRequest.UpdatedAt = &github.Timestamp{Time: older}
			}
			deliver := func(draft bool, updatedAt time.Time) {
				action := "ready_for_review"
				if draft {
					action = "converted_to_draft"
				}
				body := []byte(fmt.Sprintf(`{"action":%q,"repository":{"full_name":"acme/app"},"pull_request":{"number":101,"draft":%t,"updated_at":%q}}`, action, draft, updatedAt.Format(time.RFC3339)))
				RefreshFactoryPullRequestMergeabilityFromGitHubEvent(t.Context(), IntakeDependencies{}, &models.Webhook{AppInstallationID: &integration.ID}, "pull_request", body)
			}
			if tc.lookup {
				state := models.FactoryPullRequestStateDraft
				require.NoError(t, pr.Update(db, models.FactoryPullRequestPatch{State: &state}))
				api.pullRequest.UpdatedAt = &github.Timestamp{Time: newer}
				api.pullRequest.State = github.Ptr("open")
				// A delayed draft event must reconcile against the current GitHub value.
				deliver(true, older)
			} else {
				// Even a ready event that does not change state must establish ordering.
				deliver(false, newer)
				deliver(true, older)
			}
			stored, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pr.ID})
			require.NoError(t, err)
			assert.Equal(t, models.FactoryPullRequestStateOpen, stored.State)
			if tc.lookup {
				assert.Positive(t, published, "a lookup-only state change must notify clients")
			}
		})
	}
}

func createOpenGitHubFactoryPullRequest(
	t *testing.T,
	db *gorm.DB,
	r *support.ResourceRegistry,
	repository string,
	number int64,
) (*models.Factory, *models.FactoryPullRequest) {
	t.Helper()
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Tracked", "", &r.User, nil, nil)
	require.NoError(t, err)
	pullRequest, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
		URL: fmt.Sprintf("https://github.com/%s/pull/%d", repository, number),
	})
	require.NoError(t, err)
	return factory, pullRequest
}

func stubFactoryGitHub(t *testing.T, api factoryGitHubAPI) {
	t.Helper()
	original := newFactoryGitHubAPI
	newFactoryGitHubAPI = func(*gorm.DB, IntakeDependencies, *models.Factory) (factoryGitHubAPI, error) {
		return api, nil
	}
	t.Cleanup(func() { newFactoryGitHubAPI = original })
}

func bindFactoryMergeabilitySentryHub(t *testing.T) *memorySentryTransport {
	t.Helper()
	transport := &memorySentryTransport{}
	client, err := sentry.NewClient(sentry.ClientOptions{
		Dsn:       "https://public@localhost/1",
		Transport: transport,
	})
	require.NoError(t, err)
	hub := sentry.CurrentHub()
	previous := hub.Client()
	hub.BindClient(client)
	t.Cleanup(func() {
		hub.BindClient(previous)
	})
	return transport
}

func captureGlobalLogEntries(t *testing.T) *logtest.Hook {
	t.Helper()
	logger := log.StandardLogger()
	previous := logger.ReplaceHooks(make(log.LevelHooks))
	for _, hooks := range previous {
		for _, existing := range hooks {
			logger.AddHook(existing)
		}
	}
	hook := logtest.NewGlobal()
	t.Cleanup(func() {
		logger.ReplaceHooks(previous)
	})
	return hook
}

func requireFactoryMergeabilityLookupWarning(t *testing.T, hook *logtest.Hook, factoryID, pullRequestID, repository string) {
	t.Helper()
	for _, entry := range hook.AllEntries() {
		if entry.Message != "factory pull request mergeability lookup failed" || entry.Level != log.WarnLevel {
			continue
		}
		assert.Equal(t, factoryID, entry.Data["factory_id"])
		assert.Equal(t, pullRequestID, entry.Data["pull_request_id"])
		assert.Equal(t, repository, entry.Data["repository"])
		return
	}
	require.Fail(t, "expected a mergeability lookup warning")
}

type memorySentryTransport struct {
	mu     sync.Mutex
	events []*sentry.Event
}

func (t *memorySentryTransport) Configure(sentry.ClientOptions) {}

func (t *memorySentryTransport) Flush(time.Duration) bool { return true }

func (t *memorySentryTransport) SendEvent(event *sentry.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	clone := *event
	t.events = append(t.events, &clone)
}

func (t *memorySentryTransport) Events() []*sentry.Event {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]*sentry.Event, len(t.events))
	copy(out, t.events)
	return out
}

func mergeableFactoryGitHub(headSHA string) *fakeFactoryGitHub {
	combined, checks := successChecks()
	return &fakeFactoryGitHub{
		pullRequest: mergeableGitHubPullRequest(headSHA),
		combined:    combined,
		checkRuns:   checks,
		repository:  allMethodsRepository(),
	}
}

func TestRefreshFactoryPullRequestMergeabilityFromGitHubEvent_ClosesWorkOrder(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())

	setupOpenOrder := func(t *testing.T, repository string, number int64) (
		*models.Factory,
		*models.FactoryWorkOrder,
		*models.Webhook,
	) {
		t.Helper()
		factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
		require.NoError(t, err)
		order, err := factory.CreateWorkOrder(db, "Tracked", "", &r.User, nil, nil)
		require.NoError(t, err)
		_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{
			ToState: models.FactoryWorkOrderStateOpen,
			Actor:   &r.User,
		})
		require.NoError(t, err)
		_, err = order.SetStatusNote(db, models.FactoryWorkOrderStatusNoteParams{
			Key:      "pr-review",
			Headline: "Waiting for user review",
		})
		require.NoError(t, err)
		_, err = order.CreatePullRequest(db, models.FactoryPullRequestParams{
			URL:        fmt.Sprintf("https://github.com/%s/pull/%d", repository, number),
			Repository: repository,
			Number:     number,
			State:      models.FactoryPullRequestStateOpen,
		})
		require.NoError(t, err)
		integration, err := models.CreateIntegration(
			uuid.New(),
			r.Organization.ID,
			"github",
			support.RandomName("github"),
			map[string]any{},
		)
		require.NoError(t, err)
		return factory, order, &models.Webhook{AppInstallationID: &integration.ID}
	}

	closedPayload := func(repository string, number int64, merged bool) []byte {
		closedAt := time.Now().UTC().Format(time.RFC3339)
		mergedJSON := "false"
		mergedAt := "null"
		if merged {
			mergedJSON = "true"
			mergedAt = fmt.Sprintf("%q", closedAt)
		}
		return []byte(fmt.Sprintf(`{
			"action": "closed",
			"repository": {"full_name": %q},
			"sender": {
				"login": "alex",
				"html_url": "https://github.com/alex",
				"name": "Alex Rivera"
			},
			"pull_request": {
				"number": %d,
				"merged": %s,
				"merged_at": %s,
				"closed_at": %q,
				"merged_by": {
					"login": "alex",
					"html_url": "https://github.com/alex",
					"name": "Alex Rivera"
				},
				"head": {"sha": "abc123"}
			}
		}`, repository, number, mergedJSON, mergedAt, closedAt))
	}

	deliver := func(webhook *models.Webhook, body []byte) {
		RefreshFactoryPullRequestMergeabilityFromGitHubEvent(
			t.Context(),
			IntakeDependencies{},
			webhook,
			"pull_request",
			body,
		)
	}

	countStatusEvents := func(t *testing.T, order *models.FactoryWorkOrder) int {
		t.Helper()
		events, err := order.ListEvents(db, 0, nil)
		require.NoError(t, err)
		count := 0
		for _, event := range events {
			if event.Type == factoryevents.EventTypeOrderStatusUpdated {
				count++
			}
		}
		return count
	}

	reload := func(t *testing.T, factory *models.Factory, orderID uuid.UUID) *models.FactoryWorkOrder {
		t.Helper()
		reloaded, err := factory.FindWorkOrder(db, orderID)
		require.NoError(t, err)
		return reloaded
	}

	t.Run("closes a merged pull request as completed and clears the review note", func(t *testing.T) {
		factory, order, webhook := setupOpenOrder(t, "acme/app", 61)
		deliver(webhook, closedPayload("acme/app", 61, true))

		reloaded := reload(t, factory, order.ID)
		assert.Equal(t, models.FactoryWorkOrderStateClosed, reloaded.State)
		assert.Equal(t, models.FactoryWorkOrderResultCompleted, reloaded.Result)
		notes, err := reloaded.StatusNotes()
		require.NoError(t, err)
		assert.Empty(t, notes)

		stored, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{
			Provider:   models.FactoryPullRequestProviderGitHub,
			Repository: "acme/app",
			Number:     61,
		})
		require.NoError(t, err)
		assert.Equal(t, models.FactoryPullRequestStateMerged, stored.State)
		require.NotNil(t, stored.MergedAt)

		events, err := reloaded.ListEvents(db, 10, nil)
		require.NoError(t, err)
		var payload factoryevents.WorkOrderStatusUpdated
		found := false
		for _, event := range events {
			if event.Type != factoryevents.EventTypeOrderStatusUpdated {
				continue
			}
			var next factoryevents.WorkOrderStatusUpdated
			require.NoError(t, json.Unmarshal(event.Data, &next))
			if next.ToState != models.FactoryWorkOrderStateClosed {
				continue
			}
			payload = next
			found = true
			break
		}
		require.True(t, found)
		require.NotNil(t, payload.Automation)
		assert.Equal(t, "alex", payload.Automation.AppName)
		assert.Equal(t, "Alex Rivera", payload.Automation.NodeName)
		assert.Equal(t, "https://github.com/alex", payload.Automation.NodeID)
	})

	t.Run("closes a pull request without a merge as rejected", func(t *testing.T) {
		factory, order, webhook := setupOpenOrder(t, "acme/app", 62)
		deliver(webhook, closedPayload("acme/app", 62, false))

		reloaded := reload(t, factory, order.ID)
		assert.Equal(t, models.FactoryWorkOrderStateClosed, reloaded.State)
		assert.Equal(t, models.FactoryWorkOrderResultPRClosed, reloaded.Result)

		stored, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{
			Provider:   models.FactoryPullRequestProviderGitHub,
			Repository: "acme/app",
			Number:     62,
		})
		require.NoError(t, err)
		assert.Equal(t, models.FactoryPullRequestStateClosed, stored.State)
		require.NotNil(t, stored.ClosedAt)
	})

	t.Run("repeats do nothing and add no second status event", func(t *testing.T) {
		factory, order, webhook := setupOpenOrder(t, "acme/app", 63)
		body := closedPayload("acme/app", 63, true)
		deliver(webhook, body)

		reloaded := reload(t, factory, order.ID)
		assert.Equal(t, models.FactoryWorkOrderStateClosed, reloaded.State)
		afterFirst := countStatusEvents(t, reloaded)

		deliver(webhook, body)
		reloaded = reload(t, factory, order.ID)
		assert.Equal(t, models.FactoryWorkOrderStateClosed, reloaded.State)
		assert.Equal(t, models.FactoryWorkOrderResultCompleted, reloaded.Result)
		assert.Equal(t, afterFirst, countStatusEvents(t, reloaded))
	})

	t.Run("concurrent closed deliveries record one close event", func(t *testing.T) {
		factory, order, webhook := setupOpenOrder(t, "acme/app", 65)
		body := closedPayload("acme/app", 65, true)
		before := countStatusEvents(t, order)

		var started sync.WaitGroup
		started.Add(2)
		var wg sync.WaitGroup
		wg.Add(2)
		deliverOnce := func() {
			defer wg.Done()
			started.Done()
			started.Wait()
			deliver(webhook, body)
		}
		go deliverOnce()
		go deliverOnce()
		wg.Wait()

		reloaded := reload(t, factory, order.ID)
		assert.Equal(t, models.FactoryWorkOrderStateClosed, reloaded.State)
		assert.Equal(t, models.FactoryWorkOrderResultCompleted, reloaded.Result)
		assert.Equal(t, before+1, countStatusEvents(t, reloaded))
	})

	for _, merged := range []bool{false, true} {
		t.Run(fmt.Sprintf("preserves closure while the task is locked merged %t", merged), func(t *testing.T) {
			factory, order, webhook := setupOpenOrder(t, "acme/app", 66)
			pullRequest, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{
				Provider: models.FactoryPullRequestProviderGitHub, Repository: "acme/app", Number: 66,
			})
			require.NoError(t, err)

			// Startup and merge hold the task before touching the PR.
			locked := db.Begin()
			require.NoError(t, locked.Error)
			defer locked.Rollback()
			require.NoError(t, locked.Exec("SET LOCAL lock_timeout = '500ms'").Error)
			require.NoError(t, models.LockFactoryWorkOrder(locked, order.ID))
			var pid int
			require.NoError(t, locked.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			finished := make(chan struct{})
			body := closedPayload("acme/app", 66, merged)
			go func() {
				defer close(finished)
				RefreshFactoryPullRequestMergeabilityFromGitHubEvent(ctx, IntakeDependencies{}, webhook, "pull_request", body)
			}()
			t.Cleanup(func() {
				cancel()
				locked.Rollback()
				<-finished
			})

			// Wait for the real close transaction to block on the task lock.
			require.Eventually(t, func() bool {
				var waiting bool
				err := db.Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Scan(&waiting).Error
				return err == nil && waiting
			}, 2*time.Second, 10*time.Millisecond)
			require.NoError(t, pullRequest.LockForUpdate(locked), "closure must let the task lock holder finish without a deadlock")
			require.NoError(t, locked.Commit().Error)
			select {
			case <-finished:
			case <-ctx.Done():
				t.Fatal("close webhook did not finish after the task lock was released")
			}

			reloaded := reload(t, factory, order.ID)
			assert.Equal(t, models.FactoryWorkOrderStateClosed, reloaded.State)
			result, state := models.FactoryWorkOrderResultPRClosed, models.FactoryPullRequestStateClosed
			if merged {
				result, state = models.FactoryWorkOrderResultCompleted, models.FactoryPullRequestStateMerged
			}
			assert.Equal(t, result, reloaded.Result)
			stored, err := factory.FindPullRequest(db, models.FactoryPullRequestLookup{ID: pullRequest.ID})
			require.NoError(t, err)
			assert.Equal(t, state, stored.State)
		})
	}

	t.Run("keeps the task open until every pull request is done", func(t *testing.T) {
		factory, order, webhook := setupOpenOrder(t, "acme/app", 67)
		_, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
			Provider:   models.FactoryPullRequestProviderGitHub,
			Repository: "acme/web",
			Number:     68,
			URL:        "https://github.com/acme/web/pull/68",
			State:      models.FactoryPullRequestStateOpen,
		})
		require.NoError(t, err)

		deliver(webhook, closedPayload("acme/app", 67, true))
		reloaded := reload(t, factory, order.ID)
		assert.Equal(t, models.FactoryWorkOrderStateOpen, reloaded.State)
		assert.Empty(t, reloaded.Result)

		deliver(webhook, closedPayload("acme/web", 68, false))
		reloaded = reload(t, factory, order.ID)
		assert.Equal(t, models.FactoryWorkOrderStateClosed, reloaded.State)
		assert.Equal(t, models.FactoryWorkOrderResultCompleted, reloaded.Result, "one merged pull request completes the task")
	})

	t.Run("ignores a repository with no matching pull request", func(t *testing.T) {
		factory, order, webhook := setupOpenOrder(t, "acme/app", 64)
		deliver(webhook, closedPayload("acme/other", 64, true))

		reloaded := reload(t, factory, order.ID)
		assert.Equal(t, models.FactoryWorkOrderStateOpen, reloaded.State)
		assert.Empty(t, reloaded.Result)
		notes, err := reloaded.StatusNotes()
		require.NoError(t, err)
		require.Len(t, notes, 1)
		assert.Equal(t, "pr-review", notes[0].Key)
	})
}

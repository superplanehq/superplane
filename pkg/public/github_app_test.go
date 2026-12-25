package public

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	gh "github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	mepb "github.com/superplanehq/superplane/pkg/protos/me"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/metadata"
	"gorm.io/gorm"
)

func TestHandleGitHubAppSetup(t *testing.T) {
	previousRequestRefresh := requestGitHubAppInstallRequestRefresh
	var refreshDeadlines []time.Time
	var requestRefreshError error
	requestGitHubAppInstallRequestRefresh = func(_ context.Context, until time.Time) error {
		refreshDeadlines = append(refreshDeadlines, until)
		return requestRefreshError
	}
	t.Cleanup(func() {
		requestGitHubAppInstallRequestRefresh = previousRequestRefresh
	})

	t.Run("approval request asks for a short request refresh", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		(&Server{}).HandleGitHubAppSetup(recorder, httptest.NewRequest(
			http.MethodGet,
			"/api/v1/github/app/setup?setup_action=request",
			nil,
		))

		assert.Equal(t, http.StatusFound, recorder.Code)
		assert.Equal(t, "/", recorder.Header().Get("Location"))
		require.Len(t, refreshDeadlines, 1)
		assert.WithinDuration(t, time.Now().Add(githubInstallRequestRefreshWindow), refreshDeadlines[0], 5*time.Second)
	})

	t.Run("approval request fails when the refresh cannot be saved", func(t *testing.T) {
		requestRefreshError = errors.New("database is unavailable")
		t.Cleanup(func() { requestRefreshError = nil })
		recorder := httptest.NewRecorder()
		(&Server{}).HandleGitHubAppSetup(recorder, httptest.NewRequest(
			http.MethodGet,
			"/api/v1/github/app/setup?setup_action=request",
			nil,
		))

		assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	})

	t.Run("installation id is required", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		(&Server{}).HandleGitHubAppSetup(recorder, httptest.NewRequest(
			http.MethodGet,
			"/api/v1/github/app/setup?setup_action=install",
			nil,
		))

		assert.Equal(t, http.StatusBadRequest, recorder.Code)
	})
}

func TestGitHubInstallReturnsToCLIRequest(t *testing.T) {
	r := support.Setup(t)
	rejectGitHubAppSetupLookups(t)
	onboardingID := uuid.New()
	state, err := githubcommon.SignHostedAppInstallState("test-webhook-secret", githubcommon.HostedAppInstallTarget{
		OrganizationID: r.Organization.ID,
		OnboardingID:   onboardingID,
	})
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	(&Server{}).HandleGitHubAppSetup(recorder, githubAppSetupRequest("install", state, ""))

	assert.Equal(t, http.StatusFound, recorder.Code)
	assert.Equal(t, "/cli/workspace-onboarding/"+onboardingID.String(), recorder.Header().Get("Location"))
	assertNoGitHubAppInstallationReconciliation(t)
}

func TestHandleGitHubAppSetupReturnsToIncompleteWorkspace(t *testing.T) {
	r := support.Setup(t)
	server, _, token := setupTestServer(r, t)
	rejectGitHubAppSetupLookups(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, "Payments", "", "PAY")
	require.NoError(t, err)
	state, err := githubcommon.SignHostedAppInstallState("test-webhook-secret", githubcommon.HostedAppInstallTarget{
		OrganizationID: r.Organization.ID,
	})
	require.NoError(t, err)

	setupPath := "/" + r.Organization.Slug + "/workspaces/" + factory.RouteSegment() + "/setup"

	t.Run("install with state opens choose organization", func(t *testing.T) {
		assertGitHubAppSetupRedirect(t, server, githubAppSetupRequest("install", state, ""), setupPath, "")
	})

	t.Run("update with state opens choose organization", func(t *testing.T) {
		assertGitHubAppSetupRedirect(t, server, githubAppSetupRequest("update", state, token), setupPath, "")
	})

	t.Run("invalid state does not resume an install attempt", func(t *testing.T) {
		recorder := httptest.NewRecorder()
		server.HandleGitHubAppSetup(recorder, githubAppSetupRequest("install", state+"tampered", token))
		assert.Equal(t, http.StatusFound, recorder.Code)
		assert.Equal(t, "/", recorder.Header().Get("Location"))
	})

	t.Run("install without state opens the signed-in workspace", func(t *testing.T) {
		assertGitHubAppSetupRedirect(t, server, githubAppSetupRequest("install", "", token), setupPath, "")
	})

	t.Run("update without state opens the signed-in workspace", func(t *testing.T) {
		assertGitHubAppSetupRedirect(t, server, githubAppSetupRequest("update", "", token), setupPath, "")
	})

	t.Run("callback without state does not create a workspace", func(t *testing.T) {
		var before int64
		require.NoError(t, db.Model(&models.Factory{}).Count(&before).Error)
		recorder := httptest.NewRecorder()
		server.HandleGitHubAppSetup(recorder, githubAppSetupRequest("install", "", ""))
		var after int64
		require.NoError(t, db.Model(&models.Factory{}).Count(&after).Error)
		assert.Equal(t, before, after)
		assert.Equal(t, "/", recorder.Header().Get("Location"))
	})

	t.Run("complete setup returns home", func(t *testing.T) {
		require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)
		for _, action := range []string{"install", "update"} {
			recorder := httptest.NewRecorder()
			server.HandleGitHubAppSetup(recorder, githubAppSetupRequest(action, state, token))
			assert.Equal(t, http.StatusFound, recorder.Code)
			assert.Equal(t, "/", recorder.Header().Get("Location"))
		}
	})

	t.Run("signed state opens the only unfinished workspace", func(t *testing.T) {
		second, err := models.CreateFactory(db, r.Organization.ID, "Billing", "", "BILL")
		require.NoError(t, err)
		assertGitHubAppSetupRedirect(
			t,
			server,
			githubAppSetupRequest("install", state, ""),
			"/"+r.Organization.Slug+"/workspaces/"+second.RouteSegment()+"/setup",
			"",
		)
	})

	t.Run("two unfinished workspaces return home", func(t *testing.T) {
		require.NoError(t, db.Model(factory).Update("onboarding_completed_at", gorm.Expr("NULL")).Error)
		for _, request := range []*http.Request{
			githubAppSetupRequest("install", "", token),
			githubAppSetupRequest("install", state, ""),
			githubAppSetupRequest("update", state, ""),
		} {
			recorder := httptest.NewRecorder()
			server.HandleGitHubAppSetup(recorder, request)
			assert.Equal(t, http.StatusFound, recorder.Code)
			assert.Equal(t, "/", recorder.Header().Get("Location"))
		}
	})
	assertNoGitHubAppInstallationReconciliation(t)
}

func TestGitHubAppSetupReturnsToInitiatingWorkspace(t *testing.T) {
	r := support.Setup(t)
	rejectGitHubAppSetupLookups(t)
	server := &Server{}
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, "Payments", "", "PAY")
	require.NoError(t, err)
	_, err = models.CreateFactory(db, r.Organization.ID, "Billing", "", "BILL")
	require.NoError(t, err)
	setupPath := "/" + r.Organization.Slug + "/workspaces/" + factory.RouteSegment() + "/setup"

	t.Run("workspace state returns to the initiating draft even with two drafts", func(t *testing.T) {
		require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(
			r.Account.ID, models.ProviderGitHub, "101", "octocat", "", "",
		)))
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(
			"x-user-id", r.User.String(), "x-organization-id", r.Organization.ID.String(),
		))
		service := grpc.NewMeService(r.AuthService, r.Encryptor)
		attemptID := uuid.NewString()
		response, err := service.StartVCSProviderInstallation(ctx, &mepb.StartVCSProviderInstallationRequest{
			Provider:  models.ProviderGitHub,
			FactoryId: factory.ID.String(),
			AttemptId: attemptID,
		})
		require.NoError(t, err)
		installURL, err := url.Parse(response.GetUrl())
		require.NoError(t, err)
		assertGitHubAppSetupRedirect(t, server, githubAppSetupRequest("install", installURL.Query().Get("state"), ""), setupPath, attemptID)
	})

	t.Run("workspace state cannot select a draft outside the signed organization", func(t *testing.T) {
		other := support.CreateOrganization(t, r, r.User)
		_, err := models.CreateFactory(db, other.ID, "Shipping", "", "SHIP")
		require.NoError(t, err)
		workspaceState, err := githubcommon.SignHostedAppInstallState("test-webhook-secret", githubcommon.HostedAppInstallTarget{
			OrganizationID: other.ID,
			FactoryID:      factory.ID,
		})
		require.NoError(t, err)
		recorder := httptest.NewRecorder()
		server.HandleGitHubAppSetup(recorder, githubAppSetupRequest("install", workspaceState, ""))
		assert.Equal(t, http.StatusFound, recorder.Code)
		assert.Equal(t, "/", recorder.Header().Get("Location"))
	})
	assertNoGitHubAppInstallationReconciliation(t)
}

func TestGitHubAppSetupShowsApprovalBeforeOrAfterWebhook(t *testing.T) {
	for _, browserFirst := range []bool{true, false} {
		name := "webhook first"
		if browserFirst {
			name = "browser first"
		}
		t.Run(name, func(t *testing.T) {
			support.Setup(t)
			rejectGitHubAppSetupLookups(t)
			db := database.DB(t.Context())
			const accountID int64 = 301
			require.NoError(t, models.ReplaceVCSProviderInstallRequests(db, models.ProviderGitHub, []models.VCSProviderInstallRequest{{
				RequestID: 101, AccountID: gh.Ptr(accountID), AccountLogin: "acme", RequesterID: 42, RequestedAt: time.Now(),
			}}))

			server := &Server{}
			callback := make(chan *httptest.ResponseRecorder, 1)
			visitSetup := func() {
				response := httptest.NewRecorder()
				server.HandleGitHubAppSetup(response, githubAppSetupRequest("install", "", "").WithContext(t.Context()))
				callback <- response
			}
			if browserFirst {
				go visitSetup()
				select {
				case response := <-callback:
					t.Fatalf("callback redirected before GitHub delivered the webhook: %s", response.Header().Get("Location"))
				case <-time.After(100 * time.Millisecond):
				}
			}

			payload := fmt.Sprintf(`{"action":"created","installation":{"id":%d,"account":{"id":%d,"login":"acme"}}}`, githubAppSetupInstallationID, accountID)
			request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/github/app/webhook", strings.NewReader(payload))
			request.Header.Set("Content-Type", "application/json")
			signGitHubAppWebhookRequest(request, payload, "installation", "test-webhook-secret")
			response := httptest.NewRecorder()
			server.HandleGitHubAppWebhook(response, request)
			require.Equal(t, http.StatusOK, response.Code)
			// A catalog refresh can remove the pending row before the browser reads it.
			require.NoError(t, models.DeleteVCSProviderInstallRequestsForAccount(db, models.ProviderGitHub, gh.Ptr(accountID), "acme"))
			if !browserFirst {
				visitSetup()
			}
			select {
			case response := <-callback:
				assert.Equal(t, http.StatusFound, response.Code)
				assert.Equal(t, "/github/approved", response.Header().Get("Location"))
			case <-time.After(5 * time.Second):
				t.Fatal("callback did not redirect")
			}
		})
	}
}

const githubAppSetupInstallationID = 159131070

func githubAppSetupRequest(action, state, token string) *http.Request {
	query := url.Values{}
	query.Set("installation_id", strconv.FormatInt(githubAppSetupInstallationID, 10))
	query.Set("setup_action", action)
	if state != "" {
		query.Set("state", state)
	}
	request := httptest.NewRequest(http.MethodGet, "/github/app/setup?"+query.Encode(), nil)
	if token != "" {
		request.AddCookie(&http.Cookie{Name: "account_token", Value: token})
	}
	return request
}

func assertGitHubAppSetupRedirect(t *testing.T, server *Server, request *http.Request, setupPath, attemptID string) {
	t.Helper()
	recorder := httptest.NewRecorder()
	server.HandleGitHubAppSetup(recorder, request)
	require.Equal(t, http.StatusFound, recorder.Code)
	location, err := url.Parse(recorder.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, setupPath, location.Path)
	assert.Equal(t, "repo", location.Query().Get("step"))
	assert.Equal(t, attemptID, location.Query().Get("githubInstallReturned"))
}

func assertNoGitHubAppInstallationReconciliation(t *testing.T) {
	t.Helper()
	var jobs int64
	require.NoError(t, database.DB(t.Context()).Model(&models.VCSProviderInstallationReconcileJob{}).
		Where("provider = ?", models.ProviderGitHub).Count(&jobs).Error)
	assert.Zero(t, jobs, "browser returns must not queue installation reconciliation")
}

func rejectGitHubAppSetupLookups(t *testing.T) {
	t.Helper()
	setGitHubAppEnvironment(t)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	t.Setenv(githubcommon.EnvGitHubAppPrivateKey, string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})))
	previous := http.DefaultTransport
	http.DefaultTransport = githubAppSetupTransport{t: t}
	t.Cleanup(func() { http.DefaultTransport = previous })
}

type githubAppSetupTransport struct{ t *testing.T }

func (transport githubAppSetupTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	transport.t.Errorf("unexpected provider request during GitHub App setup return: %s %s", r.Method, r.URL.Path)
	return nil, errors.New("unexpected provider request")
}

func setGitHubAppEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv(githubcommon.EnvGitHubAppID, "12345")
	t.Setenv(githubcommon.EnvGitHubAppSlug, "superplane")
	t.Setenv(
		githubcommon.EnvGitHubAppPrivateKey,
		"-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----",
	)
	t.Setenv(githubcommon.EnvGitHubAppWebhookSecret, "test-webhook-secret")
}

func TestGitHubInstallationID(t *testing.T) {
	id, ok := githubInstallationID([]byte(`{"installation":{"id":42}}`))
	require.True(t, ok)
	assert.Equal(t, int64(42), id)

	_, ok = githubInstallationID([]byte(`{"repository":{"id":7}}`))
	assert.False(t, ok)
}

func TestHandleGitHubAppWebhookBodyLimit(t *testing.T) {
	setGitHubAppEnvironment(t)
	support.Setup(t)
	db := database.DB(t.Context())
	const installationID = 101
	const secret = "test-webhook-secret"
	const payload = `{"action":"deleted","installation":{"id":101}}`
	const jsonLimit = int64(len(payload))
	oversizedJSON := payload + strings.Repeat(" ", 16)
	form := url.Values{"payload": {payload}}.Encode()
	formLimit := int64(len(form))

	for _, tc := range []struct {
		name, body, contentType string
		limit                   int64
		unknownLength           bool
		signingSecret           string
		status                  int
	}{
		{"oversized JSON with declared length", oversizedJSON, "application/json", jsonLimit, false, secret, http.StatusRequestEntityTooLarge},
		{"oversized JSON without declared length", oversizedJSON, "application/json", jsonLimit, true, secret, http.StatusRequestEntityTooLarge},
		{"oversized form without declared length", form + "&extra=padding", "application/x-www-form-urlencoded", formLimit, true, secret, http.StatusRequestEntityTooLarge},
		{"invalid signature at the limit", payload, "application/json", jsonLimit, false, "wrong-secret", http.StatusBadRequest},
		{"valid JSON at the limit", payload, "application/json", jsonLimit, false, secret, http.StatusOK},
		{"valid form at the limit", form, "application/x-www-form-urlencoded", formLimit, true, secret, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
				Provider: models.ProviderGitHub, InstallationID: installationID, AccountLogin: "acme",
			}))
			body := strings.NewReader(tc.body)
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/github/app/webhook", body)
			if tc.unknownLength {
				r.ContentLength = -1
			}
			signGitHubAppWebhookRequest(r, tc.body, "installation", tc.signingSecret)
			r.Header.Set("Content-Type", tc.contentType)
			w := httptest.NewRecorder()

			(&Server{}).handleGitHubAppWebhook(w, r, tc.limit)

			assert.Equal(t, tc.status, w.Code)
			if r.ContentLength > tc.limit {
				assert.Equal(t, len(tc.body), body.Len(), "reject the declared length before reading")
			}
			if tc.unknownLength && tc.status == http.StatusRequestEntityTooLarge {
				assert.LessOrEqual(t, int64(len(tc.body)-body.Len()), tc.limit+1, "stop reading once overflow is detected")
			}
			_, err := models.FindVCSProviderInstallation(db, models.ProviderGitHub, installationID)
			if tc.status == http.StatusOK {
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
				return
			}
			assert.NoError(t, err, "rejected deliveries must leave the installation in the catalog")
		})
	}
}

func TestHandleGitHubAppWebhookQueuesVerifiedInstallation(t *testing.T) {
	setGitHubAppEnvironment(t)
	const created = `{"action":"created","installation":{"id":101,"account":{"id":301,"login":"acme"}}}`
	const repositoriesChanged = `{"action":"added","installation":{"id":102,"account":{"id":301,"login":"acme"}},"repository_selection":"all"}`
	for _, tc := range []struct {
		name, eventType, payload, signingSecret string
		status                                  int
		queuedInstallations                     []int64
	}{
		{"installation created", "installation", created, "test-webhook-secret", http.StatusOK, []int64{101}},
		{"repository selection changed", "installation_repositories", repositoriesChanged, "test-webhook-secret", http.StatusOK, []int64{102}},
		{"invalid signature", "installation", created, "wrong-secret", http.StatusBadRequest, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			support.Setup(t)
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/api/v1/github/app/webhook", strings.NewReader(tc.payload))
			r.Header.Set("Content-Type", "application/json")
			signGitHubAppWebhookRequest(r, tc.payload, tc.eventType, tc.signingSecret)
			w := httptest.NewRecorder()

			(&Server{}).HandleGitHubAppWebhook(w, r)

			require.Equal(t, tc.status, w.Code)
			var queuedInstallations []int64
			require.NoError(t, database.DB(t.Context()).Model(&models.VCSProviderInstallationReconcileJob{}).
				Where("provider = ?", models.ProviderGitHub).Pluck("installation_id", &queuedInstallations).Error)
			assert.ElementsMatch(t, tc.queuedInstallations, queuedInstallations)
		})
	}
}

func signGitHubAppWebhookRequest(r *http.Request, payload, eventType, secret string) {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	r.Header.Set(gh.SHA256SignatureHeader, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	r.Header.Set(gh.EventTypeHeader, eventType)
}

func TestApplyGitHubCatalogWebhook(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	const installationID = int64(101)
	const repositoryID = int64(201)
	const accountID = int64(301)
	const requesterID = int64(401)

	require.NoError(t, models.ReplaceVCSProviderInstallRequests(db, models.ProviderGitHub, []models.VCSProviderInstallRequest{{
		RequestID:      501,
		AccountID:      gh.Ptr(accountID),
		AccountLogin:   "acme",
		AccountType:    "Organization",
		RequesterID:    requesterID,
		RequesterLogin: "octocat",
		RequestedAt:    time.Now(),
	}}))

	installation := &gh.Installation{
		ID:                  gh.Ptr(installationID),
		Account:             &gh.User{ID: gh.Ptr(accountID), Login: gh.Ptr("acme")},
		HTMLURL:             gh.Ptr("https://github.com/organizations/acme/settings/installations/101"),
		TargetType:          gh.Ptr("Organization"),
		RepositorySelection: gh.Ptr("selected"),
	}
	repository := &gh.Repository{
		ID:            gh.Ptr(repositoryID),
		FullName:      gh.Ptr("acme/api"),
		Private:       gh.Ptr(true),
		DefaultBranch: gh.Ptr("main"),
	}
	created := &gh.InstallationEvent{
		Action:       gh.Ptr("created"),
		Installation: installation,
		Repositories: []*gh.Repository{repository},
	}

	// Duplicate deliveries are idempotent.
	require.NoError(t, applyGitHubCatalogWebhook(db, created, installationID))
	require.NoError(t, applyGitHubCatalogWebhook(db, created, installationID))
	requests, err := models.ListVCSProviderInstallRequests(db, models.ProviderGitHub, requesterID)
	require.NoError(t, err)
	assert.Empty(t, requests)
	stored, err := models.FindVCSProviderRepository(db, models.ProviderGitHub, repositoryID)
	require.NoError(t, err)
	assert.Equal(t, "acme/api", stored.FullName)

	var jobCount int64
	require.NoError(t, db.Model(&models.VCSProviderRepositorySyncJob{}).Where("repository_id = ?", repositoryID).Count(&jobCount).Error)
	assert.Equal(t, int64(1), jobCount)
	var queuedJob models.VCSProviderRepositorySyncJob
	require.NoError(t, db.First(&queuedJob, "provider = ? AND repository_id = ?", models.ProviderGitHub, repositoryID).Error)
	assert.Equal(t, models.VCSProviderRepositorySyncPriorityInteractive, queuedJob.Priority)
	assert.WithinDuration(t, time.Now(), queuedJob.RunAt, time.Second)

	// A member event keeps its delayed refresh even when an immediate job is
	// already queued. GitHub can take time to publish collaborator changes.
	memberReceivedAt := time.Now()
	require.NoError(t, applyGitHubCatalogWebhook(db, &gh.MemberEvent{
		Action:       gh.Ptr("edited"),
		Repo:         repository,
		Installation: installation,
	}, installationID))
	require.NoError(t, db.First(&queuedJob, "provider = ? AND repository_id = ?", models.ProviderGitHub, repositoryID).Error)
	assert.WithinDuration(t, memberReceivedAt.Add(10*time.Second), queuedJob.RunAt, time.Second)

	// Member changes enqueue the repository again after the previous job is
	// complete so cached push access is refreshed.
	claimAt := time.Now().Add(time.Minute)
	job, err := models.ClaimVCSProviderRepositorySync(db, models.ProviderGitHub, claimAt, claimAt.Add(-time.Minute))
	require.NoError(t, err)
	require.NotNil(t, job)
	require.NoError(t, models.CompleteVCSProviderRepositorySync(db, models.ProviderGitHub, repositoryID, *job.LockedAt))
	require.NoError(t, applyGitHubCatalogWebhook(db, &gh.MemberEvent{
		Action:       gh.Ptr("edited"),
		Repo:         repository,
		Installation: installation,
	}, installationID))
	require.NoError(t, db.Model(&models.VCSProviderRepositorySyncJob{}).Where("repository_id = ?", repositoryID).Count(&jobCount).Error)
	assert.Equal(t, int64(1), jobCount)

	// Repository removal revokes catalog access immediately.
	require.NoError(t, applyGitHubCatalogWebhook(db, &gh.InstallationRepositoriesEvent{
		Action:              gh.Ptr("removed"),
		Installation:        installation,
		RepositoriesRemoved: []*gh.Repository{repository},
		RepositorySelection: gh.Ptr("selected"),
	}, installationID))
	_, err = models.FindVCSProviderRepository(db, models.ProviderGitHub, repositoryID)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)

	// Uninstall revokes every local binding while retaining integrations and
	// workflow references for inspection.
	binding, err := models.FindOrCreateVCSProviderBinding(db, r.Organization.ID, models.ProviderGitHub, installationID, "acme")
	require.NoError(t, err)
	otherOrganization := support.CreateOrganization(t, r, r.User)
	otherBinding, err := models.FindOrCreateVCSProviderBinding(db, otherOrganization.ID, models.ProviderGitHub, installationID, "acme")
	require.NoError(t, err)
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider: models.ProviderGitHub, InstallationID: installationID + 1, AccountLogin: "other",
	}))
	unaffected, err := models.FindOrCreateVCSProviderBinding(db, r.Organization.ID, models.ProviderGitHub, installationID+1, "other")
	require.NoError(t, err)
	require.NoError(t, db.First(unaffected, "id = ?", unaffected.ID).Error)
	require.NoError(t, models.UpsertVCSProviderRepositories(db, models.ProviderGitHub, installationID, []models.VCSProviderRepository{{
		RepositoryID: repositoryID, FullName: "acme/api",
	}}))
	for _, integration := range []*models.Integration{binding, otherBinding} {
		require.NoError(t, models.GrantVCSProviderBindingRepository(db, integration.ID, models.ProviderGitHub, repositoryID))
	}
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "github", Name: "GitHub", Type: models.NodeTypeComponent,
	}}, nil)
	require.NoError(t, db.Model(&models.CanvasNode{}).
		Where("workflow_id = ? AND node_id = ?", canvas.ID, "github").
		Update("app_installation_id", binding.ID).Error)
	deleted := &gh.InstallationEvent{
		Action:       gh.Ptr("deleted"),
		Installation: installation,
	}
	for delivery := 0; delivery < 2; delivery++ {
		require.NoError(t, applyGitHubCatalogWebhook(db, deleted, installationID))
		_, err = models.FindVCSProviderInstallation(db, models.ProviderGitHub, installationID)
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		_, err = models.FindVCSProviderRepository(db, models.ProviderGitHub, repositoryID)
		assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		for _, original := range []*models.Integration{binding, otherBinding, unaffected} {
			integrations, err := models.ListIntegrations(db, original.OrganizationID)
			require.NoError(t, err)
			index := slices.IndexFunc(integrations, func(integration models.Integration) bool { return integration.ID == original.ID })
			require.NotEqual(t, -1, index, "integration must survive uninstall")
			persisted := integrations[index]
			if original.ID == unaffected.ID {
				assert.Equal(t, models.IntegrationStateReady, persisted.State)
				assert.Equal(t, original.StateDescription, persisted.StateDescription)
				assert.True(t, persisted.UpdatedAt.Equal(*original.UpdatedAt))
				_, err = models.FindVCSProviderIntegrationBinding(db, original.ID)
				require.NoError(t, err)
				continue
			}
			assert.Equal(t, models.IntegrationStateError, persisted.State)
			assert.Contains(t, persisted.StateDescription, "uninstalled")
			assert.True(t, persisted.UpdatedAt.After(*original.UpdatedAt))
			_, err = models.FindVCSProviderIntegrationBinding(db, original.ID)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
			var grants int64
			require.NoError(t, db.Model(&models.VCSProviderIntegrationRepository{}).Where("integration_id = ?", original.ID).Count(&grants).Error)
			assert.Zero(t, grants)
		}
		var node models.CanvasNode
		require.NoError(t, db.First(&node, "workflow_id = ? AND node_id = ?", canvas.ID, "github").Error)
		require.NotNil(t, node.AppInstallationID)
		assert.Equal(t, binding.ID, *node.AppInstallationID)
	}
}

func TestGitHubCatalogReconcilesReusedRepositoryNames(t *testing.T) {
	support.Setup(t)
	db := database.DB(t.Context())
	installation := &gh.Installation{ID: gh.Ptr(int64(101)), Account: &gh.User{ID: gh.Ptr(int64(301)), Login: gh.Ptr("acme")}}
	add := func(id int64, name string) error {
		return applyGitHubCatalogWebhook(db, &gh.InstallationRepositoriesEvent{
			Installation: installation, Action: gh.Ptr("added"),
			RepositoriesAdded: []*gh.Repository{{ID: gh.Ptr(id), FullName: gh.Ptr(name)}},
		}, installation.GetID())
	}
	require.NoError(t, add(201, "acme/api"))
	require.NoError(t, add(202, "acme/API"))
	job, err := models.ClaimVCSProviderReconciliation(db, models.ProviderGitHub, time.Now().Add(time.Minute), time.Now())
	require.NoError(t, err)
	require.NotNil(t, job)
	_, err = models.FindVCSProviderRepository(db, models.ProviderGitHub, 201)
	require.NoError(t, err)
	_, err = models.FindVCSProviderRepository(db, models.ProviderGitHub, 202)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestApplyGitHubCatalogWebhookRefreshesDefaultBranch(t *testing.T) {
	support.Setup(t)
	db := database.DB(t.Context())
	const installationID = int64(808)
	const repositoryID = int64(909)
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider:       models.ProviderGitHub,
		InstallationID: installationID,
		AccountLogin:   "acme",
		AccountType:    "Organization",
	}))
	require.NoError(t, models.UpsertVCSProviderRepositories(db, models.ProviderGitHub, installationID, []models.VCSProviderRepository{{
		RepositoryID:  repositoryID,
		FullName:      "acme/api",
		Private:       true,
		DefaultBranch: "main",
	}}))

	require.NoError(t, applyGitHubCatalogWebhook(db, &gh.RepositoryEvent{
		Action: gh.Ptr("edited"),
		Repo: &gh.Repository{
			ID:            gh.Ptr(repositoryID),
			FullName:      gh.Ptr("acme/api"),
			Private:       gh.Ptr(true),
			DefaultBranch: gh.Ptr("master"),
		},
	}, installationID))
	stored := requireCatalogRepository(t, db, repositoryID)
	assert.Equal(t, "master", stored.DefaultBranch)
	assert.Equal(t, "acme/api", stored.FullName)
	assert.True(t, stored.Private)

	require.NoError(t, applyGitHubCatalogWebhook(db, &gh.RepositoryEvent{
		Action: gh.Ptr("renamed"),
		Repo: &gh.Repository{
			ID:            gh.Ptr(repositoryID),
			FullName:      gh.Ptr("acme/service"),
			Private:       gh.Ptr(true),
			DefaultBranch: gh.Ptr("master"),
		},
	}, installationID))
	stored = requireCatalogRepository(t, db, repositoryID)
	assert.Equal(t, "acme/service", stored.FullName)

	require.NoError(t, applyGitHubCatalogWebhook(db, &gh.RepositoryEvent{
		Action: gh.Ptr("publicized"),
		Repo: &gh.Repository{
			ID:            gh.Ptr(repositoryID),
			FullName:      gh.Ptr("acme/other"),
			Private:       gh.Ptr(false),
			DefaultBranch: gh.Ptr("develop"),
		},
	}, installationID))
	stored = requireCatalogRepository(t, db, repositoryID)
	assert.Equal(t, "acme/service", stored.FullName)
	assert.Equal(t, "master", stored.DefaultBranch)
	assert.True(t, stored.Private)

	require.NoError(t, applyGitHubCatalogWebhook(db, &gh.PushEvent{
		Created: gh.Ptr(true),
		Ref:     gh.Ptr("refs/heads/master"),
		Repo: &gh.PushEventRepository{
			ID:            gh.Ptr(repositoryID),
			FullName:      gh.Ptr("acme/service"),
			Private:       gh.Ptr(true),
			DefaultBranch: gh.Ptr("develop"),
		},
	}, installationID))
	require.NoError(t, applyGitHubCatalogWebhook(db, &gh.CreateEvent{
		Ref:          gh.Ptr("v1"),
		RefType:      gh.Ptr("tag"),
		MasterBranch: gh.Ptr("develop"),
		Repo: &gh.Repository{
			ID:            gh.Ptr(repositoryID),
			FullName:      gh.Ptr("acme/service"),
			Private:       gh.Ptr(true),
			DefaultBranch: gh.Ptr("develop"),
		},
	}, installationID))
	stored = requireCatalogRepository(t, db, repositoryID)
	assert.Equal(t, "master", stored.DefaultBranch)

	require.NoError(t, applyGitHubCatalogWebhook(db, &gh.CreateEvent{
		Ref:     gh.Ptr("develop"),
		RefType: gh.Ptr("branch"),
		Repo: &gh.Repository{
			ID:            gh.Ptr(repositoryID),
			FullName:      gh.Ptr("acme/service"),
			Private:       gh.Ptr(true),
			DefaultBranch: gh.Ptr("develop"),
		},
	}, installationID))
	stored = requireCatalogRepository(t, db, repositoryID)
	assert.Equal(t, "develop", stored.DefaultBranch)

	require.NoError(t, applyGitHubCatalogWebhook(db, &gh.CreateEvent{
		Ref:          gh.Ptr("trunk"),
		RefType:      gh.Ptr("branch"),
		MasterBranch: gh.Ptr("trunk"),
		Repo: &gh.Repository{
			ID:       gh.Ptr(repositoryID),
			FullName: gh.Ptr("acme/service"),
			Private:  gh.Ptr(true),
		},
	}, installationID))
	stored = requireCatalogRepository(t, db, repositoryID)
	assert.Equal(t, "trunk", stored.DefaultBranch)

	const missingID = int64(42)
	require.NoError(t, applyGitHubCatalogWebhook(db, &gh.RepositoryEvent{
		Action: gh.Ptr("edited"),
		Repo: &gh.Repository{
			ID:            gh.Ptr(missingID),
			FullName:      gh.Ptr("acme/missing"),
			Private:       gh.Ptr(false),
			DefaultBranch: gh.Ptr("main"),
		},
	}, installationID))
	_, err := models.FindVCSProviderRepository(db, models.ProviderGitHub, missingID)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	var jobs int64
	require.NoError(t, db.Model(&models.VCSProviderReconcileJob{}).
		Where("provider = ?", models.ProviderGitHub).
		Count(&jobs).Error)
	assert.Equal(t, int64(1), jobs)
}

func requireCatalogRepository(t *testing.T, db *gorm.DB, repositoryID int64) *models.VCSProviderRepository {
	t.Helper()
	stored, err := models.FindVCSProviderRepository(db, models.ProviderGitHub, repositoryID)
	require.NoError(t, err)
	return stored
}

func TestApplyGitHubCatalogWebhookRefreshesTeamAndOrganizationAccess(t *testing.T) {
	support.Setup(t)
	db := database.DB(t.Context())
	const installationID = int64(101)

	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider:       models.ProviderGitHub,
		InstallationID: installationID,
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, installationID, []models.VCSProviderRepository{
		{RepositoryID: 201, FullName: "acme/api"},
		{RepositoryID: 202, FullName: "acme/web"},
	}))
	queuedJobs := func(t *testing.T) map[int64]models.VCSProviderRepositorySyncPriority {
		t.Helper()
		var jobs []models.VCSProviderRepositorySyncJob
		require.NoError(t, db.Find(&jobs).Error)
		queued := make(map[int64]models.VCSProviderRepositorySyncPriority, len(jobs))
		for _, job := range jobs {
			queued[job.RepositoryID] = job.Priority
		}
		return queued
	}
	clearJobs := func(t *testing.T) {
		t.Helper()
		require.NoError(t, db.Where("1 = 1").Delete(&models.VCSProviderRepositorySyncJob{}).Error)
	}
	interactive := models.VCSProviderRepositorySyncPriorityInteractive
	background := models.VCSProviderRepositorySyncPriorityBackground
	repository := &gh.Repository{ID: gh.Ptr(int64(201))}

	cases := []struct {
		name  string
		event any
		want  map[int64]models.VCSProviderRepositorySyncPriority
		delay time.Duration
	}{
		{
			name:  "team added to a repository",
			event: &gh.TeamAddEvent{Repo: repository},
			want:  map[int64]models.VCSProviderRepositorySyncPriority{201: interactive},
			delay: githubRepositoryAccessChangeDelay,
		},
		{
			name:  "team removed from a repository",
			event: &gh.TeamEvent{Action: gh.Ptr("removed_from_repository"), Repo: repository},
			want:  map[int64]models.VCSProviderRepositorySyncPriority{201: interactive},
			delay: githubRepositoryAccessChangeDelay,
		},
		{
			name:  "team repository outside the catalog",
			event: &gh.TeamAddEvent{Repo: &gh.Repository{ID: gh.Ptr(int64(999))}},
			want:  map[int64]models.VCSProviderRepositorySyncPriority{},
		},
		{
			name:  "team deleted",
			event: &gh.TeamEvent{Action: gh.Ptr("deleted")},
			want:  map[int64]models.VCSProviderRepositorySyncPriority{201: background, 202: background},
			delay: githubInstallationAccessChangeDelay,
		},
		{
			name:  "team renamed",
			event: &gh.TeamEvent{Action: gh.Ptr("edited")},
			want:  map[int64]models.VCSProviderRepositorySyncPriority{},
		},
		{
			name:  "team member removed",
			event: &gh.MembershipEvent{Action: gh.Ptr("removed")},
			want:  map[int64]models.VCSProviderRepositorySyncPriority{201: background, 202: background},
			delay: githubInstallationAccessChangeDelay,
		},
		{
			name:  "organization member removed",
			event: &gh.OrganizationEvent{Action: gh.Ptr("member_removed")},
			want:  map[int64]models.VCSProviderRepositorySyncPriority{201: background, 202: background},
			delay: githubInstallationAccessChangeDelay,
		},
		{
			name:  "organization member invited",
			event: &gh.OrganizationEvent{Action: gh.Ptr("member_invited")},
			want:  map[int64]models.VCSProviderRepositorySyncPriority{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearJobs(t)
			before := time.Now()
			require.NoError(t, applyGitHubCatalogWebhook(db, tc.event, installationID))
			after := time.Now()

			assert.Equal(t, tc.want, queuedJobs(t))
			var jobs []models.VCSProviderRepositorySyncJob
			require.NoError(t, db.Find(&jobs).Error)
			for _, job := range jobs {
				assert.False(t, job.RunAt.Before(before.Add(tc.delay).Truncate(time.Microsecond)),
					"repository %d must wait for GitHub to publish the change", job.RepositoryID)
				assert.False(t, job.RunAt.After(after.Add(tc.delay)),
					"repository %d must not wait longer than the access change delay", job.RepositoryID)
			}
		})
	}
}

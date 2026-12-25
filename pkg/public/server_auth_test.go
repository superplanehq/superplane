package public

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/markbates/goth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func setupTestServer(r *support.ResourceRegistry, t *testing.T) (*Server, *models.Account, string) {
	// Set test environment variables
	os.Setenv("GITHUB_CLIENT_ID", "test-client-id")
	os.Setenv("GITHUB_CLIENT_SECRET", "test-client-secret")
	os.Setenv("GOOGLE_CLIENT_ID", "test-google-client-id")
	os.Setenv("GOOGLE_CLIENT_SECRET", "test-google-client-secret")
	os.Setenv("BASE_URL", "http://localhost:8000")

	signer := jwt.NewSigner("test-client-secret")
	oidcProvider := support.NewOIDCProvider()
	server, err := NewServer(r.Encryptor, r.Registry, signer, oidcProvider, "", "", "", "test", "/app/templates", r.AuthService, false, nil)
	require.NoError(t, err)

	token, err := authentication.GenerateAccountToken(signer, r.Account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)

	installBillingHTTPTestRoutes(server, r)
	server.RegisterWebSocketRoutes()
	server.RegisterWebRoutes("")

	return server, r.Account, token
}

func TestPublicWebPagesBlockFraming(t *testing.T) {
	server, _, _ := setupTestServer(support.Setup(t), t)
	handler := server.httpHandler()

	for _, path := range []string{"/", "/login"} {
		t.Run(path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))

			require.Equal(t, http.StatusOK, rec.Code)
			assert.Contains(t, rec.Body.String(), `id="root"`)
			assertFramingDenied(t, rec.Result().Header)
		})
	}
}

func assertFramingDenied(t *testing.T, headers http.Header) {
	t.Helper()
	assert.Equal(t, []string{"DENY"}, headers.Values("X-Frame-Options"))
	assert.Contains(t, headers.Values("Content-Security-Policy"), "frame-ancestors 'none'")
}

func Test__Logout(t *testing.T) {
	r := support.Setup(t)
	server, _, token := setupTestServer(r, t)

	for _, tc := range []struct {
		name   string
		method string
		site   string
		status int
	}{
		{"GET cannot sign out", http.MethodGet, "same-origin", http.StatusMethodNotAllowed},
		{"a different origin cannot sign out", http.MethodPost, "same-site", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "/logout", nil)
			req.Header.Set("Sec-Fetch-Site", tc.site)
			req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
			w := httptest.NewRecorder()
			server.Router.ServeHTTP(w, req)

			assert.Equal(t, tc.status, w.Code)
			assert.Empty(t, w.Result().Cookies())
		})
	}

	req := httptest.NewRequest(http.MethodPost, "/logout?redirect=%2Fsetup", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(&http.Cookie{
		Name:  "account_token",
		Value: token,
	})

	w := httptest.NewRecorder()
	server.Router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusSeeOther, w.Code)
	assert.Equal(t, "/login?redirect=%2Fsetup", w.Header().Get("Location"))

	// Check that auth cookie was cleared
	cookies := w.Result().Cookies()
	var authCookie *http.Cookie
	for _, cookie := range cookies {
		if cookie.Name == "account_token" {
			authCookie = cookie
			break
		}
	}
	require.NotNil(t, authCookie)
	assert.Equal(t, "", authCookie.Value)
	assert.Equal(t, -1, authCookie.MaxAge)
}

func Test__GitHubAppSetup_installRequestWithoutSessionReturnsToApp(t *testing.T) {
	r := support.Setup(t)
	server, _, _ := setupTestServer(r, t)

	req := httptest.NewRequest(
		http.MethodGet,
		server.BasePath+"/github/app/setup?state=csrf&setup_action=request",
		nil,
	)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusFound, rec.Code)
	assert.Equal(t, "/", rec.Header().Get("Location"))
	assertNoGitHubAppInstallationReconciliation(t)
}

func TestPublicGitHubAppSetupRedirectsWithoutReconciling(t *testing.T) {
	r := support.Setup(t)
	server, _, token := setupTestServer(r, t)
	rejectGitHubAppSetupLookups(t)
	invalidState, err := githubcommon.SignHostedAppInstallState("wrong-secret", githubcommon.HostedAppInstallTarget{
		OrganizationID: r.Organization.ID,
		OnboardingID:   uuid.New(),
	})
	require.NoError(t, err)

	assertRedirect := func(t *testing.T, action, state, session, redirect string) {
		t.Helper()
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, githubAppSetupRequest(action, state, session))
		assert.Equal(t, http.StatusFound, rec.Code)
		assert.Equal(t, redirect, rec.Header().Get("Location"))
		assertNoGitHubAppInstallationReconciliation(t)
	}

	for _, action := range []string{"install", "update"} {
		t.Run(action+" without state or a catalog match", func(t *testing.T) {
			assertRedirect(t, action, "", "", "/")
		})
		t.Run(action+" with invalid state", func(t *testing.T) {
			assertRedirect(t, action, invalidState, "", "/")
		})
	}

	db := database.DB(t.Context())
	accountID := int64(301)
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider:       models.ProviderGitHub,
		InstallationID: githubAppSetupInstallationID,
		AccountID:      &accountID,
		AccountLogin:   "acme",
	}))
	t.Run("installation without a stored request returns home", func(t *testing.T) {
		assertRedirect(t, "install", "", "", "/")
	})

	require.NoError(t, models.ReplaceVCSProviderInstallRequests(db, models.ProviderGitHub, []models.VCSProviderInstallRequest{{
		RequestID:    101,
		AccountID:    &accountID,
		AccountLogin: "acme",
		RequesterID:  42,
		RequestedAt:  time.Now(),
	}}))
	installation, err := models.FindVCSProviderInstallation(db, models.ProviderGitHub, githubAppSetupInstallationID)
	require.NoError(t, err)
	require.NoError(t, installation.RecordRequestApproval(db, time.Now().Add(time.Minute)))
	t.Run("stored approval opens the confirmation page without a session", func(t *testing.T) {
		assertRedirect(t, "install", "", "", "/github/approved")
	})
	t.Run("stored approval opens the confirmation page with a session", func(t *testing.T) {
		_, err := models.CreateFactory(db, r.Organization.ID, "Payments", "", "PAY")
		require.NoError(t, err)
		assertRedirect(t, "install", "", token, "/github/approved")
	})
}

func Test__GetAccount(t *testing.T) {
	r := support.Setup(t)
	server, _, token := setupTestServer(r, t)

	t.Run("no authenticated account -> unauthorized", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "/account", nil)
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, req)
		assert.Equal(t, http.StatusUnauthorized, response.Code)
		assert.Empty(t, response.Header().Get("Location"))
	})

	t.Run("authenticated account -> authorized", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "/account", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, req)
		assert.Equal(t, http.StatusOK, response.Code)
	})
	t.Run("signup credit is available only before this account claims it", func(t *testing.T) {
		t.Setenv(billing.BillingEnabledEnv, "yes")
		readCredit := func(accountToken string) int64 {
			req := httptest.NewRequest(http.MethodGet, "/account", nil)
			req.AddCookie(&http.Cookie{Name: "account_token", Value: accountToken})
			response := httptest.NewRecorder()
			server.Router.ServeHTTP(response, req)
			require.Equal(t, http.StatusOK, response.Code)
			var account AccountResponse
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &account))
			return account.AvailableSignupCreditCents
		}
		require.Zero(t, readCredit(token)) // The setup account has already claimed its credit.
		newAccount, err := models.CreateAccount("New owner", uuid.NewString()+"@example.com")
		require.NoError(t, err)
		newToken, err := authentication.GenerateAccountToken(server.jwt, newAccount.ID.String(), time.Now(), time.Hour)
		require.NoError(t, err)
		require.Equal(t, billing.SignupCreditCents, readCredit(newToken))
	})
}

func Test__ListAccountOrganizations(t *testing.T) {
	r := support.Setup(t)
	server, _, token := setupTestServer(r, t)

	t.Run("no authenticated account -> unauthorized", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "/organizations", nil)
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, req)
		assert.Equal(t, http.StatusUnauthorized, response.Code)
		assert.Empty(t, response.Header().Get("Location"))
	})

	t.Run("authenticated account -> authorized", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, "/organizations", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, req)
		assert.Equal(t, http.StatusOK, response.Code)
	})

	t.Run("marks unfinished initial organizations", func(t *testing.T) {
		pendingOrg, err := models.CreateOrganization("pending-"+uuid.NewString(), "Pending Org")
		require.NoError(t, err)
		_, err = models.CreateUser(pendingOrg.ID, r.Account.ID, r.Account.Email, r.Account.Name)
		require.NoError(t, err)

		factory, err := models.CreateFactory(database.DB(t.Context()), pendingOrg.ID, support.RandomName("factory"), "", "")
		require.NoError(t, err)
		require.NoError(t, factory.SetInitialOnboardingAttempt(database.DB(t.Context()), uuid.New()))

		req, _ := http.NewRequest(http.MethodGet, "/organizations", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, req)
		require.Equal(t, http.StatusOK, response.Code)

		var body []struct {
			ID                       string `json:"id"`
			InitialOnboardingPending bool   `json:"initialOnboardingPending"`
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))

		var pendingMarked, setupMarked bool
		var pendingFound bool
		for _, organization := range body {
			if organization.ID == pendingOrg.ID.String() {
				pendingFound = true
				pendingMarked = organization.InitialOnboardingPending
			}
			if organization.ID == r.Organization.ID.String() {
				setupMarked = organization.InitialOnboardingPending
			}
		}
		assert.True(t, pendingFound)
		assert.True(t, pendingMarked)
		assert.False(t, setupMarked)
	})
}

func TestServer_ProviderConfiguration(t *testing.T) {
	t.Setenv("BITBUCKET_CLIENT_ID", "")
	t.Setenv("BITBUCKET_CLIENT_SECRET", "")
	// Test with no providers configured
	os.Unsetenv("GITHUB_CLIENT_ID")
	os.Unsetenv("GITHUB_CLIENT_SECRET")
	os.Unsetenv("GOOGLE_CLIENT_ID")
	os.Unsetenv("GOOGLE_CLIENT_SECRET")

	providers := getOAuthProviders()
	assert.Empty(t, providers)

	// Test with GitHub configured
	os.Setenv("GITHUB_CLIENT_ID", "test-client-id")
	os.Setenv("GITHUB_CLIENT_SECRET", "test-client-secret")
	os.Setenv("BASE_URL", "http://localhost:8000")

	providers = getOAuthProviders()
	assert.Contains(t, providers, "github")
	assert.Equal(t, "test-client-id", providers["github"].Key)
	assert.Equal(t, "test-client-secret", providers["github"].Secret)
	assert.Equal(t, "http://localhost:8000/auth/github/callback", providers["github"].CallbackURL)

	// Test with Google configured
	os.Setenv("GOOGLE_CLIENT_ID", "test-google-client-id")
	os.Setenv("GOOGLE_CLIENT_SECRET", "test-google-client-secret")

	providers = getOAuthProviders()
	assert.Contains(t, providers, "google")
	assert.Equal(t, "test-google-client-id", providers["google"].Key)
	assert.Equal(t, "test-google-client-secret", providers["google"].Secret)
	assert.Equal(t, "http://localhost:8000/auth/google/callback", providers["google"].CallbackURL)

	// Test with both providers configured
	assert.Contains(t, providers, "github")
	assert.Contains(t, providers, "google")
	assert.Len(t, providers, 2)
}

func TestServer_AuthIntegration(t *testing.T) {
	r := support.Setup(t)
	server, _, _ := setupTestServer(r, t)

	t.Run("should block signup when configured", func(t *testing.T) {

		signer := jwt.NewSigner("test-client-secret")
		oidcProvider := support.NewOIDCProvider()
		blockedServer, err := NewServer(r.Encryptor, r.Registry, signer, oidcProvider, "", "localhost", "", "test", "/app/templates", r.AuthService, true, nil)
		require.NoError(t, err)

		handler := blockedServer.authHandler
		gothUser := goth.User{
			UserID:   "99999",
			Email:    "newuser@example.com",
			Name:     "New User",
			Provider: "github",
		}

		resultAccount, err := handler.FindOrCreateAccountForProvider(gothUser)
		require.Error(t, err)
		assert.Equal(t, authentication.SignupDisabledError, err.Error())
		assert.Nil(t, resultAccount)
	})

	t.Run("should create new account when signup allowed", func(t *testing.T) {
		handler := server.authHandler
		gothUser := goth.User{
			UserID:   "88888",
			Email:    "brandnew@example.com",
			Name:     "Brand New User",
			Provider: "google",
		}

		resultAccount, err := handler.FindOrCreateAccountForProvider(gothUser)
		require.NoError(t, err)

		assert.NotNil(t, resultAccount)
		assert.Equal(t, gothUser.Email, resultAccount.Email)
		assert.Equal(t, gothUser.Name, resultAccount.Name)
	})
}

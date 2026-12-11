package authentication

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/markbates/goth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/githubapp"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/supportsession"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

type authConfigResponse struct {
	SignupEnabled               bool `json:"signupEnabled"`
	SignupsBlockedByEnvironment bool `json:"signupsBlockedByEnvironment"`
}

func setupAuthHandler(t *testing.T, blockSignup bool) (*Handler, *support.ResourceRegistry) {
	r := support.Setup(t)
	t.Cleanup(func() { r.Close() })

	signer := jwt.NewSigner("test-secret")
	handler := NewHandler(signer, r.AuthService, "test", "/templates", blockSignup, false, false)
	return handler, r
}

func TestSignedAccountStateRejectsExternalRedirect(t *testing.T) {
	handler := &Handler{jwtSigner: jwt.NewSigner("test-secret")}
	accountID := uuid.NewString()

	connectState, err := handler.signConnectState(accountID, models.ProviderGitHub, "https://attacker.example")
	require.NoError(t, err)
	_, err = handler.parseConnectState(connectState)
	assert.ErrorContains(t, err, "invalid connect state")

	linkState, err := handler.signLinkState(accountID, models.ProviderGitHub, "//attacker.example")
	require.NoError(t, err)
	_, err = handler.parseLinkState(linkState)
	assert.ErrorContains(t, err, "invalid link state")
}

func TestHandler_InitializeProviders_UsesEmailOnlyGitHubScope(t *testing.T) {
	handler := &Handler{}
	handler.InitializeProviders(map[string]ProviderConfig{
		models.ProviderGitHub: {
			Key:         "client-id",
			Secret:      "client-secret",
			CallbackURL: "https://app.example/auth/github/callback",
		},
	})

	provider, err := goth.GetProvider(models.ProviderGitHub)
	require.NoError(t, err)
	session, err := provider.BeginAuth("state")
	require.NoError(t, err)
	authorizeURL, err := session.GetAuthURL()
	require.NoError(t, err)
	parsed, err := url.Parse(authorizeURL)
	require.NoError(t, err)
	assert.Equal(t, "user:email", parsed.Query().Get("scope"))
}

func TestUseRealProviderAuthInDevelopment(t *testing.T) {
	t.Run("uses GitHub OAuth for an explicit account connection", func(t *testing.T) {
		request := mux.SetURLVars(
			httptest.NewRequest(http.MethodGet, "/auth/github?intent=connect", nil),
			map[string]string{"provider": models.ProviderGitHub},
		)

		assert.True(t, useRealProviderAuthInDevelopment(request))
	})

	t.Run("keeps automatic development sign-in", func(t *testing.T) {
		request := mux.SetURLVars(
			httptest.NewRequest(http.MethodGet, "/auth/github", nil),
			map[string]string{"provider": models.ProviderGitHub},
		)

		assert.False(t, useRealProviderAuthInDevelopment(request))
	})
}

func TestHandler_handleAuth_AccountPicker(t *testing.T) {
	handler, r := setupAuthHandler(t, false)
	handler.InitializeProviders(map[string]ProviderConfig{
		models.ProviderGitHub: {
			Key:         "client-id",
			Secret:      "client-secret",
			CallbackURL: "https://app.example/auth/github/callback",
		},
		models.ProviderBitbucket: {
			Key:         "bitbucket-client-id",
			Secret:      "bitbucket-client-secret",
			CallbackURL: "https://app.example/auth/bitbucket/callback",
		},
	})

	authorizeURL := func(t *testing.T, provider, target string, withSession bool) *url.URL {
		request := mux.SetURLVars(
			httptest.NewRequest(http.MethodGet, target, nil),
			map[string]string{"provider": provider},
		)
		if withSession {
			token, err := handler.jwtSigner.GenerateWithClaims(time.Hour, map[string]string{
				"sub":             r.Account.ID.String(),
				sessionStartClaim: strconv.FormatInt(time.Now().Unix(), 10),
			})
			require.NoError(t, err)
			request.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		}
		recorder := httptest.NewRecorder()

		handler.handleAuth(recorder, request)

		require.Equal(t, http.StatusTemporaryRedirect, recorder.Code)
		location, err := url.Parse(recorder.Header().Get("Location"))
		require.NoError(t, err)
		return location
	}

	t.Run("asks GitHub to show the account picker when connecting an account", func(t *testing.T) {
		location := authorizeURL(t, models.ProviderGitHub, "/auth/github?intent=connect&redirect=/onboarding", true)
		query := location.Query()

		assert.Equal(t, "github.com", location.Host)
		assert.Equal(t, "select_account", query.Get("prompt"))
		assert.Equal(t, "user:email", query.Get("scope"))
		assert.NotEmpty(t, query.Get("state"))
	})

	t.Run("asks Bitbucket to show the account picker when connecting an account", func(t *testing.T) {
		location := authorizeURL(t, models.ProviderBitbucket, "/auth/bitbucket?intent=connect&redirect=/onboarding", true)
		query := location.Query()

		assert.Equal(t, "bitbucket.org", location.Host)
		assert.Equal(t, "/site/oauth2/authorize", location.Path)
		assert.Equal(t, "select_account", query.Get("prompt"))
		assert.Equal(t, "bitbucket-client-id", query.Get("client_id"))
		assert.NotEmpty(t, query.Get("state"))
	})

	t.Run("keeps sign-in on the active GitHub account", func(t *testing.T) {
		location := authorizeURL(t, models.ProviderGitHub, "/auth/github", false)

		assert.Equal(t, "github.com", location.Host)
		assert.Empty(t, location.Query().Get("prompt"))
	})
}

func TestHandler_handleAuth_UsesEnvironmentGitHubClient(t *testing.T) {
	handler, r := setupAuthHandler(t, false)
	t.Setenv("GITHUB_CLIENT_ID", "Iv1.env")
	t.Setenv("GITHUB_CLIENT_SECRET", "env-secret")
	t.Setenv("BASE_URL", "https://azure.example")
	t.Setenv(config.EnvGitHubAppID, "")
	t.Setenv(config.EnvGitHubAppSlug, "")
	t.Setenv(config.EnvGitHubAppPrivateKey, "")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "")
	goth.ClearProviders()
	t.Cleanup(func() { goth.ClearProviders() })
	handler.InitializeProviders(map[string]ProviderConfig{
		models.ProviderGitHub: {
			Key:         "Iv1.env",
			Secret:      "env-secret",
			CallbackURL: "https://azure.example/auth/github/callback",
		},
	})

	token, err := handler.jwtSigner.GenerateWithClaims(time.Hour, map[string]string{
		"sub":             r.Account.ID.String(),
		sessionStartClaim: strconv.FormatInt(time.Now().Unix(), 10),
	})
	require.NoError(t, err)
	request := mux.SetURLVars(
		httptest.NewRequest(http.MethodGet, "/auth/github?intent=connect&redirect=/demo/workspaces/new/setup", nil),
		map[string]string{"provider": models.ProviderGitHub},
	)
	request.AddCookie(&http.Cookie{Name: "account_token", Value: token})
	recorder := httptest.NewRecorder()

	handler.handleAuth(recorder, request)

	require.Equal(t, http.StatusTemporaryRedirect, recorder.Code)
	location, err := url.Parse(recorder.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "github.com", location.Host)
	assert.Equal(t, "Iv1.env", location.Query().Get("client_id"))
	assert.Equal(t, "https://azure.example/auth/github/callback", location.Query().Get("redirect_uri"))
}

func TestHandler_handleAuth_NamesMissingGitHubClient(t *testing.T) {
	handler, r := setupAuthHandler(t, false)
	goth.ClearProviders()
	t.Cleanup(func() { goth.ClearProviders() })

	token, err := handler.jwtSigner.GenerateWithClaims(time.Hour, map[string]string{
		"sub":             r.Account.ID.String(),
		sessionStartClaim: strconv.FormatInt(time.Now().Unix(), 10),
	})
	require.NoError(t, err)
	request := mux.SetURLVars(
		httptest.NewRequest(http.MethodGet, "/auth/github?intent=connect&redirect=/settings", nil),
		map[string]string{"provider": models.ProviderGitHub},
	)
	request.AddCookie(&http.Cookie{Name: "account_token", Value: token})
	recorder := httptest.NewRecorder()

	handler.handleAuth(recorder, request)

	require.Equal(t, http.StatusBadRequest, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "set GITHUB_CLIENT_ID and GITHUB_CLIENT_SECRET")
}

func TestHandler_handleAuthConfig_IgnoresInstallationGitHubApp(t *testing.T) {
	goth.ClearProviders()
	t.Cleanup(func() { goth.ClearProviders() })

	r := support.Setup(t)
	t.Cleanup(func() { r.Close() })
	handler := NewHandler(jwt.NewSigner("test-secret"), r.AuthService, "development", "/templates", false, false, false)
	t.Setenv("GITHUB_CLIENT_ID", "")
	t.Setenv("GITHUB_CLIENT_SECRET", "")
	t.Setenv("BASE_URL", "https://azure.example")
	t.Setenv(config.EnvGitHubAppID, "")
	t.Setenv(config.EnvGitHubAppSlug, "")
	t.Setenv(config.EnvGitHubAppPrivateKey, "")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "")
	require.NoError(t, githubapp.Save(t.Context(), database.DB(t.Context()), r.Encryptor, config.GitHubHostedAppConfig{
		ID:            44,
		Slug:          "superplane-self",
		PrivateKey:    "pem",
		WebhookSecret: "whsec",
	}))

	recorder := httptest.NewRecorder()
	handler.handleAuthConfig(recorder, httptest.NewRequest(http.MethodGet, "/auth/config", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	var body struct {
		Providers []string `json:"providers"`
	}
	require.NoError(t, json.NewDecoder(recorder.Body).Decode(&body))
	assert.NotContains(t, body.Providers, models.ProviderGitHub)
}

func TestHandler_handleAuthConfig(t *testing.T) {
	t.Run("reports environment signup block separately from effective signup status", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, true)
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/auth/config", nil)

		handler.handleAuthConfig(recorder, request)

		require.Equal(t, http.StatusOK, recorder.Code)

		var response authConfigResponse
		require.NoError(t, json.NewDecoder(recorder.Body).Decode(&response))
		assert.False(t, response.SignupEnabled)
		assert.True(t, response.SignupsBlockedByEnvironment)
	})

	t.Run("reports admin signup state when environment allows signups", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/auth/config", nil)

		handler.handleAuthConfig(recorder, request)

		require.Equal(t, http.StatusOK, recorder.Code)

		var response authConfigResponse
		require.NoError(t, json.NewDecoder(recorder.Body).Decode(&response))
		assert.True(t, response.SignupEnabled)
		assert.False(t, response.SignupsBlockedByEnvironment)
	})
}

func TestSignupsEnabledFromMetadata(t *testing.T) {
	t.Run("defaults to enabled when metadata cannot be loaded", func(t *testing.T) {
		assert.True(t, signupsEnabledFromMetadata(nil, assert.AnError))
	})

	t.Run("uses stored installation setting", func(t *testing.T) {
		assert.True(t, signupsEnabledFromMetadata(&models.InstallationMetadata{SignupsEnabled: true}, nil))
		assert.False(t, signupsEnabledFromMetadata(&models.InstallationMetadata{SignupsEnabled: false}, nil))
	})
}

func TestHandler_handleMagicCodeRequest_BlockedAccount(t *testing.T) {
	handler, _ := setupAuthHandler(t, false)
	handler.magicCodeEnabled = true

	account, err := models.CreateAccount("Blocked Magic User", "blocked-magic-request@example.com")
	require.NoError(t, err)
	require.NoError(t, account.Block(database.Conn(), time.Now()))

	form := url.Values{"email": {account.Email}}
	req := httptest.NewRequest(http.MethodPost, "/auth/magic-code/request", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()

	handler.handleMagicCodeRequest(recorder, req)

	assert.Equal(t, http.StatusOK, recorder.Code)
	count, err := models.CountRecentMagicCodes(account.Email, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	assert.Zero(t, count)
}

func TestHandler_findOrCreateAccountForProvider(t *testing.T) {
	t.Run("should find existing account by provider and update email when changed", func(t *testing.T) {
		handler, r := setupAuthHandler(t, false)

		originalEmail := "original@example.com"
		account, err := models.CreateAccount("Test User", originalEmail)
		require.NoError(t, err)

		provider := &models.AccountProvider{
			AccountID:  account.ID,
			Provider:   "github",
			ProviderID: "12345",
			Username:   "testuser",
			Email:      originalEmail,
			Name:       account.Name,
		}
		err = database.Conn().Create(provider).Error
		require.NoError(t, err)

		user := &models.User{
			OrganizationID: r.Organization.ID,
			AccountID:      &account.ID,
			Email:          &originalEmail,
			Name:           account.Name,
		}
		err = database.Conn().Create(user).Error
		require.NoError(t, err)

		newEmail := "newemail@example.com"
		gothUser := goth.User{
			UserID:   "12345",
			Email:    newEmail,
			Name:     "Test User",
			Provider: "github",
		}

		otherProvider := &models.AccountProvider{
			AccountID:  account.ID,
			Provider:   "google",
			ProviderID: "67890",
			Username:   "testuser2",
			Email:      originalEmail,
			Name:       account.Name,
		}
		err = database.Conn().Create(otherProvider).Error
		require.NoError(t, err)

		resultAccount, wasCreated, err := handler.findOrCreateAccountForProvider(t.Context(), gothUser, false)
		require.NoError(t, err)

		assert.Equal(t, account.ID, resultAccount.ID)
		assert.False(t, wasCreated)
		assert.Equal(t, newEmail, resultAccount.Email)

		var accountFromDB models.Account
		err = database.Conn().Where("id = ?", account.ID).First(&accountFromDB).Error
		require.NoError(t, err)
		assert.Equal(t, newEmail, accountFromDB.Email)

		var userFromDB models.User
		err = database.Conn().Where("id = ?", user.ID).First(&userFromDB).Error
		require.NoError(t, err)
		assert.Equal(t, newEmail, userFromDB.GetEmail())

		var providerFromDB models.AccountProvider
		err = database.Conn().Where("id = ?", provider.ID).First(&providerFromDB).Error
		require.NoError(t, err)
		assert.Equal(t, newEmail, providerFromDB.Email)

		var otherProviderFromDB models.AccountProvider
		err = database.Conn().Where("id = ?", otherProvider.ID).First(&otherProviderFromDB).Error
		require.NoError(t, err)
		assert.Equal(t, originalEmail, otherProviderFromDB.Email, "Other provider should keep original email")
	})

	t.Run("should find existing account by email when provider not found", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)

		email := "test@example.com"
		account, err := models.CreateAccount("Test User", email)
		require.NoError(t, err)

		gothUser := goth.User{
			UserID:   "67890",
			Email:    email,
			Name:     "Test User",
			Provider: "google",
		}

		resultAccount, wasCreated, err := handler.findOrCreateAccountForProvider(t.Context(), gothUser, false)
		require.NoError(t, err)

		assert.Equal(t, account.ID, resultAccount.ID)
		assert.False(t, wasCreated)
		assert.Equal(t, email, resultAccount.Email)
	})

	t.Run("should reject blocked provider account before updating its email", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)

		originalEmail := "blocked-provider@example.com"
		account, err := models.CreateAccount("Blocked Provider User", originalEmail)
		require.NoError(t, err)
		require.NoError(t, database.Conn().Create(&models.AccountProvider{
			AccountID:  account.ID,
			Provider:   "github",
			ProviderID: "blocked-provider-id",
			Email:      originalEmail,
			Name:       account.Name,
		}).Error)
		require.NoError(t, account.Block(database.Conn(), time.Now()))

		resultAccount, wasCreated, err := handler.findOrCreateAccountForProvider(t.Context(), goth.User{
			UserID:   "blocked-provider-id",
			Email:    "updated-blocked-provider@example.com",
			Name:     account.Name,
			Provider: "github",
		}, false)

		require.ErrorIs(t, err, models.ErrAccountBlocked)
		assert.Nil(t, resultAccount)
		assert.False(t, wasCreated)

		account, err = models.FindAccountByID(account.ID.String())
		require.NoError(t, err)
		assert.Equal(t, originalEmail, account.Email)
	})

	t.Run("should reject blocked account found by email", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)

		account, err := models.CreateAccount("Blocked Email User", "blocked-email@example.com")
		require.NoError(t, err)
		require.NoError(t, account.Block(database.Conn(), time.Now()))

		resultAccount, wasCreated, err := handler.findOrCreateAccountForProvider(t.Context(), goth.User{
			UserID:   "new-provider-id",
			Email:    account.Email,
			Name:     account.Name,
			Provider: "google",
		}, false)

		require.ErrorIs(t, err, models.ErrAccountBlocked)
		assert.Nil(t, resultAccount)
		assert.False(t, wasCreated)
	})

	t.Run("should create new account when not found and signup allowed", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)

		gothUser := goth.User{
			UserID:   "99999",
			Email:    "newuser@example.com",
			Name:     "New User",
			Provider: "github",
		}

		resultAccount, wasCreated, err := handler.findOrCreateAccountForProvider(t.Context(), gothUser, true)
		require.NoError(t, err)

		assert.NotNil(t, resultAccount)
		assert.True(t, wasCreated)
		assert.Equal(t, gothUser.Email, resultAccount.Email)
		assert.Equal(t, gothUser.Name, resultAccount.Name)

		var accountFromDB models.Account
		err = database.Conn().Where("id = ?", resultAccount.ID).First(&accountFromDB).Error
		require.NoError(t, err)
		assert.Equal(t, gothUser.Email, accountFromDB.Email)
	})

	t.Run("should return signup disabled when account creation is unavailable", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, true)

		gothUser := goth.User{
			UserID:   "88888",
			Email:    "blocked@example.com",
			Name:     "Blocked User",
			Provider: "github",
		}

		resultAccount, wasCreated, err := handler.findOrCreateAccountForProvider(t.Context(), gothUser, false)
		require.Error(t, err)
		assert.ErrorIs(t, err, errSignupDisabled)
		assert.Nil(t, resultAccount)
		assert.False(t, wasCreated)
	})
}

func attachGitHubIdentity(t *testing.T, account *models.Account, providerID string) {
	t.Helper()
	require.NoError(t, database.Conn().Create(&models.AccountProvider{
		AccountID:  account.ID,
		Provider:   models.ProviderGitHub,
		ProviderID: providerID,
		Email:      account.Email,
		Name:       account.Name,
		AvatarURL:  "https://avatars.example/" + providerID + ".png",
	}).Error)
}

func TestGetRedirectURL(t *testing.T) {
	t.Run("should return home page when no redirect parameter", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/login", nil)

		redirectURL := getRedirectURL(req)

		assert.Equal(t, "/", redirectURL)
	})

	t.Run("should return redirect URL from redirect parameter", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/login?redirect=%2Fcanvases", nil)

		redirectURL := getRedirectURL(req)

		assert.Equal(t, "/canvases", redirectURL)
	})

	t.Run("should return redirect URL from state parameter", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/callback?state=%2Fcanvases%2F123", nil)

		redirectURL := getRedirectURL(req)

		assert.Equal(t, "/canvases/123", redirectURL)
	})

	t.Run("should return redirect URL from signup state parameter", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/callback?state=signup%3A%252Fcanvases%252F123", nil)

		redirectURL := getRedirectURL(req)

		assert.Equal(t, "/canvases/123", redirectURL)
	})

	t.Run("should reject absolute URLs", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/login?redirect=http%3A//evil.com", nil)

		redirectURL := getRedirectURL(req)

		assert.Equal(t, "/", redirectURL)
	})

	t.Run("should reject protocol-relative URLs", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/login?redirect=%2F%2Fevil.com", nil)

		redirectURL := getRedirectURL(req)

		assert.Equal(t, "/", redirectURL)
	})

	t.Run("should reject encoded protocol-relative and backslash URLs", func(t *testing.T) {
		for _, redirect := range []string{"/%2f%2fevil.com", `/\evil.com`} {
			req := httptest.NewRequest(http.MethodGet, "/login?redirect="+url.QueryEscape(redirect), nil)
			assert.Equal(t, "/", getRedirectURL(req))
		}
	})
}

func TestIsValidRedirectURLKeepsAFragment(t *testing.T) {
	assert.True(t, IsValidRedirectURL("/x?y=1#z"))
}

func TestGetSignupDisabledRedirectURL(t *testing.T) {
	t.Run("should redirect to login with an auth error and provider", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/auth/google/callback", nil)
		req = mux.SetURLVars(req, map[string]string{"provider": "google"})

		redirectURL := getSignupDisabledRedirectURL(req)

		assert.Equal(t, "/login?auth_error=signup_disabled&provider=google", redirectURL)
	})

	t.Run("should preserve the original OAuth redirect", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/auth/github/callback?state=%2Finvite%2Fabc", nil)
		req = mux.SetURLVars(req, map[string]string{"provider": "github"})

		redirectURL := getSignupDisabledRedirectURL(req)

		assert.Equal(t, "/login?auth_error=signup_disabled&provider=github&redirect=%2Finvite%2Fabc", redirectURL)
	})

	t.Run("should omit provider when it is missing from the request", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/auth/google/callback", nil)

		redirectURL := getSignupDisabledRedirectURL(req)

		assert.Equal(t, "/login?auth_error=signup_disabled", redirectURL)
	})
}

func TestGetPostLogoutRedirectURL(t *testing.T) {
	t.Run("should return login when no redirect is present", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/logout", nil)

		assert.Equal(t, "/login", getPostLogoutRedirectURL(req))
	})

	t.Run("should preserve a safe redirect on login", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/logout?redirect=%2Finvite%2Fabc", nil)

		assert.Equal(t, "/login?redirect=%2Finvite%2Fabc", getPostLogoutRedirectURL(req))
	})

	t.Run("should reject an absolute redirect", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/logout?redirect=http%3A%2F%2Fevil.com", nil)

		assert.Equal(t, "/login", getPostLogoutRedirectURL(req))
	})
}

func TestHandleLogout_ClearsSupportSessionCookie(t *testing.T) {
	handler := &Handler{}
	req := httptest.NewRequest(http.MethodPost, "/logout", nil)
	req.AddCookie(&http.Cookie{Name: supportsession.CookieName, Value: "session-token"})
	res := httptest.NewRecorder()

	handler.handleLogout(res, req)

	var cleared *http.Cookie
	for _, cookie := range res.Result().Cookies() {
		if cookie.Name == supportsession.CookieName {
			cleared = cookie
		}
	}
	require.NotNil(t, cleared, "logout should clear the support session cookie")
	assert.Equal(t, -1, cleared.MaxAge)
}

func TestHandler_completeProviderAuth(t *testing.T) {
	t.Run("should create the account when signup intent is missing", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		googleUser := goth.User{
			UserID:   "google-login-no-account",
			Email:    "google-login-no-account@example.com",
			Name:     "Google Login User",
			NickName: "googlelogin",
			Provider: "google",
		}
		req := mux.SetURLVars(
			httptest.NewRequest(http.MethodGet, "/auth/google", nil),
			map[string]string{"provider": "google"},
		)
		recorder := httptest.NewRecorder()

		handler.completeProviderAuth(recorder, req, googleUser)

		assert.Equal(t, http.StatusTemporaryRedirect, recorder.Code)
		account, err := models.FindAccountByEmail(googleUser.Email)
		require.NoError(t, err)
		assert.Equal(t, googleUser.Name, account.Name)
	})

	t.Run("should create the account when signup intent is present", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		googleUser := goth.User{
			UserID:      "google-signup-create",
			Email:       "google-signup-create@example.com",
			Name:        "Google Signup User",
			NickName:    "googlesignup",
			Provider:    "google",
			AccessToken: "google-access-token",
		}
		req := mux.SetURLVars(
			httptest.NewRequest(http.MethodGet, "/auth/google?signup=true", nil),
			map[string]string{"provider": "google"},
		)
		recorder := httptest.NewRecorder()

		handler.completeProviderAuth(recorder, req, googleUser)

		assert.Equal(t, http.StatusTemporaryRedirect, recorder.Code)

		account, err := models.FindAccountByEmail(googleUser.Email)
		require.NoError(t, err)
		assert.Equal(t, googleUser.Name, account.Name)
	})

	t.Run("should redirect to login when signup is disabled", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, true)
		googleUser := goth.User{
			UserID:      "google-signup-disabled",
			Email:       "google-signup-disabled@example.com",
			Name:        "Google Signup Disabled",
			NickName:    "googlesignupdisabled",
			Provider:    "google",
			AccessToken: "google-access-token",
		}
		req := mux.SetURLVars(
			httptest.NewRequest(http.MethodGet, "/auth/google", nil),
			map[string]string{"provider": "google"},
		)
		recorder := httptest.NewRecorder()

		handler.completeProviderAuth(recorder, req, googleUser)

		assert.Equal(t, http.StatusSeeOther, recorder.Code)
		assert.Equal(t, "/login?auth_error=signup_disabled&provider=google", recorder.Header().Get("Location"))
		_, err := models.FindAccountByEmail(googleUser.Email)
		assert.Error(t, err)
	})

	t.Run("should refuse an invalid link state instead of signing in", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, true)
		googleUser := goth.User{
			UserID:      "google-link-expired",
			Email:       "google-link-expired@example.com",
			Name:        "Google Link Expired",
			NickName:    "googlelinkexpired",
			Provider:    "google",
			AccessToken: "google-access-token",
		}
		req := mux.SetURLVars(
			httptest.NewRequest(http.MethodGet, "/auth/google/callback?state=link:expired", nil),
			map[string]string{"provider": "google"},
		)
		recorder := httptest.NewRecorder()

		handler.completeProviderAuth(recorder, req, googleUser)

		assert.Equal(t, http.StatusBadRequest, recorder.Code)
		_, err := models.FindAccountByEmail(googleUser.Email)
		assert.Error(t, err)
	})

	t.Run("should sign in directly when one GitHub account matches", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		account, err := models.CreateAccount("Solo GitHub", "solo-github@example.com")
		require.NoError(t, err)
		attachGitHubIdentity(t, account, "10001")

		githubUser := goth.User{
			UserID:   "10001",
			Email:    account.Email,
			Name:     account.Name,
			NickName: "solo",
			Provider: models.ProviderGitHub,
		}
		req := mux.SetURLVars(
			httptest.NewRequest(http.MethodGet, "/auth/github", nil),
			map[string]string{"provider": "github"},
		)
		recorder := httptest.NewRecorder()

		handler.completeProviderAuth(recorder, req, githubUser)

		assert.Equal(t, http.StatusTemporaryRedirect, recorder.Code)
		assert.Equal(t, account.ID.String(), sessionAccountID(t, recorder, handler.jwtSigner))

		linked, err := models.FindAccountLinkedAccount(database.Conn(), account.ID, models.ProviderGitHub)
		require.NoError(t, err)
		assert.Equal(t, githubUser.UserID, linked.ProviderID)
		assert.Equal(t, githubUser.NickName, linked.Username)
	})

	t.Run("should issue a session for the account that holds the identity, not an email match", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		identityAccount, err := models.CreateAccount("Identity Account", "identity-github@example.com")
		require.NoError(t, err)
		emailAccount, err := models.CreateAccount("Email Account", "shared-login-email@example.com")
		require.NoError(t, err)
		require.NotEmpty(t, emailAccount.ID)
		attachGitHubIdentity(t, identityAccount, "10002")

		githubUser := goth.User{
			UserID:      "10002",
			Email:       identityAccount.Email,
			Name:        identityAccount.Name,
			NickName:    "identity",
			Provider:    models.ProviderGitHub,
			AccessToken: "identity-token",
		}
		req := mux.SetURLVars(
			httptest.NewRequest(http.MethodGet, "/auth/github", nil),
			map[string]string{"provider": "github"},
		)
		recorder := httptest.NewRecorder()

		handler.completeProviderAuth(recorder, req, githubUser)

		assert.Equal(t, http.StatusTemporaryRedirect, recorder.Code)
		assert.Equal(t, identityAccount.ID.String(), sessionAccountID(t, recorder, handler.jwtSigner))
	})
}

func TestHandler_IdentityFlowsRequireCurrentSession(t *testing.T) {
	for _, intent := range []string{authLinkIntent, authConnectIntent} {
		for _, session := range []string{"over age", "missing session start", "current"} {
			t.Run(intent+"/"+session, func(t *testing.T) {
				handler, _ := setupAuthHandler(t, false)
				t.Setenv("GITHUB_CLIENT_ID", "client-id")
				t.Setenv("GITHUB_CLIENT_SECRET", "client-secret")
				handler.InitializeProviders(map[string]ProviderConfig{
					models.ProviderGitHub: {
						Key:         "client-id",
						Secret:      "client-secret",
						CallbackURL: "https://app.example/auth/github/callback",
					},
				})
				account, err := models.CreateAccount("Session Fixture", "session-fixture@example.com")
				require.NoError(t, err)
				providerUser := goth.User{
					Provider: models.ProviderGitHub,
					UserID:   "424242",
					NickName: "session-fixture",
					Name:     "Session Fixture",
					Email:    account.Email,
				}
				now := time.Now()
				currentToken := mintAccountToken(t, handler.jwtSigner, account.ID.String(), now, now, time.Hour)
				token := currentToken
				switch session {
				case "over age":
					token = mintAccountToken(t, handler.jwtSigner, account.ID.String(), now,
						now.Add(-AccountSessionMaxAge()-time.Hour), time.Hour)
				case "missing session start":
					token, err = handler.jwtSigner.Generate(account.ID.String(), time.Hour)
					require.NoError(t, err)
				}
				request := func(target, accountToken string) *http.Request {
					req := mux.SetURLVars(httptest.NewRequest(http.MethodGet, target, nil),
						map[string]string{"provider": models.ProviderGitHub})
					req.AddCookie(&http.Cookie{Name: "account_token", Value: accountToken})
					return req
				}
				startURL := "/auth/github?intent=" + intent + "&redirect=/settings/account/profile"
				if session != "current" {
					t.Run("rejects start before provider authorization", func(t *testing.T) {
						recorder := httptest.NewRecorder()
						handler.handleAuth(recorder, request(startURL, token))
						assert.Equal(t, http.StatusUnauthorized, recorder.Code)
						assert.Empty(t, recorder.Header().Get("Location"))
					})
				}

				// Complete with valid state from a successful start, even if the session has since expired.
				start := httptest.NewRecorder()
				handler.handleAuth(start, request(startURL, currentToken))
				require.Equal(t, http.StatusTemporaryRedirect, start.Code)
				authorizeURL, err := url.Parse(start.Header().Get("Location"))
				require.NoError(t, err)
				state := authorizeURL.Query().Get("state")
				require.NotEmpty(t, state)
				callback := request("/auth/github/callback?state="+url.QueryEscape(state), token)
				recorder := httptest.NewRecorder()

				handler.completeProviderAuth(recorder, callback, providerUser)

				assert.Equal(t, http.StatusSeeOther, recorder.Code)
				assert.Empty(t, cookieValue(recorder, "account_token"))
				tx := database.DB(t.Context())
				providers, err := account.GetAccountProviders(tx)
				require.NoError(t, err)
				linked, err := models.ListAccountLinkedAccounts(tx, account.ID)
				require.NoError(t, err)
				if session != "current" {
					assert.Equal(t, "/login?redirect="+url.QueryEscape("/settings/account/profile"), recorder.Header().Get("Location"))
					assert.Empty(t, providers)
					assert.Empty(t, linked)
					_, err = models.FindAccountByProvider(tx, providerUser.Provider, providerUser.UserID)
					assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
					return
				}
				if intent == authLinkIntent {
					assert.Equal(t, "/settings/account/profile?auth_link_result=connected&provider=github", recorder.Header().Get("Location"))
					require.Len(t, providers, 1)
					assert.Equal(t, providerUser.UserID, providers[0].ProviderID)
					assert.Empty(t, linked)
					return
				}
				assert.Equal(t, "/settings/account/profile?linked_account=linked&provider=github", recorder.Header().Get("Location"))
				assert.Empty(t, providers)
				require.Len(t, linked, 1)
				assert.Equal(t, providerUser.UserID, linked[0].ProviderID)
				assert.Equal(t, providerUser.NickName, linked[0].Username)
			})
		}
	}
}

func TestLinkProviderToAccountUpdatesIdentityProfile(t *testing.T) {
	_, registry := setupAuthHandler(t, false)
	user := goth.User{
		Provider: models.ProviderGoogle,
		UserID:   "google-linked",
		Email:    "linked@example.com",
		Name:     "Linked User",
		NickName: "linked",
	}

	require.NoError(t, LinkProviderToAccount(database.Conn(), registry.Account, user))

	user.Name = "Updated Linked User"
	require.NoError(t, LinkProviderToAccount(database.Conn(), registry.Account, user))

	provider, err := registry.Account.GetAccountProvider(user.Provider)
	require.NoError(t, err)
	assert.Equal(t, user.UserID, provider.ProviderID)
	assert.Equal(t, user.Email, provider.Email)
	assert.Equal(t, user.Name, provider.Name)
}

func sessionAccountID(t *testing.T, recorder *httptest.ResponseRecorder, signer *jwt.Signer) string {
	t.Helper()
	cookie := cookieValue(recorder, "account_token")
	require.NotEmpty(t, cookie)
	claims, err := signer.ValidateAndGetClaims(cookie)
	require.NoError(t, err)
	sub, _ := claims["sub"].(string)
	require.NotEmpty(t, sub)
	return sub
}

func sessionAccountIDOrEmpty(recorder *httptest.ResponseRecorder) string {
	return cookieValue(recorder, "account_token")
}

func cookieValue(recorder *httptest.ResponseRecorder, name string) string {
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == name {
			return cookie.Value
		}
	}
	return ""
}

func TestHandler_checkSignupPolicy(t *testing.T) {
	t.Run("should allow new magic-code account from login flow", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		req, _ := http.NewRequest("POST", "/auth/magic-code/verify", nil)

		err := handler.checkSignupPolicy("new-magic-code-login@example.com", req)

		assert.NoError(t, err)
	})

	t.Run("should reject new magic-code account when signup is disabled", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, true)
		req, _ := http.NewRequest("POST", "/auth/magic-code/verify", nil)

		err := handler.checkSignupPolicy("disabled-magic-code-login@example.com", req)

		assert.ErrorIs(t, err, errSignupDisabled)
	})

	t.Run("should allow new magic-code account from signup flow", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		req, _ := http.NewRequest("POST", "/auth/magic-code/verify?signup=true", nil)

		err := handler.checkSignupPolicy("new-magic-code-signup@example.com", req)

		assert.NoError(t, err)
	})

	t.Run("should allow existing account from login flow", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		account, err := models.CreateAccount("Existing User", "existing-magic-code@example.com")
		require.NoError(t, err)
		req, _ := http.NewRequest("POST", "/auth/magic-code/verify", nil)

		err = handler.checkSignupPolicy(account.Email, req)

		assert.NoError(t, err)
	})

	t.Run("should reject blocked account without consuming magic code", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		handler.magicCodeEnabled = true

		account, err := models.CreateAccount("Blocked User", "blocked-magic-code@example.com")
		require.NoError(t, err)
		require.NoError(t, account.Block(database.Conn(), time.Now()))

		code := "123456"
		codeHash := crypto.HashToken(code)
		_, err = models.CreateAccountMagicCode(account.Email, codeHash, time.Now().Add(time.Hour))
		require.NoError(t, err)

		form := url.Values{"email": {account.Email}, "code": {code}}
		req := httptest.NewRequest(http.MethodPost, "/auth/magic-code/verify", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", jsonContentType)
		recorder := httptest.NewRecorder()

		handler.handleMagicCodeVerify(recorder, req)

		assert.Equal(t, http.StatusForbidden, recorder.Code)
		assert.Contains(t, recorder.Body.String(), models.AccountBlockedMessage)
		_, err = models.FindValidAccountMagicCode(account.Email, codeHash, magicCodeMaxVerifyAttempts)
		assert.NoError(t, err)
	})

	t.Run("should reject new account when installation signups are disabled", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		metadata, err := models.GetInstallationMetadata(database.Conn())
		require.NoError(t, err)
		metadata.SignupsEnabled = false
		metadata.UpdatedAt = time.Now()
		require.NoError(t, models.UpdateInstallationMetadata(database.Conn(), metadata))

		req, _ := http.NewRequest("POST", "/auth/magic-code/verify?signup=true", nil)

		err = handler.checkSignupPolicy("disabled-signup@example.com", req)

		assert.Equal(t, errSignupDisabled, err)
	})
}

func TestGetAuthState(t *testing.T) {
	t.Run("should preserve signup intent and redirect", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/auth/github?signup=true&redirect=%2Finvite%2Fabc", nil)

		state := getAuthState(req)

		assert.Equal(t, "signup:%2Finvite%2Fabc", state)
	})

	t.Run("should preserve login redirect without signup intent", func(t *testing.T) {
		req, _ := http.NewRequest("GET", "/auth/github?redirect=%2Finvite%2Fabc", nil)

		state := getAuthState(req)

		assert.Equal(t, "/invite/abc", state)
	})
}

func TestHandler_getPostAuthRedirectURL(t *testing.T) {
	t.Run("should keep redirect for existing users", func(t *testing.T) {
		handler := NewHandler(nil, nil, "test", "/templates", false, false, true)
		req, _ := http.NewRequest("GET", "/login?redirect=%2Finvite%2Fabc", nil)

		redirectURL := handler.getPostAuthRedirectURL(req, false)

		assert.Equal(t, "/invite/abc", redirectURL)
	})

	t.Run("should keep redirect when magic code auth is disabled", func(t *testing.T) {
		handler := NewHandler(nil, nil, "test", "/templates", false, false, false)
		req, _ := http.NewRequest("GET", "/login?redirect=%2Finvite%2Fabc", nil)

		redirectURL := handler.getPostAuthRedirectURL(req, true)

		assert.Equal(t, "/invite/abc?auth_signup_result=created", redirectURL)
	})

	t.Run("should mark existing user when signup intent resolves to login", func(t *testing.T) {
		handler := NewHandler(nil, nil, "test", "/templates", false, false, true)
		req, _ := http.NewRequest("GET", "/callback?state=signup%3A%252Fcanvases", nil)

		redirectURL := handler.getPostAuthRedirectURL(req, false)

		assert.Equal(t, "/canvases?auth_signup_result=existing", redirectURL)
	})

	t.Run("should mark new users when welcome is disabled", func(t *testing.T) {
		handler := NewHandler(nil, nil, "test", "/templates", false, false, false)
		req, _ := http.NewRequest("GET", "/callback?state=signup%3A%252Fcanvases%253Fview%253Dlist", nil)

		redirectURL := handler.getPostAuthRedirectURL(req, true)

		assert.Equal(t, "/canvases?auth_signup_result=created&view=list", redirectURL)
	})

	t.Run("should route new cloud users through welcome with original redirect", func(t *testing.T) {
		handler := NewHandler(nil, nil, "test", "/templates", false, false, true)
		req, _ := http.NewRequest("GET", "/login?redirect=%2Finvite%2Fabc", nil)

		redirectURL := handler.getPostAuthRedirectURL(req, true)

		assert.Equal(t, "/welcome?auth_signup_result=created&redirect=%2Finvite%2Fabc", redirectURL)
	})

	t.Run("should route new cloud users through welcome without empty redirect", func(t *testing.T) {
		handler := NewHandler(nil, nil, "test", "/templates", false, false, true)
		req, _ := http.NewRequest("GET", "/login", nil)

		redirectURL := handler.getPostAuthRedirectURL(req, true)

		assert.Equal(t, "/welcome?auth_signup_result=created", redirectURL)
	})
}

func TestWritePostAuthRedirect(t *testing.T) {
	t.Run("should return JSON redirect when requested", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/auth/magic-code/verify", nil)
		req.Header.Set("Accept", "application/json")
		recorder := httptest.NewRecorder()

		writePostAuthRedirect(recorder, req, "/welcome?redirect=%2Fcanvases")

		assert.Equal(t, http.StatusOK, recorder.Code)
		assert.Equal(t, "application/json", recorder.Header().Get("Content-Type"))
		assert.JSONEq(t, `{"redirectUrl":"/welcome?redirect=%2Fcanvases"}`, recorder.Body.String())
	})

	t.Run("should keep browser redirects by default", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/auth/magic-code/verify", nil)
		recorder := httptest.NewRecorder()

		writePostAuthRedirect(recorder, req, "/welcome")

		assert.Equal(t, http.StatusSeeOther, recorder.Code)
		assert.Equal(t, "/welcome", recorder.Header().Get("Location"))
	})
}

func TestHandler_handleMagicCodeRequest_AutomaticSignup(t *testing.T) {
	t.Run("sends a code to an unknown email from login", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		handler.magicCodeEnabled = true
		email := "new-login-code@example.com"

		form := url.Values{"email": {email}}
		req := httptest.NewRequest(http.MethodPost, "/auth/magic-code/request", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recorder := httptest.NewRecorder()

		handler.handleMagicCodeRequest(recorder, req)

		assert.Equal(t, http.StatusOK, recorder.Code)
		count, err := models.CountRecentMagicCodes(email, time.Now().Add(-time.Hour))
		require.NoError(t, err)
		assert.Equal(t, int64(1), count)
	})

	t.Run("rejects an unknown email when signup is disabled", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, true)
		handler.magicCodeEnabled = true
		email := "disabled-login-code@example.com"

		form := url.Values{"email": {email}}
		req := httptest.NewRequest(http.MethodPost, "/auth/magic-code/request", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recorder := httptest.NewRecorder()

		handler.handleMagicCodeRequest(recorder, req)

		assert.Equal(t, http.StatusForbidden, recorder.Code)
		var body map[string]string
		require.NoError(t, json.NewDecoder(recorder.Body).Decode(&body))
		assert.Equal(t, authErrorSignupDisabled, body["error"])

		count, err := models.CountRecentMagicCodes(email, time.Now().Add(-time.Hour))
		require.NoError(t, err)
		assert.Zero(t, count)
	})

	t.Run("sends a code when signup intent is present", func(t *testing.T) {
		handler, _ := setupAuthHandler(t, false)
		handler.magicCodeEnabled = true
		email := "new-signup-code@example.com"

		form := url.Values{"email": {email}, "signup": {"true"}}
		req := httptest.NewRequest(http.MethodPost, "/auth/magic-code/request", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recorder := httptest.NewRecorder()

		handler.handleMagicCodeRequest(recorder, req)

		assert.Equal(t, http.StatusOK, recorder.Code)
		count, err := models.CountRecentMagicCodes(email, time.Now().Add(-time.Hour))
		require.NoError(t, err)
		assert.Equal(t, int64(1), count)
	})

	t.Run("sends a code for an invited email when registration is disabled", func(t *testing.T) {
		handler, r := setupAuthHandler(t, true)
		handler.magicCodeEnabled = true
		email := "invite-login-code@example.com"
		token := "invited-magic-code-request"
		hash := crypto.HashToken(token)
		invitation := models.OrganizationInvitation{
			OrganizationID: r.Organization.ID,
			Email:          email,
			Role:           models.RoleOrgOperator,
			InvitedBy:      r.User,
			TokenHash:      &hash,
			State:          models.InvitationStatePending,
			SentAt:         time.Now(),
			ExpiresAt:      time.Now().Add(time.Hour),
		}
		require.NoError(t, invitation.Save(database.Conn()))

		form := url.Values{"email": {email}, "redirect": {"/invitations/" + token}}
		req := httptest.NewRequest(http.MethodPost, "/auth/magic-code/request", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recorder := httptest.NewRecorder()

		handler.handleMagicCodeRequest(recorder, req)

		assert.Equal(t, http.StatusOK, recorder.Code)
		count, err := models.CountRecentMagicCodes(email, time.Now().Add(-time.Hour))
		require.NoError(t, err)
		assert.Equal(t, int64(1), count)
	})
}

func TestHandler_handleMagicCodeVerify_AutomaticSignup(t *testing.T) {
	handler, _ := setupAuthHandler(t, false)
	handler.magicCodeEnabled = true
	email := "verify-signup-required@example.com"
	code := "654321"
	_, err := models.CreateAccountMagicCode(email, crypto.HashToken(code), time.Now().Add(time.Hour))
	require.NoError(t, err)

	form := url.Values{"email": {email}, "code": {code}}
	req := httptest.NewRequest(http.MethodPost, "/auth/magic-code/verify", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()

	handler.handleMagicCodeVerify(recorder, req)

	assert.Equal(t, http.StatusSeeOther, recorder.Code)
	assert.Equal(t, "/welcome?auth_signup_result=created", recorder.Header().Get("Location"))
	account, err := models.FindAccountByEmail(email)
	require.NoError(t, err)
	assert.Equal(t, strings.Split(email, "@")[0], account.Name)
}

func TestHandler_handleMagicCodeVerify_SignupDisabled(t *testing.T) {
	handler, _ := setupAuthHandler(t, true)
	handler.magicCodeEnabled = true
	email := "verify-signup-disabled@example.com"
	code := "123456"
	codeHash := crypto.HashToken(code)
	_, err := models.CreateAccountMagicCode(email, codeHash, time.Now().Add(time.Hour))
	require.NoError(t, err)

	form := url.Values{"email": {email}, "code": {code}}
	req := httptest.NewRequest(http.MethodPost, "/auth/magic-code/verify", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", jsonContentType)
	recorder := httptest.NewRecorder()

	handler.handleMagicCodeVerify(recorder, req)

	assert.Equal(t, http.StatusForbidden, recorder.Code)
	assert.JSONEq(t, `{"error":"signup_disabled"}`, recorder.Body.String())
	_, err = models.FindAccountByEmail(email)
	assert.Error(t, err)
	_, err = models.FindValidAccountMagicCode(email, codeHash, magicCodeMaxVerifyAttempts)
	assert.NoError(t, err)
}

func TestHandler_handlePasswordSignup(t *testing.T) {
	t.Run("should route new cloud users through welcome with original redirect", func(t *testing.T) {
		r := support.Setup(t)
		t.Cleanup(func() { r.Close() })

		signer := jwt.NewSigner("test-secret")
		handler := NewHandler(signer, r.AuthService, "test", "/templates", false, true, true)

		form := url.Values{}
		form.Set("name", "New User")
		form.Set("email", "new-password-user@example.com")
		form.Set("password", "password123")

		req := httptest.NewRequest(http.MethodPost, "/signup?redirect=%2Fcanvases", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		recorder := httptest.NewRecorder()

		handler.handlePasswordSignup(recorder, req)

		assert.Equal(t, http.StatusSeeOther, recorder.Code)
		assert.Equal(t, "/welcome?auth_signup_result=created&redirect=%2Fcanvases", recorder.Header().Get("Location"))
	})
}

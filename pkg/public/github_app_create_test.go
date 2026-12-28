package public

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/githubapp"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	sentrytest "github.com/superplanehq/superplane/test/support/sentry"
)

func TestHandleGitHubAppManifest(t *testing.T) {
	t.Setenv(config.EnvGitHubAppID, "")
	t.Setenv(config.EnvGitHubAppSlug, "")
	t.Setenv(config.EnvGitHubAppPrivateKey, "")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "")
	r := support.Setup(t)
	server, account, token := setupTestServer(r, t)
	server.BaseURL = "https://app.example"
	server.WebhooksBaseURL = "https://hooks.example"

	t.Run("rejects create when the account is not an installation admin", func(t *testing.T) {
		response := execRequest(server, requestParams{
			method:     http.MethodGet,
			path:       "/github/app/manifest?return_to=/org/workspaces/new/setup",
			authCookie: token,
		})
		assert.Equal(t, http.StatusForbidden, response.Code)
	})

	require.NoError(t, models.PromoteToInstallationAdmin(account.ID.String()))

	t.Run("returns the GitHub App create form", func(t *testing.T) {
		response := execRequest(server, requestParams{
			method:     http.MethodGet,
			path:       "/github/app/manifest?return_to=/org/workspaces/new/setup",
			authCookie: token,
		})
		require.Equal(t, http.StatusOK, response.Code)

		var body githubAppManifestResponse
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		assert.Equal(t, "https://github.com/settings/apps/new", body.URL)
		assert.Equal(t, http.MethodPost, body.Method)
		assert.Contains(t, body.Form["manifest"], `"public":true`)
		assert.Contains(t, body.Form["manifest"], "https://hooks.example/api/v1/github/app/webhook")
		returnPath, accountID, err := githubapp.VerifyCreateState("test-client-secret", body.Form["state"])
		require.NoError(t, err)
		assert.Equal(t, "/org/workspaces/new/setup", returnPath)
		assert.Equal(t, account.ID, accountID)
	})

	t.Run("rejects create when env already holds the app", func(t *testing.T) {
		t.Setenv(config.EnvGitHubAppID, "99")
		t.Setenv(config.EnvGitHubAppSlug, "superplane")
		t.Setenv(config.EnvGitHubAppPrivateKey, "pem")
		t.Setenv(config.EnvGitHubAppWebhookSecret, "whsec")
		response := execRequest(server, requestParams{
			method:     http.MethodGet,
			path:       "/github/app/manifest",
			authCookie: token,
		})
		assert.Equal(t, http.StatusConflict, response.Code)
	})
}

func TestHandleGitHubAppCreatedStartsAccountConnection(t *testing.T) {
	t.Setenv(config.EnvGitHubAppID, "")
	t.Setenv(config.EnvGitHubAppSlug, "")
	t.Setenv(config.EnvGitHubAppPrivateKey, "")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "")
	r := support.Setup(t)
	server, account, _ := setupTestServer(r, t)
	require.NoError(t, models.PromoteToInstallationAdmin(account.ID.String()))
	t.Setenv("GITHUB_CLIENT_ID", "Iv1.env")
	t.Setenv("GITHUB_CLIENT_SECRET", "env-secret")
	require.NoError(t, githubapp.Save(t.Context(), database.DB(t.Context()), r.Encryptor, config.GitHubHostedAppConfig{
		ID:            44,
		Slug:          "superplane-self",
		PrivateKey:    "pem",
		WebhookSecret: "whsec",
	}))
	state, err := githubapp.SignCreateState("test-client-secret", "/demo/workspaces/new/setup?step=vcs", account.ID)
	require.NoError(t, err)

	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   "/github/app/created?code=abc&state=" + state,
	})

	require.Equal(t, http.StatusFound, response.Code)
	location, err := url.Parse(response.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "/auth/github", location.Path)
	assert.Equal(t, "connect", location.Query().Get("intent"))
	redirect, err := url.Parse(location.Query().Get("redirect"))
	require.NoError(t, err)
	assert.Equal(t, "/demo/workspaces/new/setup", redirect.Path)
	assert.Equal(t, "1", redirect.Query().Get("githubConnected"))
}

func setupGitHubAppCreation(t *testing.T) (*Server, string) {
	t.Helper()
	t.Setenv(config.EnvGitHubAppID, "")
	t.Setenv(config.EnvGitHubAppSlug, "")
	t.Setenv(config.EnvGitHubAppPrivateKey, "")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "")
	server, account, _ := setupTestServer(support.Setup(t), t)
	t.Setenv("GITHUB_CLIENT_ID", "")
	t.Setenv("GITHUB_CLIENT_SECRET", "")
	require.NoError(t, models.PromoteToInstallationAdmin(account.ID.String()))
	state, err := githubapp.SignCreateState("test-client-secret", "/demo/workspaces/new/setup?step=vcs", account.ID)
	require.NoError(t, err)
	return server, state
}

func TestHandleGitHubAppCreatedReturnsToWorkspaceSetup(t *testing.T) {
	server, state := setupGitHubAppCreation(t)
	server.githubAppManifestHTTP = &http.Client{Transport: githubAppManifestTransport(func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "https://api.github.com/app-manifests/dummy-code/conversions", r.URL.String())
		return &http.Response{
			StatusCode: http.StatusCreated,
			Body:       io.NopCloser(strings.NewReader(`{"id":44,"slug":"superplane-self","pem":"dummy-pem","webhook_secret":"dummy-secret"}`)),
		}, nil
	})}

	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   "/github/app/created?code=dummy-code&state=" + state,
	})

	require.Equal(t, http.StatusFound, response.Code)
	location, err := url.Parse(response.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "/demo/workspaces/new/setup", location.Path)
	assert.Equal(t, "vcs", location.Query().Get("step"))
	assert.Empty(t, location.Query().Get("githubLogin"))
	stored, err := githubapp.Resolve(t.Context(), database.DB(t.Context()), server.encryptor)
	require.NoError(t, err)
	assert.Equal(t, config.GitHubHostedAppConfig{
		ID: 44, Slug: "superplane-self", PrivateKey: "dummy-pem", WebhookSecret: "dummy-secret",
	}, stored)
}

func TestHandleGitHubAppCreatedRedactsFailedConversion(t *testing.T) {
	server, state := setupGitHubAppCreation(t)
	server.BasePath = "/custom/api/v1"
	server.InitRouter()
	const code = "dummy/code+value"
	var conversionURL string
	server.githubAppManifestHTTP = &http.Client{Transport: githubAppManifestTransport(func(r *http.Request) (*http.Response, error) {
		conversionURL = r.URL.String()
		return nil, errors.New("connection failed for " + conversionURL)
	})}
	logger := log.StandardLogger()
	previous := logger.Out
	var logs bytes.Buffer
	logger.SetOutput(&logs)
	t.Cleanup(func() { logger.SetOutput(previous) })
	capture := sentrytest.BindHub(t)
	path := server.BasePath + "/github/app/created"
	query := url.Values{"code": {code}, "state": {state}}

	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   "https://app.example" + path + "?" + query.Encode(),
	})

	require.Equal(t, http.StatusBadGateway, response.Code)
	assert.Equal(t, "failed to create GitHub App\n", response.Body.String())
	assert.Contains(t, conversionURL, url.PathEscape(code))
	assert.Contains(t, logs.String(), "failed to convert GitHub App manifest")
	events := capture.Events()
	require.Len(t, events, 1)
	event := events[0]
	require.NotNil(t, event.Request)
	assert.Equal(t, "http://app.example"+path, event.Request.URL)
	assert.Equal(t, "502", event.Tags["status"])
	payload, err := json.Marshal(event)
	require.NoError(t, err)
	for _, credential := range []string{code, url.PathEscape(code), url.QueryEscape(code), state} {
		assert.False(t, strings.Contains(response.Body.String(), credential), "response contains a setup credential")
		assert.False(t, strings.Contains(logs.String(), credential), "logs contain a setup credential")
		assert.False(t, bytes.Contains(payload, []byte(credential)), "Sentry event contains a setup credential")
	}
	assert.True(t, event.Request.QueryString == "", "Sentry event contains the callback query")
}

type githubAppManifestTransport func(*http.Request) (*http.Response, error)

func (f githubAppManifestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestHandleGitHubAppCreatedRejectsExternalReturnPath(t *testing.T) {
	t.Setenv(config.EnvGitHubAppID, "")
	t.Setenv(config.EnvGitHubAppSlug, "")
	t.Setenv(config.EnvGitHubAppPrivateKey, "")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "")
	r := support.Setup(t)
	server, account, _ := setupTestServer(r, t)
	t.Setenv("GITHUB_CLIENT_ID", "")
	t.Setenv("GITHUB_CLIENT_SECRET", "")
	require.NoError(t, models.PromoteToInstallationAdmin(account.ID.String()))
	require.NoError(t, githubapp.Save(t.Context(), database.DB(t.Context()), r.Encryptor, config.GitHubHostedAppConfig{
		ID:            44,
		Slug:          "superplane-self",
		PrivateKey:    "pem",
		WebhookSecret: "whsec",
	}))

	for _, returnPath := range []string{"https://attacker.example/workspace", "//attacker.example/workspace", `/%2f%2fattacker.example`, `/\attacker.example`, "://bad"} {
		state, err := githubapp.SignCreateState("test-client-secret", returnPath, account.ID)
		require.NoError(t, err)

		response := execRequest(server, requestParams{
			method: http.MethodGet,
			path:   "/github/app/created?code=abc&state=" + state,
		})

		require.Equal(t, http.StatusFound, response.Code)
		assert.Equal(t, "/", response.Header().Get("Location"))
	}
}

func TestHandleGitHubAppCreatedRejectsInvalidState(t *testing.T) {
	r := support.Setup(t)
	server, _, _ := setupTestServer(r, t)

	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   "/github/app/created?code=abc&state=bad",
	})
	assert.Equal(t, http.StatusBadRequest, response.Code)
}

func TestHandleGitHubAppCreatedRequiresInstallationAdmin(t *testing.T) {
	r := support.Setup(t)
	server, account, _ := setupTestServer(r, t)

	t.Run("rejects a signed state from a non-admin account", func(t *testing.T) {
		state, err := githubapp.SignCreateState("test-client-secret", "/org/workspaces/new/setup", account.ID)
		require.NoError(t, err)
		response := execRequest(server, requestParams{
			method: http.MethodGet,
			path:   "/github/app/created?code=abc&state=" + state,
		})
		assert.Equal(t, http.StatusForbidden, response.Code)
	})

	t.Run("rejects a signed state after the admin is demoted", func(t *testing.T) {
		require.NoError(t, models.PromoteToInstallationAdmin(account.ID.String()))
		state, err := githubapp.SignCreateState("test-client-secret", "/org/workspaces/new/setup", account.ID)
		require.NoError(t, err)
		require.NoError(t, models.DemoteFromInstallationAdmin(account.ID.String()))
		response := execRequest(server, requestParams{
			method: http.MethodGet,
			path:   "/github/app/created?code=abc&state=" + state,
		})
		assert.Equal(t, http.StatusForbidden, response.Code)
	})
}

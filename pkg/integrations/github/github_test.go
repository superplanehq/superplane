package github

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	gh "github.com/google/go-github/v84/github"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support/contexts"
)

type githubManifest struct {
	DefaultPermissions map[string]string `json:"default_permissions"`
}

func TestGitHubSyncKeepsPrivateAppManifestFlow(t *testing.T) {
	integration := &contexts.IntegrationContext{}
	require.NoError(t, (&GitHub{}).Sync(core.SyncContext{
		Configuration: Configuration{Organization: "testhq", PrivateApp: true},
		Integration:   integration,
	}))

	require.NotNil(t, integration.BrowserAction)
	assert.Equal(t, "POST", integration.BrowserAction.Method)
	assert.Equal(t, "https://github.com/organizations/testhq/settings/apps/new", integration.BrowserAction.URL)
	assertManifestContainsChecksPermission(t, integration.BrowserAction.FormFields["manifest"])
}

func TestGitHubSyncDoesNotInstallTheHostedApp(t *testing.T) {
	setHostedAppEnv(t)
	restore := withFactoriesEnabledForTest(func(string) bool { return true })
	t.Cleanup(restore)

	err := (&GitHub{}).Sync(core.SyncContext{
		OrganizationID: "11111111-1111-1111-1111-111111111111",
		Integration:    &contexts.IntegrationContext{},
	})
	require.EqualError(t, err, "select a repository from the global GitHub App catalog")
}

func TestGitHubSyncKeepsHostedBindingReady(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	organization, err := models.CreateOrganization("Hosted sync", "")
	require.NoError(t, err)
	require.NoError(t, models.UpsertVCSProviderInstallation(database.Conn(), &models.VCSProviderInstallation{
		Provider:       models.ProviderGitHub,
		InstallationID: 501,
		AccountLogin:   "acme",
	}))
	integration, err := models.FindOrCreateVCSProviderBinding(
		database.Conn(),
		organization.ID,
		models.ProviderGitHub,
		501,
		"acme",
	)
	require.NoError(t, err)

	ctx := &contexts.IntegrationContext{
		IntegrationID: integration.ID.String(),
		Metadata:      common.Metadata{HostedApp: true},
	}
	require.NoError(t, (&GitHub{}).Sync(core.SyncContext{Integration: ctx}))
	assert.Nil(t, ctx.BrowserAction)
}

func TestGitHubInstallationEventIgnoresAnotherPrivateAppInstallation(t *testing.T) {
	integration := &contexts.IntegrationContext{
		Metadata: common.Metadata{InstallationID: "42"},
		State:    "ready",
	}
	request := httptest.NewRequest(http.MethodPost, "/webhook", nil)
	response := httptest.NewRecorder()

	(&GitHub{}).handleInstallationEvent(core.HTTPRequestContext{
		Request:     request,
		Response:    response,
		Integration: integration,
		Logger:      log.New().WithField("test", t.Name()),
	}, &gh.InstallationEvent{
		Action:       gh.Ptr("deleted"),
		Installation: &gh.Installation{ID: gh.Ptr(int64(99))},
	})

	assert.Equal(t, "ready", integration.State)
	assert.Empty(t, integration.StateDescription)
}

func TestGitHubPrivateAppPendingSetup(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		status     int
	}{
		{"missing webhook secret", "/webhook", http.StatusNotFound},
		{"invalid installation ID", "/setup?state=pending&installation_id=invalid&setup_action=install", http.StatusBadRequest},
		{"invalid private key", "/setup?state=pending&installation_id=42&setup_action=install", http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			integration := &contexts.IntegrationContext{Metadata: common.Metadata{State: "pending", GitHubApp: common.GitHubAppMetadata{ID: 123}}}
			require.NoError(t, integration.SetSecret(common.GitHubAppPEM, []byte("invalid")))
			response := httptest.NewRecorder()
			client := &contexts.HTTPContext{}
			(&GitHub{}).HandleRequest(core.HTTPRequestContext{
				Request:  httptest.NewRequest(http.MethodGet, tc.path, nil),
				Response: response, Integration: integration, HTTP: client, Logger: log.New().WithField("test", t.Name()),
			})
			assert.Equal(t, tc.status, response.Code)
			assert.Empty(t, client.Requests)
			assert.Empty(t, integration.Metadata.(common.Metadata).InstallationID)
		})
	}
}

func TestGitHubWebhookWithoutSetupSecret(t *testing.T) {
	response := httptest.NewRecorder()
	(&GitHub{}).HandleRequest(core.HTTPRequestContext{
		Request:  httptest.NewRequest(http.MethodPost, "/webhook", nil),
		Response: response, Integration: &contexts.IntegrationContext{NewSetupFlow: true},
		Logger: log.New().WithField("test", t.Name()),
	})
	require.Equal(t, http.StatusNotFound, response.Code)
}

func TestGitHubRepositoryEventRequiresBoundInstallation(t *testing.T) {
	for _, id := range []string{"", "99"} {
		integration := &contexts.IntegrationContext{Metadata: common.Metadata{InstallationID: id}}
		response := httptest.NewRecorder()
		(&GitHub{}).handleInstallationRepositoriesEvent(core.HTTPRequestContext{
			Integration: integration, Response: response, Logger: log.New().WithField("test", t.Name()),
		}, &gh.InstallationRepositoriesEvent{Installation: &gh.Installation{ID: gh.Ptr(int64(42))}})
		assert.Equal(t, http.StatusOK, response.Code)
	}
}

func TestGitHubWebhookBodyLimit(t *testing.T) {
	const secret = "test-webhook-secret"
	const payload = `{"action":"suspend","installation":{"id":42}}`
	const limit = int64(len(payload))
	oversizedJSON := payload + strings.Repeat(" ", 16)
	form := url.Values{"payload": {payload}}.Encode()

	for _, tc := range []struct {
		name, body, contentType string
		unknownLength           bool
		signingSecret           string
		status                  int
		state                   string
	}{
		{"oversized JSON with declared length", oversizedJSON, "application/json", false, secret, http.StatusRequestEntityTooLarge, "ready"},
		{"oversized JSON without declared length", oversizedJSON, "application/json", true, secret, http.StatusRequestEntityTooLarge, "ready"},
		{"oversized form without declared length", form, "application/x-www-form-urlencoded", true, secret, http.StatusRequestEntityTooLarge, "ready"},
		{"invalid signature at the limit", payload, "application/json", false, "wrong-secret", http.StatusBadRequest, "ready"},
		{"valid JSON at the limit", payload, "application/json", false, secret, http.StatusOK, "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			integration := &contexts.IntegrationContext{
				Metadata: common.Metadata{InstallationID: "42"},
				State:    "ready",
			}
			require.NoError(t, integration.SetSecret(GitHubAppWebhookSecret, []byte(secret)))
			body := strings.NewReader(tc.body)
			request := httptest.NewRequest(http.MethodPost, "/webhook", body)
			if tc.unknownLength {
				request.ContentLength = -1
			}
			mac := hmac.New(sha256.New, []byte(tc.signingSecret))
			_, _ = mac.Write([]byte(tc.body))
			request.Header.Set(gh.SHA256SignatureHeader, "sha256="+hex.EncodeToString(mac.Sum(nil)))
			request.Header.Set(gh.EventTypeHeader, "installation")
			request.Header.Set("Content-Type", tc.contentType)
			response := httptest.NewRecorder()

			(&GitHub{}).handleWebhook(core.HTTPRequestContext{
				Request:     request,
				Response:    response,
				Integration: integration,
				Logger:      log.New().WithField("test", t.Name()),
			}, limit)

			assert.Equal(t, tc.status, response.Code)
			assert.Equal(t, tc.state, integration.State)
			if request.ContentLength > limit {
				assert.Equal(t, len(tc.body), body.Len(), "reject the declared length before reading")
			}
			if tc.unknownLength && tc.status == http.StatusRequestEntityTooLarge {
				assert.LessOrEqual(t, int64(len(tc.body)-body.Len()), limit+1, "stop reading once overflow is detected")
			}
		})
	}
}

func TestGitHubHandleRequestRejectsHostedIntegrationCallbacks(t *testing.T) {
	for _, path := range []string{"/redirect", "/setup", "/webhook"} {
		t.Run(path, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, path, nil)
			response := httptest.NewRecorder()

			(&GitHub{}).HandleRequest(core.HTTPRequestContext{
				Request:  request,
				Response: response,
				Integration: &contexts.IntegrationContext{
					Metadata: common.Metadata{HostedApp: true},
				},
			})

			assert.Equal(t, http.StatusNotFound, response.Code)
		})
	}
}

func TestOwnerFromRepositories(t *testing.T) {
	assert.Equal(t, "acme", ownerFromRepositories([]common.Repository{{URL: "https://github.com/acme/payments"}}))
	assert.Empty(t, ownerFromRepositories(nil))
}

func TestOwnerFromAppInstallation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/app/installations/42", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":42,"account":{"login":"acme","type":"Organization"}}`))
	}))
	t.Cleanup(server.Close)

	client := gh.NewClient(server.Client())
	baseURL, err := url.Parse(server.URL + "/")
	require.NoError(t, err)
	client.BaseURL = baseURL

	owner, err := ownerFromAppInstallation(context.Background(), client, "42")
	require.NoError(t, err)
	assert.Equal(t, "acme", owner)
}

func TestListInstallationRepositoriesPaginatesAllPages(t *testing.T) {
	type repository struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		HTMLURL string `json:"html_url"`
	}
	type response struct {
		Repositories []repository `json:"repositories"`
	}

	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "" {
			w.Header().Set("Link", fmt.Sprintf(`<%s/installation/repositories?page=2&per_page=100>; rel="next"`, server.URL))
			_ = json.NewEncoder(w).Encode(response{Repositories: []repository{{ID: 1, Name: "one"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(response{Repositories: []repository{{ID: 2, Name: "two"}}})
	}))
	t.Cleanup(server.Close)

	client := gh.NewClient(server.Client())
	baseURL, err := url.Parse(server.URL + "/")
	require.NoError(t, err)
	client.BaseURL = baseURL

	repositories, err := listInstallationRepositories(context.Background(), client)
	require.NoError(t, err)
	require.Len(t, repositories, 2)
	assert.Equal(t, int64(1), repositories[0].ID)
	assert.Equal(t, int64(2), repositories[1].ID)
}

func assertManifestContainsChecksPermission(t *testing.T, manifest string) {
	t.Helper()
	var parsed githubManifest
	require.NoError(t, json.Unmarshal([]byte(manifest), &parsed))
	assert.Equal(t, "write", parsed.DefaultPermissions["checks"])
	assert.Equal(t, "read", parsed.DefaultPermissions["vulnerability_alerts"])
}

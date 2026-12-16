package public

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/slack"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestSlackOAuthCallbackBindsActorAndConsumesState(t *testing.T) {
	resources := support.Setup(t)
	defer resources.Close()
	configureTestSlackApp(t)
	server := &Server{authService: resources.AuthService, BaseURL: "https://superplane.example"}
	destination := "/" + resources.Organization.Slug + "/workspaces/support?slackIntake=1"
	require.NotEmpty(t, resources.Organization.Slug)
	integration := createTestSlackConnection(t, resources, "connected-slack", map[string]any{
		"oauthAppId": "A1", "oauthActorId": resources.User.String(), "oauthReturnPath": destination,
	})
	browserAction := datatypes.NewJSONType(models.BrowserAction{URL: server.BaseURL + slack.OAuthStartPath + "?integrationId=" + integration.ID.String()})
	integration.BrowserAction = &browserAction
	require.NoError(t, database.DB(t.Context()).Save(integration).Error)
	anotherAccount, err := models.CreateAccount("Another User", "another-slack@example.com")
	require.NoError(t, err)

	start := func(account *models.Account) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, browserAction.Data().URL, nil)
		req = req.WithContext(context.WithValue(req.Context(), middleware.AccountContextKey, account))
		rec := httptest.NewRecorder()
		server.HandleSlackOAuthStart(rec, req)
		return rec
	}
	require.Equal(t, http.StatusBadRequest, start(anotherAccount).Code)
	startResponse := start(resources.Account)
	require.Equal(t, http.StatusSeeOther, startResponse.Code)
	authorize, err := url.Parse(startResponse.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "slack.com", authorize.Host)
	state := authorize.Query().Get("state")
	require.NotEmpty(t, state)

	callback := func(account *models.Account) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, slack.OAuthCallbackPath+"?error=access_denied&state="+state, nil)
		req = req.WithContext(context.WithValue(req.Context(), middleware.AccountContextKey, account))
		rec := httptest.NewRecorder()
		server.handleSlackOAuthCallback(rec, req, nil)
		return rec
	}
	require.Equal(t, http.StatusForbidden, callback(anotherAccount).Code)

	response := callback(resources.Account)
	require.Equal(t, http.StatusSeeOther, response.Code)
	require.Equal(t, strings.Replace(destination, "?slackIntake=1", "?slackError=denied&slackIntake=1", 1), response.Header().Get("Location"))
	require.Equal(t, http.StatusBadRequest, callback(resources.Account).Code)
}

func TestSlackOAuthCallbackConnectsAndReusesTheWorkspace(t *testing.T) {
	resources := support.Setup(t)
	defer resources.Close()
	configureTestSlackApp(t)
	server := &Server{
		authService: resources.AuthService, encryptor: resources.Encryptor,
		registry: resources.Registry, BaseURL: "https://superplane.example",
	}
	destination := "/" + resources.Organization.Slug + "/workspaces/support"
	db := database.DB(t.Context())
	connect := func(name, code string) *models.Integration {
		pending := createTestSlackConnection(t, resources, name, map[string]any{
			"oauthAppId": "A1", "oauthActorId": resources.User.String(), "oauthReturnPath": destination + "?slackIntake=1",
		})
		action := datatypes.NewJSONType(models.BrowserAction{URL: slack.OAuthStartPath + "?integrationId=" + pending.ID.String()})
		pending.BrowserAction = &action
		require.NoError(t, pending.Save(db))

		send := func(target string, handler http.HandlerFunc) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req = req.WithContext(context.WithValue(req.Context(), middleware.AccountContextKey, resources.Account))
			rec := httptest.NewRecorder()
			handler(rec, req)
			require.Equal(t, http.StatusSeeOther, rec.Code)
			return rec
		}
		started := send(action.Data().URL, server.HandleSlackOAuthStart)
		authorize, err := url.Parse(started.Header().Get("Location"))
		require.NoError(t, err)
		scope := authorize.Query().Get("scope")
		token := "bot-" + code
		transport := slackOAuthTestTransport(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/api/oauth.v2.access":
				require.NoError(t, req.ParseForm())
				require.Equal(t, code, req.Form.Get("code"))
				return slackOAuthTestResponse(fmt.Sprintf(`{"ok":true,"app_id":"A1","access_token":%q,"token_type":"bot","team":{"id":"T1"},"bot_user_id":"U1","scope":%q}`, token, scope)), nil
			case "/api/auth.test":
				require.Equal(t, "Bearer "+token, req.Header.Get("Authorization"))
				return slackOAuthTestResponse(`{"ok":true,"team":"Support","team_id":"T1","user_id":"U1","bot_id":"B1","url":"https://support.slack.com"}`), nil
			default:
				return nil, fmt.Errorf("unexpected Slack API request %s", req.URL.Path)
			}
		})
		callbackQuery := url.Values{"code": {code}, "state": {authorize.Query().Get("state")}}
		result := send(slack.OAuthCallbackPath+"?"+callbackQuery.Encode(), func(w http.ResponseWriter, r *http.Request) {
			server.handleSlackOAuthCallback(w, r, transport)
		})
		current, err := models.FindSlackOAuthWorkspace(db, "A1", "T1")
		require.NoError(t, err)
		require.Equal(t, destination+"?slackIntake=1&slackIntegrationId="+current.ID.String(), result.Header().Get("Location"))
		require.Equal(t, models.IntegrationStateReady, current.State)
		require.Nil(t, current.BrowserAction)
		connection := contexts.NewIntegrationContext(db, nil, current, resources.Encryptor, resources.Registry, nil)
		secrets, err := connection.GetSecrets()
		require.NoError(t, err)
		require.Len(t, secrets, 1)
		require.Equal(t, token, string(secrets[0].Value))
		return current
	}

	first := connect("existing-slack", "initial")
	second := connect("duplicate-slack", "new")
	require.Equal(t, first.ID, second.ID)
	require.Equal(t, first.InstallationName, second.InstallationName)
	connections, err := models.ListIntegrations(db, resources.Organization.ID)
	require.NoError(t, err)
	require.Len(t, connections, 1)
}

type slackOAuthTestTransport func(*http.Request) (*http.Response, error)

func (f slackOAuthTestTransport) Do(request *http.Request) (*http.Response, error) { return f(request) }

func slackOAuthTestResponse(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}

func TestSlackAppDeliversMentionsOnlyToTheAuthorizedWorkspaceOnce(t *testing.T) {
	resources := support.Setup(t)
	defer resources.Close()
	configureTestSlackApp(t)
	resources.Registry.Triggers["slack.onAppMention"] = &slack.OnAppMention{}
	server := &Server{registry: resources.Registry, encryptor: resources.Encryptor}
	attachTestSlackTrigger(t, resources, "support-mentions", "T1")
	attachTestSlackTrigger(t, resources, "other-mentions", "T2")

	post := func(secret, appID string) int {
		body := fmt.Sprintf(`{"type":"event_callback","api_app_id":%q,"team_id":"T2","event_id":"Ev1","authorizations":[{"team_id":"T1","is_bot":true}],"event":{"type":"app_mention","channel":"C1","user":"U1","ts":"1.1","text":"<@BOT> Help"}}`, appID)
		return postSlackAppEvent(t, server, secret, body)
	}
	require.Equal(t, http.StatusForbidden, post("wrong", "A1"))
	require.Equal(t, http.StatusForbidden, post("signing", "A2"))
	require.Equal(t, http.StatusOK, post("signing", "A1"))
	require.Equal(t, http.StatusOK, post("signing", "A1"))

	var events []models.CanvasEvent
	db := database.DB(t.Context())
	require.NoError(t, db.Where("node_id IN ?", []string{"support-mentions", "other-mentions"}).Find(&events).Error)
	require.Len(t, events, 1)
	require.Equal(t, "support-mentions", events[0].NodeID)
}

func TestSlackAppUninstallClearsTheCredentialAndPreservesTheConnection(t *testing.T) {
	resources := support.Setup(t)
	defer resources.Close()
	configureTestSlackApp(t)
	server := &Server{registry: resources.Registry, encryptor: resources.Encryptor}
	integration := createTestSlackConnection(t, resources, "uninstalled-slack", map[string]any{
		"oauthAppId": "A1", "team_id": "T1", "url": "https://workspace.slack.com",
	})
	db := database.DB(t.Context())
	integration.State = models.IntegrationStateReady
	require.NoError(t, db.Save(integration).Error)
	connection := contexts.NewIntegrationContext(db, nil, integration, resources.Encryptor, resources.Registry, nil)
	require.NoError(t, connection.SetSecret(slack.OAuthBotToken, []byte("test-bot")))

	body := fmt.Sprintf(`{"type":"event_callback","api_app_id":"A1","team_id":"T1","event_id":"uninstall","event_time":%d,"event":{"type":"app_uninstalled"}}`, time.Now().Unix())
	require.Equal(t, http.StatusOK, postSlackAppEvent(t, server, "signing", body))

	current, err := models.FindSlackOAuthWorkspace(db, "A1", "T1")
	require.NoError(t, err)
	require.Equal(t, integration.ID, current.ID)
	require.Equal(t, models.IntegrationStateError, current.State)
	connection = contexts.NewIntegrationContext(db, nil, current, resources.Encryptor, resources.Registry, nil)
	_, err = slack.NewClient(t.Context(), connection, nil)
	require.ErrorContains(t, err, "bot token is unavailable")
}

func postSlackAppEvent(t *testing.T, server *Server, secret, body string) int {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/v1/slack/events", strings.NewReader(body))
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	_, err := mac.Write([]byte("v0:" + timestamp + ":" + body))
	require.NoError(t, err)
	request.Header.Set("X-Slack-Request-Timestamp", timestamp)
	request.Header.Set("X-Slack-Signature", "v0="+hex.EncodeToString(mac.Sum(nil)))
	response := httptest.NewRecorder()
	server.HandleSlackAppEvent(response, request)
	return response.Code
}

func configureTestSlackApp(t *testing.T) {
	t.Helper()
	t.Setenv(config.EnvSlackAppID, "A1")
	t.Setenv(config.EnvSlackClientID, "client")
	t.Setenv(config.EnvSlackClientSecret, "secret")
	t.Setenv(config.EnvSlackSigningSecret, "signing")
	t.Setenv(config.EnvSlackAuthorizationsToken, "xapp-test")
}

func createTestSlackConnection(t *testing.T, resources *support.ResourceRegistry, name string, metadata map[string]any) *models.Integration {
	t.Helper()
	integration, err := models.CreateIntegration(uuid.New(), resources.Organization.ID, "slack", name, nil)
	require.NoError(t, err)
	integration.Metadata = datatypes.NewJSONType(metadata)
	require.NoError(t, database.DB(t.Context()).Save(integration).Error)
	return integration
}

func attachTestSlackTrigger(t *testing.T, resources *support.ResourceRegistry, nodeID, teamID string) {
	t.Helper()
	integration := createTestSlackConnection(t, resources, nodeID, map[string]any{
		"oauthAppId": "A1", "team_id": teamID,
	})
	integration.State = models.IntegrationStateReady
	db := database.DB(t.Context())
	require.NoError(t, db.Save(integration).Error)
	_, nodes := support.CreateCanvas(t, resources.Organization.ID, resources.User, []models.CanvasNode{{
		NodeID: nodeID, Name: nodeID, Type: models.NodeTypeTrigger, AppInstallationID: &integration.ID,
		Ref:           datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "slack.onAppMention"}}),
		Configuration: datatypes.NewJSONType(map[string]any{"channel": "C1"}),
	}}, nil)
	_, err := models.CreateIntegrationSubscriptionInTransaction(db, &nodes[0], integration,
		slack.SubscriptionConfiguration{EventTypes: []string{"app_mention"}})
	require.NoError(t, err)
}

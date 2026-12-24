package public

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestLinearOAuthRequiresInitiatingBrowserAndCurrentPermission(t *testing.T) {
	for _, mode := range []string{"hosted", "generic"} {
		t.Run(mode, func(t *testing.T) {
			r := support.Setup(t)
			defer r.Close()
			t.Setenv(config.EnvLinearOAuthClientID, "")
			t.Setenv(config.EnvLinearOAuthClientSecret, "")
			t.Setenv(config.EnvLinearOAuthWebhookSecret, "")
			if mode == "hosted" {
				t.Setenv(config.EnvLinearOAuthClientID, "hosted-client")
				t.Setenv(config.EnvLinearOAuthClientSecret, "hosted-secret")
			}

			provider := &offlineLinearOAuth{exchanging: make(chan struct{}), release: make(chan struct{})}
			r.Registry.Integrations["linear"] = provider
			server, _, _ := setupTestServer(r, t)
			server.BasePath = "/api/v1"
			server.BaseURL = "http://localhost"
			server.InitRouter()
			registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
			org := r.Organization.ID.String()
			newCookie := func(account *models.Account) string {
				cookie, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), time.Now(), time.Hour)
				require.NoError(t, err)
				return cookie
			}
			member := func(role string, permissions ...string) (*models.Account, *models.User) {
				definition := &authorization.RoleDefinition{Name: role, DomainType: models.DomainTypeOrganization}
				for _, action := range permissions {
					definition.Permissions = append(definition.Permissions, &authorization.Permission{Resource: "integrations", Action: action})
				}
				require.NoError(t, r.AuthService.CreateCustomRole(org, definition))
				account, err := models.CreateAccount(role, role+"-"+org+"@example.com")
				require.NoError(t, err)
				user, err := models.CreateUser(r.Organization.ID, account.ID, account.Email, account.Name)
				require.NoError(t, err)
				require.NoError(t, r.AuthService.AssignRole(user.ID.String(), role, org, models.DomainTypeOrganization))
				return account, user
			}
			reader, _ := member("linear-reader", "read")
			creator, _ := member("linear-creator", "create", "read")
			writer, writerUser := member("linear-writer", "read", "update", "create")
			// Limit the pool after fixture setup, which uses multiple connections.
			pool, err := database.Conn().DB()
			require.NoError(t, err)
			maxConnections := pool.Stats().MaxOpenConnections
			pool.SetMaxOpenConns(1)
			defer pool.SetMaxOpenConns(maxConnections)

			readerCookie, writerCookie, otherSession := newCookie(reader), newCookie(writer), newCookie(writer)
			request := func(method, path, cookie, body string) *httptest.ResponseRecorder {
				return execRequest(server, requestParams{
					method: method, path: path, authCookie: cookie, body: []byte(body), contentType: "application/json",
					headers: map[string]string{"x-organization-id": org},
				})
			}
			list := "/api/v1/organizations/" + org + "/integrations"
			createOnly := request(http.MethodPost, list, newCookie(creator), `{"integrationName":"linear","name":"Create only","configuration":{"clientId":"dummy-client","clientSecret":"dummy-secret"}}`)
			require.Equal(t, http.StatusOK, createOnly.Code, createOnly.Body.String())
			require.NotContains(t, createOnly.Body.String(), linear.AuthorizeURL)
			created := request(http.MethodPost, list, writerCookie, `{"integrationName":"linear","name":"Linear"}`)
			require.Equal(t, http.StatusOK, created.Code, created.Body.String())
			var connection struct {
				Integration struct {
					Metadata struct{ ID string }
					Status   struct {
						State         string
						BrowserAction struct{ URL string }
					}
				}
			}
			require.NoError(t, json.Unmarshal(created.Body.Bytes(), &connection))
			id, err := uuid.Parse(connection.Integration.Metadata.ID)
			require.NoError(t, err)
			detail := list + "/" + id.String()
			if mode == "generic" {
				require.Contains(t, connection.Integration.Status.BrowserAction.URL, linear.AppsNewURL)
				created = request(http.MethodPatch, detail, writerCookie, `{"configuration":{"clientId":"manual-client","clientSecret":"manual-secret"}}`)
				require.Equal(t, http.StatusOK, created.Code, created.Body.String())
			}
			getState := func(response *httptest.ResponseRecorder) string {
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.NoError(t, json.Unmarshal(response.Body.Bytes(), &connection))
				authorize, err := url.Parse(connection.Integration.Status.BrowserAction.URL)
				require.NoError(t, err)
				state := authorize.Query().Get("state")
				require.NotEmpty(t, state)
				require.NotContains(t, response.Body.String(), `"linearOAuthState"`)
				require.NotContains(t, response.Body.String(), `"oauthSessionId"`)
				return state
			}
			state := getState(created)
			require.Equal(t, state, getState(request(http.MethodGet, detail, writerCookie, "")))
			require.Equal(t, http.StatusNotFound, request(http.MethodPatch, detail, readerCookie, `{}`).Code)
			for _, path := range []string{list, detail} {
				for _, cookie := range []string{readerCookie, otherSession} {
					result := request(http.MethodGet, path, cookie, "")
					require.Equal(t, http.StatusOK, result.Code, result.Body.String())
					require.Contains(t, result.Body.String(), id.String())
					require.NotContains(t, result.Body.String(), state)
					require.NotContains(t, result.Body.String(), linear.AuthorizeURL)
				}
			}

			generic := "/api/v1/integrations/" + id.String() + "/callback"
			hosted := "/api/v1/linear/oauth/callback"
			callback, wrongMode := generic, hosted
			if mode == "hosted" {
				callback, wrongMode = hosted, generic
			}
			finish := func(path, state, cookie string) *httptest.ResponseRecorder {
				return request(http.MethodGet, path+"?state="+url.QueryEscape(state)+"&code=dummy-code", cookie, "")
			}
			db := database.DB(t.Context())
			load := func() *models.Integration {
				connection, err := models.FindIntegrationInTransaction(db, r.Organization.ID, id)
				require.NoError(t, err)
				return connection
			}
			pending := load()
			require.Equal(t, http.StatusUnauthorized, finish(callback, state, "").Code)
			require.Equal(t, http.StatusForbidden, finish(callback, state, readerCookie).Code)
			require.Equal(t, http.StatusForbidden, finish(callback, state, otherSession).Code)
			require.Equal(t, http.StatusNotFound, finish(callback, "wrong-state", writerCookie).Code)
			require.Equal(t, http.StatusNotFound, finish(wrongMode, state, writerCookie).Code)
			server.sso = requiredOrganizationSSO{}
			require.Equal(t, http.StatusForbidden, finish(callback, state, writerCookie).Code)
			server.sso = nil
			require.NoError(t, r.AuthService.RemoveRole(writerUser.ID.String(), "linear-writer", org, models.DomainTypeOrganization))
			require.NoError(t, r.AuthService.AssignRole(writerUser.ID.String(), "linear-reader", org, models.DomainTypeOrganization))
			require.Equal(t, http.StatusForbidden, finish(callback, state, writerCookie).Code)
			require.NotContains(t, request(http.MethodGet, detail, writerCookie, "").Body.String(), linear.AuthorizeURL)
			require.Zero(t, provider.calls.Load())
			require.Equal(t, pending.Metadata.Data(), load().Metadata.Data())
			secrets, err := models.ListIntegrationSecrets(id)
			require.NoError(t, err)
			require.Empty(t, secrets)
			require.NoError(t, r.AuthService.AssignRole(writerUser.ID.String(), "linear-writer", org, models.DomainTypeOrganization))
			require.Equal(t, state, getState(request(http.MethodGet, detail, writerCookie, "")))

			legacy := load()
			// A previous version left connections ready while they waited for consent.
			require.NoError(t, db.Model(legacy).Update("state", models.IntegrationStateReady).Error)
			waiting := request(http.MethodGet, detail, otherSession, "")
			require.Equal(t, http.StatusOK, waiting.Code, waiting.Body.String())
			require.NoError(t, json.Unmarshal(waiting.Body.Bytes(), &connection))
			require.Equal(t, models.IntegrationStatePending, connection.Integration.Status.State)
			require.NotContains(t, waiting.Body.String(), state)
			require.NotContains(t, waiting.Body.String(), linear.AuthorizeURL)

			// Older attempts lack a session binding. The settings update replaces them.
			delete(legacy.Metadata.Data(), "linearOAuthState")
			delete(legacy.Metadata.Data(), "oauthAccountId")
			delete(legacy.Metadata.Data(), "oauthSessionId")
			legacy.Metadata.Data()["state"] = state
			require.NoError(t, db.Model(legacy).Update("metadata", datatypes.NewJSONType(legacy.Metadata.Data())).Error)
			require.Equal(t, http.StatusNotFound, finish(callback, state, writerCookie).Code)
			require.Zero(t, provider.calls.Load())
			restarted := getState(request(http.MethodPatch, detail, writerCookie, `{}`))
			require.NotEqual(t, state, restarted)
			require.Equal(t, http.StatusNotFound, finish(callback, state, writerCookie).Code)
			due := time.Now().Add(-time.Minute)
			require.NoError(t, load().CreateSyncRequest(db, &due))
			resync, err := models.FindPendingRequestForIntegration(db, id)
			require.NoError(t, err)
			worker := workers.NewIntegrationRequestWorker(r.Encryptor, r.Registry, support.NewOIDCProvider(), server.BaseURL, server.BaseURL)
			require.NoError(t, worker.LockAndProcessRequest(*resync))
			require.Equal(t, restarted, getState(request(http.MethodGet, detail, writerCookie, "")))
			require.Zero(t, provider.calls.Load())

			// The replay check runs while the first callback holds the row lock.
			pool.SetMaxOpenConns(maxConnections)
			provider.beforeWorkspaceLookup = func() error {
				secrets, err := models.ListIntegrationSecrets(id)
				if err != nil {
					return err
				}
				if len(secrets) != 2 {
					return fmt.Errorf("workspace lookup began before the token pair was committed")
				}
				if _, err := models.FindPendingRequestForIntegration(db, id); err != nil {
					return fmt.Errorf("workspace lookup began before the resync was committed: %w", err)
				}
				if mode == "hosted" {
					return context.DeadlineExceeded
				}
				return nil
			}
			result := make(chan *httptest.ResponseRecorder, 1)
			go func() { result <- finish(callback, restarted, writerCookie) }()
			t.Cleanup(func() { close(provider.release) })
			select {
			case <-provider.exchanging:
			case early := <-result:
				t.Fatalf("callback ended before token exchange: %d %s", early.Code, early.Body)
			case <-time.After(5 * time.Second):
				t.Fatal("callback did not reach the offline token exchange")
			}
			require.Equal(t, http.StatusNotFound, finish(callback, restarted, writerCookie).Code)
			provider.release <- struct{}{}
			select {
			case completed := <-result:
				require.Equal(t, http.StatusSeeOther, completed.Code, completed.Body.String())
				require.Equal(t, "http://localhost/"+org+"/settings/integrations/"+id.String(), completed.Header().Get("Location"))
			case <-time.After(5 * time.Second):
				t.Fatal("callback did not finish")
			}
			callbackCalls := int32(3)
			completed := load()
			if mode == "hosted" {
				callbackCalls = 2
				require.Equal(t, models.IntegrationStateError, completed.State)
				require.Contains(t, completed.StateDescription, context.DeadlineExceeded.Error())
			} else {
				require.Equal(t, models.IntegrationStateReady, completed.State)
				require.Equal(t, "dummy-workspace", completed.Metadata.Data()["organizationId"])
			}
			require.Equal(t, callbackCalls, provider.calls.Load())
			require.Equal(t, http.StatusNotFound, finish(callback, restarted, writerCookie).Code)
			secrets, err = models.ListIntegrationSecrets(id)
			require.NoError(t, err)
			values := map[string]string{}
			for _, secret := range secrets {
				value, err := r.Encryptor.Decrypt(t.Context(), secret.Value, []byte(id.String()))
				require.NoError(t, err)
				values[secret.Name] = string(value)
			}
			require.Equal(t, map[string]string{"accessToken": "dummy-access", "refreshToken": "dummy-refresh"}, values)

			pool.SetMaxOpenConns(1)
			webhook := models.Webhook{
				ID:                uuid.New(),
				State:             models.WebhookStateReady,
				Secret:            []byte("dummy-webhook-secret"),
				AppInstallationID: &id,
				Configuration:     datatypes.NewJSONType[any](map[string]any{"appLevel": true}),
				Metadata:          datatypes.NewJSONType[any](map[string]any{"appLevel": true}),
			}
			require.NoError(t, db.Create(&webhook).Error)
			resync, err = models.FindPendingRequestForIntegration(db, id)
			require.NoError(t, err)
			require.WithinDuration(t, time.Now(), resync.RunAt, 2*time.Minute)
			require.NoError(t, db.Model(resync).Update("run_at", due).Error)
			require.NoError(t, worker.LockAndProcessRequest(*resync))
			require.Equal(t, callbackCalls+2, provider.calls.Load())
			require.Equal(t, models.IntegrationStateReady, load().State)
			require.Equal(t, "dummy-workspace", load().Metadata.Data()["organizationId"])
			updatedWebhook, err := models.FindWebhookInTransaction(db, webhook.ID)
			require.NoError(t, err)
			require.Equal(t, models.WebhookStatePending, updatedWebhook.State)

			ready := request(http.MethodPatch, detail, writerCookie, `{}`)
			require.Equal(t, http.StatusOK, ready.Code, ready.Body.String())
			require.NotContains(t, ready.Body.String(), linear.AuthorizeURL)
			require.Equal(t, models.IntegrationStateReady, load().State)
		})
	}
}

type offlineLinearOAuth struct {
	linear.Linear
	calls                 atomic.Int32
	exchanging            chan struct{}
	release               chan struct{}
	beforeWorkspaceLookup func() error
}

func (l *offlineLinearOAuth) Sync(ctx core.SyncContext) error {
	ctx.HTTP = l
	return l.Linear.Sync(ctx)
}

func (l *offlineLinearOAuth) HandleRequest(ctx core.HTTPRequestContext) {
	ctx.HTTP = l
	l.Linear.HandleRequest(ctx)
}

func (l *offlineLinearOAuth) HandleOAuthCallback(ctx core.HTTPRequestContext) bool {
	ctx.HTTP = l
	return l.Linear.HandleOAuthCallback(ctx)
}

func (l *offlineLinearOAuth) LoadWorkspaceMetadata(_ core.HTTPContext, integration core.IntegrationContext) error {
	return l.Linear.LoadWorkspaceMetadata(l, integration)
}

func (l *offlineLinearOAuth) Do(req *http.Request) (*http.Response, error) {
	l.calls.Add(1)
	var body string
	switch req.URL.String() {
	case linear.TokenURL:
		if err := req.ParseForm(); err != nil || req.Form.Get("code") != "dummy-code" {
			return nil, fmt.Errorf("unexpected offline token request")
		}
		select {
		case l.exchanging <- struct{}{}:
			<-l.release
		case <-time.After(5 * time.Second):
			return nil, fmt.Errorf("offline token exchange was not expected")
		}
		body = `{"access_token":"dummy-access","refresh_token":"dummy-refresh","token_type":"Bearer","expires_in":86399}`
	case linear.APIURL:
		if check := l.beforeWorkspaceLookup; check != nil {
			l.beforeWorkspaceLookup = nil
			if err := check(); err != nil {
				return nil, err
			}
		}
		query, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		if strings.Contains(string(query), "viewer") {
			body = `{"data":{"viewer":{"id":"dummy-user","name":"Dummy"},"organization":{"id":"dummy-workspace","name":"Dummy workspace","urlKey":"dummy"}}}`
		} else {
			body = `{"data":{"teams":{"nodes":[],"pageInfo":{"hasNextPage":false}}}}`
		}
	default:
		return nil, fmt.Errorf("unexpected offline provider URL: %s", req.URL)
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

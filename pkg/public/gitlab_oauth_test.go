package public

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/gitlab"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestGitLabOAuthAuthorizesAndConsumesAtHTTPBoundary(t *testing.T) {
	const appURL = "https://app.example"
	const baseURL = appURL + ":443"
	const legacyState = "legacy-unbound-fixture"
	t.Setenv("ACCOUNT_ABUSE_RULES", `{"failedEndpoints":1,"internalAttempts":1}`)
	r := support.Setup(t)
	db := database.DB(t.Context())
	orgID := r.Organization.ID.String()
	signer := jwt.NewSigner("gitlab-oauth-test-signer")
	token := func(accountID uuid.UUID) string {
		t.Helper()
		cookie, err := authentication.GenerateAccountToken(signer, accountID.String(), time.Now(), time.Hour)
		require.NoError(t, err)
		return cookie
	}
	member := func(email, role string) (*models.Account, *models.User) {
		t.Helper()
		account, err := models.CreateAccountInTransaction(db, email, email)
		require.NoError(t, err)
		user, err := models.CreateUserInTransaction(db, r.Organization.ID, account.ID, account.Email, account.Name)
		require.NoError(t, err)
		require.NoError(t, r.AuthService.AssignRole(user.ID.String(), role, orgID, models.DomainTypeOrganization))
		return account, user
	}
	const readerRole = "integration-reader"
	require.NoError(t, r.AuthService.CreateCustomRole(orgID, &authorization.RoleDefinition{
		Name: readerRole, DomainType: models.DomainTypeOrganization,
		Permissions: []*authorization.Permission{{Resource: "integrations", Action: "read"}},
	}))
	readerAccount, _ := member("reader@example.com", readerRole)
	updaterAccount, updater := member("updater@example.com", models.RoleOrgAdmin)
	policyTestAccount, _ := member("policy-test@example.com", models.RoleOrgAdmin)
	reader, initiator := token(readerAccount.ID), token(updaterAccount.ID)
	otherAccount, otherSession := token(r.Account.ID), token(updaterAccount.ID)

	var calls, exchanges atomic.Int32
	exchanging, release := make(chan struct{}), make(chan struct{})
	refreshing, releaseRefresh := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	var releaseRefreshOnce sync.Once
	unblockRefresh := func() { releaseRefreshOnce.Do(func() { close(releaseRefresh) }) }
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path {
		case "/oauth/token":
			assert.NoError(t, req.ParseForm())
			if req.Form.Get("grant_type") == "refresh_token" {
				close(refreshing)
				<-releaseRefresh
				_, _ = io.WriteString(w, `{"access_token":"refreshed-old-access","refresh_token":"refreshed-old-refresh"}`)
				return
			}
			exchanges.Add(1)
			switch req.Form.Get("code") {
			case "provider-failure":
				w.WriteHeader(http.StatusBadRequest)
				return
			case "superseded":
				close(exchanging)
				<-release
				_, _ = io.WriteString(w, `{"access_token":"stale-access","refresh_token":"stale-refresh"}`)
			default:
				_, _ = io.WriteString(w, `{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600}`)
			}
		case "/api/v4/user":
			_, _ = io.WriteString(w, `{"id":1,"name":"GitLab User","username":"gitlab-user"}`)
		case "/api/v4/users/1/projects":
			_, _ = io.WriteString(w, `[{"id":1,"path_with_namespace":"group/project"}]`)
		default:
			t.Errorf("unexpected GitLab request: %s %s", req.Method, req.URL.Path)
			http.NotFound(w, req)
		}
	}))
	defer provider.Close()
	defer unblock()
	defer unblockRefresh()

	providerURL, err := url.Parse(provider.URL)
	require.NoError(t, err)
	var blockProvider atomic.Bool
	r.Registry, err = registry.NewRegistry(r.Encryptor, registry.HTTPOptions{
		PolicyResolver: func() (registry.HTTPPolicy, error) {
			if blockProvider.Load() {
				return registry.HTTPPolicy{BlockedHosts: []string{providerURL.Hostname()}}, nil
			}
			return registry.HTTPPolicy{}, nil
		},
	})
	require.NoError(t, err)

	id := uuid.New()
	secret, err := r.Encryptor.Encrypt(t.Context(), []byte("dummy-client-secret"), []byte(id.String()))
	require.NoError(t, err)
	integration := models.NewIntegration(id, r.Organization.ID, "gitlab", "GitLab OAuth", map[string]any{
		"authType": gitlab.AuthTypeAppOAuth, "baseUrl": provider.URL, "clientId": "dummy-client",
		"clientSecret": base64.StdEncoding.EncodeToString(secret),
	})
	integration.Metadata = datatypes.NewJSONType(map[string]any{"state": legacyState})
	legacyAction := datatypes.NewJSONType(models.BrowserAction{URL: provider.URL + "/oauth/authorize?state=" + legacyState})
	integration.BrowserAction = &legacyAction
	require.NoError(t, db.Create(integration).Error)
	integrationContext := contexts.NewIntegrationContext(db, nil, integration, r.Encryptor, r.Registry, nil)
	require.NoError(t, integrationContext.SetSecret(gitlab.OAuthAccessToken, []byte("old-access")))
	require.NoError(t, integrationContext.SetSecret(gitlab.OAuthRefreshToken, []byte("old-refresh")))

	oidc := support.NewOIDCProvider()
	server, err := NewServer(r.Encryptor, r.Registry, signer, oidc, "/api/v1", baseURL, baseURL, "test", "/app/templates", r.AuthService, false, nil)
	require.NoError(t, err)
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, oidc)
	registerUnknownAPINotFound(server.Router)
	request := func(method, path, cookie, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, appURL+path, nil)
		req.Header.Set("X-Organization-ID", orgID)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "account_token", Value: cookie})
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		return rec
	}
	startPath := gitlab.OAuthStartPath(id)
	start := func(cookie string) string {
		t.Helper()
		rec := request(http.MethodPost, startPath, cookie, appURL)
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		authorize, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, provider.URL+"/oauth/authorize", authorize.Scheme+"://"+authorize.Host+authorize.Path)
		assert.Equal(t, gitlab.OAuthCallbackURL(baseURL, id), authorize.Query().Get("redirect_uri"))
		state := authorize.Query().Get("state")
		require.NotEmpty(t, state)
		return state
	}
	callback := func(cookie, state, code string) *httptest.ResponseRecorder {
		query := url.Values{"state": {state}, "code": {code}}
		return request(http.MethodGet, "/api/v1/integrations/"+id.String()+"/callback?"+query.Encode(), cookie, "")
	}
	assertCredentials := func(access, refresh string) {
		t.Helper()
		secrets, err := integrationContext.GetSecrets()
		require.NoError(t, err)
		actual := map[string]string{}
		for _, secret := range secrets {
			actual[secret.Name] = string(secret.Value)
		}
		assert.Equal(t, map[string]string{gitlab.OAuthAccessToken: access, gitlab.OAuthRefreshToken: refresh}, actual)
	}
	listPath := fmt.Sprintf("/api/v1/organizations/%s/integrations", orgID)
	for _, path := range []string{listPath, listPath + "/" + id.String()} {
		rec := request(http.MethodGet, path, reader, "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"pending"`)
		assert.NotContains(t, rec.Body.String(), legacyState)
		assert.NotContains(t, rec.Body.String(), "/oauth/authorize")
		assert.NotContains(t, rec.Body.String(), startPath)
	}
	updaterView := request(http.MethodGet, listPath+"/"+id.String(), initiator, "")
	require.Equal(t, http.StatusOK, updaterView.Code, updaterView.Body.String())
	assert.Contains(t, updaterView.Body.String(), startPath)
	assert.NotContains(t, updaterView.Body.String(), legacyState)

	assert.Equal(t, http.StatusForbidden, request(http.MethodPost, startPath, reader, appURL).Code)
	assert.Equal(t, http.StatusForbidden, request(http.MethodPost, startPath, initiator, "https://other.example").Code)
	assert.Equal(t, http.StatusForbidden, request(http.MethodPost, startPath, initiator, "http://app.example").Code)

	assert.Equal(t, http.StatusForbidden, callback(reader, legacyState, "dummy-code").Code)
	assert.Equal(t, http.StatusBadRequest, callback(initiator, legacyState, "dummy-code").Code)
	state := start(initiator)
	assert.Equal(t, http.StatusUnauthorized, callback("", state, "dummy-code").Code)
	assert.Equal(t, http.StatusForbidden, callback(reader, state, "dummy-code").Code)
	assert.Equal(t, http.StatusBadRequest, callback(otherAccount, state, "dummy-code").Code)
	assert.Equal(t, http.StatusBadRequest, callback(otherSession, state, "dummy-code").Code)
	require.NoError(t, r.AuthService.RemoveRole(updater.ID.String(), models.RoleOrgAdmin, orgID, models.DomainTypeOrganization))
	assert.Equal(t, http.StatusForbidden, callback(initiator, state, "dummy-code").Code)
	require.NoError(t, r.AuthService.AssignRole(updater.ID.String(), models.RoleOrgAdmin, orgID, models.DomainTypeOrganization))
	assert.Zero(t, calls.Load())
	assertCredentials("old-access", "old-refresh")

	// The valid attempt survived all rejections. A provider failure consumes it but allows retry.
	require.Equal(t, http.StatusSeeOther, callback(initiator, state, "provider-failure").Code)
	assert.Equal(t, http.StatusBadRequest, callback(initiator, state, "dummy-code").Code)
	assert.EqualValues(t, 1, exchanges.Load())
	assertCredentials("old-access", "old-refresh")

	restrictedState := start(otherAccount)
	require.Equal(t, http.StatusNotFound, request(http.MethodGet, "/api/v1/gitlab-test-missing-route", otherAccount, "").Code)
	require.Equal(t, http.StatusTooManyRequests, request(http.MethodGet, listPath, otherAccount, "").Code)
	assert.Equal(t, http.StatusTooManyRequests, request(http.MethodPost, startPath, otherAccount, appURL).Code)
	assert.Equal(t, http.StatusTooManyRequests, callback(otherAccount, restrictedState, "dummy-code").Code)
	assert.EqualValues(t, 1, exchanges.Load())

	policyCookie := token(policyTestAccount.ID)
	policyState := start(policyCookie)
	blockProvider.Store(true)
	require.Equal(t, http.StatusSeeOther, callback(policyCookie, policyState, "dummy-code").Code)
	blockProvider.Store(false)
	assert.EqualValues(t, 1, exchanges.Load())
	account, err := models.FindAccountByID(policyTestAccount.ID.String())
	require.NoError(t, err)
	assert.True(t, account.IsBlocked(), "the denied exchange must count against the account")

	state = start(initiator)
	require.NoError(t, db.Model(&models.GitLabOAuthAttempt{IntegrationID: id}).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	assert.Equal(t, http.StatusBadRequest, callback(initiator, state, "dummy-code").Code)
	assert.EqualValues(t, 1, exchanges.Load())

	// A sync can be in flight when an authorized user reconnects.
	now := time.Now()
	require.NoError(t, integration.CreateSyncRequest(db, &now))
	requestToSync, err := models.FindPendingRequestForIntegration(db, id)
	require.NoError(t, err)
	worker := workers.NewIntegrationRequestWorker(r.Encryptor, r.Registry, oidc, appURL, appURL)
	syncDone := make(chan error, 1)
	go func() { syncDone <- worker.LockAndProcessRequest(*requestToSync) }()
	select {
	case <-refreshing:
	case err := <-syncDone:
		t.Fatalf("sync ended before refresh: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("sync did not start the refresh")
	}

	state = start(initiator)
	completed := make(chan *httptest.ResponseRecorder, 1)
	go func(attempt string) { completed <- callback(initiator, attempt, "superseded") }(state)
	select {
	case <-exchanging:
	case response := <-completed:
		t.Fatalf("callback ended before exchange: %d %s", response.Code, response.Body.String())
	case <-time.After(5 * time.Second):
		t.Fatal("callback did not start the exchange")
	}
	assert.Equal(t, http.StatusBadRequest, callback(initiator, state, "dummy-code").Code)
	assert.EqualValues(t, 2, exchanges.Load())
	newState := start(initiator)
	require.Equal(t, http.StatusSeeOther, callback(initiator, newState, "dummy-code").Code)
	unblock()
	unblockRefresh()
	require.NoError(t, <-syncDone)
	assert.Equal(t, http.StatusBadRequest, (<-completed).Code)
	assert.Equal(t, http.StatusBadRequest, callback(initiator, newState, "dummy-code").Code)
	assert.EqualValues(t, 3, exchanges.Load())
	assertCredentials("new-access", "new-refresh")
	stored, err := models.FindIntegration(r.Organization.ID, id)
	require.NoError(t, err)
	assert.Equal(t, models.IntegrationStateReady, stored.State)
	assert.NotContains(t, stored.Metadata.Data(), "state")
	nextSync, err := models.FindPendingRequestForIntegration(db, id)
	require.NoError(t, err)
	assert.NotEqual(t, requestToSync.ID, nextSync.ID)
}

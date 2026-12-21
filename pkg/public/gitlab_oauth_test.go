package public

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/gitlab"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/supportsession"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestGitLabOAuthCallbackAuthorization(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	orgID := r.Organization.ID.String()
	account, err := models.CreateAccountInTransaction(db, "gitlab-initiator@example.com", "GitLab initiator")
	require.NoError(t, err)
	member, err := models.CreateUserInTransaction(db, r.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	assignMaintainer := func() {
		t.Helper()
		require.NoError(t, r.AuthService.AssignRole(member.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))
	}
	assignMaintainer()
	require.NoError(t, models.PromoteToInstallationAdmin(account.ID.String()))

	var calls, exchanges atomic.Int32
	exchanging := make(chan struct{}, 1)
	resume := make(chan struct{}, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path {
		case "/oauth/token":
			exchanges.Add(1)
			assert.Equal(t, http.MethodPost, req.Method)
			assert.Equal(t, "authorization_code", req.FormValue("grant_type"))
			select {
			case exchanging <- struct{}{}:
			default:
			}
			select {
			case <-resume:
			case <-req.Context().Done():
				return
			}
			if req.FormValue("code") == "rejected-code" {
				http.Error(w, "invalid grant", http.StatusBadRequest)
				return
			}
			assert.Equal(t, "dummy-code", req.FormValue("code"))
			fmt.Fprint(w, `{"access_token":"mock-access","refresh_token":"mock-refresh","expires_in":3600}`)
		case "/api/v4/user":
			assert.Equal(t, "Bearer mock-access", req.Header.Get("Authorization"))
			fmt.Fprint(w, `{"id":42,"name":"Mock GitLab User","username":"mock-user"}`)
		case "/api/v4/groups/123/projects":
			fmt.Fprint(w, `[]`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer provider.Close()
	defer close(resume)

	signer := jwt.NewSigner("gitlab-oauth-test-signer")
	oidc := support.NewOIDCProvider()
	server, err := NewServer(r.Encryptor, r.Registry, signer, oidc, "/api/v1", "http://localhost", "https://hooks.example", "test", "/app/templates", r.AuthService, false, nil)
	require.NoError(t, err)
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, oidc)
	accountToken := func(id uuid.UUID) string {
		t.Helper()
		token, err := authentication.GenerateAccountToken(signer, id.String(), time.Now(), time.Hour)
		require.NoError(t, err)
		return token
	}
	initiator, otherUser := accountToken(account.ID), accountToken(r.Account.ID)
	supportToken, err := supportsession.GenerateToken(signer, account.ID.String(), r.Account.ID.String())
	require.NoError(t, err)
	readToken, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: member.ID.String(), OrgID: orgID, Purpose: "test", Scopes: []string{"integrations:read"},
	}, time.Hour)
	require.NoError(t, err)

	request := func(method, path, body, session, bearer, supportCookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if strings.HasPrefix(path, "/api/v1/organizations/") {
			req.Header.Set("X-Organization-ID", orgID)
		}
		if session != "" {
			req.AddCookie(&http.Cookie{Name: "account_token", Value: session})
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if supportCookie != "" {
			req.AddCookie(&http.Cookie{Name: supportsession.CookieName, Value: supportCookie})
		}
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		return rec
	}
	collection := "/api/v1/organizations/" + orgID + "/integrations"
	created := request(http.MethodPost, collection, fmt.Sprintf(`{
		"name":"GitLab test", "integrationName":"gitlab",
		"configuration":{"authType":"appOAuth", "clientId":"dummy-client", "clientSecret":"dummy-secret", "groupId":"123", "baseUrl":%q}
	}`, provider.URL), initiator, "", "")
	require.Equal(t, http.StatusOK, created.Code, created.Body.String())
	var response struct {
		Integration struct {
			Metadata struct{ ID uuid.UUID }
		}
	}
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &response))
	id := response.Integration.Metadata.ID
	require.NotEqual(t, uuid.Nil, id)
	integrationPath := collection + "/" + id.String()
	callback := func(session, bearer, supportCookie, state, code string) *httptest.ResponseRecorder {
		query := url.Values{"state": {state}, "code": {code}}
		return request(http.MethodGet, "/api/v1/integrations/"+id.String()+"/callback?"+query.Encode(), "", session, bearer, supportCookie)
	}
	load := func(t *testing.T) *models.Integration {
		t.Helper()
		saved, err := models.FindUnscopedIntegration(id)
		require.NoError(t, err)
		return saved
	}
	stateFromAction := func() string {
		t.Helper()
		saved := load(t)
		require.NotNil(t, saved.BrowserAction)
		authorize, err := url.Parse(saved.BrowserAction.Data().URL)
		require.NoError(t, err)
		state := authorize.Query().Get("state")
		require.NotEmpty(t, state)
		return state
	}
	state := stateFromAction()
	saved := load(t)
	metadata := saved.Metadata.Data()
	metadata["user"] = map[string]any{"id": float64(7), "username": "previous-user"}
	require.NoError(t, db.Model(saved).Update("metadata", datatypes.NewJSONType(metadata)).Error)
	saved = load(t)
	oldRefresh, err := r.Encryptor.Encrypt(t.Context(), []byte("previous-refresh"), []byte(id.String()))
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.IntegrationSecret{
		OrganizationID: saved.OrganizationID, InstallationID: id, Name: gitlab.OAuthRefreshToken, Value: oldRefresh,
	}).Error)
	previousSecrets, err := models.ListIntegrationSecrets(id)
	require.NoError(t, err)

	read := request(http.MethodGet, integrationPath, "", "", readToken, "")
	require.Equal(t, http.StatusOK, read.Code, read.Body.String())
	update := request(http.MethodPatch, integrationPath, `{}`, "", readToken, "")
	require.Equal(t, http.StatusNotFound, update.Code, update.Body.String())

	for _, tc := range []struct {
		name, session, bearer, supportCookie string
		status                               int
	}{
		{name: "no session", status: http.StatusTemporaryRedirect},
		{name: "invalid session", session: "invalid", status: http.StatusTemporaryRedirect},
		{name: "read-only scoped token", bearer: readToken, status: http.StatusTemporaryRedirect},
		{name: "other organization member", session: otherUser, status: http.StatusForbidden},
		{name: "read-only support session", session: initiator, supportCookie: supportToken, status: http.StatusForbidden},
		{name: "removed membership", session: initiator, status: http.StatusForbidden},
		{name: "downgraded permissions", session: initiator, status: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			switch tc.name {
			case "removed membership":
				require.NoError(t, db.Delete(member).Error)
				t.Cleanup(func() { require.NoError(t, db.Unscoped().Model(member).Update("deleted_at", nil).Error) })
			case "downgraded permissions":
				require.NoError(t, r.AuthService.RemoveRole(member.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))
				require.NoError(t, r.AuthService.AssignRole(member.ID.String(), models.RoleOrgOperator, orgID, models.DomainTypeOrganization))
				t.Cleanup(assignMaintainer)
			}
			rec := callback(tc.session, tc.bearer, tc.supportCookie, state, "dummy-code")
			assert.Equal(t, tc.status, rec.Code, rec.Body.String())
			assert.Zero(t, calls.Load())
			persisted := load(t)
			assert.Equal(t, metadata, persisted.Metadata.Data())
			assert.Equal(t, saved.BrowserAction, persisted.BrowserAction)
			secrets, err := models.ListIntegrationSecrets(id)
			require.NoError(t, err)
			assert.Equal(t, previousSecrets, secrets)
		})
	}

	assert.Equal(t, http.StatusBadRequest, callback(initiator, "", "", "stale-state", "dummy-code").Code)
	assert.Equal(t, http.StatusBadRequest, callback(initiator, "", "", state, "").Code)
	canceled := request(http.MethodGet, "/api/v1/integrations/"+id.String()+"/callback?error=access_denied", "", initiator, "", "")
	assert.Equal(t, http.StatusBadRequest, canceled.Code)
	assert.Equal(t, metadata, load(t).Metadata.Data())
	delete(metadata, "oauthStartedBy")
	require.NoError(t, db.Model(saved).Update("metadata", datatypes.NewJSONType(metadata)).Error)
	assert.Equal(t, http.StatusForbidden, callback(initiator, "", "", state, "dummy-code").Code)
	assert.Zero(t, calls.Load())

	restart := func(previous string) string {
		t.Helper()
		rec := request(http.MethodPatch, integrationPath, `{}`, initiator, "", "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		fresh := stateFromAction()
		require.NotEqual(t, previous, fresh)
		return fresh
	}
	state = restart(state)
	startCallback := func(state, code string) <-chan *httptest.ResponseRecorder {
		t.Helper()
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- callback(initiator, "", "", state, code) }()
		select {
		case <-exchanging:
		case failed := <-done:
			t.Fatalf("callback returned before exchange: %d %s", failed.Code, failed.Body.String())
		case <-time.After(5 * time.Second):
			t.Fatal("callback did not reach the mock provider")
		}
		return done
	}
	for _, code := range []string{"rejected-code", "dummy-code"} {
		done := startCallback(state, code)
		nextState := restart(state)
		resume <- struct{}{}
		require.Equal(t, http.StatusSeeOther, (<-done).Code)
		assert.Equal(t, nextState, stateFromAction())
		assert.Equal(t, nextState, load(t).Metadata.Data()["state"])
		secrets, err := models.ListIntegrationSecrets(id)
		require.NoError(t, err)
		assert.Equal(t, previousSecrets, secrets)
		state = nextState
	}

	done := startCallback(state, "rejected-code")
	resume <- struct{}{}
	assert.Equal(t, http.StatusSeeOther, (<-done).Code)
	assert.Equal(t, http.StatusBadRequest, callback(initiator, "", "", state, "dummy-code").Code)
	state = restart(state)

	done = startCallback(state, "dummy-code")
	// The provider is still waiting, so a second callback must reject without waiting for I/O.
	replayed := make(chan *httptest.ResponseRecorder, 1)
	go func() { replayed <- callback(initiator, "", "", state, "dummy-code") }()
	select {
	case rec := <-replayed:
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	case <-time.After(5 * time.Second):
		t.Fatal("overlapping callback did not reject during token exchange")
	}
	resume <- struct{}{}
	completed := <-done
	require.Equal(t, http.StatusSeeOther, completed.Code, completed.Body.String())
	assert.Equal(t, fmt.Sprintf("/%s/settings/integrations/%s", orgID, id), completed.Header().Get("Location"))
	assert.Equal(t, http.StatusBadRequest, callback(initiator, "", "", state, "dummy-code").Code)
	assert.EqualValues(t, 4, exchanges.Load()) // Two superseded attempts, one failed attempt, and one completed attempt.

	saved = load(t)
	assert.Equal(t, models.IntegrationStateReady, saved.State)
	assert.Nil(t, saved.BrowserAction)
	assert.NotContains(t, saved.Metadata.Data(), "state")
	assert.Equal(t, map[string]any{"id": float64(42), "name": "Mock GitLab User", "username": "mock-user"}, saved.Metadata.Data()["user"])
	secrets, err := models.ListIntegrationSecrets(id)
	require.NoError(t, err)
	values := map[string]string{}
	for _, secret := range secrets {
		value, err := r.Encryptor.Decrypt(t.Context(), secret.Value, []byte(id.String()))
		require.NoError(t, err)
		values[secret.Name] = string(value)
	}
	assert.Equal(t, map[string]string{gitlab.OAuthAccessToken: "mock-access", gitlab.OAuthRefreshToken: "mock-refresh"}, values)
}

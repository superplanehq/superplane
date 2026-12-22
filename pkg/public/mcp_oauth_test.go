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

	jwtlib "github.com/golang-jwt/jwt/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/supportsession"
	"github.com/superplanehq/superplane/test/support"
)

const (
	mcpOAuthTestApp      = "http://localhost:8000"
	mcpOAuthTestHooks    = "https://hooks.example"
	mcpOAuthTestProvider = "https://provider.example"
	mcpOAuthTestCallback = mcpOAuthTestApp + "/api/v1/mcp-oauth/callback"
)

func TestMCPOAuthBindsCallbackToBrowserSession(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	factory, err := models.CreateFactory(db, r.Organization.ID, "OAuth workspace", "", "")
	require.NoError(t, err)
	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "provider", true, models.FactoryAgentResourceConfig{
		Transport: "http", URL: mcpOAuthTestProvider + "/mcp", Auth: models.FactoryAgentResourceAuthOAuth,
	})
	require.NoError(t, err)
	account, err := models.CreateAccountInTransaction(db, "another@example.com", "Another user")
	require.NoError(t, err)
	member, err := models.CreateUserInTransaction(db, r.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	orgID := r.Organization.ID.String()
	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))

	provider := stubMCPOAuthProvider(t)
	signer := jwt.NewSigner("mcp-oauth-test-signer")
	oidc := support.NewOIDCProvider()
	server, err := NewServer(r.Encryptor, nil, signer, oidc, "/api/v1", mcpOAuthTestApp, mcpOAuthTestHooks, "test", "/app/templates", r.AuthService, false, nil)
	require.NoError(t, err)
	services := testGRPCServices(t, r.AuthService, r.Registry, r.Encryptor, oidc)
	services.Factories = grpc.NewFactoryService(nil, r.Encryptor, r.AuthService, mcpOAuthTestHooks)
	require.NoError(t, server.RegisterGRPCGateway(services))

	startTime := time.Now().Add(-2 * time.Minute)
	accountToken := func(account string) string {
		t.Helper()
		token, err := authentication.GenerateAccountToken(signer, account, startTime, time.Hour)
		require.NoError(t, err)
		return token
	}
	initiator := accountToken(account.ID.String())
	claims, err := signer.ValidateAndGetClaims(initiator)
	require.NoError(t, err)
	claims["iat"] = startTime.Unix()
	initiator, err = jwtlib.NewWithClaims(jwtlib.SigningMethodHS256, claims).SignedString([]byte(signer.Secret))
	require.NoError(t, err)
	otherSession := accountToken(account.ID.String())
	otherUser := accountToken(r.Account.ID.String())

	resourcePath := fmt.Sprintf("/api/v1/factories/%s/agent-resources/%s", factory.ID, resource.ID)
	request := func(method, path, token string, configure ...func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		if method == http.MethodPost {
			req.Header.Set("X-Organization-ID", r.Organization.ID.String())
		}
		if token != "" {
			req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		}
		for _, apply := range configure {
			apply(req)
		}
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		return rec
	}
	start := func(token string) (string, *httptest.ResponseRecorder) {
		t.Helper()
		rec := request(http.MethodPost, resourcePath+"/oauth:start", token)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var response struct {
			AuthorizationURL string `json:"authorizationUrl"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		authorize, err := url.Parse(response.AuthorizationURL)
		require.NoError(t, err)
		assert.Equal(t, mcpOAuthTestCallback, authorize.Query().Get("redirect_uri"))
		assert.Equal(t, "test-client", authorize.Query().Get("client_id"))
		assert.Equal(t, provider.resource.Load(), authorize.Query().Get("resource"))
		state := authorize.Query().Get("state")
		require.NotEmpty(t, state)
		return state, rec
	}
	callback := func(token, state, response string) *httptest.ResponseRecorder {
		return request(http.MethodGet, mcpOAuthTestCallback+"?state="+url.QueryEscape(state)+"&"+response, token)
	}
	savedResource := func() *models.FactoryAgentResource {
		t.Helper()
		saved, err := factory.FindAgentResource(db, resource.ID)
		require.NoError(t, err)
		return saved
	}
	rejected := func(rec *httptest.ResponseRecorder) {
		t.Helper()
		assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		assert.Empty(t, rec.Header().Get("Location"))
	}
	apiToken, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: r.User.String(), OrgID: r.Organization.ID.String(), Purpose: "test", Scopes: []string{"factories:update"},
	}, time.Hour)
	require.NoError(t, err)
	rec := request(http.MethodPost, resourcePath+"/oauth:start", "", func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+apiToken)
	})
	require.Equal(t, http.StatusUnauthorized, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "Browser session required")
	require.NoError(t, models.PromoteToInstallationAdmin(account.ID.String()))
	supportToken, err := supportsession.GenerateToken(signer, account.ID.String(), r.Account.ID.String())
	require.NoError(t, err)
	withSupport := func(req *http.Request) {
		req.AddCookie(&http.Cookie{Name: supportsession.CookieName, Value: supportToken})
	}
	rec = request(http.MethodPost, resourcePath+"/oauth:start", initiator, withSupport)
	require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Zero(t, provider.registrations.Load())

	state, started := start(initiator)
	cookies := started.Result().Cookies()
	require.Len(t, cookies, 1)
	refreshed := cookies[0].Value
	require.NotEqual(t, initiator, refreshed)

	rejected(callback("", state, "code=test-code"))
	rejected(callback(otherUser, state, "code=test-code"))
	rejected(callback(otherSession, state, "code=test-code"))
	rejected(callback(otherSession, state, "error=access_denied"))
	rejected(request(http.MethodGet, mcpOAuthTestCallback+"?state="+url.QueryEscape(state)+"&code=test-code", refreshed, withSupport))
	require.NoError(t, db.Model(member).Update("deleted_at", time.Now()).Error)
	rejected(callback(refreshed, state, "code=test-code"))
	require.NoError(t, db.Unscoped().Model(member).Update("deleted_at", nil).Error)
	require.NoError(t, r.AuthService.RemoveRole(member.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))
	allowed, err := r.AuthService.CheckOrganizationPermission(t.Context(), member.ID.String(), orgID, "factories", "update")
	require.NoError(t, err)
	require.False(t, allowed)
	for _, response := range []string{"code=test-code", "error=access_denied"} {
		rec := callback(refreshed, state, response)
		require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	}
	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))
	assert.EqualValues(t, 0, provider.exchanges.Load())
	saved := savedResource()
	assert.Equal(t, models.FactoryAgentResourceOAuthNotConnected, saved.OAuthState())
	assert.Equal(t, state, saved.OAuthPendingState)
	require.NotNil(t, saved.OAuthPendingExpiry)
	assert.WithinDuration(t, time.Now().Add(10*time.Minute), *saved.OAuthPendingExpiry, 5*time.Second)

	require.NoError(t, db.Model(resource).Update("oauth_pending_expiry", time.Now().Add(-time.Minute)).Error)
	rejected(callback(refreshed, state, "code=test-code"))
	require.NoError(t, db.Model(resource).Updates(map[string]any{
		"oauth_pending_expiry": saved.OAuthPendingExpiry, "oauth_pending_session_id": nil,
	}).Error)
	rejected(callback(refreshed, state, "code=test-code"))
	assert.EqualValues(t, 0, provider.exchanges.Load())
	require.NoError(t, db.Model(resource).Update("oauth_pending_session_id", saved.OAuthPendingSessionID).Error)

	pauseCompletion := func(state string) (chan struct{}, <-chan *httptest.ResponseRecorder) {
		t.Helper()
		done := make(chan *httptest.ResponseRecorder, 1)
		go func() { done <- callback(refreshed, state, "code=paused-code") }()
		select {
		case resume := <-provider.paused:
			return resume, done
		case rec := <-done:
			t.Fatalf("callback returned before exchange: %d %s", rec.Code, rec.Body.String())
		case <-time.After(5 * time.Second):
			t.Fatal("callback did not begin token exchange")
		}
		return nil, nil
	}
	resume, done := pauseCompletion(state)
	rejected(callback(refreshed, state, "code=test-code"))
	close(resume)
	completed := <-done
	require.Equal(t, http.StatusFound, completed.Code)
	assert.Equal(t, "/"+r.Organization.Slug+"/workspaces/"+factory.RouteSegment()+"/agent", completed.Header().Get("Location"))
	rejected(callback(refreshed, state, "code=test-code"))
	assert.EqualValues(t, 1, provider.exchanges.Load())
	assert.Equal(t, models.FactoryAgentResourceOAuthConnected, savedResource().OAuthState())
	assert.EqualValues(t, 1, provider.registrations.Load())
	assert.True(t, savedResource().Config.Data().ToolsDefaultApplied)

	disconnect := func() {
		t.Helper()
		rec := request(http.MethodPost, resourcePath+"/oauth:disconnect", refreshed)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}
	disconnect()
	for _, operation := range []string{"restart", "disconnect"} {
		state, _ := start(refreshed)
		resume, done := pauseCompletion(state)
		var nextState string
		if operation == "restart" {
			nextState, _ = start(refreshed)
		} else {
			disconnect()
		}
		close(resume)
		rejected(<-done)
		saved := savedResource()
		assert.Equal(t, nextState, saved.OAuthPendingState, operation)
		assert.Equal(t, models.FactoryAgentResourceOAuthNotConnected, saved.OAuthState(), operation)
		_, err := saved.FindSecret(db, models.FactoryAgentResourceSecretAccessToken)
		assert.ErrorIs(t, err, models.ErrFactoryAgentResourceSecretNotFound, operation)
	}
	state, _ = start(refreshed)
	assert.Equal(t, http.StatusFound, callback(refreshed, state, "error=access_denied").Code)
	rejected(callback(refreshed, state, "code=test-code"))
	assert.Equal(t, models.FactoryAgentResourceOAuthVendorRejected, savedResource().OAuthState())
	assert.EqualValues(t, 3, provider.exchanges.Load())

	// A stored attempt from before recipient validation must fail at callback too.
	state, _ = start(refreshed)
	saved = savedResource()
	metadata := saved.OAuthMetadata.Data()
	metadata.Resource = "https://other.example/mcp"
	require.NoError(t, saved.SetOAuthMetadata(db, metadata))
	toolRequests := provider.toolRequests.Load()
	require.Equal(t, http.StatusFound, callback(refreshed, state, "code=test-code").Code)
	saved = savedResource()
	assert.Equal(t, models.FactoryAgentResourceOAuthNeedsReconnect, saved.OAuthState())
	assert.Empty(t, saved.OAuthPendingState)
	assert.EqualValues(t, 3, provider.exchanges.Load())
	assert.Equal(t, toolRequests, provider.toolRequests.Load())

	for _, test := range []struct {
		name           string
		change         func(*models.FactoryAgentResourceOAuthMetadata)
		wantRevocation bool
	}{
		{"resource changes", func(m *models.FactoryAgentResourceOAuthMetadata) { m.Resource = mcpOAuthTestProvider }, true},
		{"token endpoint changes", func(m *models.FactoryAgentResourceOAuthMetadata) {
			m.TokenEndpoint = mcpOAuthTestProvider + "/old-token"
		}, true},
		{"client ID changes", func(m *models.FactoryAgentResourceOAuthMetadata) { m.ClientID = "old-client" }, true},
		{"insecure revocation endpoint", func(m *models.FactoryAgentResourceOAuthMetadata) {
			m.Resource = mcpOAuthTestProvider
			m.RevocationEndpoint = "http://provider.example/revoke"
		}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, _ := start(refreshed)
			require.Equal(t, http.StatusFound, callback(refreshed, state, "code=test-code").Code)
			saved := savedResource()
			require.Equal(t, models.FactoryAgentResourceOAuthConnected, saved.OAuthState())
			metadata := saved.OAuthMetadata.Data()
			metadata.RevocationEndpoint = mcpOAuthTestProvider + "/revoke"
			test.change(&metadata)
			require.NoError(t, saved.SetOAuthMetadata(db, metadata))

			// Observe the stored state from the HTTP transport when revocation runs.
			previous := http.DefaultClient
			client := *previous
			client.Transport = mcpOAuthTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/revoke" {
					assert.Equal(t, "https", req.URL.Scheme)
					assert.NotEmpty(t, savedResource().OAuthPendingState, "revocation runs after commit")
				}
				return previous.Transport.RoundTrip(req)
			})
			http.DefaultClient = &client
			t.Cleanup(func() { http.DefaultClient = previous })

			wantRevocations := provider.revocations.Load()
			if test.wantRevocation {
				wantRevocations++
			}
			state, _ = start(refreshed)
			assert.Equal(t, wantRevocations, provider.revocations.Load())
			if test.wantRevocation {
				assert.Equal(t, metadata.ClientID, provider.revokedClient.Load())
			}
			saved = savedResource()
			assert.Equal(t, state, saved.OAuthPendingState)
			for _, name := range []string{models.FactoryAgentResourceSecretAccessToken, models.FactoryAgentResourceSecretRefreshToken} {
				_, err := saved.FindSecret(db, name)
				assert.ErrorIs(t, err, models.ErrFactoryAgentResourceSecretNotFound)
			}
		})
	}

	provider.resource.Store("https://other.example/mcp")
	authDiscoveries := provider.authDiscoveries.Load()
	rec = request(http.MethodPost, resourcePath+"/oauth:start", refreshed)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.NotContains(t, rec.Body.String(), "authorizationUrl")
	assert.Equal(t, authDiscoveries, provider.authDiscoveries.Load())
}

func Test__HandleMCPOAuthClientMetadata(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-client", nil)
	rec := httptest.NewRecorder()
	(&Server{BaseURL: mcpOAuthTestApp, WebhooksBaseURL: mcpOAuthTestHooks}).HandleMCPOAuthClientMetadata(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "SuperPlane", body["client_name"])
	assert.Equal(t, "https://hooks.example/.well-known/oauth-client", body["client_id"])
	redirects, ok := body["redirect_uris"].([]any)
	require.True(t, ok)
	require.Len(t, redirects, 1)
	assert.Equal(t, mcpOAuthTestCallback, redirects[0])
}

type mcpOAuthProviderStub struct {
	exchanges       atomic.Int32
	revocations     atomic.Int32
	revokedClient   atomic.Value
	registrations   atomic.Int32
	authDiscoveries atomic.Int32
	toolRequests    atomic.Int32
	resource        atomic.Value
	paused          chan chan struct{}
}

func stubMCPOAuthProvider(t *testing.T) *mcpOAuthProviderStub {
	t.Helper()
	stub := &mcpOAuthProviderStub{paused: make(chan chan struct{})}
	stub.resource.Store(mcpOAuthTestProvider + "/mcp")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+mcpOAuthTestProvider+`/.well-known/oauth-protected-resource"`)
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("POST /mcp", func(w http.ResponseWriter, r *http.Request) {
		stub.toolRequests.Add(1)
		assert.Equal(t, "Bearer synthetic-access-token", r.Header.Get("Authorization"))
		respondJSON(w, map[string]any{"jsonrpc": "2.0", "result": map[string]any{}})
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		respondJSON(w, map[string]any{"resource": stub.resource.Load(), "authorization_servers": []string{mcpOAuthTestProvider}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		stub.authDiscoveries.Add(1)
		metadata := map[string]string{
			"issuer": mcpOAuthTestProvider, "authorization_endpoint": mcpOAuthTestProvider + "/authorize",
			"token_endpoint": mcpOAuthTestProvider + "/token", "registration_endpoint": mcpOAuthTestProvider + "/register",
		}
		respondJSON(w, metadata)
	})
	mux.HandleFunc("POST /revoke", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/revoked", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("POST /revoked", func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, "synthetic-refresh-token", r.Form.Get("token"))
		stub.revokedClient.Store(r.Form.Get("client_id"))
		stub.revocations.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /register", func(w http.ResponseWriter, r *http.Request) {
		stub.registrations.Add(1)
		var registration struct {
			RedirectURIs []string `json:"redirect_uris"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&registration))
		assert.Equal(t, []string{mcpOAuthTestCallback}, registration.RedirectURIs)
		respondJSON(w, map[string]string{"client_id": "test-client"})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		stub.exchanges.Add(1)
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, mcpOAuthTestCallback, r.Form.Get("redirect_uri"))
		assert.Equal(t, stub.resource.Load(), r.Form.Get("resource"))
		assert.NotEmpty(t, r.Form.Get("code_verifier"))
		if r.Form.Get("code") == "paused-code" {
			resume := make(chan struct{})
			select {
			case stub.paused <- resume:
			case <-r.Context().Done():
				return
			}
			select {
			case <-resume:
			case <-r.Context().Done():
				return
			}
		}
		respondJSON(w, map[string]string{"access_token": "synthetic-access-token", "refresh_token": "synthetic-refresh-token", "token_type": "Bearer"})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	local, err := url.Parse(server.URL)
	require.NoError(t, err)
	previous := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: mcpOAuthTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "provider.example" {
			t.Errorf("unexpected provider host: %s", r.URL.Host)
			return nil, fmt.Errorf("unexpected provider host: %s", r.URL.Host)
		}
		request := r.Clone(r.Context())
		request.URL.Scheme, request.URL.Host = local.Scheme, local.Host
		return server.Client().Transport.RoundTrip(request)
	})}
	t.Cleanup(func() { http.DefaultClient = previous })
	return stub
}

type mcpOAuthTestTransport func(*http.Request) (*http.Response, error)

func (f mcpOAuthTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

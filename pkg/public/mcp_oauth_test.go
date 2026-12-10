package public

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/mcp"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/supportsession"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func Test__HandleMCPOAuthCallback_missingState(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/mcp-oauth/callback", nil)
	rec := httptest.NewRecorder()
	(&Server{}).HandleMCPOAuthCallback(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func Test__HandleMCPOAuthCallback_unknownState(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	signer := jwt.NewSigner("mcp-oauth-test")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/mcp-oauth/callback?state=missing", nil)
	req.AddCookie(mcpOAuthAccountCookie(t, signer, r.Account))
	rec := httptest.NewRecorder()
	(&Server{jwt: signer, authService: r.AuthService}).HandleMCPOAuthCallback(rec, req)
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func Test__HandleMCPOAuthCallback_rechecksAuthorization(t *testing.T) {
	for _, name := range []string{
		"no session", "invalid session", "insufficient role", "blocked account", "deleted account", "removed membership",
		"different authorized account", "read-only support session", "missing authorization service", "expired state", "missing expiry", "unbound state",
	} {
		t.Run(name, func(t *testing.T) {
			f := startMCPOAuth(t)
			cookies := []*http.Cookie{f.session}
			wantStatus := http.StatusForbidden
			switch name {
			case "no session":
				cookies = nil
				wantStatus = http.StatusUnauthorized
			case "invalid session":
				cookies = []*http.Cookie{{Name: "account_token", Value: "invalid"}}
				wantStatus = http.StatusUnauthorized
			case "insufficient role":
				org := f.factory.OrganizationID.String()
				require.NoError(t, f.server.authService.RemoveRole(f.user.ID.String(), models.RoleOrgMaintainer, org, models.DomainTypeOrganization))
				allowed, err := f.server.authService.CheckOrganizationPermission(t.Context(), f.user.ID.String(), org, "factories", "update")
				require.NoError(t, err)
				require.False(t, allowed)
			case "blocked account":
				require.NoError(t, f.account.Block(f.db, time.Now()))
				wantStatus = http.StatusUnauthorized
			case "deleted account":
				require.NoError(t, f.db.Delete(f.account).Error)
				wantStatus = http.StatusUnauthorized
			case "removed membership":
				// Leave grants in place to test active membership independently.
				require.NoError(t, f.user.SoftDelete(f.db, time.Now(), ""))
			case "different authorized account":
				cookies = []*http.Cookie{mcpOAuthAccountCookie(t, f.server.jwt, f.owner)}
			case "read-only support session":
				require.NoError(t, models.PromoteToInstallationAdmin(f.account.ID.String()))
				token, err := supportsession.GenerateToken(f.server.jwt, f.account.ID.String(), f.owner.ID.String())
				require.NoError(t, err)
				cookies = append(cookies, &http.Cookie{Name: supportsession.CookieName, Value: token})
			case "missing authorization service":
				f.server.authService = nil
			case "expired state":
				require.NoError(t, f.resource.SetOAuthPending(f.db, f.state, time.Now().Add(-time.Minute)))
				wantStatus = http.StatusNotFound
			case "missing expiry":
				require.NoError(t, f.db.Model(f.resource).Update("oauth_pending_expiry", nil).Error)
				wantStatus = http.StatusNotFound
			case "unbound state":
				require.NoError(t, f.db.Model(f.resource).Update("oauth_connected_by", nil).Error)
			}

			before := f.reload(t)
			secrets := f.secrets(t)
			for _, query := range []string{"error=access_denied", "", "code=dummy-code"} {
				response := f.callback(query, cookies...)
				require.Equal(t, wantStatus, response.Code, "callback query: %q", query)
				assert.Empty(t, response.Header().Get("Location"))
				assert.Equal(t, before, f.reload(t))
				assert.Equal(t, secrets, f.secrets(t))
				assert.Zero(t, f.exchanges.Load())
			}
		})
	}
}

func Test__HandleMCPOAuthCallback_authorizedInitiator(t *testing.T) {
	for _, tc := range []struct {
		name, query, status, message string
	}{
		{"success", "code=dummy-code", models.FactoryAgentResourceOAuthConnected, ""},
		{"provider error", "error=access_denied", models.FactoryAgentResourceOAuthVendorRejected, "access_denied"},
		{"missing code", "", models.FactoryAgentResourceOAuthNeedsReconnect, "the authorization server did not return a code"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := startMCPOAuth(t)
			response := f.callback(tc.query, f.session)
			require.Equal(t, http.StatusFound, response.Code)
			assert.Equal(t, "/"+f.orgSlug+"/workspaces/"+f.factory.RouteSegment()+"/agent", response.Header().Get("Location"))
			resource := f.reload(t)
			assert.Empty(t, resource.OAuthPendingState)
			assert.Nil(t, resource.OAuthPendingExpiry)
			assert.Equal(t, tc.status, resource.OAuthStatus)
			assert.Equal(t, tc.message, resource.OAuthError)
			if tc.status != models.FactoryAgentResourceOAuthConnected {
				assert.Zero(t, f.exchanges.Load())
				return
			}

			assert.NotNil(t, resource.OAuthConnectedAt)
			assert.Equal(t, &f.user.ID, resource.OAuthConnectedBy)
			_, err := resource.FindSecret(f.db, models.FactoryAgentResourceSecretCodeVerifier)
			assert.ErrorIs(t, err, models.ErrFactoryAgentResourceSecretNotFound)
			for name, want := range map[string]string{
				models.FactoryAgentResourceSecretAccessToken:  "dummy-access",
				models.FactoryAgentResourceSecretRefreshToken: "dummy-refresh",
			} {
				value, err := mcp.DecryptedResourceSecret(t.Context(), f.server.encryptor, f.db, resource, name)
				require.NoError(t, err)
				assert.Equal(t, want, value)
			}
			assert.EqualValues(t, 1, f.exchanges.Load())
			assert.Equal(t, http.StatusNotFound, f.callback(tc.query, f.session).Code)
			assert.EqualValues(t, 1, f.exchanges.Load())
		})
	}
}

type mcpOAuthFixture struct {
	server    *Server
	db        *gorm.DB
	factory   *models.Factory
	resource  *models.FactoryAgentResource
	orgSlug   string
	account   *models.Account
	owner     *models.Account
	user      *models.User
	session   *http.Cookie
	state     string
	exchanges atomic.Int32
}

func startMCPOAuth(t *testing.T) *mcpOAuthFixture {
	t.Helper()
	r := support.SetupWithOptions(t, support.SetupOptions{})
	t.Cleanup(r.Close)
	// Use the existing default HTTP client path with an offline provider.
	server, err := NewServer(r.Encryptor, nil, jwt.NewSigner("mcp-oauth-test"), support.NewOIDCProvider(),
		"/api/v1", "http://localhost:8000", "https://hooks.example", "test", "/app/templates", r.AuthService, false, nil)
	require.NoError(t, err)
	f := &mcpOAuthFixture{server: server, db: database.DB(t.Context()), orgSlug: r.Organization.Slug, owner: r.Account}
	orgID := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureWorkspaceSkills))
	f.user = support.CreateUser(t, r, orgID)
	require.NoError(t, r.AuthService.AssignRole(f.user.ID.String(), models.RoleOrgMaintainer, orgID.String(), models.DomainTypeOrganization))
	allowed, err := r.AuthService.CheckOrganizationPermission(t.Context(), f.user.ID.String(), orgID.String(), "factories", "update")
	require.NoError(t, err)
	require.True(t, allowed)
	f.account, err = models.FindAccountByID(f.user.AccountID.String())
	require.NoError(t, err)
	f.session = mcpOAuthAccountCookie(t, server.jwt, f.account)

	const issuer = "https://mcp.example.com"
	const resourceURL = issuer + "/mcp"
	var challenge atomic.Value
	provider := http.NewServeMux()
	provider.HandleFunc("GET /mcp", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	provider.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, _ *http.Request) {
		respondJSON(w, map[string]any{"resource": resourceURL, "authorization_servers": []string{issuer}})
	})
	provider.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		respondJSON(w, map[string]any{
			"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token",
			"client_id_metadata_document_supported": true,
		})
	})
	provider.HandleFunc("POST /token", func(w http.ResponseWriter, req *http.Request) {
		f.exchanges.Add(1)
		if req.FormValue("code") != "dummy-code" || mcp.S256Challenge(req.FormValue("code_verifier")) != challenge.Load() ||
			req.FormValue("redirect_uri") != "http://localhost:8000/api/v1/mcp-oauth/callback" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		respondJSON(w, map[string]any{"access_token": "dummy-access", "refresh_token": "dummy-refresh", "expires_in": 3600})
	})
	local := httptest.NewServer(provider)
	t.Cleanup(local.Close)
	previous := http.DefaultClient
	http.DefaultClient = &http.Client{Transport: mcpOAuthTransport{target: local.URL}}
	t.Cleanup(func() { http.DefaultClient = previous })

	f.factory, err = models.CreateFactory(f.db, orgID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	f.resource, err = f.factory.CreateAgentResource(f.db, models.FactoryAgentResourceKindMCPServer, "test-mcp", true, models.FactoryAgentResourceConfig{
		Transport: "http", URL: resourceURL, Auth: models.FactoryAgentResourceAuthOAuth,
	})
	require.NoError(t, err)
	ctx := authentication.SetUserIdInMetadata(t.Context(), f.user.ID.String())
	started, err := factoryactions.StartFactoryAgentResourceOAuth(ctx, factoryactions.IntakeDependencies{
		Encryptor: r.Encryptor, OAuthCallbackBaseURL: server.BaseURL, WebhookBaseURL: server.WebhooksBaseURL,
	}, orgID.String(), &pb.StartFactoryAgentResourceOAuthRequest{FactoryId: f.factory.ID.String(), ResourceId: f.resource.ID.String()})
	require.NoError(t, err)
	authorizationURL, err := url.Parse(started.GetAuthorizationUrl())
	require.NoError(t, err)
	f.state = authorizationURL.Query().Get("state")
	require.NotEmpty(t, f.state)
	challenge.Store(authorizationURL.Query().Get("code_challenge"))
	require.Equal(t, "http://localhost:8000/api/v1/mcp-oauth/callback", authorizationURL.Query().Get("redirect_uri"))
	assert.Equal(t, "https://hooks.example/.well-known/oauth-client", authorizationURL.Query().Get("client_id"))
	pending := f.reload(t)
	assert.Equal(t, &f.user.ID, pending.OAuthConnectedBy)
	require.Equal(t, f.state, pending.OAuthPendingState)
	require.NotNil(t, pending.OAuthPendingExpiry)
	assert.WithinDuration(t, time.Now().Add(10*time.Minute), *pending.OAuthPendingExpiry, time.Minute)
	return f
}

func (f *mcpOAuthFixture) reload(t *testing.T) *models.FactoryAgentResource {
	t.Helper()
	resource, err := f.factory.FindAgentResource(f.db, f.resource.ID)
	require.NoError(t, err)
	return resource
}

func (f *mcpOAuthFixture) secrets(t *testing.T) []models.FactoryAgentResourceSecret {
	t.Helper()
	var secrets []models.FactoryAgentResourceSecret
	require.NoError(t, f.db.Where("resource_id = ?", f.resource.ID).Order("name").Find(&secrets).Error)
	return secrets
}

func (f *mcpOAuthFixture) callback(query string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, f.server.BaseURL+"/api/v1/mcp-oauth/callback?state="+url.QueryEscape(f.state)+"&"+query, nil)
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	f.server.Router.ServeHTTP(response, req)
	return response
}

func mcpOAuthAccountCookie(t *testing.T, signer *jwt.Signer, account *models.Account) *http.Cookie {
	t.Helper()
	token, err := authentication.GenerateAccountToken(signer, account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)
	return &http.Cookie{Name: "account_token", Value: token}
}

type mcpOAuthTransport struct{ target string }

func (tr mcpOAuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host != "mcp.example.com" {
		return nil, fmt.Errorf("unexpected provider host: %s", req.URL.Host)
	}
	local := req.Clone(req.Context())
	var err error
	local.URL, err = url.Parse(tr.target + req.URL.RequestURI())
	if err != nil {
		return nil, err
	}
	return http.DefaultTransport.RoundTrip(local)
}

func Test__HandleMCPOAuthClientMetadata(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "https://hooks.example/.well-known/oauth-client", nil)
	rec := httptest.NewRecorder()
	(&Server{BaseURL: "http://localhost:8000", WebhooksBaseURL: "https://hooks.example"}).HandleMCPOAuthClientMetadata(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "SuperPlane", body["client_name"])
	assert.Equal(t, "https://hooks.example/.well-known/oauth-client", body["client_id"])
	redirects, ok := body["redirect_uris"].([]any)
	require.True(t, ok)
	require.Len(t, redirects, 1)
	assert.Equal(t, "http://localhost:8000/api/v1/mcp-oauth/callback", redirects[0])
}

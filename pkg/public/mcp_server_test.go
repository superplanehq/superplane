package public

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	jwtclaims "github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/ee/sso"
	"github.com/superplanehq/superplane/ee/sso/core"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/licensing"
	"github.com/superplanehq/superplane/pkg/licensing/licensingtest"
	"github.com/superplanehq/superplane/pkg/mcp"
	"github.com/superplanehq/superplane/pkg/mcpserver"
	"github.com/superplanehq/superplane/pkg/models"
	factorypb "github.com/superplanehq/superplane/pkg/protos/factories"
	organizationpb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/pkg/services"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const mcpTestPKCEVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
const mcpTestAppOrigin = "http://localhost:8000"

func mcpEnabledServer(t *testing.T) (*support.ResourceRegistry, *Server, *jwt.Signer) {
	t.Helper()
	r := support.Setup(t)
	server, _, _ := setupTestServer(r, t)
	return r, server, jwt.NewSigner("test-client-secret")
}

func mcpRequest(method, path string, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "localhost:8000"
	if body != "" && !strings.HasPrefix(path, "/oauth/token") {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func mcpAccessClaims(r *support.ResourceRegistry, factoryID uuid.UUID) mcpserver.AccessClaims {
	return mcpserver.AccessClaims{
		UserID:    r.User,
		OrgID:     r.Organization.ID,
		FactoryID: factoryID,
		ClientID:  mcpserver.LocalClientID,
		Resource:  "http://localhost:8000/mcp",
		Scopes:    mcpserver.SupportedScopes,
	}
}

func insertMCPAccessGrant(t *testing.T, claims mcpserver.AccessClaims) {
	t.Helper()
	require.NoError(t, models.CreateMCPOAuthRefreshToken(database.DB(t.Context()), &models.MCPOAuthRefreshToken{
		TokenHash:      uuid.NewString(),
		ClientID:       claims.ClientID,
		UserID:         claims.UserID,
		OrganizationID: claims.OrgID,
		FactoryID:      claims.FactoryID,
		Resource:       claims.Resource,
		Scopes:         datatypes.NewJSONSlice(claims.Scopes),
		ExpiresAt:      time.Now().Add(time.Hour),
	}))
}

func TestMCPUnauthenticatedReturns401AndMetadataURL(t *testing.T) {
	_, server, _ := mcpEnabledServer(t)
	req := mcpRequest(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Header().Get("WWW-Authenticate"), "http://localhost:8000/.well-known/oauth-protected-resource/mcp")
	assert.Contains(t, rec.Header().Get("WWW-Authenticate"), `scope="work_orders:read"`)
}

func TestMCPDeleteAndBrowserRequestsUsePublicRoute(t *testing.T) {
	const allowedOrigin = "https://mcp-client.example"
	const untrustedOrigin = "https://untrusted.example"
	const publicOrigin = "https://public-mcp.example"
	const challengeURL = "http://localhost:8000/.well-known/oauth-protected-resource/mcp"
	t.Setenv("ALLOWED_WS_ORIGINS", allowedOrigin+":443")
	r, server, signer := mcpEnabledServer(t)
	server.BaseURL = mcpTestAppOrigin
	server.WebhooksBaseURL = publicOrigin
	server.InitRouter()
	server.RegisterWebRoutes("")
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	claims := mcpAccessClaims(r, uuid.New())
	insertMCPAccessGrant(t, claims)
	token, err := mcpserver.MintAccessToken(signer, claims, time.Hour)
	require.NoError(t, err)

	serve := func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		rec.Header().Add("Vary", "Accept-Encoding")
		server.Router.ServeHTTP(rec, req)
		return rec
	}
	headerTokens := func(header http.Header, name string) []string {
		var tokens []string
		for token := range strings.SplitSeq(strings.Join(header.Values(name), ","), ",") {
			tokens = append(tokens, strings.ToLower(strings.TrimSpace(token)))
		}
		return tokens
	}

	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		t.Run("allowed "+method, func(t *testing.T) {
			req := mcpRequest(method, "/mcp", "")
			req.Header.Set("Origin", allowedOrigin)
			rec := serve(req)
			header := rec.Result().Header
			assert.Equal(t, http.StatusUnauthorized, rec.Code)
			assert.Contains(t, header.Get("WWW-Authenticate"), challengeURL)
			assert.Equal(t, allowedOrigin, header.Get("Access-Control-Allow-Origin"))
			assert.Contains(t, headerTokens(header, "Access-Control-Expose-Headers"), "www-authenticate")

			req.Header.Set("Authorization", "Bearer "+token)
			rec = serve(req)
			header = rec.Result().Header
			assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
			assert.Equal(t, http.MethodPost, header.Get("Allow"))
			assert.NotContains(t, header.Get("Content-Type"), "text/html")
			assert.Equal(t, allowedOrigin, header.Get("Access-Control-Allow-Origin"))
			assert.Contains(t, headerTokens(header, "Access-Control-Expose-Headers"), "allow")
		})
	}

	for _, tc := range []struct {
		name, origin, method, headers string
		status                        int
	}{
		{"allowed preflight", allowedOrigin, http.MethodPost, "authorization, content-type", http.StatusNoContent},
		{"GET preflight", allowedOrigin, http.MethodGet, "authorization", http.StatusNoContent},
		{"DELETE preflight", allowedOrigin, http.MethodDelete, "authorization", http.StatusNoContent},
		{"preflight with protocol version", allowedOrigin, http.MethodPost, "Mcp-Protocol-Version", http.StatusNoContent},
		{"untrusted preflight", untrustedOrigin, http.MethodPost, "authorization, content-type", http.StatusForbidden},
		{"preflight without origin", "", http.MethodPost, "authorization, content-type", http.StatusBadRequest},
		{"unsupported method", allowedOrigin, http.MethodPut, "authorization, content-type", http.StatusBadRequest},
		{"unsupported header", allowedOrigin, http.MethodPost, "authorization, mcp-session-id", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := mcpRequest(http.MethodOptions, "/mcp", "")
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			req.Header.Set("Access-Control-Request-Method", tc.method)
			req.Header.Set("Access-Control-Request-Headers", tc.headers)
			rec := serve(req)
			header := rec.Result().Header
			assert.Equal(t, tc.status, rec.Code)
			assert.ElementsMatch(t, []string{"accept-encoding", "origin", "access-control-request-method", "access-control-request-headers"}, headerTokens(header, "Vary"))
			assert.Empty(t, header.Get("Access-Control-Allow-Credentials"))
			if tc.status != http.StatusNoContent {
				assert.Empty(t, header.Get("Access-Control-Allow-Origin"))
				return
			}
			assert.Empty(t, rec.Body.String())
			assert.Equal(t, tc.origin, header.Get("Access-Control-Allow-Origin"))
			assert.Contains(t, headerTokens(header, "Access-Control-Allow-Methods"), strings.ToLower(tc.method))
			assert.ElementsMatch(t, []string{"authorization", "content-type", "mcp-protocol-version"}, headerTokens(header, "Access-Control-Allow-Headers"))
		})
	}

	for _, tc := range []struct {
		name, origin, token string
		status              int
	}{
		{"allowed POST", allowedOrigin, token, http.StatusOK},
		{"allowed unauthenticated POST", allowedOrigin, "", http.StatusUnauthorized},
		{"untrusted POST", untrustedOrigin, token, http.StatusForbidden},
		{"different scheme", "http://mcp-client.example", token, http.StatusForbidden},
		{"non-default port", allowedOrigin + ":8443", token, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := mcpRequest(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			rec := serve(req)
			header := rec.Result().Header
			assert.Equal(t, tc.status, rec.Code)
			assert.ElementsMatch(t, []string{"accept-encoding", "origin"}, headerTokens(header, "Vary"))
			assert.Empty(t, header.Get("Access-Control-Allow-Credentials"))
			if tc.status == http.StatusForbidden {
				assert.Empty(t, header.Get("Access-Control-Allow-Origin"))
				return
			}
			assert.Equal(t, tc.origin, header.Get("Access-Control-Allow-Origin"))
			assert.Contains(t, headerTokens(header, "Access-Control-Expose-Headers"), "www-authenticate")
			if tc.status == http.StatusUnauthorized {
				assert.Contains(t, header.Get("WWW-Authenticate"), challengeURL)
				return
			}
			assert.Equal(t, "application/json", header.Get("Content-Type"))
			assert.True(t, json.Valid(rec.Body.Bytes()))
		})
	}

	t.Run("configured public origin reaches bearer authentication", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, publicOrigin+"/mcp", nil)
		req.Header.Set("Origin", publicOrigin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := serve(req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.Contains(t, rec.Header().Get("WWW-Authenticate"), publicOrigin+"/.well-known/oauth-protected-resource/mcp")
	})

	t.Run("configured app origin reaches bearer authentication", func(t *testing.T) {
		req := mcpRequest(http.MethodPost, "/mcp", "")
		req.Header.Set("Origin", mcpTestAppOrigin)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := serve(req)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.Contains(t, rec.Header().Get("WWW-Authenticate"), challengeURL)
	})
}

func TestMCPOAuthBrowserRoutes(t *testing.T) {
	const allowedOrigin = "https://mcp-client.example"
	const appBrowserOrigin = "https://xn--bcher-kva.example"
	t.Setenv("ALLOWED_WS_ORIGINS", allowedOrigin)
	_, server, _ := mcpEnabledServer(t)
	server.BaseURL = "https://bücher.example:443"
	server.WebhooksBaseURL = "https://public-mcp.example"
	server.InitRouter()

	t.Run("internationalized app origin reaches token exchange", func(t *testing.T) {
		req := mcpRequest(http.MethodPost, "/oauth/token", "grant_type=unsupported")
		req.Header.Set("Origin", appBrowserOrigin)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Equal(t, appBrowserOrigin, rec.Header().Get("Access-Control-Allow-Origin"))
		assert.Contains(t, rec.Body.String(), "unsupported_grant_type")
	})

	for _, tc := range []struct {
		path, contentType, body string
	}{
		{"/oauth/token", "application/x-www-form-urlencoded", "grant_type=unsupported"},
		{"/oauth/register", "application/json", "{}"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			preflight := mcpRequest(http.MethodOptions, tc.path, "")
			preflight.Header.Set("Origin", allowedOrigin)
			preflight.Header.Set("Access-Control-Request-Method", http.MethodPost)
			preflight.Header.Set("Access-Control-Request-Headers", "content-type")
			rec := httptest.NewRecorder()
			server.Router.ServeHTTP(rec, preflight)
			assert.Equal(t, http.StatusNoContent, rec.Code)
			assert.Equal(t, allowedOrigin, rec.Header().Get("Access-Control-Allow-Origin"))
			assert.Equal(t, http.MethodPost, rec.Header().Get("Access-Control-Allow-Methods"))
			assert.Contains(t, rec.Header().Get("Access-Control-Allow-Headers"), "Content-Type")

			req := mcpRequest(http.MethodPost, tc.path, tc.body)
			req.Header.Set("Content-Type", tc.contentType)
			req.Header.Set("Origin", allowedOrigin)
			rec = httptest.NewRecorder()
			server.Router.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.Equal(t, allowedOrigin, rec.Header().Get("Access-Control-Allow-Origin"))
			assert.Contains(t, rec.Header().Values("Vary"), "Origin")
			assert.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"))

			req = mcpRequest(http.MethodPost, tc.path, tc.body)
			req.Host = "untrusted.example"
			req.Header.Set("Origin", "http://untrusted.example")
			rec = httptest.NewRecorder()
			server.Router.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusForbidden, rec.Code)
			assert.Empty(t, rec.Header().Get("Access-Control-Allow-Origin"))
		})
	}

	for _, path := range []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-protected-resource/mcp",
		"/.well-known/oauth-authorization-server",
		"/.well-known/oauth-authorization-server/mcp",
	} {
		t.Run(path, func(t *testing.T) {
			for _, origin := range []string{"null", "vscode-file://vscode-app", "http://localhost:6274"} {
				req := mcpRequest(http.MethodGet, path, "")
				req.Header.Set("Origin", origin)
				rec := httptest.NewRecorder()
				server.Router.ServeHTTP(rec, req)
				assert.Equal(t, http.StatusOK, rec.Code, origin)
				assert.Equal(t, "*", rec.Header().Get("Access-Control-Allow-Origin"), origin)
				assert.Empty(t, rec.Header().Get("Access-Control-Allow-Credentials"), origin)
				assert.Equal(t, "application/json", rec.Header().Get("Content-Type"), origin)
			}

			preflight := mcpRequest(http.MethodOptions, path, "")
			preflight.Header.Set("Origin", "http://localhost:6274")
			preflight.Header.Set("Access-Control-Request-Method", http.MethodGet)
			preflight.Header.Set("Access-Control-Request-Headers", "mcp-protocol-version")
			rec := httptest.NewRecorder()
			server.Router.ServeHTTP(rec, preflight)
			assert.Equal(t, http.StatusNoContent, rec.Code)
			assert.Equal(t, "*", rec.Header().Get("Access-Control-Allow-Origin"))
			assert.Equal(t, http.MethodGet, rec.Header().Get("Access-Control-Allow-Methods"))
			assert.Equal(t, "mcp-protocol-version", strings.ToLower(rec.Header().Get("Access-Control-Allow-Headers")))
		})
	}
}

func TestMCPTokenExchangeFailureCases(t *testing.T) {
	r, server, _ := mcpEnabledServer(t)
	resource := "http://localhost:8000/mcp"
	code := "one-time-code-" + uuid.NewString()
	require.NoError(t, models.CreateMCPOAuthCode(database.Conn(), &models.MCPOAuthCode{
		CodeHash:            crypto.HashToken(code),
		ClientID:            mcpserver.LocalClientID,
		RedirectURI:         mcpserver.CursorRedirectURIs[0],
		Resource:            resource,
		CodeChallenge:       mcp.S256Challenge(mcpTestPKCEVerifier),
		CodeChallengeMethod: "S256",
		UserID:              r.User,
		OrganizationID:      r.Organization.ID,
		FactoryID:           uuid.New(),
		Scopes:              datatypes.NewJSONSlice(mcpserver.SupportedScopes),
		ExpiresAt:           time.Now().Add(time.Minute),
	}))

	postToken := func(values url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(values.Encode()))
		req.Host = "localhost:8000"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		return rec
	}

	t.Run("missing PKCE", func(t *testing.T) {
		values := url.Values{}
		values.Set("grant_type", "authorization_code")
		values.Set("code", code)
		values.Set("client_id", mcpserver.LocalClientID)
		values.Set("redirect_uri", mcpserver.CursorRedirectURIs[0])
		values.Set("resource", resource)
		rec := postToken(values)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "invalid_request")
	})

	t.Run("wrong resource", func(t *testing.T) {
		values := url.Values{}
		values.Set("grant_type", "authorization_code")
		values.Set("code", code)
		values.Set("code_verifier", mcpTestPKCEVerifier)
		values.Set("client_id", mcpserver.LocalClientID)
		values.Set("redirect_uri", mcpserver.CursorRedirectURIs[0])
		values.Set("resource", "https://other.example/mcp")
		rec := postToken(values)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Body.String(), "invalid_target")
	})

	t.Run("reused code", func(t *testing.T) {
		values := url.Values{}
		values.Set("grant_type", "authorization_code")
		values.Set("code", code)
		values.Set("code_verifier", mcpTestPKCEVerifier)
		values.Set("client_id", mcpserver.LocalClientID)
		values.Set("redirect_uri", mcpserver.CursorRedirectURIs[0])
		values.Set("resource", resource)

		first := postToken(values)
		assert.Equal(t, http.StatusOK, first.Code)

		second := postToken(values)
		assert.Equal(t, http.StatusBadRequest, second.Code)
		assert.Contains(t, second.Body.String(), "invalid_grant")
	})
}

func TestMCPToolCallWorkspaceBindingAndMissingAgent(t *testing.T) {
	r, server, signer := mcpEnabledServer(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	db := database.DB(t.Context())

	factoryA, err := models.CreateFactory(db, r.Organization.ID, "Workspace A", "", "WSA")
	require.NoError(t, err)
	factoryB, err := models.CreateFactory(db, r.Organization.ID, "Workspace B", "", "WSB")
	require.NoError(t, err)
	orderB, err := factoryB.CreateWorkOrder(db, "Secret", "", &r.User, nil, nil)
	require.NoError(t, err)
	orderA, err := factoryA.CreateWorkOrder(db, "No agent", "", &r.User, nil, nil)
	require.NoError(t, err)

	token, err := mcpserver.MintAccessToken(signer, mcpAccessClaims(r, factoryA.ID), time.Hour)
	require.NoError(t, err)
	insertMCPAccessGrant(t, mcpAccessClaims(r, factoryA.ID))

	callTool := func(name string, args map[string]any) *httptest.ResponseRecorder {
		payload, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": args},
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(payload))
		req.Host = "localhost:8000"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		return rec
	}

	t.Run("other workspace is not found", func(t *testing.T) {
		rec := callTool("get_task", map[string]any{"task": orderB.ID.String()})
		assert.Equal(t, http.StatusOK, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		result, ok := body["result"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, true, result["isError"])
		content, ok := result["content"].([]any)
		require.True(t, ok)
		require.NotEmpty(t, content)
		item, ok := content[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "Not found", item["text"])
	})

	t.Run("missing agent is a tool error", func(t *testing.T) {
		rec := callTool("get_task_agent", map[string]any{"task": orderA.ID.String()})
		assert.Equal(t, http.StatusOK, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Nil(t, body["error"])
		result, ok := body["result"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, true, result["isError"])
		content, ok := result["content"].([]any)
		require.True(t, ok)
		item, ok := content[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "This task has no agent session.", item["text"])
	})
}

func TestMCPBlockedAccountReturns401(t *testing.T) {
	r, server, signer := mcpEnabledServer(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))

	token, err := mcpserver.MintAccessToken(signer, mcpAccessClaims(r, uuid.New()), time.Hour)
	require.NoError(t, err)
	require.NoError(t, r.Account.Block(database.DB(t.Context()), time.Now()))

	req := mcpRequest(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Header().Get("WWW-Authenticate"), "http://localhost:8000/.well-known/oauth-protected-resource/mcp")
}

func TestMCPToolsListSucceedsWithoutMCPServerFlag(t *testing.T) {
	r, server, signer := mcpEnabledServer(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	claims := mcpAccessClaims(r, uuid.New())
	insertMCPAccessGrant(t, claims)
	token, err := mcpserver.MintAccessToken(signer, claims, time.Hour)
	require.NoError(t, err)

	req := mcpRequest(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Nil(t, body["error"])
	result, ok := body["result"].(map[string]any)
	require.True(t, ok)
	tools, ok := result["tools"].([]any)
	require.True(t, ok)
	assert.NotEmpty(t, tools)
}

func TestMCPDiscoveryListsAreEmpty(t *testing.T) {
	r, server, signer := mcpEnabledServer(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))

	claims := mcpAccessClaims(r, uuid.New())
	insertMCPAccessGrant(t, claims)
	token, err := mcpserver.MintAccessToken(signer, claims, time.Hour)
	require.NoError(t, err)

	for _, method := range []string{"resources/list", "prompts/list", "resources/templates/list"} {
		req := mcpRequest(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"`+method+`"}`)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, method)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body), method)
		assert.Nil(t, body["error"], method)
		result, ok := body["result"].(map[string]any)
		require.True(t, ok, method)
		switch method {
		case "resources/list":
			assert.Equal(t, []any{}, result["resources"])
		case "prompts/list":
			assert.Equal(t, []any{}, result["prompts"])
		case "resources/templates/list":
			assert.Equal(t, []any{}, result["resourceTemplates"])
		}
	}
}

func TestMCPRevokedGrantReturns401(t *testing.T) {
	r, server, signer := mcpEnabledServer(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	factory, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	claims := mcpAccessClaims(r, factory.ID)
	insertMCPAccessGrant(t, claims)
	token, err := mcpserver.MintAccessToken(signer, claims, time.Hour)
	require.NoError(t, err)

	req := mcpRequest(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	require.NoError(t, models.DeleteMCPOAuthRefreshTokensForClient(
		database.DB(t.Context()),
		claims.OrgID,
		claims.FactoryID,
		claims.UserID,
		claims.ClientID,
	))
	rec = httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestMCPMembershipRevocation(t *testing.T) {
	for _, tc := range []struct {
		name           string
		legacyRemoval  bool
		ssoRestore     bool
		initialVersion int64
	}{
		{name: "upgraded removal and invitation"},
		{name: "legacy removal and invitation", legacyRemoval: true},
		{name: "legacy removal and SSO", legacyRemoval: true, ssoRestore: true, initialVersion: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, server, signer := mcpEnabledServer(t)
			db := database.DB(t.Context())
			member := createMCPMember(t, r)
			orgID := member.OrganizationID
			require.NoError(t, db.Model(member).UpdateColumn("mcp_credentials_version", tc.initialVersion).Error)
			makeWorkspace := func(orgID uuid.UUID) *models.Factory {
				require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureFactories))
				require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureSuperPlaneMCPServer))
				factory, err := models.CreateFactory(db, orgID, "Membership fixture", "", "MCP")
				require.NoError(t, err)
				return factory
			}
			factory := makeWorkspace(orgID)
			account, err := models.FindActiveAccount(db, *member.AccountID)
			require.NoError(t, err)
			cookie, err := authentication.GenerateAccountToken(signer, account, time.Now(), time.Hour)
			require.NoError(t, err)
			otherOrg, err := models.CreateOrganization(support.RandomName("org"), "Other")
			require.NoError(t, err)
			otherMember, err := models.CreateUser(otherOrg.ID, *member.AccountID, member.GetEmail(), member.Name)
			require.NoError(t, err)
			require.NoError(t, r.AuthService.AssignRole(otherMember.ID.String(), models.RoleOrgOperator, otherOrg.ID.String(), models.DomainTypeOrganization))
			otherFactory := makeWorkspace(otherOrg.ID)

			review := func(factory *models.Factory) url.Values {
				initial := submitMCPAuthorization(server, cookie, http.MethodGet, mcpAuthorizationQuery())
				require.Equal(t, http.StatusOK, initial.Code)
				org := factory.OrganizationID.String()
				form := url.Values{"consent": {mcpConsentToken(t, initial.Body.String())}, "organization_id": {org}}
				selected := submitMCPAuthorization(server, cookie, http.MethodPost, form)
				require.Equal(t, http.StatusOK, selected.Code)
				form.Set("consent", mcpConsentToken(t, selected.Body.String()))
				form.Set("workspaces_for", org)
				form.Set("factory_id", factory.ID.String())
				return form
			}
			approve := func(form url.Values) string {
				res := submitMCPAuthorization(server, cookie, http.MethodPost, form)
				require.Equal(t, http.StatusFound, res.Code, res.Body.String())
				location, err := url.Parse(res.Header().Get("Location"))
				require.NoError(t, err)
				return location.Query().Get("code")
			}
			exchange := func(code string) *httptest.ResponseRecorder {
				return exchangeMCPCode(server, code, mcpserver.LocalClientID, mcpserver.CursorRedirectURIs[0])
			}
			refresh := func(token string) *httptest.ResponseRecorder {
				return passwordMCPRefresh(server, token, mcpserver.LocalClientID)
			}
			checkAccess := func(token string, status int) {
				req := mcpRequest(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
				req.Header.Set("Authorization", "Bearer "+token)
				res := httptest.NewRecorder()
				server.Router.ServeHTTP(res, req)
				require.Equal(t, status, res.Code, res.Body.String())
			}

			oldReview := review(factory)
			oldAccess, oldRefresh := passwordMCPTokens(t, exchange(approve(oldReview)))
			pending := approve(oldReview)
			delayedCode := approve(oldReview)
			otherAccess, otherRefresh := passwordMCPTokens(t, exchange(approve(review(otherFactory))))
			checkAccess(oldAccess, http.StatusOK)
			oldClaims, err := mcpserver.ParseAccessToken(signer, oldAccess, "http://localhost:8000/mcp")
			require.NoError(t, err)
			var delayedIssue *mcpserver.TokenIssue
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				var oauthErr *mcpserver.OAuthError
				delayedIssue, _, oauthErr = mcpserver.ExchangeAuthorizationCode(tx, mcpCodeExchangeForm(delayedCode, oldClaims.ClientID, mcpserver.CursorRedirectURIs[0]), oldClaims.Resource)
				if oauthErr != nil {
					return oauthErr
				}
				return nil
			}))

			assertRevoked := func() {
				require.False(t, mcpserver.AccessGrantIsActive(db, oldClaims, time.Now()), "the previous reader must find no live grant")
				_, err := models.FindMCPOAuthCode(db, crypto.HashToken(pending), time.Now())
				require.ErrorIs(t, err, models.ErrMCPOAuthCodeNotFound)
				_, err = models.FindMCPOAuthRefreshToken(db, crypto.HashToken(oldRefresh), time.Now())
				require.ErrorIs(t, err, models.ErrMCPOAuthRefreshNotFound)
			}
			wantVersion := tc.initialVersion + 1
			if tc.legacyRemoval {
				require.NoError(t, member.SoftDelete(db, time.Now(), ""))
				_, err := models.FindMCPOAuthCode(db, crypto.HashToken(pending), time.Now())
				require.NoError(t, err)
				_, err = models.FindMCPOAuthRefreshToken(db, crypto.HashToken(oldRefresh), time.Now())
				require.NoError(t, err)
			} else {
				_, err := organizations.RemoveUser(t.Context(), r.AuthService, orgID.String(), member.ID.String())
				require.NoError(t, err)
				assertRevoked()
				var removed models.User
				require.NoError(t, db.Unscoped().First(&removed, "id = ?", member.ID).Error)
				require.Equal(t, wantVersion, removed.MCPCredentialsVersion)
				wantVersion++
			}
			checkAccess(oldAccess, http.StatusUnauthorized)
			if tc.ssoRestore {
				restoreMCPMemberWithSSO(t, r, member)
			} else {
				reinviteMCPMember(t, r, member)
			}
			restored, err := models.FindActiveHumanUserByAccountAndOrganization(db, orgID, *member.AccountID)
			require.NoError(t, err)
			require.Equal(t, member.ID, restored.ID)
			require.Equal(t, wantVersion, restored.MCPCredentialsVersion)
			assertRevoked()
			checkAccess(oldAccess, http.StatusUnauthorized)
			for _, res := range []*httptest.ResponseRecorder{exchange(pending), refresh(oldRefresh)} {
				require.Equal(t, http.StatusBadRequest, res.Code)
				require.Contains(t, res.Body.String(), `"invalid_grant"`)
			}
			// An old writer can still insert a baseline refresh grant during rollout.
			baselineRefresh := uuid.NewString()
			require.NoError(t, models.CreateMCPOAuthRefreshToken(db, &models.MCPOAuthRefreshToken{
				TokenHash: crypto.HashToken(baselineRefresh), ClientID: oldClaims.ClientID, OrganizationID: orgID,
				UserID: member.ID, FactoryID: factory.ID, Resource: oldClaims.Resource,
				Scopes: datatypes.NewJSONSlice(oldClaims.Scopes), ExpiresAt: time.Now().Add(time.Hour),
			}))
			staleRefresh := refresh(baselineRefresh)
			require.Equal(t, http.StatusBadRequest, staleRefresh.Code)
			require.Contains(t, staleRefresh.Body.String(), `"invalid_grant"`)
			staleReview := submitMCPAuthorization(server, cookie, http.MethodPost, oldReview)
			require.Equal(t, http.StatusConflict, staleReview.Code)
			require.Empty(t, staleReview.Header().Get("Location"))

			freshAccess, freshRefresh := passwordMCPTokens(t, exchange(approve(review(factory))))
			require.True(t, mcpserver.AccessGrantIsActive(db, oldClaims, time.Now()), "the previous reader sees the new matching grant")
			// Older readers ignore the additive claim but still check expiration.
			freshJWT, err := signer.ValidateAndGetClaims(freshAccess)
			require.NoError(t, err)
			require.Equal(t, oldClaims.UserID.String(), freshJWT["sub"])
			require.Equal(t, oldClaims.Resource, freshJWT["aud"])
			oldJWT, err := signer.ValidateAndGetClaims(oldAccess)
			require.NoError(t, err)
			oldExpiry := int64(oldJWT["exp"].(float64))
			require.Equal(t, int64(time.Hour/time.Second), oldExpiry-int64(oldJWT["iat"].(float64)))
			require.False(t, oldJWT.VerifyExpiresAt(oldExpiry, true))

			// A malformed version must not be interpreted as a missing version.
			legacyJWT, err := signer.ValidateAndGetClaims(otherAccess)
			require.NoError(t, err)
			legacyJWT["mcp_credentials_version"] = 0
			malformed, err := jwtclaims.NewWithClaims(jwtclaims.SigningMethodHS256, legacyJWT).SignedString([]byte(signer.Secret))
			require.NoError(t, err)
			checkAccess(malformed, http.StatusUnauthorized)
			checkAccess(oldAccess, http.StatusUnauthorized)
			// Signing after removal must still use the version captured by the exchange.
			delayedClaims := *oldClaims
			delayedClaims.MCPCredentialsVersion = delayedIssue.MCPCredentialsVersion
			delayed, err := mcpserver.MintAccessToken(signer, delayedClaims, time.Hour)
			require.NoError(t, err)
			checkAccess(delayed, http.StatusUnauthorized)
			checkAccess(freshAccess, http.StatusOK)
			rotatedAccess, _ := passwordMCPTokens(t, refresh(freshRefresh))
			checkAccess(rotatedAccess, http.StatusOK)
			checkAccess(otherAccess, http.StatusOK)
			passwordMCPTokens(t, refresh(otherRefresh))
		})
	}
}

func TestMCPAuthorizeRequiresNewConsentForReplacementMembership(t *testing.T) {
	r, server, signer := mcpEnabledServer(t)
	server.sso = sso.New(sso.Config{})
	db := database.DB(t.Context())
	member := createMCPMember(t, r)
	orgID := member.OrganizationID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureFactories))
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureSuperPlaneMCPServer))
	factory, err := models.CreateFactory(db, orgID, "Consent workspace", "", "CNS")
	require.NoError(t, err)
	account, err := models.FindActiveAccount(db, *member.AccountID)
	require.NoError(t, err)
	session, err := authentication.GenerateAccountToken(signer, account, time.Now(), time.Hour)
	require.NoError(t, err)
	review := submitMCPAuthorization(server, session, http.MethodGet, mcpAuthorizationQuery())
	require.Equal(t, http.StatusOK, review.Code)
	form := url.Values{
		"consent": {mcpConsentToken(t, review.Body.String())}, "organization_id": {orgID.String()},
		"workspaces_for": {orgID.String()}, "factory_id": {factory.ID.String()},
	}

	account, err = models.FindAccountByID(member.AccountID.String())
	require.NoError(t, err)
	newEmail := uuid.NewString() + "@example.com"
	require.NoError(t, db.Create(&models.AccountProvider{
		AccountID: account.ID, Provider: "google", ProviderID: uuid.NewString(), Email: newEmail,
	}).Error)
	_, err = organizations.RemoveUser(t.Context(), r.AuthService, orgID.String(), member.ID.String())
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return account.SetEmail(tx, newEmail) }))
	invitation := *member
	invitation.Email = &newEmail
	reinviteMCPMember(t, r, &invitation)
	replacement, err := models.FindActiveHumanUserByAccountAndOrganization(db, orgID, account.ID)
	require.NoError(t, err)
	require.NotEqual(t, member.ID, replacement.ID)
	require.Equal(t, member.MCPCredentialsVersion, replacement.MCPCredentialsVersion)

	stale := submitMCPAuthorization(server, session, http.MethodPost, form)
	require.Equal(t, http.StatusConflict, stale.Code)
	require.Empty(t, stale.Header().Get("Location"))
	form.Set("consent", mcpConsentToken(t, stale.Body.String()))
	assertMCPAuthorizationScopes(t, server, submitMCPAuthorization(server, session, http.MethodPost, form), "work_orders:read")
}

func reinviteMCPMember(t *testing.T, r *support.ResourceRegistry, member *models.User) {
	t.Helper()
	service := &organizations.InvitationService{AuthService: r.AuthService, EmailService: services.NewNoopEmailService(), BaseURL: "https://example.com"}
	invitation, err := service.Create(t.Context(), member.OrganizationID.String(), r.User.String(), &organizationpb.CreateInvitationRequest{Email: member.GetEmail()})
	require.NoError(t, err)
	_, err = service.Accept(t.Context(), member.AccountID.String(), strings.TrimPrefix(invitation.AcceptanceUrl, "https://example.com/invitations/"))
	require.NoError(t, err)
}

func createMCPMember(t *testing.T, r *support.ResourceRegistry) *models.User {
	t.Helper()
	account, err := models.CreateAccount("MCP member", uuid.NewString()+"@example.com")
	require.NoError(t, err)
	member, err := models.CreateUser(r.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), models.RoleOrgOperator, r.Organization.ID.String(), models.DomainTypeOrganization))
	return member
}

func restoreMCPMemberWithSSO(t *testing.T, r *support.ResourceRegistry, member *models.User) {
	t.Helper()
	db := database.DB(t.Context())
	conn := &models.SSOConnection{
		OrganizationID: member.OrganizationID, Protocol: models.SSOProtocolOIDC,
		Preset: models.SSOPresetGeneric, DisplayName: "Test SSO", Status: models.SSOStatusActive,
		DefaultRole: models.RoleOrgOperator, JITEnabled: true, Config: datatypes.JSON(`{}`),
		Enforcement: models.SSOEnforcementOptional, MaxSessionAgeSeconds: models.SSODefaultSessionAge,
	}
	require.NoError(t, conn.Save(db))
	subject := uuid.NewString()
	require.NoError(t, db.Create(&models.SSOIdentity{
		ConnectionID: conn.ID, OrganizationID: member.OrganizationID, AccountID: *member.AccountID,
		UserID: &member.ID, Subject: &subject, Email: member.GetEmail(), Active: true, ProvisionedBy: models.SSOProvisionedByJIT,
	}).Error)
	pipeline := core.Pipeline{Auth: r.AuthService, Entitlements: licensingtest.OrganizationEntitlements{member.OrganizationID: {licensing.FeatureSSO}}}
	result, err := pipeline.SignIn(t.Context(), conn, core.ExternalIdentity{Subject: subject, Email: member.GetEmail(), EmailVerified: true}, "/", nil)
	require.NoError(t, err)
	require.Equal(t, member.AccountID.String(), result.Account.ID.String())
}

func TestMCPMembershipRemovalRace(t *testing.T) {
	for _, operation := range []string{"consent", "exchange", "refresh", "workspace revocation"} {
		for _, removalFirst := range []bool{false, true} {
			order := "oauth-first"
			if removalFirst {
				order = "removal-first"
			}
			t.Run(operation+"/"+order, func(t *testing.T) {
				r, server, signer := mcpEnabledServer(t)
				db := database.DB(t.Context())
				orgID := r.Organization.ID
				member := createMCPMember(t, r)
				require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureFactories))
				require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureSuperPlaneMCPServer))
				factory, err := models.CreateFactory(db, orgID, "Race workspace", "", "RAC")
				require.NoError(t, err)
				account, err := models.FindActiveAccount(db, *member.AccountID)
				require.NoError(t, err)
				session, err := authentication.GenerateAccountToken(signer, account, time.Now(), time.Hour)
				require.NoError(t, err)
				cookie := &http.Cookie{Name: "account_token", Value: session}
				client, redirect := mcpserver.LocalClientID, mcpserver.CursorRedirectURIs[0]
				pending := passwordMCPCode(t, server, cookie, orgID.String(), factory.ID.String(), client)
				issuedCode := passwordMCPCode(t, server, cookie, orgID.String(), factory.ID.String(), client)
				_, refresh := passwordMCPTokens(t, exchangeMCPCode(server, issuedCode, client, redirect))
				stored, err := models.FindMCPOAuthRefreshToken(db, crypto.HashToken(refresh), time.Now())
				require.NoError(t, err)
				review := submitMCPAuthorization(server, session, http.MethodGet, mcpAuthorizationQuery())
				require.Equal(t, http.StatusOK, review.Code)
				form := url.Values{
					"consent": {mcpConsentToken(t, review.Body.String())}, "organization_id": {orgID.String()},
					"workspaces_for": {orgID.String()}, "factory_id": {factory.ID.String()},
				}
				path := "/oauth/authorize"
				if operation == "exchange" {
					path, form = "/oauth/token", mcpCodeExchangeForm(pending, client, redirect)
				}
				if operation == "refresh" {
					path, form = "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {client}}
				}
				var response *httptest.ResponseRecorder
				oauth := func(ctx context.Context) error {
					if operation == "workspace revocation" {
						_, err := factories.RevokeFactoryMCPClient(ctx, orgID.String(), &factorypb.RevokeFactoryMCPClientRequest{
							FactoryId: factory.ID.String(), ClientId: stored.ID.String(),
						})
						return err
					}
					req := mcpRequest(http.MethodPost, path, form.Encode()).WithContext(ctx)
					req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
					req.AddCookie(cookie)
					response = httptest.NewRecorder()
					server.Router.ServeHTTP(response, req)
					return nil
				}
				remove := func(ctx context.Context) error {
					_, err := organizations.RemoveUser(ctx, r.AuthService, orgID.String(), member.ID.String())
					return err
				}
				first, second := oauth, remove
				if removalFirst {
					first, second = remove, oauth
				}
				// Pause the first request after it acquires the organization lock.
				// The second must wait there before either can touch credentials.
				type firstRequestKey struct{}
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				locked, resume := make(chan struct{}), make(chan struct{})
				var releaseOnce, pauseOnce sync.Once
				release := func() { releaseOnce.Do(func() { close(resume) }) }
				defer release()
				queries := database.Conn().Callback().Query()
				callback := "mcp_removal_race_" + uuid.NewString()
				require.NoError(t, queries.After("gorm:query").Register(callback, func(tx *gorm.DB) {
					if tx.Error != nil || tx.Statement.Context.Value(firstRequestKey{}) != true || tx.Statement.Table != "organizations" {
						return
					}
					if _, locking := tx.Statement.Clauses["FOR"]; !locking {
						return
					}
					pauseOnce.Do(func() {
						close(locked)
						select {
						case <-resume:
						case <-ctx.Done():
						}
					})
				}))
				defer func() { require.NoError(t, queries.Remove(callback)) }()
				firstDone := run(func() error { return first(context.WithValue(ctx, firstRequestKey{}, true)) })
				select {
				case <-locked:
				case <-ctx.Done():
					t.Fatal("first operation did not acquire the organization lock")
				}
				secondDone := run(func() error { return second(ctx) })
				(&acceptanceRace{t: t}).waitForLockWaiters(1)
				release()
				require.NoError(t, finished(t, firstDone))
				err = finished(t, secondDone)
				if operation == "workspace revocation" && removalFirst {
					require.Equal(t, codes.NotFound, grpcerrors.Code(err))
				} else {
					require.NoError(t, err)
				}
				switch {
				case operation == "workspace revocation":
				case removalFirst:
					require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
					if operation != "consent" {
						require.Contains(t, response.Body.String(), `"invalid_grant"`)
					}
				case operation == "consent":
					require.Equal(t, http.StatusFound, response.Code, response.Body.String())
				default:
					passwordMCPTokens(t, response)
				}
				for _, model := range []any{&models.MCPOAuthCode{}, &models.MCPOAuthRefreshToken{}} {
					var count int64
					require.NoError(t, db.Model(model).Where("user_id = ? AND organization_id = ?", member.ID, orgID).Count(&count).Error)
					require.Zero(t, count)
				}
			})
		}
	}
}

func TestMCPRevokedPendingCodeDoesNotRestoreAccess(t *testing.T) {
	r, server, signer := mcpEnabledServer(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	claims := mcpAccessClaims(r, factory.ID)
	insertMCPAccessGrant(t, claims)
	token, err := mcpserver.MintAccessToken(signer, claims, time.Hour)
	require.NoError(t, err)

	code := "pending-code-" + uuid.NewString()
	require.NoError(t, models.CreateMCPOAuthCode(db, &models.MCPOAuthCode{
		CodeHash:            crypto.HashToken(code),
		ClientID:            claims.ClientID,
		RedirectURI:         mcpserver.CursorRedirectURIs[0],
		Resource:            claims.Resource,
		CodeChallenge:       mcp.S256Challenge(mcpTestPKCEVerifier),
		CodeChallengeMethod: "S256",
		UserID:              claims.UserID,
		OrganizationID:      claims.OrgID,
		FactoryID:           claims.FactoryID,
		Scopes:              datatypes.NewJSONSlice(claims.Scopes),
		ExpiresAt:           time.Now().Add(time.Minute),
	}))
	require.NoError(t, models.DeleteMCPOAuthRefreshTokensForClient(db, claims.OrgID, claims.FactoryID, claims.UserID, claims.ClientID))
	require.NoError(t, models.DeleteMCPOAuthCodesForClient(db, claims.OrgID, claims.FactoryID, claims.UserID, claims.ClientID))

	values := url.Values{}
	values.Set("grant_type", "authorization_code")
	values.Set("code", code)
	values.Set("code_verifier", mcpTestPKCEVerifier)
	values.Set("client_id", claims.ClientID)
	values.Set("redirect_uri", mcpserver.CursorRedirectURIs[0])
	values.Set("resource", claims.Resource)
	tokenReq := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(values.Encode()))
	tokenReq.Host = "localhost:8000"
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenRec := httptest.NewRecorder()
	server.Router.ServeHTTP(tokenRec, tokenReq)
	assert.Equal(t, http.StatusBadRequest, tokenRec.Code)
	assert.Contains(t, tokenRec.Body.String(), "invalid_grant")

	req := mcpRequest(http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestMCPProtectedResourceMetadata(t *testing.T) {
	_, server, _ := mcpEnabledServer(t)
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		t.Run(path, func(t *testing.T) {
			req := mcpRequest(http.MethodGet, path, "")
			rec := httptest.NewRecorder()
			server.Router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)

			var body struct {
				Resource               string   `json:"resource"`
				ScopesSupported        []string `json:"scopes_supported"`
				BearerMethodsSupported []string `json:"bearer_methods_supported"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
			assert.Equal(t, "http://localhost:8000/mcp", body.Resource)
			assert.ElementsMatch(t, mcpserver.SupportedScopes, body.ScopesSupported)
			assert.Equal(t, []string{"header"}, body.BearerMethodsSupported)
		})
	}
}

func TestMCPAuthorizationServerMetadataOnResourcePath(t *testing.T) {
	_, server, _ := mcpEnabledServer(t)
	req := mcpRequest(http.MethodGet, "/.well-known/oauth-authorization-server/mcp", "")
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "http://localhost:8000", body["issuer"])
	assert.Equal(t, "http://localhost:8000/oauth/authorize", body["authorization_endpoint"])
	assert.Equal(t, "http://localhost:8000/oauth/register", body["registration_endpoint"])
}

func TestMCPUnauthenticatedGETReturns401(t *testing.T) {
	_, server, _ := mcpEnabledServer(t)
	req := mcpRequest(http.MethodGet, "/mcp", "")
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Contains(t, rec.Header().Get("WWW-Authenticate"), "http://localhost:8000/.well-known/oauth-protected-resource/mcp")
}

func TestMCPRegisterRejectsOversizedMetadata(t *testing.T) {
	_, server, _ := mcpEnabledServer(t)
	const valid = `{"redirect_uris":["http://127.0.0.1/callback"]}`
	for name, body := range map[string]string{
		"body":       valid + strings.Repeat(" ", (1<<20)-len(valid)) + "x",
		"name":       `{"client_name":"` + strings.Repeat("é", 129) + `","redirect_uris":["http://127.0.0.1/callback"]}`,
		"URI count":  `{"redirect_uris":[` + strings.Repeat(`"http://127.0.0.1/callback",`, 10) + `"http://127.0.0.1/callback"]}`,
		"URI length": `{"redirect_uris":["http://127.0.0.1/` + strings.Repeat("x", 2048) + `"]}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			server.Router.ServeHTTP(rec, mcpRequest(http.MethodPost, mcpserver.PathRegister, body))
			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Contains(t, rec.Body.String(), `"error":"invalid_client_metadata"`)
		})
	}
	var count int64
	require.NoError(t, database.DB(t.Context()).Model(&models.MCPOAuthClient{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestMCPRegisterSharesQuotaAcrossServers(t *testing.T) {
	r, first, _ := mcpEnabledServer(t)
	second, _, _ := setupTestServer(r, t)
	first.mcpRegistrationLimit = 2
	second.mcpRegistrationLimit = 2
	t.Setenv("SUPERPLANE_MCP_REGISTRATION_RETENTION", "no")
	register := func(server *Server, peer string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := mcpRequest(http.MethodPost, mcpserver.PathRegister, `{"redirect_uris":["http://127.0.0.1/callback"]}`)
		req.RemoteAddr = peer
		server.Router.ServeHTTP(rec, req)
		return rec
	}
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 8)
	for i := range cap(results) {
		server := []*Server{first, second}[i%2]
		go func() {
			<-start
			results <- register(server, "192.0.2."+strconv.Itoa(i+1)+":1234")
		}()
	}
	close(start)
	created := 0
	for range cap(results) {
		rec := <-results
		if rec.Code == http.StatusCreated {
			created++
			continue
		}
		require.Equal(t, http.StatusTooManyRequests, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), `"error":"rate_limit_exceeded"`)
		seconds, err := strconv.Atoi(rec.Header().Get("Retry-After"))
		require.NoError(t, err)
		require.Positive(t, seconds)
	}
	require.Equal(t, 2, created)
	db := database.DB(t.Context())
	var clients []models.MCPOAuthClient
	require.NoError(t, db.Find(&clients).Error)
	require.Len(t, clients, 2)
	for _, client := range clients {
		require.Nil(t, client.ProvisionalExpiresAt)
	}
	require.NoError(t, db.Model(&clients[0]).Update("created_at", time.Now().Add(-2*time.Hour)).Error)
	require.Equal(t, http.StatusCreated, register(second, "192.0.2.9:1234").Code)
	require.Equal(t, http.StatusTooManyRequests, register(first, "192.0.2.10:1234").Code)
}

func TestMCPRegisterLimitsSourceAcrossServers(t *testing.T) {
	r, first, _ := mcpEnabledServer(t)
	second, _, _ := setupTestServer(r, t)
	first.mcpRegistrationLimit = 4
	second.mcpRegistrationLimit = 4
	t.Setenv(TrustedProxiesEnv, "192.0.2.10")
	register := func(server *Server, peer, forwarded string, want int) {
		t.Helper()
		req := mcpRequest(http.MethodPost, mcpserver.PathRegister, `{"redirect_uris":["http://127.0.0.1/callback"]}`)
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", forwarded)
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		require.Equal(t, want, rec.Code, rec.Body.String())
	}
	register(first, "192.0.2.1:1234", "198.51.100.1", http.StatusCreated)
	register(second, "192.0.2.10:1234", "192.0.2.1", http.StatusCreated)
	register(second, "192.0.2.1:5678", "198.51.100.2", http.StatusTooManyRequests)
	register(first, "192.0.2.10:5678", "192.0.2.2", http.StatusCreated)
}

func TestMCPRegisterReturnsRetryableResponseWhenLockIsBusy(t *testing.T) {
	_, server, _ := mcpEnabledServer(t)
	tx := database.DB(t.Context()).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "mcp-oauth-registration").Error)

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req := mcpRequest(http.MethodPost, mcpserver.PathRegister, `{"redirect_uris":["http://127.0.0.1/callback"]}`).WithContext(ctx)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.NoError(t, ctx.Err())
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	require.Equal(t, "1", rec.Header().Get("Retry-After"))
}

func TestMCPEphemeralLoopbackAuthorizeAndExchange(t *testing.T) {
	t.Setenv("SUPERPLANE_MCP_REGISTRATION_RETENTION", "yes")
	r := support.Setup(t)
	server, _, token := setupTestServer(r, t)
	handler := server.httpHandler()
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	factory, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, "OpenCode", "", "OPC")
	require.NoError(t, err)

	registered := "http://127.0.0.1/callback"
	requested := "http://127.0.0.1:52291/callback"
	regReq := httptest.NewRequest(http.MethodPost, "/oauth/register", strings.NewReader(
		`{"client_name":"OpenCode","redirect_uris":["`+registered+`"]}`,
	))
	regReq.Host = "localhost:8000"
	regReq.Header.Set("Content-Type", "application/json")
	regRec := httptest.NewRecorder()
	server.Router.ServeHTTP(regRec, regReq)
	require.Equal(t, http.StatusCreated, regRec.Code)
	var registeredClient struct {
		ClientID string `json:"client_id"`
	}
	require.NoError(t, json.Unmarshal(regRec.Body.Bytes(), &registeredClient))
	require.NotEmpty(t, registeredClient.ClientID)
	db := database.DB(t.Context())
	client, err := models.FindMCPOAuthClient(db, registeredClient.ClientID)
	require.NoError(t, err)
	require.NotNil(t, client.ProvisionalExpiresAt)
	provisionalExpiry := *client.ProvisionalExpiresAt

	query := url.Values{}
	query.Set("client_id", registeredClient.ClientID)
	query.Set("redirect_uri", requested)
	query.Set("response_type", "code")
	query.Set("code_challenge", mcp.S256Challenge(mcpTestPKCEVerifier))
	query.Set("code_challenge_method", "S256")
	query.Set("state", " state-1 ")
	authReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+query.Encode(), nil)
	authReq.Host = "localhost:8000"
	authReq.AddCookie(&http.Cookie{Name: "account_token", Value: token})
	authRec := httptest.NewRecorder()
	handler.ServeHTTP(authRec, authReq)
	require.Equal(t, http.StatusOK, authRec.Code)
	assertFramingDenied(t, authRec.Result().Header)
	require.Contains(t, authRec.Body.String(), "Read tasks")
	require.Contains(t, authRec.Body.String(), "email addresses")
	require.Contains(t, authRec.Body.String(), requested)
	require.NotContains(t, authRec.Body.String(), "Create tasks")
	consent := mcpConsentToken(t, authRec.Body.String())

	form := url.Values{}
	form.Set("consent", consent)
	form.Set("organization_id", r.Organization.ID.String())
	form.Set("workspaces_for", r.Organization.ID.String())
	submitConsent := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
		req.Host = "localhost:8000"
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	t.Run("consent error blocks framing", func(t *testing.T) {
		rec := submitConsent()
		require.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Contains(t, rec.Result().Header.Get("Content-Type"), "text/html")
		assertFramingDenied(t, rec.Result().Header)
	})
	stillProvisional, err := models.FindMCPOAuthClient(db, client.ClientID)
	require.NoError(t, err)
	require.NotNil(t, stillProvisional.ProvisionalExpiresAt)

	form.Set("factory_id", factory.ID.String())
	form.Set("scope", "work_orders:create work_orders:update")
	require.NoError(t, db.Model(client).Update("provisional_expires_at", time.Now().Add(-time.Minute)).Error)
	expired := submitConsent()
	require.Equal(t, http.StatusBadRequest, expired.Code)
	require.Contains(t, expired.Body.String(), `"error":"invalid_client"`)
	var codes int64
	require.NoError(t, db.Model(&models.MCPOAuthCode{}).Where("client_id = ?", client.ClientID).Count(&codes).Error)
	require.Zero(t, codes)
	require.NoError(t, db.Model(client).Update("provisional_expires_at", provisionalExpiry).Error)
	t.Setenv("SUPERPLANE_MCP_REGISTRATION_RETENTION", "no")
	var postRec *httptest.ResponseRecorder
	t.Run("cleanup overlaps approval", func(t *testing.T) {
		var deleted int64
		var cleanupErr error
		cleanupRan := false
		creates := db.Callback().Create()
		const callback = "test_mcp_cleanup_during_approval"
		require.NoError(t, creates.Before("gorm:create").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Table != "mcp_oauth_codes" {
				return
			}
			cleanupRan = true
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			deleted, cleanupErr = models.DeleteExpiredMCPOAuthClients(database.DB(ctx), provisionalExpiry.Add(time.Second), 500)
		}))
		t.Cleanup(func() { require.NoError(t, creates.Remove(callback)) })
		postRec = submitConsent()
		require.Equal(t, http.StatusFound, postRec.Code, postRec.Body.String())
		require.True(t, cleanupRan)
		require.NoError(t, cleanupErr)
		require.Zero(t, deleted)
	})
	require.Equal(t, http.StatusFound, postRec.Code)
	location, err := url.Parse(postRec.Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1:52291", location.Host)
	require.Equal(t, "/callback", location.EscapedPath())
	require.Equal(t, " state-1 ", location.Query().Get("state"))
	code := location.Query().Get("code")
	require.NotEmpty(t, code)

	rejected := exchangeMCPCode(server, code, registeredClient.ClientID, registered)
	require.Equal(t, http.StatusBadRequest, rejected.Code)
	require.Contains(t, rejected.Body.String(), "invalid_grant")

	accepted := exchangeMCPCode(server, code, registeredClient.ClientID, requested)
	require.Equal(t, http.StatusOK, accepted.Code)
	var tokenBody map[string]any
	require.NoError(t, json.Unmarshal(accepted.Body.Bytes(), &tokenBody))
	require.NotEmpty(t, tokenBody["access_token"])
	require.NotEmpty(t, tokenBody["refresh_token"])
	require.Equal(t, "work_orders:read", tokenBody["scope"])
	claims, err := mcpserver.ParseAccessToken(server.jwt, tokenBody["access_token"].(string), "http://localhost:8000/mcp")
	require.NoError(t, err)
	require.Equal(t, []string{"work_orders:read"}, claims.Scopes)

	_, err = models.DeleteExpiredMCPOAuthClients(db, provisionalExpiry.Add(time.Second), 500)
	require.NoError(t, err)
	refresh := url.Values{"grant_type": {"refresh_token"}, "client_id": {client.ClientID}, "refresh_token": {tokenBody["refresh_token"].(string)}}
	refreshReq := mcpRequest(http.MethodPost, mcpserver.PathToken, refresh.Encode())
	refreshReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	refreshRec := httptest.NewRecorder()
	server.Router.ServeHTTP(refreshRec, refreshReq)
	require.Equal(t, http.StatusOK, refreshRec.Code, refreshRec.Body.String())
	require.NoError(t, models.DeleteMCPOAuthRefreshTokensForClient(db, r.Organization.ID, factory.ID, r.User, client.ClientID))
	_, err = models.DeleteExpiredMCPOAuthClients(db, provisionalExpiry.Add(time.Second), 500)
	require.NoError(t, err)
	approved, err := models.FindMCPOAuthClient(db, client.ClientID)
	require.NoError(t, err)
	require.Nil(t, approved.ProvisionalExpiresAt)
}

func TestMCPAuthorizeWithoutMatchingWorkspacesForDoesNotCreateCode(t *testing.T) {
	r := support.Setup(t)
	server, _, token := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	factory, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, "OpenCode", "", "OPC")
	require.NoError(t, err)

	query := url.Values{}
	query.Set("client_id", mcpserver.LocalClientID)
	query.Set("redirect_uri", mcpserver.CursorRedirectURIs[0])
	query.Set("response_type", "code")
	query.Set("code_challenge", mcp.S256Challenge(mcpTestPKCEVerifier))
	query.Set("code_challenge_method", "S256")
	authReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+query.Encode(), nil)
	authReq.Host = "localhost:8000"
	authReq.AddCookie(&http.Cookie{Name: "account_token", Value: token})
	authRec := httptest.NewRecorder()
	server.Router.ServeHTTP(authRec, authReq)
	require.Equal(t, http.StatusOK, authRec.Code)
	assert.Contains(t, authRec.Body.String(), `name="factory_id" value="`+factory.ID.String()+`"`)

	form := url.Values{}
	form.Set("consent", mcpConsentToken(t, authRec.Body.String()))
	form.Set("organization_id", r.Organization.ID.String())
	form.Set("factory_id", factory.ID.String())
	postReq := httptest.NewRequest(http.MethodPost, "/oauth/authorize", strings.NewReader(form.Encode()))
	postReq.Host = "localhost:8000"
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.AddCookie(&http.Cookie{Name: "account_token", Value: token})
	postRec := httptest.NewRecorder()
	server.Router.ServeHTTP(postRec, postReq)
	require.Equal(t, http.StatusOK, postRec.Code)
	assert.NotEqual(t, http.StatusFound, postRec.Code)
	assert.Contains(t, postRec.Body.String(), `name="workspaces_for" value="`+r.Organization.ID.String()+`"`)
	assert.Empty(t, postRec.Header().Get("Location"))
}

func TestMCPAuthorizeReviewsEffectiveScopes(t *testing.T) {
	r := support.Setup(t)
	server, account, token := setupTestServer(r, t)
	db := database.DB(t.Context())
	workspace := func(orgID uuid.UUID) *models.Factory {
		require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureFactories))
		require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureSuperPlaneMCPServer))
		factory, err := models.CreateFactory(db, orgID, "Consent workspace", "", "CNS")
		require.NoError(t, err)
		return factory
	}
	first := workspace(r.Organization.ID)
	otherOrg, err := models.CreateOrganization(support.RandomName("org"), "Other")
	require.NoError(t, err)
	other := workspace(otherOrg.ID)
	member, err := models.CreateUser(otherOrg.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	orgID := otherOrg.ID.String()
	reader := &authorization.RoleDefinition{
		Name: "task-reader", DisplayName: "Task reader", DomainType: models.DomainTypeOrganization,
		Permissions: []*authorization.Permission{{Resource: "work_orders", Action: "read"}},
	}
	require.NoError(t, r.AuthService.CreateCustomRole(orgID, reader))
	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), reader.Name, orgID, models.DomainTypeOrganization))

	const read = "work_orders:read"
	const writes = "work_orders:create work_orders:update"
	const all = read + " " + writes
	query := mcpAuthorizationQuery()
	query.Set("scope", read+" "+all)
	initial := submitMCPAuthorization(server, token, http.MethodGet, query)
	require.Equal(t, http.StatusOK, initial.Code)
	assert.Contains(t, initial.Body.String(), "Review access</button>")
	assert.Contains(t, initial.Body.String(), "Deny access</button>")
	form := url.Values{"consent": {mcpConsentToken(t, initial.Body.String())}, "organization_id": {first.OrganizationID.String()}}
	review := submitMCPAuthorization(server, token, http.MethodPost, form)
	require.Equal(t, http.StatusOK, review.Code)
	assert.Contains(t, review.Body.String(), "Allow access</button>")
	assert.Contains(t, review.Body.String(), "Deny access</button>")
	assert.Contains(t, review.Body.String(), "Create tasks")
	assert.Contains(t, review.Body.String(), "Update task assignments")
	assert.Contains(t, review.Body.String(), "Create workspace labels")
	assert.Contains(t, review.Body.String(), "Hand off tasks to start agents")
	form.Set("consent", mcpConsentToken(t, review.Body.String()))
	form.Set("workspaces_for", first.OrganizationID.String())
	form.Set("factory_id", first.ID.String())
	assertMCPAuthorizationScopes(t, server, submitMCPAuthorization(server, token, http.MethodPost, form), all)

	// Even when the submitted workspace marker matches the new organization,
	// the previously reviewed consent cannot approve it.
	form.Set("organization_id", orgID)
	form.Set("workspaces_for", orgID)
	form.Set("factory_id", other.ID.String())
	review = submitMCPAuthorization(server, token, http.MethodPost, form)
	require.Equal(t, http.StatusOK, review.Code)
	assert.Empty(t, review.Header().Get("Location"))
	assert.Contains(t, review.Body.String(), "Read tasks")
	assert.NotContains(t, review.Body.String(), "Create tasks")
	assert.NotContains(t, review.Body.String(), "Create workspace labels")
	form.Set("consent", mcpConsentToken(t, review.Body.String()))
	assertMCPAuthorizationScopes(t, server, submitMCPAuthorization(server, token, http.MethodPost, form), read)

	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), models.RoleOrgOperator, orgID, models.DomainTypeOrganization))
	changed := submitMCPAuthorization(server, token, http.MethodPost, form)
	require.Equal(t, http.StatusConflict, changed.Code)
	assert.Empty(t, changed.Header().Get("Location"))
	assert.Contains(t, changed.Body.String(), "Hand off tasks to start agents")

	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), reader.Name, orgID, models.DomainTypeOrganization))
	query.Set("scope", writes)
	initial = submitMCPAuthorization(server, token, http.MethodGet, query)
	require.Equal(t, http.StatusOK, initial.Code)
	form.Set("consent", mcpConsentToken(t, initial.Body.String()))
	review = submitMCPAuthorization(server, token, http.MethodPost, form)
	require.Equal(t, http.StatusOK, review.Code)
	assert.NotContains(t, review.Body.String(), "Allow access</button>")
	form.Set("consent", mcpConsentToken(t, review.Body.String()))
	denied := submitMCPAuthorization(server, token, http.MethodPost, form)
	require.Equal(t, http.StatusConflict, denied.Code)
	assert.Empty(t, denied.Header().Get("Location"))

	query.Set("scope", read)
	initial = submitMCPAuthorization(server, token, http.MethodGet, query)
	require.Equal(t, http.StatusOK, initial.Code)
	form.Set("consent", mcpConsentToken(t, initial.Body.String()))
	review = submitMCPAuthorization(server, token, http.MethodPost, form)
	require.Equal(t, http.StatusOK, review.Code)
	assert.Contains(t, review.Body.String(), "Read tasks")
	assert.NotContains(t, review.Body.String(), "Create tasks")
	form.Set("consent", mcpConsentToken(t, review.Body.String()))
	assertMCPAuthorizationScopes(t, server, submitMCPAuthorization(server, token, http.MethodPost, form), read)
}

func TestMCPAuthorizeDeniesAccessWithoutWorkspace(t *testing.T) {
	r := support.Setup(t)
	server, _, token := setupTestServer(r, t)
	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	db := database.DB(t.Context())
	const callback = "https://client.example/callback?keep=1&code=stale&state=stale"
	client, err := models.CreateMCPOAuthClient(db, uuid.NewString(), "Denial fixture", []string{callback})
	require.NoError(t, err)

	for _, state := range []string{" original+state&? ", ""} {
		name := "with state"
		if state == "" {
			name = "without state"
		}
		t.Run(name, func(t *testing.T) {
			query := mcpAuthorizationQuery()
			query.Set("client_id", client.ClientID)
			query.Set("redirect_uri", callback)
			wantQuery := url.Values{"keep": {"1"}, "error": {"access_denied"}}
			if state != "" {
				query.Set("state", state)
				wantQuery.Set("state", state)
			}
			page := submitMCPAuthorization(server, token, http.MethodGet, query)
			require.Equal(t, http.StatusOK, page.Code)
			assert.Contains(t, page.Body.String(), "This account has no organization")
			assert.Contains(t, page.Body.String(), "Deny access</button>")
			denied := submitMCPAuthorization(server, token, http.MethodPost, url.Values{
				"consent": {mcpConsentToken(t, page.Body.String())}, "decision": {"deny"},
			})
			require.Equal(t, http.StatusFound, denied.Code)
			location, err := url.Parse(denied.Header().Get("Location"))
			require.NoError(t, err)
			assert.Equal(t, wantQuery, location.Query())
			location.RawQuery = ""
			assert.Equal(t, "https://client.example/callback", location.String())
		})
	}

	var count int64
	require.NoError(t, db.Model(&models.MCPOAuthCode{}).Where("client_id = ?", client.ClientID).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, db.Model(&models.MCPOAuthRefreshToken{}).Where("client_id = ?", client.ClientID).Count(&count).Error)
	assert.Zero(t, count)
}

func TestMCPAuthorizeDenialValidatesConsentAndCallback(t *testing.T) {
	server, _, token := setupTestServer(support.Setup(t), t)
	claims := map[string]string{
		"purpose": mcpserver.ConsentPurpose, "client_id": mcpserver.LocalClientID,
		"redirect_uri": mcpserver.CursorRedirectURIs[0], "resource": "http://localhost:8000/mcp",
		"code_challenge": mcp.S256Challenge(mcpTestPKCEVerifier), "code_challenge_method": "S256",
		"response_type": "code", "requested_scope": "work_orders:read",
	}
	expired, err := server.jwt.GenerateWithClaims(-time.Minute, claims)
	require.NoError(t, err)
	claims["redirect_uri"] = "https://unregistered.example/callback"
	disallowed, err := server.jwt.GenerateWithClaims(time.Minute, claims)
	require.NoError(t, err)

	for _, tc := range []struct {
		name, consent, message string
	}{
		{"invalid consent", "invalid", "authorization request expired"},
		{"expired consent", expired, "authorization request expired"},
		{"disallowed callback", disallowed, "redirect_uri is not allowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := submitMCPAuthorization(server, token, http.MethodPost, url.Values{
				"consent": {tc.consent}, "decision": {"deny"},
			})
			assert.Equal(t, http.StatusBadRequest, res.Code)
			assert.Contains(t, res.Body.String(), tc.message)
			assert.Empty(t, res.Header().Get("Location"))
		})
	}
}

func TestMCPAuthorizeRejectsInvalidScopes(t *testing.T) {
	r := support.Setup(t)
	server, _, token := setupTestServer(r, t)
	for _, scopes := range [][]string{
		{"admin"}, {"superplane:admin"}, {"*"}, {"Work_orders:read"}, {""},
		{"work_orders:read  work_orders:update"}, {"work_orders:read\twork_orders:update"},
		{"work_orders:read", "work_orders:read"},
	} {
		t.Run(strings.Join(scopes, ","), func(t *testing.T) {
			query := mcpAuthorizationQuery()
			query.Set("state", "original+state&")
			query["scope"] = scopes
			res := submitMCPAuthorization(server, token, http.MethodGet, query)
			require.Equal(t, http.StatusFound, res.Code)
			location, err := url.Parse(res.Header().Get("Location"))
			require.NoError(t, err)
			assert.Equal(t, "invalid_scope", location.Query().Get("error"))
			assert.Equal(t, "original+state&", location.Query().Get("state"))
			assert.Empty(t, location.Query().Get("code"))
			location.RawQuery = ""
			assert.Equal(t, query.Get("redirect_uri"), location.String())
		})
	}
	query := mcpAuthorizationQuery()
	query.Set("scope", "admin")
	query.Set("redirect_uri", "https://unregistered.example/callback")
	res := submitMCPAuthorization(server, token, http.MethodGet, query)
	assert.Equal(t, http.StatusBadRequest, res.Code)
	assert.Empty(t, res.Header().Get("Location"))

	const invalidCallback = "https://client.example/callback#fragment"
	registered, err := models.CreateMCPOAuthClient(database.DB(t.Context()), uuid.NewString(), "Callback fixture", []string{invalidCallback})
	require.NoError(t, err)
	query.Set("client_id", registered.ClientID)
	query.Set("redirect_uri", invalidCallback)
	res = submitMCPAuthorization(server, token, http.MethodGet, query)
	assert.Equal(t, http.StatusBadRequest, res.Code)
	assert.Empty(t, res.Header().Get("Location"))
}

func TestMCPAuthorizeRejectsConsentWithoutScopeReview(t *testing.T) {
	r := support.Setup(t)
	server, _, token := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureSuperPlaneMCPServer))
	factory, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, "Consent workspace", "", "CNS")
	require.NoError(t, err)
	legacy, err := server.jwt.GenerateWithClaims(time.Minute, map[string]string{
		"purpose": "mcp_consent", "client_id": mcpserver.LocalClientID,
		"redirect_uri": mcpserver.CursorRedirectURIs[0], "resource": "http://localhost:8000/mcp",
		"code_challenge": mcp.S256Challenge(mcpTestPKCEVerifier), "code_challenge_method": "S256", "response_type": "code",
	})
	require.NoError(t, err)
	form := url.Values{
		"consent": {legacy}, "organization_id": {r.Organization.ID.String()},
		"workspaces_for": {r.Organization.ID.String()}, "factory_id": {factory.ID.String()},
	}
	res := submitMCPAuthorization(server, token, http.MethodPost, form)
	assert.Equal(t, http.StatusBadRequest, res.Code)
	assert.Empty(t, res.Header().Get("Location"))
}

func mcpAuthorizationQuery() url.Values {
	return url.Values{
		"client_id": {mcpserver.LocalClientID}, "redirect_uri": {mcpserver.CursorRedirectURIs[0]},
		"response_type": {"code"}, "code_challenge": {mcp.S256Challenge(mcpTestPKCEVerifier)},
		"code_challenge_method": {"S256"},
	}
}

func submitMCPAuthorization(server *Server, token, method string, values url.Values) *httptest.ResponseRecorder {
	path, body := "/oauth/authorize", ""
	if method == http.MethodGet {
		path += "?" + values.Encode()
	} else {
		body = values.Encode()
	}
	req := mcpRequest(method, path, body)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
	res := httptest.NewRecorder()
	server.Router.ServeHTTP(res, req)
	return res
}

func assertMCPAuthorizationScopes(t *testing.T, server *Server, approval *httptest.ResponseRecorder, scopes string) {
	t.Helper()
	require.Equal(t, http.StatusFound, approval.Code, approval.Body.String())
	location, err := url.Parse(approval.Header().Get("Location"))
	require.NoError(t, err)
	code := location.Query().Get("code")
	require.NotEmpty(t, code)
	res := exchangeMCPCode(server, code, mcpserver.LocalClientID, mcpserver.CursorRedirectURIs[0])
	require.Equal(t, http.StatusOK, res.Code)
	var token struct {
		AccessToken string `json:"access_token"`
		Scope       string `json:"scope"`
	}
	require.NoError(t, json.Unmarshal(res.Body.Bytes(), &token))
	require.Equal(t, scopes, token.Scope)
	claims, err := mcpserver.ParseAccessToken(server.jwt, token.AccessToken, "http://localhost:8000/mcp")
	require.NoError(t, err)
	require.Equal(t, strings.Fields(scopes), claims.Scopes)
}

func TestMCPAuthorizeEnforcesSelectedOrganizationSSO(t *testing.T) {
	r := support.Setup(t)
	server, _, _ := setupTestServer(r, t)
	server.sso = sso.New(sso.Config{})
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	member := support.CreateUser(t, r, orgID)
	require.False(t, member.IsOwner)
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureFactories))
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureSuperPlaneMCPServer))
	factory, err := models.CreateFactory(db, orgID, "Consent fixture", "", "CNS")
	require.NoError(t, err)
	otherOrg, err := models.CreateOrganization(support.RandomName("org"), "Other")
	require.NoError(t, err)
	otherMember, err := models.CreateUser(otherOrg.ID, *member.AccountID, member.Name, *member.Email)
	require.NoError(t, err)

	createConnection := func(user *models.User) uuid.UUID {
		connection := &models.SSOConnection{
			OrganizationID: user.OrganizationID, Protocol: models.SSOProtocolOIDC,
			Preset: models.SSOPresetGeneric, DisplayName: "Test SSO", Status: models.SSOStatusActive,
			Enforcement: models.SSOEnforcementRequired, AllowOwnerBypass: false,
			DefaultRole: models.RoleOrgOperator, MaxSessionAgeSeconds: models.SSODefaultSessionAge,
			Config: datatypes.JSON(`{}`),
		}
		require.NoError(t, connection.Save(db))
		subject := user.ID.String()
		require.NoError(t, db.Create(&models.SSOIdentity{
			ConnectionID: connection.ID, OrganizationID: user.OrganizationID, AccountID: *user.AccountID,
			UserID: &user.ID, Subject: &subject, Email: *user.Email, Active: true, ProvisionedBy: models.SSOProvisionedByJIT,
		}).Error)
		return connection.ID
	}
	connectionID := createConnection(member)
	otherConnectionID := createConnection(otherMember)
	redirectURI := mcpserver.CursorRedirectURIs[0]
	consent, err := mcpserver.MintConsentToken(server.jwt, mcpserver.ConsentClaims{
		ClientID: mcpserver.LocalClientID, RedirectURI: redirectURI, Resource: "http://localhost:8000/mcp",
		CodeChallenge: mcp.S256Challenge(mcpTestPKCEVerifier), CodeChallengeMethod: "S256", ResponseType: "code",
		RequestedScopes: []string{"work_orders:read"}, ReviewedOrgID: orgID.String(), ReviewedScopes: []string{"work_orders:read"},
		ReviewedMembershipID: member.ID.String(),
	})
	require.NoError(t, err)
	form := url.Values{
		"consent": {consent}, "organization_id": {orgID.String()},
		"workspaces_for": {orgID.String()}, "factory_id": {factory.ID.String()},
	}

	for _, tc := range []struct {
		name         string
		connectionID uuid.UUID
		allowed      bool
	}{
		{name: "requires SSO for a non-SSO session"},
		{name: "requires SSO for a session from another organization", connectionID: otherConnectionID},
		{name: "accepts SSO for the selected organization", connectionID: connectionID, allowed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			claims := map[string]string{}
			if tc.connectionID != uuid.Nil {
				claims[authentication.SSOSessionClaim] = authentication.MergeSSOSession("", authentication.SSOSession{ConnectionID: tc.connectionID, AuthUnix: now.Unix()})
			}
			account, err := models.FindActiveAccount(db, *member.AccountID)
			require.NoError(t, err)
			token, err := authentication.GenerateAccountToken(server.jwt, account, now, time.Hour, claims)
			require.NoError(t, err)
			req := mcpRequest(http.MethodPost, "/oauth/authorize", form.Encode())
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("X-Organization-ID", otherOrg.ID.String())
			req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
			res := httptest.NewRecorder()
			server.Router.ServeHTTP(res, req)

			if !tc.allowed {
				assert.Equal(t, http.StatusUnauthorized, res.Code)
				assert.Equal(t, "/auth/sso/"+connectionID.String()+"/start", res.Header().Get("X-SuperPlane-SSO-Start"))
				assert.Contains(t, res.Body.String(), "try again")
				assert.Empty(t, res.Header().Get("Location"))
				var count int64
				require.NoError(t, db.Model(&models.MCPOAuthCode{}).
					Where("client_id = ? AND organization_id = ? AND user_id = ?", mcpserver.LocalClientID, orgID, member.ID).
					Count(&count).Error)
				assert.Zero(t, count)
				return
			}
			require.Equal(t, http.StatusFound, res.Code, res.Body.String())
			location, err := url.Parse(res.Header().Get("Location"))
			require.NoError(t, err)
			require.NotEmpty(t, location.Query().Get("code"))
			location.RawQuery = ""
			assert.Equal(t, redirectURI, location.String())
		})
	}
}

func TestMCPAuthorizeConsentDoesNotShowCodexMetadataURL(t *testing.T) {
	r := support.Setup(t)
	server, _, token := setupTestServer(r, t)
	const codexID = "https://chatgpt.com/oauth/codex/example/client.json"
	_, err := models.CreateMCPOAuthClient(database.DB(t.Context()), codexID, codexID, []string{mcpserver.CursorRedirectURIs[0]})
	require.NoError(t, err)

	query := url.Values{}
	query.Set("client_id", codexID)
	query.Set("redirect_uri", mcpserver.CursorRedirectURIs[0])
	query.Set("response_type", "code")
	query.Set("code_challenge", mcp.S256Challenge(mcpTestPKCEVerifier))
	query.Set("code_challenge_method", "S256")
	query.Set("state", "state-1")
	authReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?"+query.Encode(), nil)
	authReq.Host = "localhost:8000"
	authReq.AddCookie(&http.Cookie{Name: "account_token", Value: token})
	authRec := httptest.NewRecorder()
	server.Router.ServeHTTP(authRec, authReq)
	require.Equal(t, http.StatusOK, authRec.Code)
	body := authRec.Body.String()
	assert.Contains(t, body, "Choose the organization, then the workspaces Codex can use")
	assert.NotContains(t, body, "Choose the organization, then the workspaces "+codexID)
}

func exchangeMCPCode(server *Server, code, clientID, redirectURI string) *httptest.ResponseRecorder {
	values := mcpCodeExchangeForm(code, clientID, redirectURI)
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(values.Encode()))
	req.Host = "localhost:8000"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	return rec
}

func mcpCodeExchangeForm(code, clientID, redirectURI string) url.Values {
	values := url.Values{}
	values.Set("grant_type", "authorization_code")
	values.Set("code", code)
	values.Set("code_verifier", mcpTestPKCEVerifier)
	values.Set("client_id", clientID)
	values.Set("redirect_uri", redirectURI)
	values.Set("resource", "http://localhost:8000/mcp")
	return values
}

func mcpConsentToken(t *testing.T, page string) string {
	t.Helper()
	const marker = `name="consent" value="`
	start := strings.Index(page, marker)
	require.NotEqual(t, -1, start)
	rest := page[start+len(marker):]
	end := strings.Index(rest, `"`)
	require.NotEqual(t, -1, end)
	token := rest[:end]
	require.NotEmpty(t, token)
	return token
}

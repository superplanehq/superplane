package public

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/ee/sso"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/mcp"
	"github.com/superplanehq/superplane/pkg/mcpserver"
	"github.com/superplanehq/superplane/pkg/models"
	factorypb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

const mcpTestPKCEVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"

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

func TestMCPProtectedResourceMetadataOnResourcePath(t *testing.T) {
	_, server, _ := mcpEnabledServer(t)
	req := mcpRequest(http.MethodGet, "/.well-known/oauth-protected-resource/mcp", "")
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "http://localhost:8000/mcp", body["resource"])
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

func TestMCPEphemeralLoopbackAuthorizeAndExchange(t *testing.T) {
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
	require.Contains(t, authRec.Body.String(), `name="workspace_scope" value="specific" checked`)
	require.Contains(t, authRec.Body.String(), "All current and future workspaces")
	require.Contains(t, authRec.Body.String(), "includes new workspaces in this organization")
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

	form.Set("factory_id", factory.ID.String())
	form.Set("scope", "work_orders:create work_orders:update")
	postRec := submitConsent()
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
	form := url.Values{"consent": {mcpConsentToken(t, initial.Body.String())}, "organization_id": {first.OrganizationID.String()}}
	review := submitMCPAuthorization(server, token, http.MethodPost, form)
	require.Equal(t, http.StatusOK, review.Code)
	assert.Contains(t, review.Body.String(), "Create tasks")
	assert.Contains(t, review.Body.String(), "Update task assignments")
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

func TestMCPOngoingWorkspaceAccess(t *testing.T) {
	r := support.Setup(t)
	server, account, session := setupTestServer(r, t)
	db := database.DB(t.Context())
	org, err := models.CreateOrganization(support.RandomName("org"), "Ongoing access")
	require.NoError(t, err)
	for _, orgID := range []uuid.UUID{org.ID, r.Organization.ID} {
		require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureFactories))
		require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureSuperPlaneMCPServer))
	}
	member, err := models.CreateUser(org.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	role := &authorization.RoleDefinition{
		Name: "mcp-workspace-reader", DisplayName: "Workspace reader", DomainType: models.DomainTypeOrganization,
		Permissions: []*authorization.Permission{{Resource: "work_orders", Action: "read"}, {Resource: "factories", Action: "read"}},
	}
	require.NoError(t, r.AuthService.CreateCustomRole(org.ID.String(), role))
	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), role.Name, org.ID.String(), models.DomainTypeOrganization))
	outside, err := models.CreateFactory(db, r.Organization.ID, "Outside", "", "OUT")
	require.NoError(t, err)

	initial := submitMCPAuthorization(server, session, http.MethodGet, mcpAuthorizationQuery())
	require.Equal(t, http.StatusOK, initial.Code)
	form := url.Values{"consent": {mcpConsentToken(t, initial.Body.String())}, "organization_id": {r.Organization.ID.String()}}
	review := submitMCPAuthorization(server, session, http.MethodPost, form)
	require.Equal(t, http.StatusOK, review.Code)
	form.Set("consent", mcpConsentToken(t, review.Body.String()))
	form.Set("organization_id", org.ID.String())
	form.Set("workspaces_for", org.ID.String())
	form.Set("workspace_scope", "all")
	changed := submitMCPAuthorization(server, session, http.MethodPost, form)
	require.Equal(t, http.StatusOK, changed.Code)
	require.Empty(t, changed.Header().Get("Location"))
	require.Contains(t, changed.Body.String(), `name="workspace_scope" value="specific" checked`)
	require.Contains(t, changed.Body.String(), "All current and future workspaces")
	form.Set("consent", mcpConsentToken(t, changed.Body.String()))
	approve := func() string {
		res := submitMCPAuthorization(server, session, http.MethodPost, form)
		require.Equal(t, http.StatusFound, res.Code, res.Body.String())
		location, err := url.Parse(res.Header().Get("Location"))
		require.NoError(t, err)
		code := location.Query().Get("code")
		require.NotEmpty(t, code)
		return code
	}
	exchange := func(code string) *httptest.ResponseRecorder {
		return exchangeMCPCode(server, code, mcpserver.LocalClientID, mcpserver.CursorRedirectURIs[0])
	}
	refresh := func(token string) *httptest.ResponseRecorder {
		req := mcpRequest(http.MethodPost, "/oauth/token", url.Values{
			"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {mcpserver.LocalClientID},
		}.Encode())
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res := httptest.NewRecorder()
		server.Router.ServeHTTP(res, req)
		return res
	}
	readTokens := func(res *httptest.ResponseRecorder) (string, string) {
		require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		var tokens struct {
			Access  string `json:"access_token"`
			Refresh string `json:"refresh_token"`
		}
		require.NoError(t, json.Unmarshal(res.Body.Bytes(), &tokens))
		require.NotEmpty(t, tokens.Access)
		require.NotEmpty(t, tokens.Refresh)
		return tokens.Access, tokens.Refresh
	}
	call := func(token, tool, workspace string) *httptest.ResponseRecorder {
		args := map[string]string{}
		if workspace != "" {
			args["workspace"] = workspace
		}
		body, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args},
		})
		require.NoError(t, err)
		req := mcpRequest(http.MethodPost, "/mcp", string(body))
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		server.Router.ServeHTTP(res, req)
		return res
	}
	toolText := func(res *httptest.ResponseRecorder, wantError bool) string {
		require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		var payload struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		require.NoError(t, json.Unmarshal(res.Body.Bytes(), &payload))
		require.Len(t, payload.Result.Content, 1, res.Body.String())
		require.Equal(t, wantError, payload.Result.IsError, res.Body.String())
		return payload.Result.Content[0].Text
	}

	access, firstRefresh := readTokens(exchange(approve()))
	assert.JSONEq(t, `{"workspaces":[]}`, toolText(call(access, "list_workspaces", ""), false))
	rotatedAccess, rotatedRefresh := readTokens(refresh(firstRefresh))
	first, err := models.CreateFactory(db, org.ID, "First", "", "FST")
	require.NoError(t, err)
	toolText(call(access, "list_tasks", ""), false)
	form.Set("workspace_scope", "specific")
	form.Set("factory_id", first.ID.String())
	fixedAccess, _ := readTokens(exchange(approve()))
	form.Set("workspace_scope", "all")
	form.Del("factory_id")
	pending := approve()
	later, err := models.CreateFactory(db, org.ID, "Later", "", "LTR")
	require.NoError(t, err)
	order, err := later.CreateWorkOrder(db, "Task in a later workspace", "", &member.ID, nil, nil)
	require.NoError(t, err)
	for _, token := range []string{access, rotatedAccess} {
		discovery := toolText(call(token, "list_workspaces", ""), false)
		assert.Contains(t, discovery, later.ID.String())
		assert.NotContains(t, discovery, outside.ID.String())
		assert.Contains(t, toolText(call(token, "list_tasks", later.ID.String()), false), order.ID.String())
	}
	assert.Contains(t, toolText(call(access, "list_tasks", ""), true), "Pass workspace")
	assert.Equal(t, "Not found", toolText(call(access, "list_tasks", outside.ID.String()), true))
	assert.Equal(t, "Not found", toolText(call(fixedAccess, "list_tasks", later.ID.String()), true))
	assert.NotContains(t, toolText(call(fixedAccess, "list_workspaces", ""), false), later.ID.String())

	role.Permissions = role.Permissions[:1] // Retain task read, remove workspace read.
	require.NoError(t, r.AuthService.UpdateCustomRole(org.ID.String(), role))
	assert.Equal(t, "Not found", toolText(call(access, "list_workspaces", ""), true))
	assert.Equal(t, "Not found", toolText(call(access, "list_tasks", later.ID.String()), true))
	toolText(call(fixedAccess, "list_tasks", first.ID.String()), false)
	role.Permissions = []*authorization.Permission{{Resource: "factories", Action: "read"}}
	require.NoError(t, r.AuthService.UpdateCustomRole(org.ID.String(), role))
	assert.Equal(t, "Not found", toolText(call(access, "list_tasks", later.ID.String()), true))
	role.Permissions = append(role.Permissions, &authorization.Permission{Resource: "work_orders", Action: "read"})
	require.NoError(t, r.AuthService.UpdateCustomRole(org.ID.String(), role))
	toolText(call(access, "list_tasks", later.ID.String()), false)

	listed, err := factoryactions.ListFactoryMCPClients(t.Context(), org.ID.String(), &factorypb.ListFactoryMCPClientsRequest{FactoryId: later.ID.String()})
	require.NoError(t, err)
	require.Len(t, listed.GetClients(), 1)
	require.True(t, listed.GetClients()[0].GetAllWorkspaces())
	deleted, err := models.CreateFactory(db, org.ID, "Deleted", "", "DEL")
	require.NoError(t, err)
	toolText(call(access, "list_tasks", deleted.ID.String()), false)
	require.NoError(t, deleted.SoftDelete(db))
	assert.NotContains(t, toolText(call(access, "list_workspaces", ""), false), deleted.ID.String())
	assert.Equal(t, "Not found", toolText(call(access, "list_tasks", deleted.ID.String()), true))

	_, err = factoryactions.RevokeFactoryMCPClient(t.Context(), org.ID.String(), &factorypb.RevokeFactoryMCPClientRequest{
		FactoryId: later.ID.String(), ClientId: listed.GetClients()[0].GetId(),
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, call(access, "list_workspaces", "").Code)
	assert.Equal(t, http.StatusUnauthorized, call(rotatedAccess, "list_workspaces", "").Code)
	for _, res := range []*httptest.ResponseRecorder{refresh(rotatedRefresh), exchange(pending)} {
		assert.Equal(t, http.StatusBadRequest, res.Code)
		assert.Contains(t, res.Body.String(), "invalid_grant")
	}
	toolText(call(fixedAccess, "list_tasks", first.ID.String()), false)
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
				claims[authentication.SSOSessionClaim] = authentication.MergeSSOSession("", tc.connectionID, now.Unix())
			}
			token, err := authentication.GenerateAccountToken(server.jwt, member.AccountID.String(), now, time.Hour, claims)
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
	values := url.Values{}
	values.Set("grant_type", "authorization_code")
	values.Set("code", code)
	values.Set("code_verifier", mcpTestPKCEVerifier)
	values.Set("client_id", clientID)
	values.Set("redirect_uri", redirectURI)
	values.Set("resource", "http://localhost:8000/mcp")
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(values.Encode()))
	req.Host = "localhost:8000"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	return rec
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

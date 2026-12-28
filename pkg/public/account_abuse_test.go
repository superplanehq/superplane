package public

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/test/support"
)

func TestDistinctFailuresRestrictAcrossReplicas(t *testing.T) {
	t.Setenv("ACCOUNT_ABUSE_RULES", "{}")
	resources := support.Setup(t)
	first, _, cookie := setupTestServer(resources, t)
	second, _, _ := setupTestServer(resources, t)
	db := database.DB(t.Context())
	token := models.NewUserAPIToken(resources.User, "test", crypto.HashToken("personal"))
	require.NoError(t, models.CreateUserAPIToken(db, token))
	for i := 0; i < 305; i++ {
		req := requestParams{method: "GET", path: fmt.Sprintf("/api/v1/unknown/%d", i), authCookie: cookie}
		if i%2 == 1 {
			req.authCookie = ""
			req.authToken = "personal"
		}
		response := execRequest([]*Server{first, second}[i%2], req)
		if i < 50 {
			require.Equal(t, http.StatusNotFound, response.Code)
			continue
		}
		require.Equal(t, http.StatusTooManyRequests, response.Code)
		if i == 50 {
			delay, err := strconv.Atoi(response.Header().Get("Retry-After"))
			require.NoError(t, err)
			require.InDelta(t, 3600, delay, 5)
		}
	}
	require.Equal(t, http.StatusNotFound, execRequest(first, requestParams{method: "GET", path: "/api/v1/unknown"}).Code)
}

func TestAccountAbuseDistinguishesGatewayRoutesFromResources(t *testing.T) {
	r := support.Setup(t)
	rules, err := models.ParseAccountAbuseRules(`{"failedEndpoints":2}`)
	require.NoError(t, err)
	gateway := runtime.NewServeMux(runtime.WithRoutingErrorHandler(middleware.GatewayRoutingError))
	require.NoError(t, gateway.HandlePath("GET", "/items/{id}", func(w http.ResponseWriter, req *http.Request, _ map[string]string) {
		http.NotFound(w, req)
	}))
	handler := middleware.AccountAbuse(nil, rules)(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if middleware.AdmitAccount(w, req, r.Account.ID) {
			gateway.ServeHTTP(w, req)
		}
	}))
	get := func(path string) int {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		return res.Code
	}
	require.Equal(t, 404, get("/items/a"))
	require.Equal(t, 404, get("/items/b"))
	require.Equal(t, 404, get("/items/a/unknown"))
	require.Equal(t, 404, get("/items/b/unknown"))
	require.Equal(t, 429, get("/items/c"))
}

func TestAccountAbuseSignals(t *testing.T) {
	t.Setenv("ACCOUNT_ABUSE_RULES", `{"adminAttempts":2,"failedEndpoints":3}`)
	server, account, cookie := setupTestServer(support.Setup(t), t)
	get := func(path string) int {
		return execRequest(server, requestParams{method: "GET", path: path, authCookie: cookie}).Code
	}
	for i := 0; i < 4; i++ {
		require.Equal(t, 404, get(fmt.Sprintf("/api/missing?q=%d", i)))
	}
	require.Equal(t, 404, get("/admin/api/accounts"))
	require.Equal(t, 404, get("/admin/api/accounts"))
	require.Equal(t, 200, get("/account"))
	require.Equal(t, 404, get("/api/second"))
	require.Equal(t, 404, get("/api/third"))
	require.Equal(t, 403, execRequest(server, requestParams{method: "POST", path: "/organizations", body: []byte(`{"name":"denied"}`), authCookie: cookie}).Code)
	current, err := models.FindAccountByID(account.ID.String())
	require.NoError(t, err)
	require.True(t, current.IsBlocked())
}

func TestBrowserAbuseIgnoresMissingResourcesOnKnownRoutes(t *testing.T) {
	t.Setenv("ACCOUNT_ABUSE_RULES", `{"failedEndpoints":2}`)
	server, _, cookie := setupAdminTestServer(t)
	for range 3 {
		path := "/admin/api/organizations/" + uuid.NewString()
		require.Equal(t, 404, execRequest(server, requestParams{method: "GET", path: path, authCookie: cookie}).Code)
	}
	require.Equal(t, 200, execRequest(server, requestParams{method: "GET", path: "/account", authCookie: cookie}).Code)
}

func TestBrowserAbuseClassifiesGatewayPathsWithoutAnOrganization(t *testing.T) {
	t.Setenv("ACCOUNT_ABUSE_RULES", `{"failedEndpoints":2}`)
	r := support.Setup(t)
	server, _, cookie := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	get := func(path string) int {
		return execRequest(server, requestParams{method: "GET", path: path, authCookie: cookie}).Code
	}
	for range 3 {
		require.Equal(t, http.StatusNotFound, get("/api/v1/canvases/"+uuid.NewString()))
	}
	require.Equal(t, http.StatusOK, get("/account"))
	for _, path := range []string{"/api/v1/canvases/example/missing-one", "/api/v1/canvases/example/missing-two"} {
		require.Equal(t, http.StatusNotFound, get(path))
	}
	require.Equal(t, http.StatusTooManyRequests, get("/account"))
}

func TestAccountAbuseAllowsBulkAPIAndBrowserTraffic(t *testing.T) {
	// Deployments may still supply the retired volume settings during upgrades.
	t.Setenv("ACCOUNT_ABUSE_RULES", `{"requests":1,"throttleSeconds":300,"failedEndpoints":2}`)
	r := support.Setup(t)
	server, _, cookie := setupTestServer(r, t)
	db := database.DB(t.Context())
	token := models.NewUserAPIToken(r.User, "cli", crypto.HashToken("personal"))
	require.NoError(t, models.CreateUserAPIToken(db, token))
	require.NoError(t, models.PromoteToInstallationAdmin(r.Account.ID.String()))

	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE", "GET"} {
		req := requestParams{method: method, path: "/api/v1/unknown", authToken: "personal"}
		require.Equal(t, http.StatusNotFound, execRequest(server, req).Code)
		require.Equal(t, http.StatusOK, execRequest(server, requestParams{method: "GET", path: "/account", authCookie: cookie}).Code)
	}
	// Missing objects on a known route must not count as distinct endpoints.
	for range 3 {
		req := requestParams{method: "GET", path: "/admin/api/organizations/" + uuid.NewString(), authToken: "personal"}
		require.Equal(t, http.StatusNotFound, execRequest(server, req).Code)
	}
	var count int64
	require.NoError(t, db.Model(&models.AccountAbuseEvent{}).Where("account_id = ?", r.Account.ID).Count(&count).Error)
	require.Zero(t, count)
}

func TestAccountBlockRevokesOAuth(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	expires := time.Now().Add(time.Hour)
	require.NoError(t, models.CreateMCPOAuthCode(db, &models.MCPOAuthCode{UserID: r.User, OrganizationID: r.Organization.ID, FactoryID: factory.ID, CodeHash: "code", ExpiresAt: expires}))
	require.NoError(t, models.CreateMCPOAuthRefreshToken(db, &models.MCPOAuthRefreshToken{UserID: r.User, OrganizationID: r.Organization.ID, FactoryID: factory.ID, TokenHash: "refresh", ExpiresAt: expires}))
	now := time.Now()
	require.NoError(t, r.Account.Block(db, now))
	require.NoError(t, r.Account.Unblock(db))
	require.False(t, r.Account.IsSessionFresh(now.Unix()))
	_, err = models.FindMCPOAuthCode(db, "code", now)
	require.ErrorIs(t, err, models.ErrMCPOAuthCodeNotFound)
	_, err = models.FindMCPOAuthRefreshToken(db, "refresh", now)
	require.ErrorIs(t, err, models.ErrMCPOAuthRefreshNotFound)
}

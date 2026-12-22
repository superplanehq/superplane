package public

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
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

func TestThrottleOnlyWritesFromOneCredential(t *testing.T) {
	t.Setenv("ACCOUNT_ABUSE_RULES", `{"requests":2,"adminAttempts":1}`)
	r := support.Setup(t)
	first, _, cookie := setupTestServer(r, t)
	second, _, _ := setupTestServer(r, t)
	db := database.DB(t.Context())
	for _, key := range []string{"first", "second"} {
		token := models.NewUserAPIToken(r.User, key, crypto.HashToken(key))
		require.NoError(t, models.CreateUserAPIToken(db, token))
	}
	const path = "/api/v1/unknown"
	for range 4 {
		require.Equal(t, 200, execRequest(first, requestParams{method: "GET", path: "/account", authCookie: cookie}).Code)
		require.Equal(t, 404, execRequest(first, requestParams{method: "POST", path: path, authCookie: cookie}).Code)
		require.Equal(t, 404, execRequest(second, requestParams{method: "GET", path: path, authToken: "first"}).Code)
	}
	for _, method := range []string{"POST", "PUT"} {
		require.Equal(t, 404, execRequest(first, requestParams{method: method, path: path, authToken: "first"}).Code)
	}
	for _, method := range []string{"PATCH", "DELETE"} {
		response := execRequest(second, requestParams{method: method, path: path, authToken: "first"})
		require.Equal(t, 429, response.Code)
		delay, err := strconv.Atoi(response.Header().Get("Retry-After"))
		require.NoError(t, err)
		require.InDelta(t, 300, delay, 5)
	}
	require.Equal(t, 404, execRequest(first, requestParams{method: "GET", path: path, authToken: "first"}).Code)
	require.Equal(t, 404, execRequest(first, requestParams{method: "POST", path: path, authToken: "second"}).Code)
	require.Equal(t, 404, execRequest(first, requestParams{method: "POST", path: path, authCookie: cookie}).Code)
	// A volume limit cannot combine with a denied admin request to suspend the account.
	require.Equal(t, 404, execRequest(first, requestParams{method: "GET", path: "/admin/api/accounts", authCookie: cookie}).Code)
	require.Equal(t, 200, execRequest(first, requestParams{method: "GET", path: "/account", authCookie: cookie}).Code)
	var events []models.AccountAbuseEvent
	require.NoError(t, db.Where("account_id = ? AND action = ?", r.Account.ID, "throttle").Find(&events).Error)
	require.Len(t, events, 1)
	require.Contains(t, events[0].Evidence, "3 write requests")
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

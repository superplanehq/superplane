package public

import (
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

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

func TestThrottleBeforeRequestRuns(t *testing.T) {
	t.Setenv("ACCOUNT_ABUSE_RULES", `{"requests":2}`)
	server, _, cookie := setupTestServer(support.Setup(t), t)
	for _, status := range []int{200, 200, 429} {
		response := execRequest(server, requestParams{method: "GET", path: "/account", authCookie: cookie})
		require.Equal(t, status, response.Code)
		if status == 429 {
			delay, err := strconv.Atoi(response.Header().Get("Retry-After"))
			require.NoError(t, err)
			require.InDelta(t, 300, delay, 5)
		}
	}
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

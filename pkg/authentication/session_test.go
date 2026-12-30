package authentication

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	jwtLib "github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
)

func TestAccountSessionTTL(t *testing.T) {
	t.Run("defaults to 24 hours", func(t *testing.T) {
		ResetAccountSessionTTLForTests()
		t.Cleanup(ResetAccountSessionTTLForTests)

		assert.Equal(t, 24*time.Hour, AccountSessionTTL())
	})

	t.Run("reads ACCOUNT_SESSION_TTL from environment", func(t *testing.T) {
		ResetAccountSessionTTLForTests()
		t.Cleanup(ResetAccountSessionTTLForTests)
		t.Setenv("ACCOUNT_SESSION_TTL", "48h")

		assert.Equal(t, 48*time.Hour, AccountSessionTTL())
	})
}

func TestAccountSessionMaxAge(t *testing.T) {
	t.Run("defaults to 7 days", func(t *testing.T) {
		ResetAccountSessionTTLForTests()
		t.Cleanup(ResetAccountSessionTTLForTests)

		assert.Equal(t, 7*24*time.Hour, AccountSessionMaxAge())
	})

	t.Run("reads ACCOUNT_SESSION_MAX_AGE from environment", func(t *testing.T) {
		ResetAccountSessionTTLForTests()
		t.Cleanup(ResetAccountSessionTTLForTests)
		t.Setenv("ACCOUNT_SESSION_MAX_AGE", "168h")

		assert.Equal(t, 168*time.Hour, AccountSessionMaxAge())
	})
}

func mintAccountToken(t *testing.T, signer *jwt.Signer, account *models.Account, issuedAt time.Time, sessionStart time.Time, ttl time.Duration) string {
	t.Helper()

	token := jwtLib.NewWithClaims(jwtLib.SigningMethodHS256, jwtLib.MapClaims{
		"sub":                account.ID.String(),
		passwordVersionClaim: account.PasswordVersion(),
		"iat":                issuedAt.Unix(),
		"nbf":                issuedAt.Unix(),
		"exp":                issuedAt.Add(ttl).Unix(),
		sessionStartClaim:    fmt.Sprintf("%d", sessionStart.Unix()),
	})

	tokenString, err := token.SignedString([]byte(signer.Secret))
	require.NoError(t, err)

	return tokenString
}

func TestMaybeRefreshAccountSession(t *testing.T) {
	changed := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Microsecond)
	account := &models.Account{ID: uuid.New(), PasswordChangedAt: &changed}
	signer := jwt.NewSigner("test-secret")

	t.Run("refreshes on activity when token is older than one minute", func(t *testing.T) {
		ResetAccountSessionTTLForTests()
		t.Cleanup(ResetAccountSessionTTLForTests)

		issuedAt := time.Now().Add(-2 * time.Minute)
		oldToken := mintAccountToken(t, signer, account, issuedAt, issuedAt, 20*time.Hour)

		req := httptest.NewRequest(http.MethodGet, "/account", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: oldToken})
		res := httptest.NewRecorder()

		MaybeRefreshAccountSession(res, req, signer)

		cookies := res.Result().Cookies()
		require.Len(t, cookies, 1)
		assert.NotEqual(t, oldToken, cookies[0].Value)
		assert.Equal(t, int(24*time.Hour.Seconds()), cookies[0].MaxAge)

		newClaims, err := signer.ValidateAndGetClaims(cookies[0].Value)
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprintf("%d", issuedAt.Unix()), newClaims[sessionStartClaim])
		assert.Greater(t, newClaims["exp"].(float64), mustClaims(t, signer, oldToken)["exp"].(float64))
	})

	t.Run("does not refresh a token that was just issued", func(t *testing.T) {
		ResetAccountSessionTTLForTests()
		t.Cleanup(ResetAccountSessionTTLForTests)

		token, err := GenerateAccountToken(signer, account, time.Now(), 24*time.Hour)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodGet, "/account", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		res := httptest.NewRecorder()

		MaybeRefreshAccountSession(res, req, signer)

		assert.Empty(t, res.Result().Cookies())
	})

	t.Run("extends session for daily morning usage pattern", func(t *testing.T) {
		ResetAccountSessionTTLForTests()
		t.Cleanup(ResetAccountSessionTTLForTests)

		sessionStart := time.Now().Add(-24*time.Hour + time.Minute)
		issuedAt := sessionStart
		oldToken := mintAccountToken(t, signer, account, issuedAt, sessionStart, 24*time.Hour)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/canvases", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: oldToken})
		res := httptest.NewRecorder()

		MaybeRefreshAccountSession(res, req, signer)

		cookies := res.Result().Cookies()
		require.Len(t, cookies, 1)

		newClaims, err := signer.ValidateAndGetClaims(cookies[0].Value)
		require.NoError(t, err)

		exp, ok := newClaims["exp"].(float64)
		require.True(t, ok)
		assert.Greater(t, int64(exp)-time.Now().Unix(), int64(23*time.Hour.Seconds()))
	})

	t.Run("keeps SSO proof, session ID, and password version on refresh", func(t *testing.T) {
		ResetAccountSessionTTLForTests()
		t.Cleanup(ResetAccountSessionTTLForTests)

		issuedAt := time.Now().Add(-2 * time.Minute)
		ssoClaim := "11111111-1111-4111-8111-111111111111:" + fmt.Sprintf("%d", issuedAt.Unix())
		sid := uuid.NewString()
		token := jwtLib.NewWithClaims(jwtLib.SigningMethodHS256, jwtLib.MapClaims{
			"sub":                account.ID.String(),
			passwordVersionClaim: account.PasswordVersion(),
			"iat":                issuedAt.Unix(),
			"nbf":                issuedAt.Unix(),
			"exp":                issuedAt.Add(20 * time.Hour).Unix(),
			sessionStartClaim:    fmt.Sprintf("%d", issuedAt.Unix()),
			SSOSessionClaim:      ssoClaim,
			sessionIDClaim:       sid,
		})
		signed, err := token.SignedString([]byte(signer.Secret))
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodGet, "/account", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: signed})
		res := httptest.NewRecorder()
		MaybeRefreshAccountSession(res, req, signer)

		cookies := res.Result().Cookies()
		require.Len(t, cookies, 1)
		claims, err := signer.ValidateAndGetClaims(cookies[0].Value)
		require.NoError(t, err)
		assert.Equal(t, ssoClaim, claims[SSOSessionClaim])
		assert.Equal(t, sid, claims[sessionIDClaim])
		assert.Equal(t, account.PasswordVersion(), claims[passwordVersionClaim])
		assert.Equal(t, fmt.Sprintf("%d", issuedAt.Unix()), claims[sessionStartClaim])
	})

	t.Run("rejects tokens without ses claim", func(t *testing.T) {
		token, err := signer.GenerateWithClaims(time.Hour, map[string]string{
			"sub": account.ID.String(), passwordVersionClaim: account.PasswordVersion(),
		})
		require.NoError(t, err)

		assert.False(t, IsAccountSessionWithinMaxAge(mustClaims(t, signer, token)))
	})

	t.Run("does not refresh once absolute max age is reached", func(t *testing.T) {
		ResetAccountSessionTTLForTests()
		t.Cleanup(ResetAccountSessionTTLForTests)
		t.Setenv("ACCOUNT_SESSION_MAX_AGE", "48h")

		sessionStart := time.Now().Add(-49 * time.Hour)
		issuedAt := time.Now().Add(-2 * time.Minute)
		oldToken := mintAccountToken(t, signer, account, issuedAt, sessionStart, 24*time.Hour)

		req := httptest.NewRequest(http.MethodGet, "/account", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: oldToken})
		res := httptest.NewRecorder()

		MaybeRefreshAccountSession(res, req, signer)

		assert.Empty(t, res.Result().Cookies())
		assert.False(t, IsAccountSessionWithinMaxAge(mustClaims(t, signer, oldToken)))
	})
}

func mustClaims(t *testing.T, signer *jwt.Signer, token string) jwtLib.MapClaims {
	t.Helper()

	claims, err := signer.ValidateAndGetClaims(token)
	require.NoError(t, err)

	return claims
}

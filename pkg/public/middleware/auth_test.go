package middleware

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
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/supportsession"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestOrganizationAuthMiddleware_CookieAuthErrors(t *testing.T) {
	r := support.Setup(t)
	signer := jwt.NewSigner("test-secret")

	token, err := authentication.GenerateAccountToken(signer, r.Account, time.Now(), time.Hour)
	require.NoError(t, err)

	handler := OrganizationAuthMiddleware(signer)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	t.Run("missing account cookie returns unauthorized", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("x-organization-id", r.Organization.ID.String())

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusUnauthorized, res.Code)
	})

	t.Run("missing organization id returns not found", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusNotFound, res.Code)
	})

	t.Run("organization without matching user returns not found", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		req.Header.Set("x-organization-id", uuid.NewString())

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusNotFound, res.Code)
	})

	t.Run("valid cookie and organization reaches next handler", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		req.Header.Set("x-organization-id", r.Organization.ID.String())

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusNoContent, res.Code)
	})

	t.Run("organization slug in header resolves to the matching user", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		req.Header.Set("x-organization-id", r.Organization.Slug)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusNoContent, res.Code)
	})

	t.Run("unknown organization slug returns not found", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		req.Header.Set("x-organization-id", "does-not-exist-slug")

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusNotFound, res.Code)
	})

	t.Run("blocked account cookie returns contact-support message", func(t *testing.T) {
		require.NoError(t, r.Account.Block(database.Conn(), time.Now()))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		req.Header.Set("x-organization-id", r.Organization.ID.String())

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusForbidden, res.Code)
		assert.Contains(t, res.Body.String(), models.AccountBlockedMessage)
	})
}

func TestOrganizationAuthMiddleware_BearerAuth(t *testing.T) {
	r := support.Setup(t)
	signer := jwt.NewSigner("test-secret")

	handler := OrganizationAuthMiddleware(signer)(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		user, ok := GetUserFromContext(req.Context())
		require.True(t, ok)
		assert.Equal(t, r.User, user.ID)

		w.WriteHeader(http.StatusNoContent)
	}))

	t.Run("scoped token reaches next handler", func(t *testing.T) {
		token, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: r.User.String(),
			OrgID:   r.Organization.ID.String(),
			Purpose: "test-scope",
			Scopes:  []string{"canvases:read"},
		}, time.Minute)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+token)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusNoContent, res.Code)
	})

	t.Run("scoped token with wrong org returns unauthorized", func(t *testing.T) {
		token, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: r.User.String(),
			OrgID:   uuid.NewString(),
			Purpose: "test-scope",
			Scopes:  []string{"canvases:read"},
		}, time.Minute)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+token)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusUnauthorized, res.Code)
	})

	t.Run("existing api token still reaches next handler", func(t *testing.T) {
		rawToken, err := crypto.Base64String(32)
		require.NoError(t, err)
		require.NoError(t, r.UserModel.UpdateTokenHash(database.DB(t.Context()), crypto.HashToken(rawToken)))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+rawToken)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusNoContent, res.Code)
	})

	t.Run("scoped token issued before password change is rejected", func(t *testing.T) {
		token, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: r.User.String(),
			OrgID:   r.Organization.ID.String(),
			Purpose: "test-scope",
			Scopes:  []string{"canvases:read"},
		}, time.Minute)
		require.NoError(t, err)

		// Bump the account's password_changed_at to a moment after the
		// token was issued, simulating a password rotation.
		require.NoError(t, r.Account.MarkPasswordChangedInTransaction(database.Conn(), time.Now().Add(time.Minute)))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+token)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusUnauthorized, res.Code)
	})

	t.Run("scoped token for blocked account returns contact-support message", func(t *testing.T) {
		token, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: r.User.String(),
			OrgID:   r.Organization.ID.String(),
			Purpose: "test-scope",
			Scopes:  []string{"canvases:read"},
		}, time.Minute)
		require.NoError(t, err)
		require.NoError(t, r.Account.Block(database.Conn(), time.Now()))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+token)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusForbidden, res.Code)
		assert.Contains(t, res.Body.String(), models.AccountBlockedMessage)
	})

	t.Run("expired API key api token is rejected", func(t *testing.T) {
		rawToken, err := crypto.Base64String(32)
		require.NoError(t, err)
		expiredAt := time.Now().Add(-time.Minute)
		apiKey := &models.User{
			ID:              uuid.New(),
			OrganizationID:  r.Organization.ID,
			Name:            "expired-bot",
			Type:            models.UserTypeAPIKey,
			TokenHash:       crypto.HashToken(rawToken),
			APIKeyExpiresAt: &expiredAt,
			APIKeyCanvasIDs: datatypes.NewJSONSlice([]string{}),
		}
		require.NoError(t, database.Conn().Create(apiKey).Error)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+rawToken)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusUnauthorized, res.Code)
	})

	t.Run("personal token for blocked account is rejected", func(t *testing.T) {
		rawToken, err := crypto.Base64String(32)
		require.NoError(t, err)
		require.NoError(t, r.UserModel.UpdateTokenHash(database.DB(t.Context()), crypto.HashToken(rawToken)))
		require.NoError(t, r.Account.Block(database.Conn(), time.Now()))

		// Re-set hash after block cleared it so we exercise the blocked-account check.
		require.NoError(t, r.UserModel.UpdateTokenHash(database.DB(t.Context()), crypto.HashToken(rawToken)))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+rawToken)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusForbidden, res.Code)
		assert.Contains(t, res.Body.String(), models.AccountBlockedMessage)
	})
}

func TestOrganizationAuthMiddleware_RejectsCredentialsForDeletedOrganization(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	signer := jwt.NewSigner("test-secret")
	key, err := models.CreateAPIKey(db, r.Organization.ID, "Deletion test key", nil, r.User, nil, nil)
	require.NoError(t, err)
	keyToken, err := crypto.Base64String(32)
	require.NoError(t, err)
	require.NoError(t, key.UpdateTokenHash(db, crypto.HashToken(keyToken)))
	personalToken, err := crypto.Base64String(32)
	require.NoError(t, err)
	require.NoError(t, models.CreateUserAPIToken(db, models.NewUserAPIToken(r.User, "Deletion test token", crypto.HashToken(personalToken))))
	scopedToken, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: r.User.String(), OrgID: r.Organization.ID.String(), Purpose: "test-scope", Scopes: []string{"canvases:read"},
	}, time.Hour)
	require.NoError(t, err)

	// Bypass credential cleanup to represent an organization deleted before revocation was added.
	require.NoError(t, db.Delete(r.Organization).Error)

	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	for _, test := range []struct {
		name, token string
		handler     http.Handler
	}{
		{"legacy API key", keyToken, OrganizationAuthMiddleware(signer)(next)},
		{"named personal token", personalToken, OrganizationAuthMiddleware(signer)(next)},
		{"scoped token", scopedToken, OrganizationAuthMiddleware(signer)(next)},
		{"named personal token on admin routes", personalToken, AdminAuthMiddleware(signer, "")(next)},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("Authorization", "Bearer "+test.token)
			res := httptest.NewRecorder()
			test.handler.ServeHTTP(res, req)
			assert.Equal(t, http.StatusUnauthorized, res.Code)
		})
	}
	storedToken, err := models.FindUserAPITokenByHash(db, crypto.HashToken(personalToken))
	require.NoError(t, err)
	assert.Nil(t, storedToken.LastUsedAt)
}

func TestOrganizationAuthMiddleware_PersonalAPIToken(t *testing.T) {
	r := support.Setup(t)
	signer := jwt.NewSigner("test-secret")

	handler := OrganizationAuthMiddleware(signer)(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		user, ok := GetUserFromContext(req.Context())
		require.True(t, ok)
		assert.Equal(t, r.User, user.ID)

		w.WriteHeader(http.StatusNoContent)
	}))

	t.Run("valid personal token authenticates as the owning user", func(t *testing.T) {
		rawToken, err := crypto.Base64String(32)
		require.NoError(t, err)
		token := models.NewUserAPIToken(r.User, "CI token", crypto.HashToken(rawToken))
		require.NoError(t, models.CreateUserAPIToken(database.Conn(), token))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+rawToken)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusNoContent, res.Code)

		found, err := models.FindUserAPITokenByHash(database.Conn(), crypto.HashToken(rawToken))
		require.NoError(t, err)
		assert.NotNil(t, found.LastUsedAt, "last_used_at should advance on successful auth")
	})

	t.Run("revoked personal token is rejected", func(t *testing.T) {
		rawToken, err := crypto.Base64String(32)
		require.NoError(t, err)
		token := models.NewUserAPIToken(r.User, "Revoked token", crypto.HashToken(rawToken))
		require.NoError(t, models.CreateUserAPIToken(database.Conn(), token))
		require.NoError(t, token.HardDelete(database.Conn()))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+rawToken)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusUnauthorized, res.Code)
	})

	t.Run("revoking one personal token does not invalidate the others", func(t *testing.T) {
		rawA, err := crypto.Base64String(32)
		require.NoError(t, err)
		tokenA := models.NewUserAPIToken(r.User, "Token A", crypto.HashToken(rawA))
		require.NoError(t, models.CreateUserAPIToken(database.Conn(), tokenA))

		rawB, err := crypto.Base64String(32)
		require.NoError(t, err)
		tokenB := models.NewUserAPIToken(r.User, "Token B", crypto.HashToken(rawB))
		require.NoError(t, models.CreateUserAPIToken(database.Conn(), tokenB))

		require.NoError(t, tokenA.HardDelete(database.Conn()))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+rawB)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusNoContent, res.Code)
	})

	t.Run("blocking the account revokes the personal token", func(t *testing.T) {
		rawToken, err := crypto.Base64String(32)
		require.NoError(t, err)
		token := models.NewUserAPIToken(r.User, "Blocked account token", crypto.HashToken(rawToken))
		require.NoError(t, models.CreateUserAPIToken(database.Conn(), token))

		// Account.Block hard-deletes every personal token for the account,
		// so the token stops authenticating immediately.
		require.NoError(t, r.Account.Block(database.Conn(), time.Now()))

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+rawToken)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusUnauthorized, res.Code)
	})

	t.Run("personal token is rejected as a defense-in-depth check for a blocked account", func(t *testing.T) {
		// Simulate a row that somehow survived a block (defense in depth):
		// block the account directly, without going through Account.Block,
		// so the token row is not deleted, then confirm auth still rejects it.
		rawToken, err := crypto.Base64String(32)
		require.NoError(t, err)
		token := models.NewUserAPIToken(r.User, "Surviving token", crypto.HashToken(rawToken))
		require.NoError(t, models.CreateUserAPIToken(database.Conn(), token))

		now := time.Now()
		require.NoError(t, database.Conn().Model(&models.Account{}).
			Where("id = ?", r.Account.ID).
			Update("blocked_at", now).Error)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
		req.Header.Set("Authorization", "Bearer "+rawToken)

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusForbidden, res.Code)
		assert.Contains(t, res.Body.String(), models.AccountBlockedMessage)
	})
}

func TestOrganizationAuthMiddleware_APIKeyWithDeletedCreator(t *testing.T) {
	r := support.Setup(t)
	signer := jwt.NewSigner("test-secret")
	rawToken, err := crypto.Base64String(32)
	require.NoError(t, err)

	description := "key owned by a removed member"
	apiKey, err := models.CreateAPIKey(
		database.Conn(),
		r.Organization.ID,
		"removed-member-key",
		&description,
		r.User,
		nil,
		nil,
	)
	require.NoError(t, err)
	require.NoError(t, apiKey.UpdateTokenHash(database.DB(t.Context()), crypto.HashToken(rawToken)))
	require.NoError(t, r.UserModel.Delete())

	handler := OrganizationAuthMiddleware(signer)(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		user, ok := GetUserFromContext(req.Context())
		require.True(t, ok)
		assert.Equal(t, apiKey.ID, user.ID)
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
	req.Header.Set("Authorization", "Bearer "+rawToken)

	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)

	assert.Equal(t, http.StatusNoContent, res.Code)
}

func TestOrganizationAuthMiddleware_BlockedSupportSessionTargetFallsBackToAdmin(t *testing.T) {
	r := support.Setup(t)
	signer := jwt.NewSigner("test-secret")
	require.NoError(t, models.PromoteToInstallationAdmin(r.Account.ID.String()))

	targetAccount, err := models.CreateAccount("Blocked Target", "blocked-target@example.com")
	require.NoError(t, err)
	_, err = models.CreateUser(r.Organization.ID, targetAccount.ID, targetAccount.Email, targetAccount.Name)
	require.NoError(t, err)

	accountToken, err := authentication.GenerateAccountToken(signer, r.Account, time.Now(), time.Hour)
	require.NoError(t, err)
	supportSessionToken, err := supportsession.GenerateToken(signer, r.Account.ID.String(), targetAccount.ID.String())
	require.NoError(t, err)
	require.NoError(t, targetAccount.Block(database.Conn(), time.Now()))

	handler := OrganizationAuthMiddleware(signer)(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		user, ok := GetUserFromContext(req.Context())
		require.True(t, ok)
		assert.Equal(t, r.User, user.ID)
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
	req.AddCookie(&http.Cookie{Name: "account_token", Value: accountToken})
	req.AddCookie(&http.Cookie{Name: "support_session_token", Value: supportSessionToken})
	req.Header.Set("x-organization-id", r.Organization.ID.String())

	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)

	assert.Equal(t, http.StatusNoContent, res.Code)
	assertSupportSessionCookieCleared(t, res)
}

func TestAccountAuthMiddleware_BlockedSupportSessionTargetClearsCookie(t *testing.T) {
	r := support.Setup(t)
	signer := jwt.NewSigner("test-secret")
	require.NoError(t, models.PromoteToInstallationAdmin(r.Account.ID.String()))

	targetAccount, err := models.CreateAccount("Blocked Target", "blocked-account-target@example.com")
	require.NoError(t, err)

	accountToken, err := authentication.GenerateAccountToken(signer, r.Account, time.Now(), time.Hour)
	require.NoError(t, err)
	supportSessionToken, err := supportsession.GenerateToken(signer, r.Account.ID.String(), targetAccount.ID.String())
	require.NoError(t, err)
	require.NoError(t, targetAccount.Block(database.Conn(), time.Now()))

	handler := AccountAuthMiddleware(signer)(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		account, ok := GetEffectiveAccountFromContext(req.Context())
		require.True(t, ok)
		assert.Equal(t, r.Account.ID, account.ID)
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/account", nil)
	req.AddCookie(&http.Cookie{Name: "account_token", Value: accountToken})
	req.AddCookie(&http.Cookie{Name: "support_session_token", Value: supportSessionToken})

	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)

	assert.Equal(t, http.StatusNoContent, res.Code)
	assertSupportSessionCookieCleared(t, res)
}

func TestAccountAuthMiddleware_FreshnessCheck(t *testing.T) {
	r := support.Setup(t)
	signer := jwt.NewSigner("test-secret")

	handler := AccountAuthMiddleware(signer)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	t.Run("valid JWT beyond absolute session age is rejected", func(t *testing.T) {
		now := time.Now()
		token := mintTestAccountToken(t, signer, r.Account, now,
			now.Add(-authentication.AccountSessionMaxAge()-time.Hour), time.Hour)
		_, err := signer.ValidateAndGetClaims(token)
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodGet, "/account", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusUnauthorized, res.Code)
	})

	t.Run("token without ses claim is rejected", func(t *testing.T) {
		legacyToken, err := signer.GenerateWithClaims(time.Hour, map[string]string{
			"sub": r.Account.ID.String(), "password_version": r.Account.PasswordVersion(),
		})
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodGet, "/account", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: legacyToken})

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusUnauthorized, res.Code)
	})

	for _, test := range []struct {
		name    string
		version any
	}{
		{name: "missing"},
		{name: "wrong type", version: 1},
		{name: "malformed", version: "not-a-version"},
	} {
		t.Run("rejects a "+test.name+" password version", func(t *testing.T) {
			require.Nil(t, r.Account.PasswordChangedAt)
			now := time.Now()
			claims := testAccountClaims(r.Account, now, now, time.Hour)
			delete(claims, "password_version")
			if test.version != nil {
				claims["password_version"] = test.version
			}
			token, err := jwtLib.NewWithClaims(jwtLib.SigningMethodHS256, claims).SignedString([]byte(signer.Secret))
			require.NoError(t, err)
			_, err = signer.ValidateAndGetClaims(token)
			require.NoError(t, err)

			req := httptest.NewRequest(http.MethodGet, "/account", nil)
			req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)
			require.Equal(t, http.StatusUnauthorized, res.Code)
		})
	}

	t.Run("rotation invalidates a cookie issued in the same second", func(t *testing.T) {
		issued := time.Now().UTC().Truncate(time.Second).Add(-time.Second + 100*time.Microsecond)
		oldToken := mintTestAccountToken(t, signer, r.Account, issued, issued, time.Hour)
		req := httptest.NewRequest(http.MethodGet, "/account", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: oldToken})

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		require.Equal(t, http.StatusNoContent, res.Code)

		require.NoError(t, r.Account.MarkPasswordChangedInTransaction(database.Conn(), issued.Add(time.Microsecond)))
		res = httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusUnauthorized, res.Code)
	})

	t.Run("extra claims cannot override the version on a fresh cookie", func(t *testing.T) {
		freshToken, err := authentication.GenerateAccountToken(signer, r.Account, time.Now(), time.Hour, map[string]string{
			"password_version": "never",
		})
		require.NoError(t, err)

		req := httptest.NewRequest(http.MethodGet, "/account", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: freshToken})

		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)

		assert.Equal(t, http.StatusNoContent, res.Code)
	})

	t.Run("blocked account cookie is rejected with contact-support message", func(t *testing.T) {
		token, err := authentication.GenerateAccountToken(signer, r.Account, time.Now(), time.Hour)
		require.NoError(t, err)
		require.NoError(t, r.Account.Block(database.Conn(), time.Now()))

		for _, path := range []string{"/account", "/account/experimental-features", "/admin/api/accounts"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.AddCookie(&http.Cookie{Name: "account_token", Value: token})

			res := httptest.NewRecorder()
			handler.ServeHTTP(res, req)

			assert.Equal(t, http.StatusForbidden, res.Code, path)
			assert.Contains(t, res.Body.String(), models.AccountBlockedMessage, path)
		}
	})
}

func TestBrowserSessionRevocationSurvivesSuspensionExpiry(t *testing.T) {
	r := support.Setup(t)
	signer := jwt.NewSigner("test-secret")
	db := database.DB(t.Context())
	now := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	rules, err := models.ParseAccountAbuseRules(`{"internalAttempts":1,"suspendSeconds":5}`)
	require.NoError(t, err)
	suspend := func() {
		_, err := rules.Record(db, r.Account.ID, models.AbuseObservation{Internal: true}, now)
		require.NoError(t, err)
	}
	valid := func(token string) bool {
		req := httptest.NewRequest(http.MethodGet, "/account", nil)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
		_, ok := AccountFromRequest(req, signer)
		return ok
	}
	first := mintTestAccountToken(t, signer, r.Account, now, now, time.Hour)
	require.True(t, valid(first))
	suspend()
	unblocked, err := models.FindActiveAccount(db, r.Account.ID)
	require.NoError(t, err)
	require.NotNil(t, unblocked.SuspendedUntil)
	require.False(t, unblocked.IsBlocked())
	require.False(t, valid(first))

	second := mintTestAccountToken(t, signer, unblocked, now, now, time.Hour)
	require.True(t, valid(second))
	firstCutoff := *unblocked.PasswordChangedAt
	require.Equal(t, now.Add(time.Second), firstCutoff.UTC())
	suspend()
	stored, err := models.FindActiveAccount(db, r.Account.ID)
	require.NoError(t, err)
	require.True(t, stored.PasswordChangedAt.After(firstCutoff))
	require.False(t, valid(second))
}

func TestBrowserSessionRefreshCannotCrossPasswordRotation(t *testing.T) {
	r := support.Setup(t)
	signer := jwt.NewSigner("test-secret")
	issued := time.Now().Add(-2 * time.Minute)
	oldToken := mintTestAccountToken(t, signer, r.Account, issued, issued, time.Hour)
	req := httptest.NewRequest(http.MethodGet, "/account", nil)
	req.AddCookie(&http.Cookie{Name: "account_token", Value: oldToken})
	account, err := getValidatedAccountFromCookie(req, signer)
	require.NoError(t, err)
	priorVersion := account.PasswordVersion()

	require.NoError(t, account.MarkPasswordChangedInTransaction(database.DB(t.Context()), time.Now().UTC().Truncate(time.Microsecond)))
	res := httptest.NewRecorder()
	authentication.MaybeRefreshAccountSession(res, req, signer)
	cookies := res.Result().Cookies()
	require.Len(t, cookies, 1)
	refreshed := httptest.NewRequest(http.MethodGet, "/account", nil)
	refreshed.AddCookie(cookies[0])
	session, err := authentication.AccountSessionFromRequest(refreshed, signer)
	require.NoError(t, err)
	require.Equal(t, priorVersion, session.PasswordVersion)
	_, err = getValidatedAccountFromCookie(refreshed, signer)
	require.Error(t, err)
}

func TestOrganizationAuthMiddleware_RefreshesSessionOnActivity(t *testing.T) {
	r := support.Setup(t)
	signer := jwt.NewSigner("test-secret")

	issuedAt := time.Now().Add(-2 * time.Hour)
	sessionStart := issuedAt
	oldToken := mintTestAccountToken(t, signer, r.Account, issuedAt, sessionStart, 24*time.Hour)

	handler := OrganizationAuthMiddleware(signer)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/canvases", nil)
	req.AddCookie(&http.Cookie{Name: "account_token", Value: oldToken})
	req.Header.Set("x-organization-id", r.Organization.ID.String())

	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)

	require.Equal(t, http.StatusNoContent, res.Code)

	cookies := res.Result().Cookies()
	require.Len(t, cookies, 1)
	assert.Equal(t, "account_token", cookies[0].Name)
	assert.NotEqual(t, oldToken, cookies[0].Value)
}

func mintTestAccountToken(t *testing.T, signer *jwt.Signer, account *models.Account, issuedAt, sessionStart time.Time, ttl time.Duration) string {
	t.Helper()

	token := jwtLib.NewWithClaims(jwtLib.SigningMethodHS256, testAccountClaims(account, issuedAt, sessionStart, ttl))

	tokenString, err := token.SignedString([]byte(signer.Secret))
	require.NoError(t, err)

	return tokenString
}

func testAccountClaims(account *models.Account, issuedAt, sessionStart time.Time, ttl time.Duration) jwtLib.MapClaims {
	return jwtLib.MapClaims{
		"sub":              account.ID.String(),
		"iat":              issuedAt.Unix(),
		"nbf":              issuedAt.Unix(),
		"exp":              issuedAt.Add(ttl).Unix(),
		"ses":              fmt.Sprintf("%d", sessionStart.Unix()),
		"password_version": account.PasswordVersion(),
	}
}

func assertSupportSessionCookieCleared(t *testing.T, recorder *httptest.ResponseRecorder) {
	t.Helper()

	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == "support_session_token" {
			assert.Less(t, cookie.MaxAge, 0)
			return
		}
	}

	assert.Fail(t, "support session cookie was not cleared")
}

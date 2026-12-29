package public

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestPersonalTokenGatewayAllowsUnrestrictedCredentials(t *testing.T) {
	r := support.Setup(t)
	server, _, cookie := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())

	headers := map[string]string{
		"X-Organization-Id":            r.Organization.ID.String(),
		"X-Token-Scopes":               "[]",
		"Grpc-Metadata-X-Token-Scopes": "[]",
	}
	created := execRequest(server, requestParams{
		method: http.MethodPost, path: "/api/v1/me/tokens", authCookie: cookie, headers: headers,
		contentType: "application/json", body: []byte(`{"name":"gateway test"}`),
	})
	require.Equal(t, http.StatusOK, created.Code)
	var personal struct {
		Plaintext string
		Token     struct{ ID string }
	}
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &personal))
	require.NotEmpty(t, personal.Plaintext)
	require.NotEmpty(t, personal.Token.ID)

	// Use the new personal credential to confirm that it can authenticate
	// and retains access to legacy token regeneration.
	regenerated := execRequest(server, requestParams{
		method: http.MethodPost, path: "/api/v1/me/token", authToken: personal.Plaintext, headers: headers,
	})
	require.Equal(t, http.StatusOK, regenerated.Code)

	revoked := execRequest(server, requestParams{
		method: http.MethodDelete, path: "/api/v1/me/tokens/" + personal.Token.ID,
		authToken: personal.Plaintext, headers: headers,
	})
	require.Equal(t, http.StatusOK, revoked.Code)

	me := execRequest(server, requestParams{
		method: http.MethodGet, path: "/api/v1/me", authToken: personal.Plaintext,
	})
	require.Equal(t, http.StatusUnauthorized, me.Code)
}

func TestPersonalTokenGatewayRejectsScopedCredentials(t *testing.T) {
	r := support.Setup(t)
	server, _, _ := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())

	db := database.DB(t.Context())
	legacyHash := crypto.HashToken("existing legacy token")
	require.NoError(t, r.UserModel.UpdateTokenHash(db, legacyHash))
	personal := models.NewUserAPIToken(r.User, "existing named token", crypto.HashToken("existing named token"))
	require.NoError(t, models.CreateUserAPIToken(db, personal))
	before, err := models.ListUserAPITokens(db, r.User)
	require.NoError(t, err)

	scopedToken, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: r.User.String(),
		OrgID:   r.Organization.ID.String(),
		Purpose: "gateway test",
		Scopes:  []string{"canvases:read"},
	}, time.Hour)
	require.NoError(t, err)

	me := execRequest(server, requestParams{method: http.MethodGet, path: "/api/v1/me", authToken: scopedToken})
	require.Equal(t, http.StatusOK, me.Code)

	for _, tc := range []struct{ name, method, path, body string }{
		{"create", http.MethodPost, "/api/v1/me/tokens", `{"name":"new token"}`},
		{"regenerate", http.MethodPost, "/api/v1/me/token", ""},
		{"revoke", http.MethodDelete, "/api/v1/me/tokens/" + personal.ID.String(), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := execRequest(server, requestParams{
				method: tc.method, path: tc.path, authToken: scopedToken,
				contentType: "application/json", body: []byte(tc.body),
			})
			require.Equal(t, http.StatusForbidden, response.Code)
		})
	}

	after, err := models.ListUserAPITokens(db, r.User)
	require.NoError(t, err)
	require.Equal(t, before, after)
	user, err := models.FindActiveUserByIDAnyOrg(db, r.User)
	require.NoError(t, err)
	require.Equal(t, legacyHash, user.TokenHash)
}

func TestPersonalTokenGatewayRejectsIssuanceAfterPasswordRotation(t *testing.T) {
	for _, tc := range []struct{ name, path, body string }{
		{"browser", "/api/v1/me/tokens", `{"name":"after authentication"}`},
		{"named token", "/api/v1/me/token", ""},
		{"legacy token", "/api/v1/me/tokens", `{"name":"after authentication"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, r, token := setupChangePasswordTestServer(t)
			server.InitRouter()
			registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
			db := database.DB(t.Context())
			cookie := &http.Cookie{Name: "account_token", Value: token}
			issue := func(ctx context.Context, session *http.Cookie, bearer string) *httptest.ResponseRecorder {
				t.Helper()
				request := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body)).WithContext(ctx)
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("X-Organization-Id", r.Organization.ID.String())
				switch tc.name {
				case "browser":
					request.AddCookie(session)
				case "named token":
					credential := models.NewUserAPIToken(r.User, "dummy authorizing token", crypto.HashToken(bearer))
					require.NoError(t, models.CreateUserAPIToken(db, credential))
					request.Header.Set("Authorization", "Bearer "+bearer)
				case "legacy token":
					require.NoError(t, r.UserModel.UpdateTokenHash(db, crypto.HashToken(bearer)))
					request.Header.Set("Authorization", "Bearer "+bearer)
				}
				response := httptest.NewRecorder()
				server.Router.ServeHTTP(response, request)
				return response
			}

			// Commit rotation after gateway authentication and before issuance takes the account lock.
			type delayedIssuanceKey struct{}
			ctx := context.WithValue(t.Context(), delayedIssuanceKey{}, true)
			passwords := mustMarshal(t, changePasswordRequest{CurrentPassword: testCurrentPassword, NewPassword: testNewPassword})
			var rotated *httptest.ResponseRecorder
			queries := database.Conn().Callback().Query()
			const callback = "test_personal_token_password_rotation"
			require.NoError(t, queries.Before("gorm:query").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Context.Value(delayedIssuanceKey{}) != true || tx.Statement.Table != "accounts" || rotated != nil {
					return
				}
				if _, locking := tx.Statement.Clauses["FOR"]; locking {
					rotated = sendChangePasswordRequest(server, passwords, cookie)
				}
			}))
			t.Cleanup(func() { require.NoError(t, queries.Remove(callback)) })

			response := issue(ctx, cookie, "dummy credential before rotation")
			require.NotNil(t, rotated, "issuance must reach the account lock after authentication")
			require.Equal(t, http.StatusNoContent, rotated.Code)
			require.Equal(t, http.StatusUnauthorized, response.Code)
			count, err := models.CountUserAPITokens(db, r.User)
			require.NoError(t, err)
			require.Zero(t, count)
			user, err := models.FindActiveUserByIDAnyOrg(db, r.User)
			require.NoError(t, err)
			require.Empty(t, user.TokenHash)

			var renewed *http.Cookie
			for _, c := range rotated.Result().Cookies() {
				if c.Name == "account_token" {
					renewed = c
					break
				}
			}
			require.NotNil(t, renewed)
			fresh := issue(t.Context(), renewed, "dummy credential after rotation")
			require.Equal(t, http.StatusOK, fresh.Code)
		})
	}
}

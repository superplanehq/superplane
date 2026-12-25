package public

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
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
		Scopes:  []string{"factories:read"},
	}, time.Hour)
	require.NoError(t, err)

	me := execRequest(server, requestParams{method: http.MethodGet, path: "/api/v1/me", authToken: scopedToken})
	require.Equal(t, http.StatusOK, me.Code)
	var identity struct {
		User struct{ OrganizationID, OrganizationSlug string }
	}
	require.NoError(t, json.Unmarshal(me.Body.Bytes(), &identity))
	require.Equal(t, r.Organization.ID.String(), identity.User.OrganizationID)
	require.NotEmpty(t, r.Organization.Slug)
	require.Equal(t, r.Organization.Slug, identity.User.OrganizationSlug)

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

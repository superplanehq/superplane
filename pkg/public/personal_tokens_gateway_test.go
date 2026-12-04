package public

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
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

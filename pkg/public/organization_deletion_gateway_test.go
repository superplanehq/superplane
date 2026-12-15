package public

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestGatewayOrganizationDeletionRevokesCredentials(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, ownerCookie := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	db := database.DB(t.Context())
	otherOrg, err := models.CreateOrganization("Other organization", "")
	require.NoError(t, err)
	otherMember, err := models.CreateUserInTransaction(db, otherOrg.ID, r.Account.ID, r.Account.Email, r.Account.Name)
	require.NoError(t, err)

	deletedCredentials := createOrganizationDeletionCredentials(t, db, r.UserModel)
	activeCredentials := createOrganizationDeletionCredentials(t, db, otherMember)
	checkMe := func(credentials organizationDeletionCredentials, status int) {
		t.Helper()
		for _, token := range []string{credentials.keyToken, credentials.personalToken} {
			response := execRequest(server, requestParams{method: http.MethodGet, path: "/api/v1/me", authToken: token})
			require.Equal(t, status, response.Code, response.Body.String())
		}
	}
	checkMe(deletedCredentials, http.StatusOK)
	checkMe(activeCredentials, http.StatusOK)

	orgID := r.Organization.ID.String()
	response := execRequest(server, requestParams{
		method: http.MethodDelete, path: "/api/v1/organizations/" + orgID, authCookie: ownerCookie,
		headers: map[string]string{"x-organization-id": orgID},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	checkMe(deletedCredentials, http.StatusUnauthorized)
	checkMe(activeCredentials, http.StatusOK)
	deletedCredentials.requireRevoked(t, db)
}

type organizationDeletionCredentials struct {
	key                     *models.User
	keyToken, personalToken string
}

func createOrganizationDeletionCredentials(t *testing.T, db *gorm.DB, member *models.User) organizationDeletionCredentials {
	t.Helper()
	key, err := models.CreateAPIKey(db, member.OrganizationID, "Deletion test key", nil, member.ID, nil, nil)
	require.NoError(t, err)
	keyToken, err := crypto.Base64String(32)
	require.NoError(t, err)
	require.NoError(t, key.UpdateTokenHash(db, crypto.HashToken(keyToken)))
	personalToken, err := crypto.Base64String(32)
	require.NoError(t, err)
	require.NoError(t, models.CreateUserAPIToken(db, models.NewUserAPIToken(member.ID, "Deletion test token", crypto.HashToken(personalToken))))
	return organizationDeletionCredentials{key: key, keyToken: keyToken, personalToken: personalToken}
}

func (c organizationDeletionCredentials) requireRevoked(t *testing.T, db *gorm.DB) {
	t.Helper()
	var key models.User
	require.NoError(t, db.First(&key, "id = ?", c.key.ID).Error)
	require.Empty(t, key.TokenHash)
	_, err := models.FindUserAPITokenByHash(db, crypto.HashToken(c.personalToken))
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

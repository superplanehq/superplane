package public

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/secrets"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/gorm"
)

func TestGatewayDeleteSecret(t *testing.T) {
	r := support.SetupWithOptions(t, support.SetupOptions{})
	server, _, ownerCookie := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	orgID := r.Organization.ID.String()
	db := database.DB(t.Context())

	operator := support.CreateUser(t, r, r.Organization.ID)
	account, err := models.FindActiveAccount(db, *operator.AccountID)
	require.NoError(t, err)
	operatorCookie, err := authentication.GenerateAccountToken(server.jwt, account, time.Now(), time.Hour)
	require.NoError(t, err)
	readToken, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: r.User.String(), OrgID: orgID, Purpose: "secret-read-test", Scopes: []string{"secrets:read"},
	}, time.Hour)
	require.NoError(t, err)

	otherOrg := support.CreateOrganization(t, r, r.User)
	// An empty identifier must never resolve to a stored secret.
	emptyNameSecret, err := models.CreateSecret("", secrets.ProviderLocal, r.User.String(), models.DomainTypeOrganization, r.Organization.ID, []byte(`{}`))
	require.NoError(t, err)
	for _, tc := range []struct {
		name       string
		cookie     string
		token      string
		emptyID    bool
		outsideOrg bool
		wantStatus int
	}{
		{name: "owner must provide a secret identifier", cookie: ownerCookie, emptyID: true, wantStatus: http.StatusBadRequest},
		{name: "operator is denied before validation", cookie: operatorCookie, emptyID: true, wantStatus: http.StatusNotFound},
		{name: "read-only token is denied before validation", token: readToken, emptyID: true, wantStatus: http.StatusNotFound},
		{name: "operator cannot delete a secret", cookie: operatorCookie, wantStatus: http.StatusNotFound},
		{name: "owner cannot delete a secret outside the selected organization", cookie: ownerCookie, outsideOrg: true, wantStatus: http.StatusBadRequest},
		{name: "owner can delete a secret", cookie: ownerCookie, wantStatus: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secretOrg := r.Organization.ID
			if tc.outsideOrg {
				secretOrg = otherOrg.ID
			}
			secret := emptyNameSecret
			path := "/api/v1/secrets/"
			if !tc.emptyID {
				var err error
				secret, err = models.CreateSecret(support.RandomName("secret"), secrets.ProviderLocal, r.User.String(), models.DomainTypeOrganization, secretOrg, []byte(`{}`))
				require.NoError(t, err)
				path += secret.ID.String()
			}

			response := execRequest(server, requestParams{
				method: http.MethodDelete, path: path, authCookie: tc.cookie, authToken: tc.token,
				headers: map[string]string{"x-organization-id": orgID},
			})
			require.Equal(t, tc.wantStatus, response.Code, response.Body.String())

			_, err := models.FindSecretByIDInTransaction(db, models.DomainTypeOrganization, secretOrg, secret.ID.String())
			if tc.wantStatus == http.StatusOK {
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
				return
			}
			require.NoError(t, err)
		})
	}
}

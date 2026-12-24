package public

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestRoleGatewayAllowsDelegatedCustomRoleDeletion(t *testing.T) {
	r := support.Setup(t)
	server, _, _ := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())

	ctx := t.Context()
	orgID := r.Organization.ID.String()
	domain := models.DomainTypeOrganization
	const deleterRole = "role-deleter"
	const targetRole = "canvas-reader"
	require.NoError(t, r.AuthService.CreateCustomRole(orgID, &authorization.RoleDefinition{
		Name: deleterRole, DomainType: domain,
		Permissions: []*authorization.Permission{{Resource: "roles", Action: "delete"}},
	}))
	require.NoError(t, r.AuthService.CreateCustomRole(orgID, &authorization.RoleDefinition{
		Name: targetRole, DomainType: domain,
		Permissions: []*authorization.Permission{{Resource: "canvases", Action: "read"}},
	}))

	account, err := models.CreateAccount("Role deleter", "role-deleter@example.com")
	require.NoError(t, err)
	actor, err := models.CreateUser(r.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	actorID := actor.ID.String()
	require.NoError(t, r.AuthService.AssignRole(actorID, deleterRole, orgID, domain))
	allowed, err := r.AuthService.CheckOrganizationPermission(ctx, actorID, orgID, "roles", "delete")
	require.NoError(t, err)
	require.True(t, allowed)
	for _, action := range []string{"delete", "update"} {
		allowed, err := r.AuthService.CheckOrganizationPermission(ctx, actorID, orgID, "members", action)
		require.NoError(t, err)
		require.False(t, allowed, "unexpected members:%s permission", action)
	}

	readerAccount, err := models.CreateAccount("Canvas reader", "canvas-reader@example.com")
	require.NoError(t, err)
	reader, err := models.CreateUser(r.Organization.ID, readerAccount.ID, readerAccount.Email, readerAccount.Name)
	require.NoError(t, err)
	readerID := reader.ID.String()
	require.NoError(t, r.AuthService.AssignRole(readerID, models.RoleOrgOperator, orgID, domain))
	require.NoError(t, r.AuthService.AssignRole(readerID, targetRole, orgID, domain))
	grantees, err := r.AuthService.GetOrgUsersForRole(ctx, targetRole, orgID)
	require.NoError(t, err)
	require.Equal(t, []string{readerID}, grantees)

	token, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)
	response := execRequest(server, requestParams{
		method: http.MethodDelete, path: "/api/v1/roles/" + targetRole, authCookie: token,
		headers: map[string]string{"x-organization-id": orgID},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())

	_, err = r.AuthService.GetRoleDefinition(ctx, targetRole, domain, orgID)
	require.Error(t, err)
	grantees, err = r.AuthService.GetOrgUsersForRole(ctx, targetRole, orgID)
	require.NoError(t, err)
	require.Empty(t, grantees)
}

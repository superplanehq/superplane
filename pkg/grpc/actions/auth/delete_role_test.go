package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
)

func TestDeleteRoleRejectsBuiltInRolesBeforeCleanup(t *testing.T) {
	for _, roleName := range models.DefaultOrganizationRoles {
		t.Run(roleName, func(t *testing.T) {
			authService := builtInRoleDeletionAuth{t: t}
			_, err := DeleteRole(context.Background(), models.DomainTypeOrganization, uuid.NewString(), roleName, authService)
			require.EqualError(t, err, "invalid role delete request")
			assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
		})
	}
}

// Only role lookup and classification are available. Cleanup must not start.
type builtInRoleDeletionAuth struct {
	authorization.Authorization
	t *testing.T
}

func (a builtInRoleDeletionAuth) GetRoleDefinition(_ context.Context, roleName, domainType, _ string) (*authorization.RoleDefinition, error) {
	return &authorization.RoleDefinition{Name: roleName, DomainType: domainType}, nil
}

func (a builtInRoleDeletionAuth) IsDefaultRole(roleName, domainType string) bool {
	return (&authorization.AuthService{}).IsDefaultRole(roleName, domainType)
}

func (a builtInRoleDeletionAuth) GetGroups(context.Context, string, string) ([]string, error) {
	a.t.Fatal("started group cleanup for a built-in role")
	return nil, nil
}

func Test_DeleteRole(t *testing.T) {
	r := support.Setup(t)
	ctx := context.Background()
	orgID := r.Organization.ID.String()
	canvasPath := "canvases"

	customRoleDef := &authorization.RoleDefinition{
		Name:       "test-custom-role-to-delete",
		DomainType: models.DomainTypeOrganization,
		Permissions: []*authorization.Permission{
			{
				Resource:   canvasPath,
				Action:     "read",
				DomainType: models.DomainTypeOrganization,
			},
			{
				Resource:   canvasPath,
				Action:     "update",
				DomainType: models.DomainTypeOrganization,
			},
		},
	}

	err := r.AuthService.CreateCustomRole(orgID, customRoleDef)
	require.NoError(t, err)

	t.Run("successful custom role deletion", func(t *testing.T) {
		roleDef, err := r.AuthService.GetRoleDefinition(context.Background(), "test-custom-role-to-delete", models.DomainTypeOrganization, orgID)
		require.NoError(t, err)
		assert.Equal(t, "test-custom-role-to-delete", roleDef.Name)

		resp, err := DeleteRole(ctx, models.DomainTypeOrganization, orgID, "test-custom-role-to-delete", r.AuthService)
		require.NoError(t, err)
		assert.NotNil(t, resp)

		_, err = r.AuthService.GetRoleDefinition(context.Background(), "test-custom-role-to-delete", models.DomainTypeOrganization, orgID)
		assert.Error(t, err)
	})

	t.Run("invalid request - missing role name", func(t *testing.T) {
		_, err := DeleteRole(ctx, models.DomainTypeOrganization, orgID, "", r.AuthService)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "role name must be specified")
	})

	t.Run("invalid request - invalid domain type", func(t *testing.T) {
		_, err := DeleteRole(ctx, "invalid-domain-type", orgID, "test-role", r.AuthService)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "role not found")
	})

	t.Run("invalid request - nonexistent role", func(t *testing.T) {
		_, err := DeleteRole(ctx, models.DomainTypeOrganization, orgID, "nonexistent-role", r.AuthService)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "role not found")
	})

	t.Run("invalid request - invalid UUID", func(t *testing.T) {
		_, err := DeleteRole(ctx, models.DomainTypeOrganization, "invalid-uuid", "test-role", r.AuthService)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "role not found")
	})

	t.Run("delete role that users are assigned to", func(t *testing.T) {
		customRoleWithUsers := &authorization.RoleDefinition{
			Name:       "test-role-with-users",
			DomainType: models.DomainTypeOrganization,
			Permissions: []*authorization.Permission{
				{
					Resource:   canvasPath,
					Action:     "read",
					DomainType: models.DomainTypeOrganization,
				},
			},
		}
		err = r.AuthService.CreateCustomRole(orgID, customRoleWithUsers)
		require.NoError(t, err)

		userID := uuid.New().String()
		err = r.AuthService.AssignRole(userID, "test-role-with-users", orgID, models.DomainTypeOrganization)
		require.NoError(t, err)

		resp, err := DeleteRole(ctx, models.DomainTypeOrganization, orgID, "test-role-with-users", r.AuthService)
		require.NoError(t, err)
		assert.NotNil(t, resp)

		_, err = r.AuthService.GetRoleDefinition(context.Background(), "test-role-with-users", models.DomainTypeOrganization, orgID)
		assert.Error(t, err)

		userRoles, err := r.AuthService.GetUserRolesForOrg(context.Background(), userID, orgID)
		require.NoError(t, err)
		for _, role := range userRoles {
			assert.NotEqual(t, "test-role-with-users", role.Name)
		}
	})

	t.Run("delete role removes users with only that role from org", func(t *testing.T) {
		customRoleOnly := &authorization.RoleDefinition{
			Name:       "test-role-only-users",
			DomainType: models.DomainTypeOrganization,
			Permissions: []*authorization.Permission{
				{
					Resource:   canvasPath,
					Action:     "read",
					DomainType: models.DomainTypeOrganization,
				},
			},
		}
		err = r.AuthService.CreateCustomRole(orgID, customRoleOnly)
		require.NoError(t, err)

		account, err := models.CreateAccount("only-role-user", "only-role-user@test.com")
		require.NoError(t, err)
		user, err := models.CreateUser(r.Organization.ID, account.ID, account.Email, account.Name)
		require.NoError(t, err)

		err = r.AuthService.AssignRole(user.ID.String(), "test-role-only-users", orgID, models.DomainTypeOrganization)
		require.NoError(t, err)

		resp, err := DeleteRole(ctx, models.DomainTypeOrganization, orgID, "test-role-only-users", r.AuthService)
		require.NoError(t, err)
		assert.NotNil(t, resp)

		_, err = models.FindActiveUserByID(orgID, user.ID.String())
		assert.Error(t, err)
	})

	t.Run("delete role reassigns groups to the operator role", func(t *testing.T) {
		customRoleForGroup := &authorization.RoleDefinition{
			Name:       "test-role-for-group",
			DomainType: models.DomainTypeOrganization,
			Permissions: []*authorization.Permission{
				{
					Resource:   canvasPath,
					Action:     "read",
					DomainType: models.DomainTypeOrganization,
				},
			},
		}
		err = r.AuthService.CreateCustomRole(orgID, customRoleForGroup)
		require.NoError(t, err)

		groupName := "test-group-role-reassign"
		err = r.AuthService.CreateGroup(orgID, models.DomainTypeOrganization, groupName, customRoleForGroup.Name, "Test Group", "Test Group")
		require.NoError(t, err)

		updateErr := errors.New("group update failed")
		failingAuth := groupUpdateFailureAuth{Authorization: r.AuthService, err: updateErr}
		_, err = DeleteRole(ctx, models.DomainTypeOrganization, orgID, customRoleForGroup.Name, failingAuth)
		require.ErrorIs(t, err, updateErr)
		require.Equal(t, codes.Internal, grpcerrors.Code(err))
		_, err = r.AuthService.GetRoleDefinition(ctx, customRoleForGroup.Name, models.DomainTypeOrganization, orgID)
		require.NoError(t, err, "the role must remain after group reassignment fails")
		groupRole, err := r.AuthService.GetGroupRole(ctx, orgID, models.DomainTypeOrganization, groupName)
		require.NoError(t, err)
		require.Equal(t, customRoleForGroup.Name, groupRole)

		resp, err := DeleteRole(ctx, models.DomainTypeOrganization, orgID, customRoleForGroup.Name, r.AuthService)
		require.NoError(t, err)
		assert.NotNil(t, resp)

		groupRole, err = r.AuthService.GetGroupRole(ctx, orgID, models.DomainTypeOrganization, groupName)
		require.NoError(t, err)
		assert.Equal(t, models.RoleOrgOperator, groupRole)
	})
}

type groupUpdateFailureAuth struct {
	authorization.Authorization
	err error
}

func (a groupUpdateFailureAuth) UpdateGroup(_, _, _, _, _, _ string) error {
	return a.err
}

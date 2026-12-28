package rbac

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/groups"
	"github.com/superplanehq/superplane/test/support"
)

func TestUpdateGroup(t *testing.T) {
	r := support.Setup(t)
	ctx := context.Background()
	orgID := r.Organization.ID.String()

	t.Run("successful role update", func(t *testing.T) {
		err := r.AuthService.CreateGroup(orgID, models.DomainTypeOrganization, "test-group", models.RoleOrgOperator, "Test Group", "Test Description")
		require.NoError(t, err)

		groupSpec := &pb.Group_Spec{
			Role: models.RoleOrgAdmin,
		}

		resp, err := updateGroup(ctx, models.DomainTypeOrganization, orgID, "test-group", groupSpec, r.AuthService)
		require.NoError(t, err)
		assert.NotNil(t, resp)
		assert.Equal(t, models.RoleOrgAdmin, resp.Group.Spec.Role)

		role, err := r.AuthService.GetGroupRole(context.Background(), orgID, models.DomainTypeOrganization, "test-group")
		require.NoError(t, err)
		assert.Equal(t, models.RoleOrgAdmin, role)
	})

	t.Run("successful metadata update", func(t *testing.T) {
		err := r.AuthService.CreateGroup(orgID, models.DomainTypeOrganization, "metadata-group", models.RoleOrgOperator, "Metadata Group", "Metadata Description")
		require.NoError(t, err)

		groupSpec := &pb.Group_Spec{
			DisplayName: "Updated Display Name",
			Description: "Updated Description",
		}

		resp, err := updateGroup(ctx, models.DomainTypeOrganization, orgID, "metadata-group", groupSpec, r.AuthService)
		require.NoError(t, err)
		assert.NotNil(t, resp)
		assert.Equal(t, "Updated Display Name", resp.Group.Spec.DisplayName)
		assert.Equal(t, "Updated Description", resp.Group.Spec.Description)
	})

	t.Run("successful role and metadata update", func(t *testing.T) {
		err := r.AuthService.CreateGroup(orgID, models.DomainTypeOrganization, "full-update-group", models.RoleOrgOperator, "Full Update Group", "Full Update Description")
		require.NoError(t, err)

		groupSpec := &pb.Group_Spec{
			Role:        models.RoleOrgAdmin,
			DisplayName: "Full Update Display",
			Description: "Full Update Description",
		}

		resp, err := updateGroup(ctx, models.DomainTypeOrganization, orgID, "full-update-group", groupSpec, r.AuthService)
		require.NoError(t, err)
		assert.NotNil(t, resp)
		assert.Equal(t, models.RoleOrgAdmin, resp.Group.Spec.Role)
		assert.Equal(t, "Full Update Display", resp.Group.Spec.DisplayName)
		assert.Equal(t, "Full Update Description", resp.Group.Spec.Description)
	})

	t.Run("metadata update preserves an incoming-only legacy role", func(t *testing.T) {
		const roleName = "legacy-group-role"
		const groupName = "legacy-role-group"
		domainType := models.DomainTypeOrganization
		require.NoError(t, r.AuthService.CreateCustomRole(orgID, &authorization.RoleDefinition{
			Name: roleName, DomainType: domainType,
			InheritsFrom: &authorization.RoleDefinition{Name: models.RoleOrgOperator},
		}))
		require.NoError(t, r.AuthService.CreateGroup(orgID, domainType, groupName, roleName, "Legacy Group", ""))
		require.NoError(t, r.AuthService.UpdateCustomRole(orgID, &authorization.RoleDefinition{Name: roleName, DomainType: domainType}))
		// Legacy roles can have assignments without a metadata row.
		require.NoError(t, models.DeleteRoleMetadataInTransaction(database.DB(ctx), roleName, domainType, orgID))

		resp, err := updateGroup(ctx, domainType, orgID, groupName, &pb.Group_Spec{DisplayName: "Renamed Group"}, r.AuthService)
		require.NoError(t, err)
		assert.Equal(t, roleName, resp.Group.Spec.Role)
		metadata, err := models.FindGroupMetadata(groupName, domainType, orgID)
		require.NoError(t, err)
		assert.Equal(t, "Renamed Group", metadata.DisplayName)
	})

	t.Run("update preserves group membership", func(t *testing.T) {
		err := r.AuthService.CreateGroup(orgID, models.DomainTypeOrganization, "membership-group", models.RoleOrgOperator, "Membership Group", "Membership Description")
		require.NoError(t, err)

		userID1 := uuid.New().String()
		userID2 := uuid.New().String()
		err = r.AuthService.AddUserToGroup(orgID, models.DomainTypeOrganization, userID1, "membership-group")
		require.NoError(t, err)
		err = r.AuthService.AddUserToGroup(orgID, models.DomainTypeOrganization, userID2, "membership-group")
		require.NoError(t, err)

		groupSpec := &pb.Group_Spec{
			Role: models.RoleOrgAdmin,
		}

		resp, err := updateGroup(ctx, models.DomainTypeOrganization, orgID, "membership-group", groupSpec, r.AuthService)
		require.NoError(t, err)
		assert.NotNil(t, resp)

		users, err := r.AuthService.GetGroupUsers(context.Background(), orgID, models.DomainTypeOrganization, "membership-group")
		require.NoError(t, err)
		assert.Contains(t, users, userID1)
		assert.Contains(t, users, userID2)
		assert.Len(t, users, 2)
	})

	t.Run("nil spec returns current state without panic", func(t *testing.T) {
		err := r.AuthService.CreateGroup(orgID, models.DomainTypeOrganization, "nil-spec-group", models.RoleOrgOperator, "Nil Spec Group", "Nil Spec Description")
		require.NoError(t, err)

		resp, err := updateGroup(ctx, models.DomainTypeOrganization, orgID, "nil-spec-group", nil, r.AuthService)
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, models.RoleOrgOperator, resp.Group.Spec.Role)
		assert.Equal(t, "Nil Spec Group", resp.Group.Spec.DisplayName)
		assert.Equal(t, "Nil Spec Description", resp.Group.Spec.Description)
	})

	t.Run("group not found", func(t *testing.T) {
		groupSpec := &pb.Group_Spec{
			Role: models.RoleOrgAdmin,
		}

		_, err := updateGroup(ctx, models.DomainTypeOrganization, orgID, "non-existent-group", groupSpec, r.AuthService)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "group not found")
	})

	t.Run("missing group name", func(t *testing.T) {
		groupSpec := &pb.Group_Spec{
			Role: models.RoleOrgAdmin,
		}

		_, err := updateGroup(ctx, models.DomainTypeOrganization, orgID, "", groupSpec, r.AuthService)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "group name must be specified")
	})
}

package auth

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/models"
	pbAuth "github.com/superplanehq/superplane/pkg/protos/authorization"
	"github.com/superplanehq/superplane/test/support"
)

func Test_DescribeRole(t *testing.T) {
	r := support.Setup(t)
	ctx := context.Background()
	orgID := r.Organization.ID.String()

	t.Run("successful role description", func(t *testing.T) {
		resp, err := DescribeRole(ctx, models.DomainTypeOrganization, orgID, models.RoleOrgAdmin, r.AuthService)
		require.NoError(t, err)
		assert.NotNil(t, resp.Role)
		assert.NotNil(t, resp.Role.Spec.InheritedRole)
		assert.Equal(t, models.RoleOrgAdmin, resp.Role.Metadata.Name)
		assert.Equal(t, models.RoleOrgMaintainer, resp.Role.Spec.InheritedRole.Metadata.Name)
		readAgentContent := &pbAuth.Permission{
			Resource:   "work_order_agent_content",
			Action:     "read",
			DomainType: pbAuth.DomainType_DOMAIN_TYPE_ORGANIZATION,
		}
		assert.Contains(t, resp.Role.Spec.Permissions, readAgentContent)
		assert.Contains(t, resp.Role.Spec.InheritedRole.Spec.Permissions, readAgentContent)
		assert.Equal(t, "Admin", resp.Role.Spec.DisplayName)
		assert.Equal(t, "Maintainer", resp.Role.Spec.InheritedRole.Spec.DisplayName)
		assert.Contains(t, resp.Role.Spec.Description, "Can manage members, billing, and organization settings")
		assert.Contains(t, resp.Role.Spec.InheritedRole.Spec.Description, "Can create and edit automations")
	})
}

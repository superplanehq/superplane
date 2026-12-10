package metadata

import (
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

func (*GetRepositoryPermission) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.RepositoryPermissionCallSchema, ReadOnly: true}
}

package deployments

import (
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

func (*CreateDeployment) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.DeploymentCallSchema}
}
func (*CreateDeploymentStatus) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.DeploymentStatusCallSchema}
}

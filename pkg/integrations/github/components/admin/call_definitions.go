package admin

import (
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

func (*GetWorkflowUsage) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.WorkflowUsageCallSchema, ReadOnly: true}
}

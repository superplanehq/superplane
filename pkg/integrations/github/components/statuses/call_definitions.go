package statuses

import (
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

func (*GetCombinedCommitStatus) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.CombinedStatusCallSchema, ReadOnly: true}
}
func (*PublishCommitStatus) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.CommitStatusCallSchema}
}

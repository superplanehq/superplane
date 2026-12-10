package checks

import (
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

func (*ListCheckRunsForRef) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.CheckRunsCallSchema, ReadOnly: true}
}

package contents

import (
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

func (*CreateRelease) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.ReleaseCallSchema}
}
func (*GetRelease) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.ReleaseCallSchema, ReadOnly: true}
}
func (*UpdateRelease) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.ReleaseCallSchema, PartialUpdate: true}
}
func (*DeleteRelease) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("GitHubDeletedRelease", map[string]any{
		"id": map[string]any{"type": "number"}, "tag_name": map[string]any{"type": "string"}, "tag_deleted": map[string]any{"type": "boolean"},
	})}
}

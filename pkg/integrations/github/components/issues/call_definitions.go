package issues

import (
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

func (*GetIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.IssueCallSchema, ReadOnly: true}
}
func (*CreateIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.IssueCallSchema}
}
func (*UpdateIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.IssueCallSchema, PartialUpdate: true}
}
func (*CreateIssueComment) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.CommentCallSchema}
}
func (*UpdateIssueComment) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.CommentCallSchema, PartialUpdate: true}
}
func (*AddIssueAssignee) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.IssueCallSchema}
}
func (*RemoveIssueAssignee) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.IssueCallSchema}
}
func (*AddIssueLabel) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: map[string]any{"type": "array", "items": common.LabelCallSchema}}
}
func (*RemoveIssueLabel) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: map[string]any{"type": "array", "items": common.LabelCallSchema}}
}

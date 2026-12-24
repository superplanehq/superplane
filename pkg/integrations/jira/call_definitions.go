package jira

import "github.com/superplanehq/superplane/pkg/core"

var issueCallSchema = core.ObjectCallSchema("JiraIssue", map[string]any{
	"id": map[string]any{"type": "string"}, "key": map[string]any{"type": "string"}, "self": map[string]any{"type": "string"}, "fields": map[string]any{"type": "object", "additionalProperties": true},
}, "id", "key", "self", "fields")

func (*CreateIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: issueCallSchema}
}
func (*GetIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: issueCallSchema, ReadOnly: true}
}
func (*UpdateIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: issueCallSchema, PartialUpdate: true}
}
func (*TransitionIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: issueCallSchema}
}
func (*DeleteIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("JiraDeletedIssue", map[string]any{
		"id": map[string]any{"type": "string"}, "key": map[string]any{"type": "string"}, "deleted": map[string]any{"type": "boolean"},
	}, "id", "key", "deleted")}
}
func (*GetWorkflow) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{ReadOnly: true, OutputSchema: core.ObjectCallSchema("JiraWorkflow", map[string]any{
		"issueKey": map[string]any{"type": "string"}, "issueType": map[string]any{"type": "string"}, "projectKey": map[string]any{"type": "string"},
		"workflowName": map[string]any{"type": "string"}, "workflowSchemeId": map[string]any{"type": "string"}, "workflowSchemeName": map[string]any{"type": "string"},
		"currentStatus": map[string]any{"type": "string"}, "currentStatusId": map[string]any{"type": "string"},
		"statuses": map[string]any{"type": "array", "items": core.ObjectCallSchema("JiraWorkflowStatus", map[string]any{
			"id": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}, "category": map[string]any{"type": "string"}, "isCurrent": map[string]any{"type": "boolean"},
		}, "name")},
		"availableTransitions": map[string]any{"type": "array", "items": core.ObjectCallSchema("JiraTransition", map[string]any{
			"id": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}, "toStatusId": map[string]any{"type": "string"}, "toStatus": map[string]any{"type": "string"},
		}, "id", "name", "toStatus")},
	}, "issueKey")}
}

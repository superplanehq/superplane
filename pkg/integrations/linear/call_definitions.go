package linear

import "github.com/superplanehq/superplane/pkg/core"

var (
	stringSchema = map[string]any{"type": "string"}
	boolSchema   = map[string]any{"type": "boolean"}
	numberSchema = map[string]any{"type": "number"}
	teamSchema   = core.ObjectCallSchema("LinearTeam", map[string]any{
		"id": stringSchema, "key": stringSchema, "name": stringSchema,
	}, "id", "key", "name")
	projectSchema = core.ObjectCallSchema("LinearProject", map[string]any{
		"id": stringSchema, "name": stringSchema,
	}, "id", "name")
	labelSchema = core.ObjectCallSchema("LinearLabel", map[string]any{
		"id": stringSchema, "name": stringSchema,
	}, "id", "name")
	stateSchema = core.ObjectCallSchema("LinearWorkflowState", map[string]any{
		"id": stringSchema, "name": stringSchema, "type": stringSchema,
	}, "id", "name")
	userSchema = core.ObjectCallSchema("LinearUser", map[string]any{
		"id": stringSchema, "name": stringSchema, "displayName": stringSchema, "email": stringSchema,
	}, "id", "name")
	issueSchema = core.ObjectCallSchema("LinearIssue", map[string]any{
		"id": stringSchema, "identifier": stringSchema, "number": numberSchema, "title": stringSchema,
		"description": stringSchema, "url": stringSchema, "priority": numberSchema, "priorityLabel": stringSchema,
		"branchName": stringSchema, "createdAt": stringSchema, "updatedAt": stringSchema,
		"state": stateSchema, "team": teamSchema, "assignee": userSchema, "creator": userSchema,
		"project": projectSchema, "labels": arraySchema(labelSchema),
	}, "id", "identifier", "number", "title", "url", "priority")
	issueReferenceSchema = core.ObjectCallSchema("LinearIssueReference", map[string]any{
		"id": stringSchema, "identifier": stringSchema, "title": stringSchema, "url": stringSchema,
	}, "id", "identifier", "title", "url")
	commentSchema = core.ObjectCallSchema("LinearComment", map[string]any{
		"id": stringSchema, "body": stringSchema, "url": stringSchema, "createdAt": stringSchema,
		"updatedAt": stringSchema, "editedAt": stringSchema, "user": userSchema, "issue": issueReferenceSchema,
	}, "id", "body", "url")
	attachmentSchema = core.ObjectCallSchema("LinearAttachment", map[string]any{
		"id": stringSchema, "title": stringSchema, "subtitle": stringSchema, "url": stringSchema,
		"createdAt": stringSchema, "updatedAt": stringSchema, "creator": userSchema, "issue": issueReferenceSchema,
	}, "id", "title", "url")
	cycleSchema = core.ObjectCallSchema("LinearCycle", map[string]any{
		"id": stringSchema, "number": numberSchema, "name": nullableSchema(stringSchema), "startsAt": stringSchema, "endsAt": stringSchema,
	}, "id", "number", "name", "startsAt", "endsAt")
)

func arraySchema(item map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": item}
}

func nullableSchema(value map[string]any) map[string]any {
	return map[string]any{"anyOf": []any{value, map[string]any{"type": "null"}}}
}

func (*CreateIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: issueSchema}
}

func (*GetIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{ReadOnly: true, OutputSchema: issueSchema}
}

func (*UpdateIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{PartialUpdate: true, OutputSchema: issueSchema,
		Description: "Update supplied issue fields. Pass empty strings to clear description, assignee, or project. Pass an empty labels list to remove all labels."}
}

func (*AddIssueLabel) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: issueSchema}
}

func (*RemoveIssueLabel) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: issueSchema,
		Description: "Remove only the specified labels. Set failIfNotFound to true to fail if a specified label is absent."}
}

func (*AddIssueComment) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: commentSchema}
}

func (*UpdateIssueComment) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{PartialUpdate: true, OutputSchema: commentSchema,
		Description: "Replace the body of a comment that the connected account can edit. Supply issue to verify the comment belongs to it."}
}

func (*CreateAttachment) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: attachmentSchema}
}

func (*DeleteAttachment) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("LinearDeletedAttachment", map[string]any{
		"id": stringSchema, "deleted": boolSchema,
	}, "id", "deleted")}
}

func (*AddReaction) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{Description: "Add an emoji reaction to an issue or comment. An existing reaction can return an empty ID.",
		OutputSchema: core.ObjectCallSchema("LinearReaction", map[string]any{
			"id": stringSchema, "emoji": stringSchema, "createdAt": stringSchema, "user": userSchema,
		}, "id", "emoji")}
}

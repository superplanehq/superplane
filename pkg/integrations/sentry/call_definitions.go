package sentry

import (
	"time"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

var (
	callString = map[string]any{"type": "string"}
	callNumber = map[string]any{"type": "number"}
	callBool   = map[string]any{"type": "boolean"}
	callObject = map[string]any{"type": "object", "additionalProperties": true}

	projectSchema    = core.ObjectCallSchema("SentryProject", map[string]any{"id": callString, "slug": callString, "name": callString}, "id", "slug", "name")
	issueEventSchema = core.ObjectCallSchema("SentryIssueEvent", map[string]any{
		"id": callString, "eventID": callString, "title": callString, "message": callString, "dateCreated": callString, "platform": callString,
	}, "id", "eventID")
	issueSchema = core.ObjectCallSchema("SentryIssue", map[string]any{
		"id": callString, "shortId": callString, "title": callString, "status": callString, "priority": callString,
		"project": nullable(projectSchema), "permalink": callString, "culprit": callString, "count": callString,
		"hasSeen": callBool, "isPublic": callBool, "isSubscribed": callBool, "firstSeen": callString, "lastSeen": callString,
		"assignedTo": nullable(core.ObjectCallSchema("SentryAssignee", map[string]any{"type": callString, "id": callString, "name": callString})),
		"events":     callArray(issueEventSchema),
	}, "id", "project", "status", "title")
	alertSchema = core.ObjectCallSchema("SentryAlert", map[string]any{
		"id": callString, "name": callString, "query": callString, "aggregate": callString, "timeWindow": callNumber,
		"projects": nullable(callArray(callString)), "eventTypes": nullable(callArray(callString)),
		"triggers": nullable(callArray(core.ObjectCallSchema("SentryAlertTrigger", map[string]any{
			"id": callString, "label": callString, "alertThreshold": nullable(callNumber), "resolveThreshold": nullable(callNumber),
			"actions": nullable(callArray(core.ObjectCallSchema("SentryAlertNotification", map[string]any{"type": callString, "targetType": callString, "targetIdentifier": callString}))),
		}))),
	}, "id", "name", "projects", "triggers")
	releaseSchema = core.ObjectCallSchema("SentryRelease", map[string]any{
		"id": callNumber, "version": callString, "shortVersion": callString, "dateCreated": callString, "dateReleased": callString,
		"projects": nullable(callArray(core.ObjectCallSchema("SentryReleaseProject", map[string]any{"name": callString, "slug": callString}))),
	}, "id", "version", "projects")
	eventDetailSchema = core.ObjectCallSchema("SentryIssueEventDetail", map[string]any{
		"id": callString, "eventID": callString, "title": callString, "message": callString, "dateCreated": callString,
		"issueId": callString, "project": nullable(projectSchema), "stackFrames": callArray(core.ObjectCallSchema("SentryStackFrame", map[string]any{
			"filename": nullable(callString), "function": nullable(callString), "lineNo": nullable(callNumber), "inApp": nullable(callBool),
		})),
		"release": core.ObjectCallSchema("SentryEventRelease", map[string]any{"Version": callString}, "Version"),
		"entries": nullable(callArray(core.ObjectCallSchema("SentryEventEntry", map[string]any{"type": callString, "data": nullable(callObject)}, "type", "data"))),
	}, "id", "eventID", "issueId", "project", "entries", "release", "stackFrames")
)

func callArray(items map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": items}
}

func nullable(schema map[string]any) map[string]any {
	return map[string]any{"anyOf": []any{schema, map[string]any{"type": "null"}}}
}

func pageSchema(name string, items map[string]any) map[string]any {
	return core.ObjectCallSchema(name, map[string]any{"items": callArray(items), "nextCursor": callString}, "items", "nextCursor")
}

func callTextField(name, description string, required bool) configuration.Field {
	return configuration.Field{Name: name, Description: description, Type: configuration.FieldTypeString, Required: required}
}

func issueProjectField() configuration.Field {
	return callTextField("project", "Require the issue to belong to this project slug.", false)
}

func (a *CreateAlert) CallDefinition() core.ActionCallDefinition {
	fields := a.Configuration()
	for i := range fields {
		if fields[i].Name == "eventTypes" {
			fields[i].Default = []any{"default", "error"}
		}
	}
	return core.ActionCallDefinition{InputFields: fields, OutputSchema: alertSchema}
}

func (a *UpdateAlert) CallDefinition() core.ActionCallDefinition {
	fields := a.Configuration()
	fields[0].Description = "Require the alert to include this project slug. Its projects do not change."
	return core.ActionCallDefinition{InputFields: fields, OutputSchema: alertSchema, PartialUpdate: true,
		Description: "Update only the supplied alert settings. Use an empty query, environment, or eventTypes list to clear that setting."}
}

func (*DeleteAlert) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("SentryDeletedAlert", map[string]any{
		"id": callString, "name": callString, "deleted": callBool,
	}, "id", "name", "deleted")}
}

func (a *ListAlerts) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{InputFields: append(a.Configuration(), pageFields()...), ReadOnly: true,
		Description:  "List a page of metric alerts. The optional project filter applies to items in that page.",
		OutputSchema: pageSchema("SentryAlertPage", alertSchema)}
}

func (*GetAlert) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: alertSchema, ReadOnly: true}
}

func (a *GetIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{InputFields: append(a.Configuration(), issueProjectField()), OutputSchema: issueSchema, ReadOnly: true}
}

func (*EnrichIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{InputFields: issueRefFields(), ReadOnly: true,
		Description: "Read an issue and its preferred event. Return structured diagnostic context, a description, and warnings for unavailable event data.",
		OutputSchema: core.ObjectCallSchema("SentryEnrichedIssue", map[string]any{
			"issue": issueSchema, "event": nullable(eventDetailSchema), "description": callString, "warnings": callArray(callString),
		}, "issue", "event", "description", "warnings")}
}

func (a *CreateRelease) CallDefinition() core.ActionCallDefinition {
	fields := a.Configuration()
	for _, field := range fields {
		if field.Name != "commits" {
			continue
		}
		for i, commitField := range field.TypeOptions.List.ItemDefinition.Schema {
			if commitField.Name == "timestamp" {
				field.TypeOptions.List.ItemDefinition.Schema[i] = callTimestampField(commitField, "Commit timestamp in RFC3339 format.")
			}
		}
	}
	return core.ActionCallDefinition{InputFields: fields, OutputSchema: releaseSchema}
}

func (a *CreateDeploy) CallDefinition() core.ActionCallDefinition {
	fields := a.Configuration()
	for i, field := range fields {
		switch field.Name {
		case "dateStarted":
			fields[i] = callTimestampField(field, "Deployment start time in RFC3339 format.")
		case "dateFinished":
			fields[i] = callTimestampField(field, "Deployment finish time in RFC3339 format.")
		}
	}
	return core.ActionCallDefinition{InputFields: fields, OutputSchema: core.ObjectCallSchema("SentryDeploy", map[string]any{
		"id": callString, "environment": callString, "name": callString, "url": callString, "releaseVersion": callString,
		"dateStarted": callString, "dateFinished": callString, "projects": callArray(callString),
	}, "id", "environment", "releaseVersion")}
}

func callTimestampField(field configuration.Field, description string) configuration.Field {
	field.Description = description
	field.TypeOptions = &configuration.TypeOptions{DateTime: &configuration.DateTimeTypeOptions{Format: time.RFC3339}}
	return field
}

func (a *UpdateIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{InputFields: append(a.Configuration(), issueProjectField()), OutputSchema: issueSchema, PartialUpdate: true,
		Description: "Update only the supplied issue fields. Resolve, reopen, ignore, or assign the issue. Pass an empty assignedTo to clear the assignee."}
}

func (a *LinkGitHubIssue) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{InputFields: append(a.Configuration(), issueProjectField()), OutputSchema: core.ObjectCallSchema("SentryGitHubIssueLink", map[string]any{
		"key": callString, "url": callString, "displayName": callString,
	}, "key", "url")}
}

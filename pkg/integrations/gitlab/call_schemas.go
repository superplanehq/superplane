package gitlab

import "github.com/superplanehq/superplane/pkg/core"

var (
	stringType = map[string]any{"type": "string"}
	numberType = map[string]any{"type": "number"}
	boolType   = map[string]any{"type": "boolean"}

	userSchema = core.ObjectCallSchema("GitLabUser", map[string]any{
		"id": numberType, "name": stringType, "username": stringType, "web_url": stringType,
	}, "id", "username")
	issueSchema = core.ObjectCallSchema("GitLabIssue", map[string]any{
		"id": numberType, "iid": numberType, "project_id": numberType, "title": stringType,
		"description": stringType, "state": stringType, "web_url": stringType, "labels": nullable(arrayOf(stringType)),
		"assignees": nullable(arrayOf(userSchema)), "author": userSchema, "due_date": nullable(stringType),
	}, "id", "iid", "project_id", "title", "state", "web_url")
	noteSchema = core.ObjectCallSchema("GitLabNote", map[string]any{
		"id": numberType, "body": stringType, "author": userSchema, "system": boolType,
		"resolvable": boolType, "confidential": boolType, "internal": boolType,
	})
	mergeRequestSchema = core.ObjectCallSchema("GitLabMergeRequest", map[string]any{
		"id": numberType, "iid": numberType, "project_id": numberType, "title": stringType, "state": stringType,
		"source_branch": stringType, "target_branch": stringType, "description": stringType, "draft": boolType,
		"sha": stringType, "detailed_merge_status": stringType, "merge_commit_sha": nullable(stringType),
		"web_url": stringType, "labels": nullable(arrayOf(stringType)), "reviewers": nullable(arrayOf(userSchema)),
	}, "id", "iid", "project_id", "state", "draft", "sha", "web_url")
	approvalSchema = core.ObjectCallSchema("GitLabMergeRequestApproval", map[string]any{
		"id": numberType, "iid": numberType, "project_id": numberType, "state": stringType,
		"approvals_required": numberType, "approvals_left": numberType,
		"approved_by": nullable(arrayOf(core.ObjectCallSchema("GitLabApprover", map[string]any{"user": userSchema, "approved_at": stringType}))),
	}, "id", "iid", "approvals_required", "approvals_left")
	reactionSchema = core.ObjectCallSchema("GitLabReaction", map[string]any{
		"id": numberType, "name": stringType, "user": userSchema,
	}, "id", "name")
	pipelineSchema = core.ObjectCallSchema("GitLabPipeline", map[string]any{
		"id": numberType, "iid": numberType, "project_id": numberType, "status": stringType, "ref": stringType,
		"sha": stringType, "web_url": stringType, "yaml_errors": nullable(stringType), "duration": numberType,
	}, "id", "status", "ref", "sha", "web_url")
	pipelineOperationSchema = core.ObjectCallSchema("GitLabPipelineOperation", map[string]any{
		"project": stringType, "pipeline": stringType, "web_url": stringType, "status": stringType,
	}, "project", "pipeline", "web_url", "status")
	testReportSchema = core.ObjectCallSchema("GitLabTestReportSummary", map[string]any{
		"total": nullable(reportCountsSchema), "test_suites": nullable(arrayOf(reportCountsSchema)),
	}, "total", "test_suites")
	reportCountsSchema = core.ObjectCallSchema("GitLabTestCounts", map[string]any{
		"name": stringType, "count": numberType, "total_count": numberType, "success": numberType,
		"failed": numberType, "skipped": numberType, "error": numberType, "time": numberType,
	})
	usageSchema = core.ObjectCallSchema("GitLabPipelineMinutesUsage", map[string]any{
		"month": stringType, "monthIso8601": stringType, "minutes": numberType, "sharedRunnersDuration": numberType,
		"projects": nullable(arrayOf(core.ObjectCallSchema("GitLabProjectMinutesUsage", map[string]any{
			"minutes": numberType, "sharedRunnersDuration": numberType,
			"project": nullable(core.ObjectCallSchema("GitLabUsageProject", map[string]any{"id": stringType, "name": stringType, "fullPath": stringType})),
		}))),
	}, "month", "monthIso8601", "minutes", "sharedRunnersDuration", "projects")
	deploymentSchema = core.ObjectCallSchema("GitLabDeployment", map[string]any{
		"id": numberType, "iid": numberType, "ref": stringType, "sha": stringType, "status": stringType,
		"environment": core.ObjectCallSchema("GitLabDeploymentEnvironment", map[string]any{"id": numberType, "name": stringType}),
	}, "id", "status", "ref", "sha")
	releaseSchema        = gitLabReleaseSchema(false)
	deletedReleaseSchema = gitLabReleaseSchema(true)
	commitSchema         = core.ObjectCallSchema("GitLabCommit", map[string]any{
		"id": stringType, "title": stringType, "message": stringType, "status": stringType, "web_url": stringType,
		"last_pipeline": core.ObjectCallSchema("GitLabCommitPipeline", map[string]any{
			"id": numberType, "status": stringType, "ref": stringType, "sha": stringType, "web_url": stringType,
		}, "id", "status"),
	}, "id", "status", "title")
	commitStatusSchema = core.ObjectCallSchema("GitLabCommitStatus", map[string]any{
		"id": numberType, "sha": stringType, "ref": stringType, "status": stringType, "name": stringType,
		"pipeline_id": numberType, "coverage": nullable(numberType), "allow_failure": boolType,
	}, "id", "sha", "status", "name")
)

func gitLabReleaseSchema(deleted bool) map[string]any {
	properties := map[string]any{"tag_name": stringType, "name": stringType, "description": stringType, "released_at": stringType}
	if deleted {
		properties["tag_deleted"] = boolType
		return core.ObjectCallSchema("GitLabDeletedRelease", properties, "tag_name", "tag_deleted")
	}
	return core.ObjectCallSchema("GitLabRelease", properties, "tag_name", "name", "description", "released_at")
}

func arrayOf(items map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": items}
}

func nullable(schema map[string]any) map[string]any {
	return map[string]any{"anyOf": []any{schema, map[string]any{"type": "null"}}}
}

func writes(schema map[string]any) core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: schema}
}

func reads(schema map[string]any) core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: schema, ReadOnly: true}
}

func patchResult(schema map[string]any, description string) core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: schema, PartialUpdate: true, Description: description}
}

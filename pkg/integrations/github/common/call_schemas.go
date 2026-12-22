package common

import "github.com/superplanehq/superplane/pkg/core"

var stringCallSchema = map[string]any{"type": "string"}
var numberCallSchema = map[string]any{"type": "number"}
var boolCallSchema = map[string]any{"type": "boolean"}
var nullableStringCallSchema = map[string]any{"anyOf": []any{stringCallSchema, map[string]any{"type": "null"}}}

var LabelCallSchema = core.ObjectCallSchema("GitHubLabel", map[string]any{
	"id": numberCallSchema, "name": stringCallSchema, "color": stringCallSchema, "description": nullableStringCallSchema,
})
var IssueCallSchema = core.ObjectCallSchema("GitHubIssue", map[string]any{
	"id": numberCallSchema, "number": numberCallSchema, "title": stringCallSchema, "body": nullableStringCallSchema,
	"html_url": stringCallSchema, "state": stringCallSchema, "labels": map[string]any{"type": "array", "items": LabelCallSchema},
}, "id", "number", "title", "html_url", "state")
var CommentCallSchema = core.ObjectCallSchema("GitHubComment", map[string]any{
	"id": numberCallSchema, "body": stringCallSchema, "html_url": stringCallSchema,
}, "id", "body", "html_url")
var branchCallSchema = core.ObjectCallSchema("GitHubPullRequestBranch", map[string]any{"ref": stringCallSchema, "sha": stringCallSchema})
var PullRequestCallSchema = core.ObjectCallSchema("GitHubPullRequest", map[string]any{
	"id": numberCallSchema, "number": numberCallSchema, "html_url": stringCallSchema, "title": stringCallSchema,
	"state": stringCallSchema, "body": nullableStringCallSchema, "draft": boolCallSchema, "head": branchCallSchema, "base": branchCallSchema,
}, "id", "number", "html_url", "title", "state")
var ReleaseCallSchema = core.ObjectCallSchema("GitHubRelease", map[string]any{
	"id": numberCallSchema, "tag_name": stringCallSchema, "name": nullableStringCallSchema, "body": nullableStringCallSchema,
	"html_url": stringCallSchema, "draft": boolCallSchema, "prerelease": boolCallSchema,
}, "id", "tag_name", "html_url")
var DeploymentCallSchema = core.ObjectCallSchema("GitHubDeployment", map[string]any{
	"id": numberCallSchema, "ref": stringCallSchema, "sha": stringCallSchema, "environment": stringCallSchema, "url": stringCallSchema,
}, "id")
var DeploymentStatusCallSchema = core.ObjectCallSchema("GitHubDeploymentStatus", map[string]any{
	"id": numberCallSchema, "state": stringCallSchema, "environment_url": stringCallSchema, "log_url": stringCallSchema, "description": stringCallSchema,
}, "id", "state")
var ReactionCallSchema = core.ObjectCallSchema("GitHubReaction", map[string]any{"id": numberCallSchema, "content": stringCallSchema})
var ReviewCallSchema = core.ObjectCallSchema("GitHubReview", map[string]any{
	"id": numberCallSchema, "state": stringCallSchema, "body": stringCallSchema, "html_url": stringCallSchema, "commit_id": stringCallSchema,
}, "id")
var reviewerCallSchema = core.ObjectCallSchema("GitHubReviewer", map[string]any{"id": numberCallSchema, "login": stringCallSchema}, "id", "login")
var ReviewCandidatesCallSchema = core.ObjectCallSchema("GitHubReviewCandidates", map[string]any{
	"repository": stringCallSchema, "pullNumber": numberCallSchema, "state": stringCallSchema, "merged": boolCallSchema,
	"head": branchCallSchema, "base": branchCallSchema, "author": reviewerCallSchema,
	"candidates":         map[string]any{"type": "array", "items": reviewerCallSchema},
	"requestedReviewers": map[string]any{"type": "array", "items": reviewerCallSchema},
	"previousSelection":  map[string]any{"type": "array", "items": reviewerCallSchema},
}, "repository", "pullNumber", "candidates", "previousSelection")
var CommitStatusCallSchema = core.ObjectCallSchema("GitHubCommitStatus", map[string]any{
	"id": numberCallSchema, "state": stringCallSchema, "context": stringCallSchema, "description": nullableStringCallSchema, "target_url": nullableStringCallSchema,
})
var CombinedStatusCallSchema = core.ObjectCallSchema("GitHubCombinedCommitStatus", map[string]any{
	"state": stringCallSchema, "sha": stringCallSchema, "total_count": numberCallSchema,
	"statuses": map[string]any{"type": "array", "items": CommitStatusCallSchema},
})
var CheckRunsCallSchema = core.ObjectCallSchema("GitHubCheckRuns", map[string]any{
	"total_count": numberCallSchema, "check_runs": map[string]any{"anyOf": []any{map[string]any{"type": "array", "items": core.ObjectCallSchema("GitHubCheckRun", map[string]any{
		"id": numberCallSchema, "name": stringCallSchema, "status": stringCallSchema, "conclusion": nullableStringCallSchema, "head_sha": stringCallSchema, "html_url": stringCallSchema,
	})}, map[string]any{"type": "null"}}},
})
var RepositoryPermissionCallSchema = map[string]any{"anyOf": []any{
	core.ObjectCallSchema("GitHubRepositoryPermission", map[string]any{"permission": stringCallSchema, "role_name": stringCallSchema}), map[string]any{"type": "null"},
}}

var WorkflowUsageCallSchema = core.ObjectCallSchema("GitHubWorkflowUsage", map[string]any{
	"minutes_used": numberCallSchema, "included_minutes": numberCallSchema, "total_paid_minutes_used": numberCallSchema,
	"minutes_used_breakdown": map[string]any{"type": "object", "additionalProperties": numberCallSchema},
	"repositories":           map[string]any{"type": "array", "items": stringCallSchema},
}, "minutes_used", "included_minutes", "total_paid_minutes_used", "minutes_used_breakdown")

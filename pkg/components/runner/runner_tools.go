package runner

import "slices"

// RunnerFlow names the kind of agent run that holds a runner token.
type RunnerFlow string

// RunnerToolScope names one permission that a runner token can carry.
type RunnerToolScope string

const (
	RunnerFlowPlanning        RunnerFlow = "planning"
	RunnerFlowTask            RunnerFlow = "task"
	RunnerFlowMergeConfidence RunnerFlow = "merge_confidence"
	RunnerFlowSchedule        RunnerFlow = "schedule"
	RunnerFlowAssistant       RunnerFlow = "assistant"

	ScopeMembersRead        RunnerToolScope = "members:read"
	ScopeOwnerRead          RunnerToolScope = "owner:read"
	ScopeOwnerWrite         RunnerToolScope = "owner:write"
	ScopeTasksRead          RunnerToolScope = "tasks:read"
	ScopeTaskLabelsWrite    RunnerToolScope = "task_labels:write"
	ScopeTasksCreate        RunnerToolScope = "tasks:create"
	ScopeTasksClose         RunnerToolScope = "tasks:close"
	ScopeTasksMove          RunnerToolScope = "tasks:move"
	ScopeTasksAttach        RunnerToolScope = "tasks:attach"
	ScopeChecksRead         RunnerToolScope = "checks:read"
	ScopeChecksWrite        RunnerToolScope = "checks:write"
	ScopeArtifactsRead      RunnerToolScope = "artifacts:read"
	ScopeArtifactsWrite     RunnerToolScope = "artifacts:write"
	ScopeEvidenceWrite      RunnerToolScope = "evidence:write"
	ScopeMergeChecksWrite   RunnerToolScope = "merge_checks:write"
	ScopePullRequestsRead   RunnerToolScope = "pull_requests:read"
	ScopePullRequestsWrite  RunnerToolScope = "pull_requests:write"
	ScopeCodeReview         RunnerToolScope = "pull_requests:review"
	ScopeReviewCandidates   RunnerToolScope = "pull_requests:review_candidates"
	ScopeEnsureReviewers    RunnerToolScope = "pull_requests:ensure_reviewers"
	ScopeCommentPullRequest RunnerToolScope = "pull_requests:comment"
	ScopeClosePullRequest   RunnerToolScope = "pull_requests:close"
	ScopeMergePullRequest   RunnerToolScope = "pull_requests:merge"
	ScopeChatAsk            RunnerToolScope = "chat:ask"
	ScopeChatPost           RunnerToolScope = "chat:post"
	ScopeChatAct            RunnerToolScope = "chat:act"
)

// RunnerTool is one tool of the global runner MCP server and the scope that
// the backend requires on every call.
type RunnerTool struct {
	Name  string
	Scope RunnerToolScope
	Flow  RunnerFlow
}

var runnerTools = []RunnerTool{
	{Name: "list_members", Scope: ScopeMembersRead},
	{Name: "assign_task_owner", Scope: ScopeOwnerWrite},
	{Name: "suggest_task_owner", Scope: ScopeOwnerRead},
	{Name: "list_tasks", Scope: ScopeTasksRead},
	{Name: "get_task", Scope: ScopeTasksRead},
	{Name: "list_task_labels", Scope: ScopeTasksRead},
	{Name: "update_task_labels", Scope: ScopeTaskLabelsWrite},
	{Name: "create_task", Scope: ScopeTasksCreate},
	{Name: "import_pull_request", Scope: ScopeTasksCreate, Flow: RunnerFlowSchedule},
	{Name: "close_task", Scope: ScopeTasksClose},
	{Name: "list_checks", Scope: ScopeChecksRead},
	{Name: "add_checks", Scope: ScopeChecksWrite},
	{Name: "remove_checks", Scope: ScopeChecksWrite},
	{Name: "list_artifacts", Scope: ScopeArtifactsRead},
	{Name: "get_artifact", Scope: ScopeArtifactsRead},
	{Name: "add_artifact", Scope: ScopeArtifactsWrite},
	{Name: "remove_artifact", Scope: ScopeArtifactsWrite},
	{Name: "report_visual_evidence_unavailable", Scope: ScopeEvidenceWrite},
	{Name: "report_merge_check", Scope: ScopeMergeChecksWrite},
	{Name: "open_pull_request", Scope: ScopePullRequestsWrite},
	{Name: "list_pull_requests", Scope: ScopePullRequestsRead},
	{Name: "start_review_collection", Scope: ScopeCodeReview, Flow: RunnerFlowTask},
	{Name: "start_review_verification", Scope: ScopeCodeReview, Flow: RunnerFlowTask},
	{Name: "get_review_status", Scope: ScopeCodeReview, Flow: RunnerFlowTask},
	{Name: "list_pull_request_review_candidates", Scope: ScopeReviewCandidates},
	{Name: "ensure_pull_request_reviewers", Scope: ScopeEnsureReviewers},
	{Name: "add_pull_request_comment", Scope: ScopeCommentPullRequest},
	{Name: "close_pull_request", Scope: ScopeClosePullRequest},
	{Name: "merge_pull_request", Scope: ScopeMergePullRequest},
	{Name: "move_task", Scope: ScopeTasksMove},
	{Name: "attach_task", Scope: ScopeTasksAttach},
	{Name: "ask_user", Scope: ScopeChatAsk},
	{Name: "post_message", Scope: ScopeChatPost},
	// Task runs, including Planning, need the catalog to name a real automation.
	// A schedule run has no task, so it does not receive this tool.
	{Name: "list_automations", Scope: ScopeTasksRead, Flow: RunnerFlowTask},
	{Name: "list_automations", Scope: ScopeTasksRead, Flow: RunnerFlowPlanning},
	{Name: "list_automations", Scope: ScopeTasksRead, Flow: RunnerFlowMergeConfidence},
	{Name: "list_automations", Scope: ScopeTasksRead, Flow: RunnerFlowAssistant},
	{Name: "list_runs", Scope: ScopeChatAct, Flow: RunnerFlowAssistant},
	{Name: "get_run", Scope: ScopeChatAct, Flow: RunnerFlowAssistant},
	{Name: "start_automation", Scope: ScopeChatAct, Flow: RunnerFlowAssistant},
	{Name: "stop_run", Scope: ScopeChatAct, Flow: RunnerFlowAssistant},
	{Name: "move_task", Scope: ScopeChatAct, Flow: RunnerFlowAssistant},
	{Name: "search_chat_history", Scope: ScopeChatAct, Flow: RunnerFlowAssistant},
}

func IsGitHubPullRequestScope(scope RunnerToolScope) bool {
	switch scope {
	case ScopeCodeReview, ScopeReviewCandidates, ScopeEnsureReviewers, ScopeCommentPullRequest, ScopeClosePullRequest, ScopeMergePullRequest:
		return true
	default:
		return false
	}
}

// Every flow receives these tools for now. Narrow the list here later.
var sharedRunnerScopes = []RunnerToolScope{
	ScopeMembersRead,
	ScopeOwnerRead,
	ScopeOwnerWrite,
	ScopeTasksRead,
	ScopeTasksCreate,
	ScopeTasksClose,
	ScopeChecksRead,
	ScopeChecksWrite,
	ScopeArtifactsRead,
	ScopeArtifactsWrite,
	ScopeChatAsk,
	ScopeChatPost,
}

// Flow tools work only in their flow. Task runs get the evidence scope from
// the run settings, see TaskCapabilityScopes.
var runnerFlowScopes = map[RunnerFlow][]RunnerToolScope{
	// Planning is a finite task run. It writes the plan with add_artifact.
	// It does not receive propose_plan.
	RunnerFlowPlanning:        withScopes(),
	RunnerFlowTask:            withScopes(ScopeTasksMove),
	RunnerFlowMergeConfidence: withScopes(ScopeMergeChecksWrite, ScopeTasksMove),
	// A schedule run has no task. It can find and create tasks, and move
	// tasks that wait in its own stage. It can attach its run to those
	// tasks, so the task timeline shows the run. It can label tasks its
	// automation created and archive them when idle.
	RunnerFlowSchedule: {ScopeTasksRead, ScopeTasksCreate, ScopeTasksClose, ScopeTasksMove, ScopeTasksAttach},
	// The assistant explains and directs work. It does not write artifacts,
	// checks, or pull requests. Automations do that work.
	RunnerFlowAssistant: {
		ScopeTasksRead,
		ScopeChecksRead,
		ScopeArtifactsRead,
		ScopePullRequestsRead,
		ScopeChatAsk,
		ScopeChatPost,
		ScopeChatAct,
	},
}

func withScopes(extra ...RunnerToolScope) []RunnerToolScope {
	return append(slices.Clone(sharedRunnerScopes), extra...)
}

func (f RunnerFlow) Valid() bool {
	_, ok := runnerFlowScopes[f]
	return ok
}

// ScopesForFlow returns the default scopes that a run of this flow receives.
func ScopesForFlow(flow RunnerFlow) []RunnerToolScope {
	return slices.Clone(runnerFlowScopes[flow])
}

// TaskCapabilityScopes returns the evidence scope when the artifact attach
// call turned it on for this run.
func TaskCapabilityScopes(environment []TaskEnvironmentVariable) []RunnerToolScope {
	if HasVisualEvidence(environment) || (HasArtifactUploadToken(environment) && !HasPublishLinks(environment)) {
		return []RunnerToolScope{ScopeEvidenceWrite}
	}
	return []RunnerToolScope{}
}

// AllowedRunnerTools returns the tool names that the scopes allow, in catalog
// order.
func AllowedRunnerTools(flow RunnerFlow, scopes []RunnerToolScope) []string {
	names := []string{}
	for _, tool := range runnerTools {
		if (tool.Flow == "" || tool.Flow == flow) && slices.Contains(scopes, tool.Scope) {
			names = append(names, tool.Name)
		}
	}
	return names
}

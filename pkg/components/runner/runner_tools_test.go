package runner

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAllowedRunnerTools(t *testing.T) {
	assert.Equal(t,
		[]string{"assign_task_owner", "suggest_task_owner"},
		AllowedRunnerTools(RunnerFlowTask, []RunnerToolScope{ScopeOwnerWrite, ScopeOwnerRead}),
	)
	assert.Equal(t, []string{"suggest_task_owner"}, AllowedRunnerTools(RunnerFlowTask, []RunnerToolScope{ScopeOwnerRead}))
	assert.Empty(t, AllowedRunnerTools(RunnerFlowTask, nil))
}

func TestReviewToolsRequireReviewerTask(t *testing.T) {
	scopes := []RunnerToolScope{"pull_requests:review"}
	assert.Equal(t, []string{"start_review_collection", "start_review_verification", "get_review_status"}, AllowedRunnerTools(RunnerFlowTask, scopes))
	assert.Empty(t, AllowedRunnerTools(RunnerFlowPlanning, scopes))
}

func TestFlowTools(t *testing.T) {
	// The agent tools docs page lists these tools for every run.
	shared := []string{
		"list_members", "assign_task_owner", "suggest_task_owner", "list_tasks", "get_task", "list_task_labels", "create_task", "close_task",
		"list_checks", "add_checks", "remove_checks",
		"list_artifacts", "get_artifact", "add_artifact", "remove_artifact",
	}
	for flow, extra := range map[RunnerFlow][]string{
		RunnerFlowPlanning:        {},
		RunnerFlowTask:            {"move_task"},
		RunnerFlowMergeConfidence: {"report_merge_check", "move_task"},
	} {
		want := append(append([]string{}, shared...), extra...)
		want = append(want, "ask_user", "post_message", "list_automations")
		assert.Equal(t, want, AllowedRunnerTools(flow, ScopesForFlow(flow)), flow)
	}
	assert.Equal(t, []string{
		"list_tasks", "get_task", "list_task_labels", "list_checks", "list_artifacts", "get_artifact", "list_pull_requests",
		"ask_user", "post_message", "list_automations", "list_runs", "get_run", "start_automation",
		"stop_run", "move_task", "search_chat_history",
	}, AllowedRunnerTools(RunnerFlowAssistant, ScopesForFlow(RunnerFlowAssistant)))
	assert.Empty(t, ScopesForFlow("deploy"))
	assert.Equal(t, []string{"list_tasks", "get_task", "list_task_labels", "create_task", "import_pull_request", "close_task", "move_task", "attach_task"}, AllowedRunnerTools(RunnerFlowSchedule, ScopesForFlow(RunnerFlowSchedule)))
}

func TestTaskCapabilityScopes(t *testing.T) {
	artifactToken := TaskEnvironmentVariable{Name: EnvSuperplaneArtifactToken, Value: "token"}
	visualEvidence := TaskEnvironmentVariable{Name: EnvSuperplaneVisualEvidence, Value: "yes"}
	publishLinks := TaskEnvironmentVariable{Name: EnvSuperplanePublishLinks, Value: "yes"}

	for name, test := range map[string]struct {
		environment []TaskEnvironmentVariable
		want        []RunnerToolScope
	}{
		"no artifact settings":          {nil, []RunnerToolScope{}},
		"visual evidence":               {[]TaskEnvironmentVariable{artifactToken, visualEvidence}, []RunnerToolScope{ScopeEvidenceWrite}},
		"artifact token without links":  {[]TaskEnvironmentVariable{artifactToken}, []RunnerToolScope{ScopeEvidenceWrite}},
		"links only":                    {[]TaskEnvironmentVariable{artifactToken, publishLinks}, []RunnerToolScope{}},
		"visual evidence and the links": {[]TaskEnvironmentVariable{artifactToken, visualEvidence, publishLinks}, []RunnerToolScope{ScopeEvidenceWrite}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, test.want, TaskCapabilityScopes(test.environment))
		})
	}
}

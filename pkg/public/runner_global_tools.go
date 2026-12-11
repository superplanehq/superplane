package public

import (
	"net/http"
	"slices"

	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
)

// taskChatActionTools are the assistant tools that the task chat feature gates.
var taskChatActionTools = []string{"start_automation", "stop_run", "move_task"}

func (s *Server) handleRunnerTools(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, "")
	if !ok {
		return
	}
	grants := runneraction.ActiveGitHubPullRequestScopes(database.DB(r.Context()), scope)
	scopes := slices.DeleteFunc(scope.Scopes, func(grant runneraction.RunnerToolScope) bool {
		return runneraction.IsGitHubPullRequestScope(grant) && !slices.Contains(grants, grant)
	})
	tools := runneraction.AllowedRunnerTools(scope.Flow, scopes)
	if scope.Flow == runneraction.RunnerFlowAssistant {
		tools = withoutDisabledTaskChatActions(tools, models.TaskChatFeatureEnabled(database.DB(r.Context()), scope.OrganizationID))
	}
	calls, err := s.registry.CallableActions()
	if err != nil {
		http.Error(w, "Action catalog unavailable", http.StatusInternalServerError)
		return
	}
	installations := map[string]*models.Integration{}
	for _, call := range calls {
		installation, checked := installations[call.Provider]
		if !checked {
			installation, _ = runnerIntegrationInstallation(r, scope, call.Provider)
			installations[call.Provider] = installation
		}
		if installation != nil && installation.HasCapabilityEnabled(call.Name) {
			tools = append(tools, call.ToolName)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": tools})
}

// withoutDisabledTaskChatActions removes the assistant action tools when the
// task chat feature is off. The assistant then cannot start, stop, or move work.
func withoutDisabledTaskChatActions(tools []string, enabled bool) []string {
	if enabled {
		return tools
	}
	return slices.DeleteFunc(tools, func(name string) bool {
		return slices.Contains(taskChatActionTools, name)
	})
}

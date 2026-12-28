package public

import (
	"net/http"
	"slices"

	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
)

func (s *Server) handleRunnerTools(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, "")
	if !ok {
		return
	}
	db := database.DB(r.Context())
	grants := runneraction.ActiveGitHubPullRequestScopes(db, scope)
	scopes := slices.DeleteFunc(scope.Scopes, func(grant runneraction.RunnerToolScope) bool {
		return runneraction.IsGitHubPullRequestScope(grant) && !slices.Contains(grants, grant)
	})
	tools := runneraction.AllowedRunnerTools(scope.Flow, scopes)
	labelsEnabled, err := models.OrganizationHasExperimentalFeatures(db, scope.OrganizationID, features.FeatureFactoryTaskLabels)
	if err != nil {
		http.Error(w, "Tool catalog unavailable", http.StatusInternalServerError)
		return
	}
	if !labelsEnabled {
		tools = slices.DeleteFunc(tools, func(name string) bool {
			return name == "list_task_labels" || name == "update_task_labels"
		})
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

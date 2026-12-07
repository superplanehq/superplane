package public

import (
	"net/http"
	"slices"

	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
)

func (s *Server) handleRunnerTools(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, "")
	if !ok {
		return
	}
	grants := runneraction.ActiveGitHubPullRequestScopes(database.DB(r.Context()), scope)
	scopes := slices.DeleteFunc(scope.Scopes, func(grant runneraction.RunnerToolScope) bool {
		return runneraction.IsGitHubPullRequestScope(grant) && !slices.Contains(grants, grant)
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"tools": runneraction.AllowedRunnerTools(scope.Flow, scopes),
	})
}

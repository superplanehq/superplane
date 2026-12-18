package public

import (
	"net/http"

	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
)

func (s *Server) handleRunnerGlobalSuggestOwners(w http.ResponseWriter, r *http.Request) {
	s.handleRunnerSuggestOwners(w, r, s.runnerOwnerTarget(runneraction.ScopeOwnerRead))
}

func (s *Server) handleRunnerGlobalAssignOwner(w http.ResponseWriter, r *http.Request) {
	s.handleRunnerAssignOwner(w, r, s.runnerOwnerTarget(runneraction.ScopeOwnerWrite))
}

// runnerOwnerTarget resolves the task of a runner token. Planning runs read
// the draft task from the session, because the draft can change during the
// session.
func (s *Server) runnerOwnerTarget(required runneraction.RunnerToolScope) ownerTargetLoader {
	return func(w http.ResponseWriter, r *http.Request) (*taskOwnerTarget, bool) {
		scope, ok := s.authenticateRunner(w, r, required)
		if !ok {
			return nil, false
		}
		if runnerScopeAllowsClosedTask(required) {
			return s.readableTaskOwnerTarget(w, r, scope)
		}
		return s.runnerTaskTarget(w, r, scope)
	}
}

func (s *Server) runnerTaskTarget(w http.ResponseWriter, r *http.Request, scope *runneraction.RunnerScope) (*taskOwnerTarget, bool) {
	if scope.Flow == runneraction.RunnerFlowPlanning {
		writeRunnerFlowMismatch(w)
		return nil, false
	}
	target, found := s.openTaskOwnerTarget(w, r, scope.OrganizationID, scope.FactoryID, scope.WorkOrderID)
	if !found {
		return nil, false
	}
	target.canvasID = scope.CanvasID
	target.canvasRunID = scope.CanvasRunID
	return target, true
}

func runnerScopeAllowsClosedTask(required runneraction.RunnerToolScope) bool {
	switch required {
	case runneraction.ScopeOwnerRead, runneraction.ScopeTasksRead, runneraction.ScopeArtifactsRead:
		return true
	default:
		return false
	}
}

// readableTaskOwnerTarget allows a closed task and rejects an archived task.
func (s *Server) readableTaskOwnerTarget(w http.ResponseWriter, r *http.Request, scope *runneraction.RunnerScope) (*taskOwnerTarget, bool) {
	if scope.Flow == runneraction.RunnerFlowPlanning {
		writeRunnerFlowMismatch(w)
		return nil, false
	}
	target, err := s.loadTaskOwnerTarget(r.Context(), scope.OrganizationID, scope.FactoryID, scope.WorkOrderID, "")
	if err != nil {
		writeMergeConfidenceLookupError(w, err)
		return nil, false
	}
	if target.order.IsArchived() {
		http.Error(w, "Task is archived", http.StatusConflict)
		return nil, false
	}
	target.canvasID = scope.CanvasID
	target.canvasRunID = scope.CanvasRunID
	return target, true
}

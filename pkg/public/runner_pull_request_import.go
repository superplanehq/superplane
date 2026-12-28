package public

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/models"
	"google.golang.org/grpc/status"
)

func (s *Server) handleRunnerImportPullRequest(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeTasksCreate)
	if !ok {
		return
	}
	if scope.Flow != runneraction.RunnerFlowSchedule || scope.WorkOrderID != uuid.Nil {
		http.Error(w, "Only workspace runs can import a pull request", http.StatusForbidden)
		return
	}
	var request struct {
		PullRequestURL string `json:"pull_request_url"`
		LineID         string `json:"line_id"`
		OwnerFromPR    bool   `json:"owner_from_pr"`
	}
	if err := decodeRunnerJSON(w, r, &request, runnerTaskMutationBodyMaxBytes); err != nil {
		return
	}
	lineID, err := uuid.Parse(request.LineID)
	if err != nil || lineID == uuid.Nil {
		http.Error(w, "Choose a workspace line", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	factory, err := models.FindFactory(database.DB(ctx), scope.OrganizationID, scope.FactoryID)
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}
	order, created, err := factoryactions.ImportPullRequestFromRun(ctx, s.ownerDeps(), factory, request.PullRequestURL, lineID, scope.CanvasRunID, request.OwnerFromPR)
	if err != nil {
		safe := status.Convert(grpc.SanitizeError(ctx, err))
		http.Error(w, safe.Message(), runtime.HTTPStatusFromCode(safe.Code()))
		return
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	_ = writeJSON(w, code, runnerCreateTaskView{runnerTaskViewFrom(s.BaseURL, factory, order), created})
}

package public

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type runnerTaskDetailView struct {
	runnerTaskView
	Description   string                        `json:"description"`
	Stage         *runnerStageView              `json:"stage,omitempty"`
	NextStage     *runnerStageView              `json:"next_stage,omitempty"`
	PreviousStage *runnerStageView              `json:"previous_stage,omitempty"`
	PullRequests  []runnerTaskPullRequestDetail `json:"pull_requests"`
	Relationships runnerTaskRelationships       `json:"relationships"`
}

type runnerRelatedTask struct {
	ID     string `json:"id"`
	Key    string `json:"key"`
	Title  string `json:"title"`
	State  string `json:"state"`
	Result string `json:"result,omitempty"`
}

type runnerTaskRelationships struct {
	Parent    *runnerRelatedTask  `json:"parent"`
	Children  []runnerRelatedTask `json:"children"`
	BlockedBy []runnerRelatedTask `json:"blocked_by"`
	Blocking  []runnerRelatedTask `json:"blocking"`
}

func runnerRelationshipsFrom(factory *models.Factory, links *models.WorkOrderRelationships) runnerTaskRelationships {
	ref := func(order models.WorkOrderRelationshipRef) runnerRelatedTask {
		return runnerRelatedTask{ID: order.ID.String(), Key: factory.WorkOrderKey(order.Number), Title: order.Title, State: order.State, Result: order.Result}
	}
	refs := func(orders []models.WorkOrderRelationshipRef) []runnerRelatedTask {
		rows := make([]runnerRelatedTask, 0, len(orders))
		for _, order := range orders {
			rows = append(rows, ref(order))
		}
		return rows
	}
	result := runnerTaskRelationships{Children: refs(links.Children), BlockedBy: refs(links.BlockedBy), Blocking: refs(links.Blocking)}
	if links.Parent != nil {
		parent := ref(*links.Parent)
		result.Parent = &parent
	}
	return result
}

type runnerStageView struct {
	Key  string `json:"key"`
	Name string `json:"name,omitempty"`
}

func runnerStage(stage models.FactoryLineStage, found bool) *runnerStageView {
	if !found {
		return nil
	}
	return &runnerStageView{Key: stage.Key, Name: stage.Name}
}

type runnerTaskPullRequestDetail struct {
	runnerPullRequestView
	HeadSHA string `json:"head_sha,omitempty"`
}

// handleRunnerGetTask finds one task from a reference in a webhook payload,
// such as a task key, a pull request, a commit, or the origin link of the task.
func (s *Server) handleRunnerGetTask(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeTasksRead)
	if !ok {
		return
	}
	query := r.URL.Query()
	task := strings.TrimSpace(query.Get("task"))
	pullRequest := strings.TrimSpace(query.Get("pull_request"))
	repository := strings.TrimSpace(query.Get("repository"))
	number := strings.TrimSpace(query.Get("number"))
	commit := strings.TrimSpace(query.Get("commit"))
	origin := strings.TrimSpace(query.Get("origin"))
	selectors := slices.DeleteFunc([]string{task, pullRequest, number, commit, origin}, func(value string) bool { return value == "" })
	if len(selectors) != 1 || (repository != "" && number == "") {
		http.Error(w, "Pass exactly one of task, pull_request, number with an optional repository, commit, or origin", http.StatusBadRequest)
		return
	}

	db := database.DB(r.Context())
	factoryModel, err := models.FindFactory(db, scope.OrganizationID, scope.FactoryID)
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}

	var order *models.FactoryWorkOrder
	switch {
	case task != "":
		order, err = factoryModel.FindWorkOrderByRef(db, task)
	case origin != "":
		order, err = factoryModel.FindLatestWorkOrderByOriginURL(db, origin)
		if err == nil && order == nil {
			err = models.ErrFactoryWorkOrderNotFound
		}
	case pullRequest != "":
		var found *models.FactoryPullRequest
		found, err = factoryModel.FindPullRequest(db, models.FactoryPullRequestLookup{URL: pullRequest})
		if err == nil {
			order, err = runnerPullRequestTask(db, factoryModel, []models.FactoryPullRequest{*found})
		}
	case number != "":
		parsed, parseErr := strconv.ParseInt(number, 10, 64)
		if parseErr != nil || parsed < 1 {
			http.Error(w, "number must be a positive integer", http.StatusBadRequest)
			return
		}
		var found []models.FactoryPullRequest
		found, err = factoryModel.ListPullRequestsByNumber(db, repository, parsed)
		if err == nil {
			order, err = runnerPullRequestTask(db, factoryModel, found)
		}
	default:
		var found []models.FactoryPullRequest
		found, err = factoryModel.ListPullRequestsByCommitSHA(db, commit)
		if err == nil {
			order, err = runnerPullRequestTask(db, factoryModel, found)
		}
	}
	var ambiguous *runnerAmbiguousTaskError
	if errors.As(err, &ambiguous) {
		http.Error(w, "Several tasks match: "+strings.Join(ambiguous.keys, ", ")+". Pass repository or a more exact selector", http.StatusConflict)
		return
	}
	if err == nil && order.IsArchived() {
		err = models.ErrFactoryWorkOrderNotFound
	}
	switch {
	case errors.Is(err, models.ErrFactoryWorkOrderNotFound), errors.Is(err, models.ErrFactoryPullRequestNotFound):
		http.Error(w, "Task not found", http.StatusNotFound)
		return
	case errors.Is(err, models.ErrFactoryPullRequestInvalid):
		http.Error(w, "pull_request must be a pull request URL", http.StatusBadRequest)
		return
	case err != nil:
		writeRunnerTaskError(w, err)
		return
	}

	view, err := s.runnerTaskDetail(db, factoryModel, order)
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}
	_ = writeJSON(w, http.StatusOK, view)
}

type runnerAmbiguousTaskError struct {
	keys []string
}

func (e *runnerAmbiguousTaskError) Error() string {
	return "several tasks match: " + strings.Join(e.keys, ", ")
}

// runnerPullRequestTask returns the one task of the pull requests. More than
// one task is ambiguous, so the error lists their keys.
func runnerPullRequestTask(tx *gorm.DB, factoryModel *models.Factory, pullRequests []models.FactoryPullRequest) (*models.FactoryWorkOrder, error) {
	var ids []uuid.UUID
	for _, pullRequest := range pullRequests {
		if !slices.Contains(ids, pullRequest.WorkOrderID) {
			ids = append(ids, pullRequest.WorkOrderID)
		}
	}
	if len(ids) == 0 {
		return nil, models.ErrFactoryWorkOrderNotFound
	}
	if len(ids) == 1 {
		return factoryModel.FindWorkOrder(tx, ids[0])
	}
	keys := make([]string, 0, len(ids))
	for _, id := range ids {
		order, err := factoryModel.FindWorkOrder(tx, id)
		if err != nil {
			return nil, err
		}
		keys = append(keys, factoryModel.WorkOrderKey(order.Number))
	}
	return nil, &runnerAmbiguousTaskError{keys: keys}
}

func (s *Server) runnerTaskDetail(tx *gorm.DB, factoryModel *models.Factory, order *models.FactoryWorkOrder) (runnerTaskDetailView, error) {
	view := runnerTaskDetailView{runnerTaskView: runnerTaskViewFrom(s.BaseURL, factoryModel, order), Description: order.Description}
	links, err := factoryModel.WorkOrderRelationships(tx, order.ID)
	if err != nil {
		return view, err
	}
	view.Relationships = runnerRelationshipsFrom(factoryModel, links)
	boardStage, err := models.WorkOrderBoardColumn(tx, order)
	if err != nil {
		return view, err
	}
	if boardStage != "" {
		view.Stage = &runnerStageView{Key: boardStage}
	}
	if order.IsOpen() {
		dispatch, err := order.LatestLineDispatch(tx)
		if err != nil && !errors.Is(err, models.ErrFactoryWorkOrderLineDispatchNotFound) {
			return view, err
		}
		if dispatch != nil && dispatch.CurrentStageKey != "" {
			key := dispatch.CurrentStageKey
			view.Stage = runnerStage(dispatch.StageByKey(key))
			if view.Stage == nil {
				view.Stage = &runnerStageView{Key: key}
			}
			view.NextStage = runnerStage(dispatch.NextStageAfter(key))
			view.PreviousStage = runnerStage(dispatch.PreviousStageBefore(key))
		}
	}
	pullRequests, err := factoryactions.ListTaskPullRequests(tx, order)
	if err != nil {
		return view, err
	}
	view.PullRequests = make([]runnerTaskPullRequestDetail, 0, len(pullRequests))
	for i := range pullRequests {
		detail := runnerTaskPullRequestDetail{runnerPullRequestView: runnerPullRequestViewFrom(&pullRequests[i])}
		if pullRequests[i].CurrentRevisionID != nil {
			revision, err := models.FindPullRequestRevision(tx, *pullRequests[i].CurrentRevisionID)
			if err != nil {
				return view, err
			}
			detail.HeadSHA = revision.SHA
		}
		view.PullRequests = append(view.PullRequests, detail)
	}
	return view, nil
}

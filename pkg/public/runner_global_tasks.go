package public

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	workersctx "github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	runnerTaskListMax              = models.DefaultFactoryWorkOrderListLimit
	runnerTaskStateParamMax        = 3
	runnerTaskTitleMaxRunes        = 256
	runnerTaskDescriptionMaxRunes  = 20000
	runnerArtifactTitleMaxRunes    = 1024
	runnerTaskCreateBodyMaxBytes   = 128 * 1024
	runnerTaskMutationBodyMaxBytes = 8 * 1024
)

type runnerCreateTaskRequest struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Origin      string   `json:"origin"`
	Labels      []string `json:"labels"`
}

type runnerCloseTaskRequest struct {
	Task   *string `json:"task"`
	Result string  `json:"result"`
}

var (
	errRunnerTaskClosed             = errors.New("Task is closed or archived")
	errRunnerArchiveTaskActive      = errors.New("Task has a running stage or an open pull request")
	errRunnerTaskNotCreator         = errors.New("This automation did not create the task")
	errRunnerTaskScope              = errors.New("Runner scope is invalid")
	errRunnerTaskCredentialCoverage = errors.New("cannot verify credential protection for this task")
	errRunnerTaskOriginCredential   = errors.New("Use an origin URL without credentials or invalid escapes")
	errRunnerTaskLabelCredential    = errors.New("Use label names without credentials")
	errRunnerTaskTitleTooLong       = fmt.Errorf("title must be at most %d characters", runnerTaskTitleMaxRunes)
	errRunnerTaskDescriptionTooLong = fmt.Errorf("description must be at most %d characters", runnerTaskDescriptionMaxRunes)
)

type runnerRemoveArtifactRequest struct {
	Key   string `json:"key"`
	Title string `json:"title"`
}

type runnerTaskView struct {
	ID     string                    `json:"id"`
	Key    string                    `json:"key"`
	Title  string                    `json:"title"`
	State  string                    `json:"state"`
	Result string                    `json:"result,omitempty"`
	URL    string                    `json:"url"`
	Origin *runnerTaskOrigin         `json:"origin,omitempty"`
	Labels []models.FactoryTaskLabel `json:"labels,omitzero"`
}

type runnerTaskOrigin struct {
	URL   string `json:"url"`
	Label string `json:"label,omitempty"`
}

func (s *Server) handleRunnerListTasks(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeTasksRead)
	if !ok {
		return
	}

	states, err := runnerTaskStates(r.URL.Query()["state"])
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	limit, err := runnerListLimit(r.URL.Query().Get("limit"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	db := database.DB(r.Context())
	factoryModel, err := models.FindFactory(db, scope.OrganizationID, scope.FactoryID)
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}

	// The filter and the returned labels must describe the same snapshot.
	var orders []models.FactoryWorkOrder
	err = db.Transaction(func(tx *gorm.DB) error {
		var err error
		orders, err = factoryModel.ListWorkOrderSummaries(tx, models.ListFactoryWorkOrdersFilters{
			States:          states,
			LabelNames:      r.URL.Query()["label"],
			Limit:           limit,
			ExcludeArchived: true,
		})
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}

	tasks := make([]runnerTaskView, 0, len(orders))
	for i := range orders {
		tasks = append(tasks, runnerTaskViewFrom(s.BaseURL, factoryModel, &orders[i]))
	}
	_ = writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (s *Server) handleRunnerCreateTask(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeTasksCreate)
	if !ok {
		return
	}

	var request runnerCreateTaskRequest
	if err := decodeRunnerJSON(w, r, &request, runnerTaskCreateBodyMaxBytes); err != nil {
		return
	}
	if len(request.Labels) > 0 && !authorizeRunnerTool(w, r, scope, runneraction.ScopeTaskLabelsWrite) {
		return
	}
	title := strings.TrimSpace(request.Title)
	description := strings.TrimSpace(request.Description)
	if err := validateRunnerTaskContent(title, description); err != nil {
		writeRunnerTaskError(w, err)
		return
	}

	origin := ""
	if strings.TrimSpace(request.Origin) != "" {
		origin = models.NormalizeWorkOrderOriginURL(request.Origin)
		if origin == "" {
			http.Error(w, "origin must be an http or https URL", http.StatusBadRequest)
			return
		}
	}

	db := database.DB(r.Context())
	factoryModel, err := models.FindFactory(db, scope.OrganizationID, scope.FactoryID)
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}

	// The run that calls this tool is the creator. Its link lets the task
	// show the run that created it.
	sourceRunID := scope.CanvasRunID
	var order *models.FactoryWorkOrder
	existed := false
	err = db.Transaction(func(tx *gorm.DB) error {
		if origin != "" {
			if err := factoryModel.LockWorkOrderOriginURL(tx, origin); err != nil {
				return err
			}
			existing, err := factoryModel.FindLatestWorkOrderByOriginURL(tx, origin)
			if err != nil {
				return err
			}
			if existing != nil && existing.State != models.FactoryWorkOrderStateClosed {
				order, existed = existing, true
				return nil
			}
		}
		redactor := s.loadRunnerRedactor(tx, scope, bearerToken(r.Header.Get("Authorization")), taskPublication)
		if redactor == nil {
			return errRunnerTaskCredentialCoverage
		}
		if origin != "" && !runnerTaskOriginIsSafe(origin, redactor.ContainsCredential) {
			return errRunnerTaskOriginCredential
		}
		for _, name := range request.Labels {
			display := models.TaskLabelDisplayName(name)
			if redactor.ContainsCredential(name) || redactor.ContainsCredential(display) {
				return errRunnerTaskLabelCredential
			}
		}
		title, description := redactor.RedactText(title), redactor.RedactText(description)
		if err := validateRunnerTaskContent(title, description); err != nil {
			return err
		}
		assignees, err := factoryModel.TasklessCreationAssignees(tx, sourceRunID)
		if err != nil {
			return err
		}
		var created *models.FactoryWorkOrder
		var createErr error
		if origin != "" {
			created, createErr = factoryModel.CreateWorkOrderWithOrigin(tx, title, description, nil, assignees, &sourceRunID, models.WorkOrderOrigin{URL: origin})
		} else {
			created, createErr = factoryModel.CreateWorkOrder(tx, title, description, nil, assignees, &sourceRunID)
		}
		if createErr != nil {
			return createErr
		}
		order = created
		if len(request.Labels) > 0 {
			_, err = order.UpdateLabels(tx, request.Labels, nil, runnerLabelActor(scope))
			return err
		}
		return nil
	})
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}
	if existed {
		_ = writeJSON(w, http.StatusOK, runnerCreateTaskView{runnerTaskViewFrom(s.BaseURL, factoryModel, order), false})
		return
	}

	workersctx.EmitWorkOrderCreated(db, factoryModel, order)
	publishRunnerTaskUpdate(factoryModel, order, factoryevents.EventTypeOrderStatusUpdated)
	_ = writeJSON(w, http.StatusCreated, runnerCreateTaskView{runnerTaskViewFrom(s.BaseURL, factoryModel, order), true})
}

func runnerTaskOriginIsSafe(origin string, containsCredential func(string) bool) bool {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.User != nil {
		return false
	}
	values := []string{origin, parsed.Host, parsed.Path, "?" + parsed.Fragment, models.OriginLabelFromURL(origin)}
	if slices.ContainsFunc(values, containsCredential) {
		return false
	}
	for param := range strings.SplitSeq(parsed.RawQuery, "&") {
		key, value, _ := strings.Cut(param, "=")
		decodedKey, keyErr := url.QueryUnescape(key)
		decodedValue, valueErr := url.QueryUnescape(value)
		// Apply the query key rules before decoded value delimiters change its shape.
		query := "?" + decodedKey + "=" + value
		if keyErr != nil || valueErr != nil || containsCredential(query) || containsCredential(decodedKey) || containsCredential(decodedValue) {
			return false
		}
	}
	return true
}

func validateRunnerTaskContent(title, description string) error {
	if title == "" {
		return models.ErrFactoryWorkOrderTitleRequired
	}
	if utf8.RuneCountInString(title) > runnerTaskTitleMaxRunes {
		return errRunnerTaskTitleTooLong
	}
	if utf8.RuneCountInString(description) > runnerTaskDescriptionMaxRunes {
		return errRunnerTaskDescriptionTooLong
	}
	return nil
}

// Created is false when a task that is not closed already had the origin.
type runnerCreateTaskView struct {
	runnerTaskView
	Created bool `json:"created"`
}

func (s *Server) handleRunnerCloseTask(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticateRunner(w, r, runneraction.ScopeTasksClose)
	if !ok {
		return
	}

	var request runnerCloseTaskRequest
	if err := decodeRunnerJSON(w, r, &request, runnerTaskMutationBodyMaxBytes); err != nil {
		return
	}
	if scope.Flow == runneraction.RunnerFlowSchedule {
		s.archiveRunnerCreatedTask(w, r, scope, request)
		return
	}

	target, ok := s.runnerTaskTarget(w, r, scope)
	if !ok {
		return
	}
	db := database.DB(r.Context())
	if request.Task != nil {
		own, err := target.factory.FindWorkOrderByRef(db, *request.Task)
		if err != nil || own.ID != target.order.ID {
			http.Error(w, "A task run can close only its own task. Remove task", http.StatusBadRequest)
			return
		}
	}
	result, err := runnerCloseResult(request.Result)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	fromState := target.order.State
	leftColumn, leftErr := models.WorkOrderBoardColumn(db, target.order)
	// Pass this run so close does not cancel the agent that called the tool.
	changed, err := target.order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{
		ToState:  models.FactoryWorkOrderStateClosed,
		Result:   result,
		Run:      &factoryevents.RunRef{ID: target.canvasRunID},
		App:      &factoryevents.AppRef{ID: target.canvasID},
		SkipSame: true,
	})
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}
	if !changed {
		http.Error(w, "Task is closed or archived", http.StatusConflict)
		return
	}
	order := target.order

	if leftErr != nil {
		log.WithError(leftErr).Warnf("Failed to read the column for order %s", order.ID)
	} else if leftColumn != "" {
		next, nextErr := models.WorkOrderBoardColumn(db, order)
		if nextErr != nil {
			log.WithError(nextErr).Warnf("Failed to read the column for order %s", order.ID)
		} else if leftColumn != next {
			if err := factoryactions.StartColumnLeaveCustomAutomations(db, target.factory, order, leftColumn, ""); err != nil {
				log.WithError(err).Warnf("Failed to start %s leave automation for order %s", leftColumn, order.ID)
			}
		}
	}
	if err := factoryactions.StartAutomaticTaskColumnCustomAutomations(db, target.factory, order, models.CanvasColumnKeyDone); err != nil {
		log.WithError(err).Warnf("Failed to start Done custom automation for order %s", order.ID)
	}
	publishRunnerTaskUpdate(target.factory, order, factoryevents.EventTypeOrderStatusUpdated)
	notification := messages.FactoryWorkOrderNotificationMessage{
		OrganizationID: target.factory.OrganizationID.String(),
		FactoryID:      target.factory.ID.String(),
		OrderID:        order.ID.String(),
		EventType:      factoryevents.EventTypeOrderStatusUpdated,
		FromState:      fromState,
		ToState:        models.FactoryWorkOrderStateClosed,
		Result:         result,
	}
	if err := notification.Publish(); err != nil {
		log.WithError(err).Warnf("Failed to publish work order notification for order %s", order.ID)
	}
	messages.PublishWorkOrderRunCancellations(db, order)
	_ = writeJSON(w, http.StatusOK, runnerTaskViewFrom(s.BaseURL, target.factory, order))
}

// A run with no task can archive a task that its own automation created
// while nothing works on it, for example a scan finding that is now fixed.
// Archived tasks do not block create_task, so a finding that returns gets a
// new task.
func (s *Server) archiveRunnerCreatedTask(w http.ResponseWriter, r *http.Request, scope *runneraction.RunnerScope, request runnerCloseTaskRequest) {
	if result := strings.ToLower(strings.TrimSpace(request.Result)); result != "" && result != models.FactoryWorkOrderResultArchived {
		http.Error(w, "A run with no task can only archive a task. Use result archived", http.StatusBadRequest)
		return
	}

	target, ok := s.runnerMutationTarget(w, r, scope, request.Task)
	if !ok {
		return
	}
	db := database.DB(r.Context())
	factoryModel, order := target.factory, target.order
	var fromState, leftColumn string
	err := db.Transaction(func(tx *gorm.DB) error {
		// Manual stage starts hold this lock until their work is visible.
		if err := target.lockForMutation(tx, scope); err != nil {
			return err
		}
		busy, err := order.HasActiveWork(tx, scope.CanvasRunID)
		if err != nil {
			return err
		}
		if busy {
			return errRunnerArchiveTaskActive
		}

		fromState = order.State
		leftColumn, err = models.WorkOrderBoardColumn(tx, order)
		if err != nil {
			log.WithError(err).Warnf("Failed to read the column for order %s", order.ID)
			leftColumn = ""
		}
		_, err = order.UpdateStatus(tx, models.FactoryWorkOrderStatusUpdate{
			ToState: models.FactoryWorkOrderStateClosed,
			Result:  models.FactoryWorkOrderResultArchived,
			Run:     &factoryevents.RunRef{ID: scope.CanvasRunID},
			App:     &factoryevents.AppRef{ID: scope.CanvasID},
		})
		return err
	})
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}
	factoryactions.PublishWorkOrderClosed(db, factoryModel.OrganizationID, factoryModel, order, nil, fromState, models.FactoryWorkOrderResultArchived, false, leftColumn)
	messages.PublishWorkOrderRunCancellations(db, order)
	_ = writeJSON(w, http.StatusOK, runnerTaskViewFrom(s.BaseURL, factoryModel, order))
}

// Only workspace runs can supply a task reference. Check the creator under
// the task lock before writing.
func (s *Server) runnerMutationTarget(w http.ResponseWriter, r *http.Request, scope *runneraction.RunnerScope, task *string) (*taskOwnerTarget, bool) {
	if scope.Flow != runneraction.RunnerFlowSchedule {
		if task != nil {
			http.Error(w, "Omit task. This run can change only its own task", http.StatusBadRequest)
			return nil, false
		}
		return s.runnerTaskTarget(w, r, scope)
	}
	if scope.WorkOrderID != uuid.Nil {
		http.Error(w, errRunnerTaskScope.Error(), http.StatusForbidden)
		return nil, false
	}
	if task == nil || strings.TrimSpace(*task) == "" {
		http.Error(w, "Pass task. This run has no task", http.StatusBadRequest)
		return nil, false
	}
	db := database.DB(r.Context())
	factoryModel, err := models.FindFactory(db, scope.OrganizationID, scope.FactoryID)
	if err != nil {
		writeRunnerTaskError(w, err)
		return nil, false
	}
	order, err := factoryModel.FindWorkOrderByRef(db, *task)
	if err != nil {
		writeRunnerTaskError(w, err)
		return nil, false
	}
	return &taskOwnerTarget{factory: factoryModel, order: order}, true
}

func (target *taskOwnerTarget) lockForMutation(tx *gorm.DB, scope *runneraction.RunnerScope) error {
	if err := target.order.LockForUpdate(tx); err != nil {
		return err
	}
	if target.order.FactoryID != scope.FactoryID || target.order.OrganizationID != scope.OrganizationID {
		return errRunnerTaskScope
	}
	if target.order.IsClosed() {
		return errRunnerTaskClosed
	}
	// Keep the same task-then-session lock order as task status changes.
	if scope.Flow == runneraction.RunnerFlowPlanning {
		if err := target.session.LockForUpdate(tx); err != nil {
			return err
		}
		if draft := target.session.DraftWorkOrderID; draft == nil || *draft != target.order.ID {
			return errRunnerTaskScope
		}
	}
	// The lock may have waited for a draft change or cancellation.
	if err := runneraction.ValidateRunnerScope(tx, scope); err != nil {
		return errRunnerTaskScope
	}
	if scope.Flow != runneraction.RunnerFlowSchedule {
		return nil
	}
	created, err := target.order.CreatedByCanvas(tx, scope.CanvasID)
	if err != nil {
		return err
	}
	if !created {
		return errRunnerTaskNotCreator
	}
	return nil
}

func (s *Server) handleRunnerRemoveArtifact(w http.ResponseWriter, r *http.Request) {
	target, ok := s.runnerOwnerTarget(runneraction.ScopeArtifactsWrite)(w, r)
	if !ok {
		return
	}

	var request runnerRemoveArtifactRequest
	if err := decodeRunnerJSON(w, r, &request, runnerTaskMutationBodyMaxBytes); err != nil {
		return
	}
	key := strings.TrimSpace(request.Key)
	title := strings.TrimSpace(request.Title)
	if len(key) > models.MaxFactoryWorkOrderArtifactKeyBytes {
		http.Error(w, fmt.Sprintf("key must be at most %d bytes", models.MaxFactoryWorkOrderArtifactKeyBytes), http.StatusBadRequest)
		return
	}
	if utf8.RuneCountInString(title) > runnerArtifactTitleMaxRunes {
		http.Error(w, fmt.Sprintf("title must be at most %d characters", runnerArtifactTitleMaxRunes), http.StatusBadRequest)
		return
	}

	db := database.DB(r.Context())
	if key != "" {
		artifact, err := findRunnerArtifactByKey(db, target.order, key)
		if err != nil {
			writeRunnerTaskError(w, err)
			return
		}
		key = *artifact.Key
		title = ""
	}
	removed, err := target.order.RemoveArtifact(db, key, title, nil)
	if err != nil {
		writeRunnerTaskError(w, err)
		return
	}

	publishRunnerTaskUpdate(target.factory, target.order, factoryevents.EventTypeOrderArtifactsCleared)
	_ = writeJSON(w, http.StatusOK, map[string]any{
		"id":    removed.ID.String(),
		"title": artifactTitle(removed.Data),
	})
}

func runnerTaskViewFrom(baseURL string, factoryModel *models.Factory, order *models.FactoryWorkOrder) runnerTaskView {
	result := order.Result
	if result == models.FactoryWorkOrderResultManualRejected {
		result = models.FactoryWorkOrderResultRejected
	}
	view := runnerTaskView{
		ID:     order.ID.String(),
		Key:    factoryModel.WorkOrderKey(order.Number),
		Title:  order.Title,
		State:  order.State,
		Result: result,
		URL:    runnerTaskURL(baseURL, factoryModel, order.Number),
		Labels: order.Labels,
	}
	if origin := order.Origin(); origin != nil {
		view.Origin = &runnerTaskOrigin{URL: origin.URL, Label: origin.Label}
	}
	return view
}

func runnerTaskURL(baseURL string, factoryModel *models.Factory, number int64) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	return fmt.Sprintf("%s/%s/workspaces/%s/task/%d", base, factoryModel.OrganizationID, factoryModel.RouteSegment(), number)
}

func runnerTaskStates(values []string) ([]string, error) {
	if len(values) > runnerTaskStateParamMax {
		return nil, fmt.Errorf("state must be draft, open, or closed")
	}
	seen := make(map[string]struct{}, len(values))
	states := make([]string, 0, len(values))
	for _, value := range values {
		state := strings.ToLower(strings.TrimSpace(value))
		switch state {
		case models.FactoryWorkOrderStateDraft, models.FactoryWorkOrderStateOpen, models.FactoryWorkOrderStateClosed:
		default:
			return nil, fmt.Errorf("state must be draft, open, or closed")
		}
		if _, ok := seen[state]; ok {
			continue
		}
		seen[state] = struct{}{}
		states = append(states, state)
	}
	return states, nil
}

func runnerListLimit(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return runnerTaskListMax, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		return 0, fmt.Errorf("limit must be a positive integer")
	}
	if value > runnerTaskListMax {
		return runnerTaskListMax, nil
	}
	return value, nil
}

func runnerCloseResult(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "completed":
		return models.FactoryWorkOrderResultCompleted, nil
	case "rejected":
		return models.FactoryWorkOrderResultManualRejected, nil
	case "failed":
		return models.FactoryWorkOrderResultFailed, nil
	default:
		return "", fmt.Errorf("result must be completed, rejected, or failed")
	}
}

func decodeRunnerJSON(w http.ResponseWriter, r *http.Request, dest any, maxBytes int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	decoder := json.NewDecoder(r.Body)
	err := decoder.Decode(dest)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err == nil {
		return nil
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		http.Error(w, "Request body is too large", http.StatusRequestEntityTooLarge)
		return err
	}
	http.Error(w, "Invalid JSON body", http.StatusBadRequest)
	return err
}

func publishRunnerTaskUpdate(factoryModel *models.Factory, order *models.FactoryWorkOrder, reason string) {
	if err := messages.PublishFactoryWorkOrderUpdated(factoryModel.ID.String(), order.ID.String(), reason); err != nil {
		log.WithError(err).Warnf("Failed to publish factory work order updated for order %s", order.ID)
	}
}

func writeRunnerTaskError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, models.ErrTaskLabelsDisabled):
		http.Error(w, "Not found", http.StatusNotFound)
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, models.ErrFactoryWorkOrderNotFound):
		http.Error(w, "Task not found", http.StatusNotFound)
	case errors.Is(err, errRunnerTaskClosed), errors.Is(err, errRunnerArchiveTaskActive):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, errRunnerTaskNotCreator), errors.Is(err, errRunnerTaskScope), errors.Is(err, errRunnerTaskCredentialCoverage):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, models.ErrInvalidTaskLabel), errors.Is(err, errRunnerTaskOriginCredential), errors.Is(err, errRunnerTaskLabelCredential):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, models.ErrFactoryWorkOrderArtifactNotFound):
		http.Error(w, "Artifact not found", http.StatusNotFound)
	case errors.Is(err, models.ErrFactoryWorkOrderArtifactInvalid), errors.Is(err, models.ErrFactoryWorkOrderTitleRequired),
		errors.Is(err, errRunnerTaskTitleTooLong), errors.Is(err, errRunnerTaskDescriptionTooLong):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, models.ErrSubscriptionOwnerRequired), errors.Is(err, models.ErrSubscriptionOwnerInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, models.ErrFactoryWorkOrderInvalidState):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		log.WithError(err).Error("runner task request failed")
		http.Error(w, "Task request failed", http.StatusInternalServerError)
	}
}

func artifactTitle(data datatypes.JSON) string {
	fields := map[string]any{}
	if err := json.Unmarshal(json.RawMessage(data), &fields); err != nil {
		return ""
	}
	title, _ := fields["title"].(string)
	return strings.TrimSpace(title)
}

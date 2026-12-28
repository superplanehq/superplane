package public

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/blob"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
)

const runnerLogSignedURLTTL = 15 * time.Minute
const legacyRunnerLogAccessWindow = 30 * 24 * time.Hour

func (s *Server) handleRunnerTaskLogs(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetUserFromContext(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	vars := mux.Vars(r)
	canvasID, err := uuid.Parse(strings.TrimSpace(vars["canvas_id"]))
	if err != nil {
		http.Error(w, "Invalid canvas id", http.StatusBadRequest)
		return
	}

	allowed, err := s.canReadCanvas(r.Context(), user, canvasID)
	if err != nil {
		middleware.SetServerError(r.Context(), err, nil)
		http.Error(w, "Authorization check failed", http.StatusInternalServerError)
		return
	}
	if !allowed {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	executionID, err := uuid.Parse(strings.TrimSpace(vars["execution_id"]))
	if err != nil {
		http.Error(w, "Invalid execution id", http.StatusBadRequest)
		return
	}
	access, err := runneraction.ResolveLiveLogAccess(database.DB(r.Context()), user.OrganizationID, canvasID, executionID)
	if err != nil {
		writeRunnerLiveLogSessionError(w, r, err)
		return
	}
	if access.Task.IsWaitingForLogs() {
		writeRunnerLogNotReady(w)
		return
	}
	cursor := r.URL.Query().Get("after")
	if runnerTaskNeverStarted(access.Task) {
		if cursor != "" {
			writeRunnerLogReset(w)
			return
		}
		writeRunnerLogState(w, models.RunnerTaskLogStateArchived, "")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if !s.authorizeRunnerLogs(w, r, user, access.Task) {
		return
	}
	s.serveRunnerTaskLogs(w, r, access.Task, cursor)
}

func runnerTaskNeverStarted(task *models.RunnerTask) bool {
	return task.Backend == models.RunnerTaskBackendIntegrated && task.StartedAt == nil &&
		(task.State == models.RunnerTaskStateCanceled || task.State == models.RunnerTaskStateFailed || task.State == models.RunnerTaskStateLost)
}

func (s *Server) authorizeRunnerLogs(w http.ResponseWriter, r *http.Request, user *models.User, task *models.RunnerTask) bool {
	if !task.HasUnclassifiedLogs() {
		return true
	}
	// Old logs can contain credentials that are no longer available to redact.
	finishedAt := task.CreatedAt
	if task.FinishedAt != nil {
		finishedAt = *task.FinishedAt
	}
	if task.IsTerminal() && time.Since(finishedAt) >= legacyRunnerLogAccessWindow {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "Task logs not found", http.StatusNotFound)
		return false
	}

	allowed, err := s.canReadLegacyRunnerLogs(r.Context(), user)
	if err != nil {
		middleware.SetServerError(r.Context(), err, nil)
		http.Error(w, "Authorization check failed", http.StatusInternalServerError)
		return false
	}
	if !allowed {
		http.Error(w, "Forbidden", http.StatusForbidden)
	}
	return allowed
}

func (s *Server) serveRunnerTaskLogs(
	w http.ResponseWriter,
	r *http.Request,
	task *models.RunnerTask,
	cursor string,
) {
	lifecycle, err := task.FindLifecycle(database.DB(r.Context()))
	if errors.Is(err, models.ErrTaskLogLifecycleNotFound) {
		if cursor != "" {
			writeRunnerLogReset(w)
			return
		}
		// The lifecycle row is created when the task starts. Until then the
		// execution already has a task ID, so this is a wait, not a missing log.
		if !task.IsTerminal() {
			writeRunnerLogNotReady(w)
			return
		}
		if task.Backend == models.RunnerTaskBackendIntegrated && task.StartedAt == nil {
			writeRunnerLogState(w, models.RunnerTaskLogStateArchived, "")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s.serveFinalRunnerTaskLog(w, r, task, nil)
		return
	}
	if err != nil {
		writeCouldNotReadTaskLogs(w, r, err)
		return
	}

	switch lifecycle.State {
	case models.RunnerTaskLogStateArchived:
		if cursor == "" {
			s.serveFinalRunnerTaskLog(w, r, task, lifecycle)
			return
		}
		if lifecycle.FinalCursor != nil && cursor == *lifecycle.FinalCursor {
			writeRunnerLogState(w, models.RunnerTaskLogStateArchived, cursor)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}

	store := runnerlogs.Current()
	if store == nil || store.Name() != lifecycle.ActiveStore {
		http.Error(w, "Active log storage is unavailable", http.StatusServiceUnavailable)
		return
	}
	result, err := store.ReadAfter(r.Context(), task.ID, cursor)
	if errors.Is(err, runnerlogs.ErrInvalidCursor) {
		if lifecycle.State == models.RunnerTaskLogStateArchived {
			writeRunnerLogReset(w)
			return
		}
		http.Error(w, "Invalid log cursor", http.StatusBadRequest)
		return
	}
	if errors.Is(err, runnerlogs.ErrNotFound) {
		if lifecycle.State == models.RunnerTaskLogStateActive ||
			lifecycle.State == models.RunnerTaskLogStateArchivable ||
			lifecycle.State == models.RunnerTaskLogStateArchiving {
			writeRunnerLogState(w, lifecycle.State, "0")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeRunnerLogReset(w)
		return
	}
	if err != nil {
		writeCouldNotReadTaskLogs(w, r, err)
		return
	}
	defer result.Content.Close()

	state := lifecycle.State
	if state == models.RunnerTaskLogStateArchived && lifecycle.FinalCursor != nil &&
		result.Cursor != *lifecycle.FinalCursor {
		state = models.RunnerTaskLogStateArchiving
	}
	writeRunnerLogState(w, state, result.Cursor)
	content, err := io.ReadAll(result.Content)
	if err != nil {
		writeCouldNotReadTaskLogs(w, r, err)
		return
	}
	if len(content) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	_, _ = w.Write(content)
}

func writeCouldNotReadTaskLogs(w http.ResponseWriter, r *http.Request, err error) {
	middleware.SetServerError(r.Context(), err, nil)
	http.Error(w, "Could not read task logs", http.StatusInternalServerError)
}

func writeRunnerLogState(w http.ResponseWriter, state, cursor string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(runnerlogs.HeaderState, state)
	w.Header().Set(runnerlogs.HeaderCursor, cursor)
}

func writeRunnerLogNotReady(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(runneraction.LiveLogErrorCodeHeader, runneraction.LiveLogSessionNotReadyErrorCode)
	http.Error(
		w,
		"Logs are not available for this execution yet. Check again shortly.",
		http.StatusNotFound,
	)
}

func writeRunnerLogReset(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(runnerlogs.HeaderState, models.RunnerTaskLogStateArchived)
	w.Header().Set(runnerlogs.HeaderReset, "true")
	w.WriteHeader(http.StatusConflict)
}

func (s *Server) serveFinalRunnerTaskLog(
	w http.ResponseWriter,
	r *http.Request,
	task *models.RunnerTask,
	lifecycle *models.RunnerTaskLogLifecycle,
) {
	provider := blob.Current()
	key := ""
	cursor := ""
	if lifecycle != nil {
		if lifecycle.FinalObjectKey != nil {
			key = *lifecycle.FinalObjectKey
		}
		if lifecycle.FinalCursor != nil {
			cursor = *lifecycle.FinalCursor
		}
	}
	if key == "" {
		installationID, err := models.GetInstallationID(database.DB(r.Context()))
		if err != nil {
			writeCouldNotReadTaskLogs(w, r, err)
			return
		}
		key = runnerlogs.FinalKey(installationID, task.OrganizationID, task.ID)
	}
	info, err := provider.Head(r.Context(), key)
	if errors.Is(err, blob.ErrNotFound) {
		http.Error(w, "Task logs not found", http.StatusNotFound)
		return
	}
	if err != nil {
		writeCouldNotReadTaskLogs(w, r, err)
		return
	}

	if info.Size == 0 {
		writeRunnerLogState(w, models.RunnerTaskLogStateArchived, cursor)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	// Use signed URLs only for archives from tasks that did not receive credentials.
	if !task.HasUnclassifiedLogs() && !*task.LogContainsSecrets {
		signedURL, signErr := provider.SignedGetURL(r.Context(), key, runnerLogSignedURLTTL)
		if signErr == nil {
			writeRunnerLogState(w, models.RunnerTaskLogStateArchived, cursor)
			w.Header().Set(runnerlogs.HeaderURL, signedURL)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !errors.Is(signErr, blob.ErrSignedURLUnsupported) {
			writeCouldNotReadTaskLogs(w, r, signErr)
			return
		}
	}

	reader, err := provider.Get(r.Context(), key)
	if err != nil {
		writeCouldNotReadTaskLogs(w, r, err)
		return
	}
	defer reader.Close()
	writeRunnerLogState(w, models.RunnerTaskLogStateArchived, cursor)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size, 10))
	if _, err := io.Copy(w, reader); err != nil && r.Context().Err() == nil {
		log.WithError(err).WithField("task_id", task.ID).Error("failed to send archived runner task logs")
	}
}

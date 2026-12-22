package runnerapi

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	runnerclientapi "github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	"gorm.io/gorm"
)

func (s *Server) uploadTaskLogChunk(w http.ResponseWriter, r *http.Request) {
	runner, ok := runnerFromContext(r.Context())
	if !ok {
		http.Error(w, "runner authentication is required", http.StatusUnauthorized)
		return
	}

	taskID, err := uuid.Parse(mux.Vars(r)["task_id"])
	if err != nil {
		http.Error(w, "invalid task ID", http.StatusBadRequest)
		return
	}
	sequence, err := strconv.ParseInt(mux.Vars(r)["sequence"], 10, 64)
	if err != nil || sequence < 0 {
		http.Error(w, "invalid chunk sequence", http.StatusBadRequest)
		return
	}

	maxUploadBytes := runnerclientapi.DefaultLogUploadPolicy().MaxUploadBytes()
	content, err := io.ReadAll(io.LimitReader(r.Body, maxUploadBytes+1))
	if err != nil {
		http.Error(w, "failed to read log chunk", http.StatusBadRequest)
		return
	}
	if int64(len(content)) > maxUploadBytes {
		http.Error(w, "log chunk exceeds the upload limit", http.StatusRequestEntityTooLarge)
		return
	}

	store := runnerlogs.Current()
	if store == nil {
		http.Error(w, "log storage is unavailable", http.StatusServiceUnavailable)
		return
	}

	tx := database.DB(r.Context())
	task, err := models.FindRunnerTask(tx, taskID)
	if errors.Is(err, models.ErrRunnerTaskNotFound) ||
		(err == nil && (task.RunnerID == nil || *task.RunnerID != runner.ID)) {
		err = models.ErrTaskLogLifecycleNotFound
	}
	var lifecycle *models.RunnerTaskLogLifecycle
	if err == nil {
		lifecycle, err = task.FindLifecycle(tx)
	}
	if err == nil && lifecycle.ActiveStore != store.Name() {
		err = models.ErrTaskLogLifecycleNotFound
	}
	if err == nil && (task.IsTerminal() || lifecycle.State != models.RunnerTaskLogStateActive) {
		err = models.ErrTaskLogLifecycleClosed
	}
	var appendResult runnerlogs.AppendResult
	if err == nil {
		content, err = s.redactLogChunk(tx, task, lifecycle, content)
	}
	if err == nil {
		appendResult, err = store.Append(r.Context(), taskID, sequence, content)
	}
	switch {
	case err == nil:
		writeLogUploadResponse(w, appendResult.Truncated)
	case errors.Is(err, models.ErrTaskLogLifecycleNotFound):
		http.Error(w, "task log lifecycle not found", http.StatusNotFound)
	case errors.Is(err, runnerlogs.ErrSequenceConflict):
		http.Error(w, "log chunk sequence is not next", http.StatusConflict)
	case errors.Is(err, models.ErrTaskLogLifecycleClosed):
		http.Error(w, "task log lifecycle is closed", http.StatusConflict)
	default:
		http.Error(w, "failed to upload log chunk", http.StatusInternalServerError)
	}
}

func (s *Server) redactLogChunk(tx *gorm.DB, task *models.RunnerTask, lifecycle *models.RunnerTaskLogLifecycle, content []byte) ([]byte, error) {
	ciphertext, err := s.ensureLogRedaction(tx, task, lifecycle)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) == 0 {
		return content, nil
	}
	redactor, err := runnerlogs.OpenRedaction(tx.Statement.Context, encryption.ForDB(tx, s.encryptor), task.ID, ciphertext)
	if err != nil {
		return nil, err
	}
	var redacted bytes.Buffer
	_, err = redactor.WriteNDJSON(&redacted, bytes.NewReader(content))
	return redacted.Bytes(), err
}

func (s *Server) ensureLogRedaction(tx *gorm.DB, task *models.RunnerTask, lifecycle *models.RunnerTaskLogLifecycle) ([]byte, error) {
	if len(lifecycle.RedactionCiphertext) > 0 || !task.HasUnclassifiedLogs() {
		return lifecycle.RedactionCiphertext, nil
	}
	// Tasks started before deployment can still have unredacted logs in the active store.
	ctx := tx.Statement.Context
	encryptor := encryption.ForDB(tx, s.encryptor)
	payload, err := encryptor.Decrypt(ctx, task.PayloadCiphertext, []byte(task.ID.String()))
	if err != nil {
		return nil, err
	}
	ciphertext, err := runnerlogs.SealRedaction(ctx, encryptor, task.ID, payload)
	if err != nil || len(ciphertext) == 0 {
		return nil, err
	}
	saved, err := task.InitializeLogRedaction(tx, ciphertext)
	if err != nil || saved {
		return ciphertext, err
	}
	// Credential registration can supply newer redaction values during recovery.
	current, err := task.FindLifecycle(tx)
	if err != nil {
		return nil, err
	}
	if current.State != models.RunnerTaskLogStateActive {
		return nil, models.ErrTaskLogLifecycleClosed
	}
	return current.RedactionCiphertext, nil
}

func writeLogUploadResponse(w http.ResponseWriter, stop bool) {
	action := runnerclientapi.LogUploadActionContinue
	if stop {
		action = runnerclientapi.LogUploadActionStop
	}
	policy := runnerclientapi.DefaultLogUploadPolicy()
	w.Header().Set(runnerclientapi.HeaderLogUploadAction, action)
	w.Header().Set(
		runnerclientapi.HeaderLogTargetChunkBytes,
		strconv.FormatInt(policy.TargetChunkBytes, 10),
	)
	w.Header().Set(
		runnerclientapi.HeaderLogFlushMinimumMS,
		strconv.FormatInt(policy.PartialFlushMinimumMS, 10),
	)
	w.Header().Set(
		runnerclientapi.HeaderLogFlushMaximumMS,
		strconv.FormatInt(policy.PartialFlushMaximumMS, 10),
	)
	w.WriteHeader(http.StatusNoContent)
}

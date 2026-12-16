package runnerapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) issueCursorCredential(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	authenticated, ok := runnerFromContext(r.Context())
	token, tokenOK := bearerToken(r)
	if !ok || !tokenOK {
		writeError(w, http.StatusUnauthorized, "runner credential is required")
		return
	}
	id, err := uuid.Parse(mux.Vars(r)["task_id"])
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid task ID")
		return
	}
	var key []byte
	defer func() { clear(key) }()
	err = database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		runner, err := models.FindRunner(tx.Clauses(lock), authenticated.ID)
		if err != nil {
			return err
		}
		if _, err := models.FindRunnerByAccessTokenHash(tx.Clauses(clause.Locking{Strength: "SHARE", Table: clause.Table{Name: "runner_credentials"}}), crypto.HashToken(token)); err != nil {
			return err
		}
		task, err := models.FindRunnerTask(tx.Clauses(lock), id)
		if err != nil {
			return err
		}
		if task.RunnerID == nil || *task.RunnerID != runner.ID {
			return models.ErrRunnerTaskNotFound
		}
		if task.CursorAuthorization.Data() == nil || task.StartedAt == nil || task.State != models.RunnerTaskStateRunning {
			return models.ErrCursorRunIneligible
		}
		payload, err := s.encryptor.Decrypt(r.Context(), task.PayloadCiphertext, []byte(id.String()))
		if err != nil {
			return err
		}
		var spec api.TaskPayload
		if json.Unmarshal(payload, &spec) != nil || !spec.CursorSubscription || spec.ExecutionMode != "host" || spec.DockerImage != "" {
			return models.ErrCursorRunIneligible
		}
		timeout := api.DefaultExecutionTimeoutSeconds
		if spec.ExecutionTimeoutSeconds != nil && *spec.ExecutionTimeoutSeconds > 0 {
			timeout = *spec.ExecutionTimeoutSeconds
		}
		if !time.Now().Before(task.StartedAt.Add(time.Duration(timeout) * time.Second)) {
			return models.ErrCursorRunIneligible
		}
		connection, err := task.AdmitCursorCredential(tx, runner)
		if err != nil {
			return err
		}
		key, err = encryption.ForDB(tx, s.encryptor).Decrypt(r.Context(), connection.CredentialCiphertext, []byte(connection.ID.String()))
		if err == nil && (len(key) == 0 || len(key) > 16384) {
			return models.ErrCursorRunConnection
		}
		return err
	})
	if err != nil {
		status := http.StatusInternalServerError
		var busy *models.CodexConnectionBusyError
		switch {
		case errors.Is(err, models.ErrRunnerCredentialNotFound):
			status = http.StatusUnauthorized
		case errors.Is(err, models.ErrRunnerTaskNotFound):
			status = http.StatusNotFound
		case models.IsPermanentSubscriptionAdmissionError(err), errors.Is(err, gorm.ErrRecordNotFound):
			status = http.StatusForbidden
		case errors.As(err, &busy):
			status = http.StatusServiceUnavailable
		}
		writeError(w, status, "Cursor credential is unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(key)
}

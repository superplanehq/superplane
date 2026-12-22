package public

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/google/uuid"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/runners/api"
	runnerlogs "github.com/superplanehq/superplane/pkg/runners/logs"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Keep the provider rotation committed even if the log state cannot be saved.
func (s *Server) recordCodexIssuedCredentials(ctx context.Context, scope *runner.CodexSubscriptionScope, issued []string) error {
	return database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		task, err := models.FindRunnerTask(tx.Clauses(clause.Locking{Strength: "UPDATE"}), scope.TaskID)
		if errors.Is(err, models.ErrRunnerTaskNotFound) && scope.FactoryID == uuid.Nil {
			// A sign-in lease can outlive its task. There are no task logs to classify.
			return nil
		}
		if err != nil {
			return err
		}
		if task.IsTerminal() || task.CancelRequestedAt != nil || s.encryptor == nil {
			return models.ErrCodexConnectionStale
		}
		encryptor := encryption.ForDB(tx, s.encryptor)
		if err := recordCodexLogCredentials(tx, encryptor, task, issued); err != nil {
			return err
		}
		if scope.Refinement {
			return recordCodexRefinementCredentials(tx, encryptor, task, issued)
		}
		return nil
	})
}

func recordCodexLogCredentials(tx *gorm.DB, encryptor crypto.Encryptor, task *models.RunnerTask, issued []string) error {
	ctx := tx.Statement.Context
	lifecycle, err := task.FindLifecycle(tx.Clauses(clause.Locking{Strength: "UPDATE"}))
	if errors.Is(err, models.ErrTaskLogLifecycleNotFound) && task.HasUnclassifiedLogs() {
		return nil
	}
	if err != nil {
		return err
	}
	if lifecycle.State != models.RunnerTaskLogStateActive {
		return models.ErrCodexConnectionStale
	}
	var spec api.TaskPayload
	if len(lifecycle.RedactionCiphertext) == 0 {
		plain, err := encryptor.Decrypt(ctx, task.PayloadCiphertext, []byte(task.ID.String()))
		if err != nil {
			return err
		}
		if json.Unmarshal(plain, &spec) != nil {
			return models.ErrCodexConnectionStale
		}
	}
	ciphertext, err := runnerlogs.ExtendRedaction(ctx, encryptor, task.ID, lifecycle.RedactionCiphertext, spec, issued...)
	if err != nil {
		return err
	}
	return task.SaveLogRedaction(tx, ciphertext)
}

func recordCodexRefinementCredentials(tx *gorm.DB, encryptor crypto.Encryptor, task *models.RunnerTask, issued []string) error {
	if task.State != models.RunnerTaskStateRunning {
		return models.ErrCodexConnectionStale
	}
	ctx := tx.Statement.Context
	associatedData := []byte(task.ID.String())
	plain, err := encryptor.Decrypt(ctx, task.PayloadCiphertext, associatedData)
	if err != nil {
		return err
	}
	var stored runner.StoredRunnerTaskPayload
	if json.Unmarshal(plain, &stored) != nil || stored.ID != task.ID.String() ||
		!stored.IsolateRefinementEnv || !runner.UsesCodexSubscription(stored.Environment) {
		return models.ErrCodexConnectionStale
	}
	credentials := stored.CodexRefinementCredentials
	for _, value := range issued {
		if value != "" && !slices.Contains(credentials, value) {
			credentials = append(credentials, value)
		}
	}
	if len(credentials) == len(stored.CodexRefinementCredentials) {
		return nil
	}
	encoded, err := json.Marshal(credentials)
	if err != nil {
		return err
	}
	if len(encoded) > maxCodexSubscriptionBodyBytes {
		return models.ErrCodexConnectionStale
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(plain, &document); err != nil {
		return err
	}
	document[runner.CodexRefinementCredentialsField] = encoded
	plain, err = json.Marshal(document)
	if err != nil {
		return err
	}
	ciphertext, err := encryptor.Encrypt(ctx, plain, associatedData)
	if err != nil {
		return err
	}
	return task.UpdateRunningPayload(tx, ciphertext)
}

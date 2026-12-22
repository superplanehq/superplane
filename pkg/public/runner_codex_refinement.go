package public

import (
	"context"
	"encoding/json"
	"slices"

	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Record the issued values before sending them. Task completion discards the
// encrypted payload, so credentials do not outlive the task that received them.
func (s *Server) recordCodexCredentials(ctx context.Context, scope *runner.CodexSubscriptionScope, issued []string, offer string) error {
	// The provider transaction has committed. Never wait for completion's
	// task lock while holding the shared connection lock.
	return database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		task, err := models.FindRunnerTask(tx.Clauses(clause.Locking{Strength: "UPDATE"}), scope.TaskID)
		if err != nil {
			return err
		}
		if task.CancelRequestedAt != nil || s.encryptor == nil || task.OrganizationID != scope.OrganizationID {
			return models.ErrCodexConnectionStale
		}
		encryptor := encryption.ForDB(tx, s.encryptor)
		associatedData := []byte(task.ID.String())
		plain, err := encryptor.Decrypt(ctx, task.PayloadCiphertext, associatedData)
		if err != nil {
			return err
		}
		var stored runner.StoredRunnerTaskPayload
		if json.Unmarshal(plain, &stored) != nil || stored.ID != task.ID.String() || stored.IsolateRefinementEnv != scope.Refinement {
			return models.ErrCodexConnectionStale
		}
		if !scope.Refinement && stored.CodexImplement == nil {
			// Other subscription runs and legacy tasks cannot gain publication access.
			return nil
		}
		if task.State != models.RunnerTaskStateRunning || !runner.UsesCodexSubscription(stored.Environment) {
			return models.ErrCodexConnectionStale
		}
		if scope.Refinement {
			plain, err = appendRefinementCredentials(plain, stored, issued)
			if err != nil || plain == nil {
				return err
			}
		} else {
			if stored.CodexImplement.Scope != *scope {
				return models.ErrCodexConnectionStale
			}
			if _, err := stored.ValidateCodexImplement(tx, task.ID, task.OrganizationID); err != nil {
				return err
			}
			if err := stored.CodexImplement.RecordCredentials(issued, offer); err != nil {
				return err
			}
			plain, err = json.Marshal(stored)
			if err != nil {
				return err
			}
		}
		ciphertext, err := encryptor.Encrypt(ctx, plain, associatedData)
		if err != nil {
			return err
		}
		return task.UpdateRunningPayload(tx, ciphertext)
	})
}

func appendRefinementCredentials(plain []byte, stored runner.StoredRunnerTaskPayload, issued []string) ([]byte, error) {
	credentials := stored.CodexRefinementCredentials
	for _, value := range issued {
		if value != "" && !slices.Contains(credentials, value) {
			credentials = append(credentials, value)
		}
	}
	if len(credentials) == len(stored.CodexRefinementCredentials) {
		return nil, nil
	}
	encoded, err := json.Marshal(credentials)
	if err != nil {
		return nil, err
	}
	if len(encoded) > maxCodexSubscriptionBodyBytes {
		return nil, models.ErrCodexConnectionStale
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(plain, &document); err != nil {
		return nil, err
	}
	document[runner.CodexRefinementCredentialsField] = encoded
	return json.Marshal(document)
}

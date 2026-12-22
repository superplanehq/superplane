package public

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/google/uuid"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// Record the issued values before sending them. Task completion discards the
// encrypted payload, so credentials do not outlive the task that received them.
func (s *Server) recordCodexRefinementCredentials(ctx context.Context, tx *gorm.DB, taskID uuid.UUID, issued []string) error {
	task, err := models.FindRunnerTask(tx, taskID)
	if err != nil {
		return err
	}
	if task.State != models.RunnerTaskStateRunning || task.CancelRequestedAt != nil || s.encryptor == nil {
		return models.ErrCodexConnectionStale
	}
	encryptor := encryption.ForDB(tx, s.encryptor)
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

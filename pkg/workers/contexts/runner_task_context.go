package contexts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	runnerapi "github.com/superplanehq/superplane/pkg/runners/api"
	runnercontrol "github.com/superplanehq/superplane/pkg/runners/control"
	"gorm.io/gorm"
)

type RunnerTaskContext struct {
	tx             *gorm.DB
	encryptor      crypto.Encryptor
	organizationID uuid.UUID
	runID          uuid.UUID
	snapshotID     string
	snapshot       *core.RunnerTask
	snapshotError  error
	cursor         *CursorSubscriptionContext
}

func NewRunnerTaskContext(
	tx *gorm.DB,
	encryptor crypto.Encryptor,
	organizationID uuid.UUID,
) *RunnerTaskContext {
	return &RunnerTaskContext{
		tx:             tx,
		encryptor:      encryption.ForDB(tx, encryptor),
		organizationID: organizationID,
	}
}

func (c *RunnerTaskContext) WithRun(runID uuid.UUID) *RunnerTaskContext {
	c.runID = runID
	return c
}

func (c *RunnerTaskContext) admitCodexPublication(id uuid.UUID, stored *runner.StoredRunnerTaskPayload) error {
	implement, err := runner.IsImplementRun(c.tx, c.runID)
	if err != nil {
		return err
	}
	if implement && os.Getenv("SUPERPLANE_CODEX_SUBSCRIPTION_IMPLEMENT") != "yes" {
		return errors.New("use an API key for Codex Implement until ChatGPT subscription pull requests are enabled")
	}
	if !implement && !stored.HasScheduledTaskPublicationScope() {
		return nil
	}
	for _, variable := range stored.Environment {
		if variable.Name != runner.EnvCodexSubscriptionToken {
			continue
		}
		scope, err := runner.ParseCodexSubscriptionToken(jwt.NewSigner(strings.TrimSpace(os.Getenv("JWT_SECRET"))), variable.Value)
		if err != nil {
			return models.ErrCodexConnectionStale
		}
		return stored.AdmitCodexPublication(c.tx, id, c.organizationID, c.runID, *scope)
	}
	return models.ErrCodexConnectionStale
}

func (c *RunnerTaskContext) Create(rawID, fleetID string, payload []byte) error {
	if c.encryptor == nil {
		return errors.New("runner task encryptor is required")
	}
	id, err := uuid.Parse(rawID)
	if err != nil {
		return fmt.Errorf("invalid runner task ID: %w", err)
	}
	var spec runnerapi.TaskPayload
	if err := json.Unmarshal(payload, &spec); err != nil {
		return fmt.Errorf("runner task payload must be valid JSON: %w", err)
	}
	if spec.CursorSubscription != (c.cursor != nil) || (spec.CursorSubscription && (spec.ExecutionMode != "host" || spec.DockerImage != "" || spec.ClaudeSubscription)) {
		return models.ErrCursorRunIneligible
	}
	for _, entry := range spec.Environment {
		if entry.Name == "SUPERPLANE_CURSOR_CREDENTIAL_SOCKET" || entry.Name == runnerapi.CursorSubscriptionProxyEnvironment {
			return models.ErrCursorRunIneligible
		}
	}
	if _, err := spec.LogSecrets(); err != nil {
		return err
	}
	policy := runnerapi.DefaultLogUploadPolicy()
	spec.LogUploadPolicy = &policy
	stored := runner.StoredRunnerTaskPayload{TaskPayload: spec}
	// ChatGPT sign-in and catalog refresh use login leases without a canvas run.
	if c.runID != uuid.Nil && runner.UsesCodexSubscription(spec.Environment) && !spec.IsolateRefinementEnv {
		if err := c.admitCodexPublication(id, &stored); err != nil {
			return err
		}
	}
	payload, err = json.Marshal(stored)
	if err != nil {
		return fmt.Errorf("marshal runner task payload: %w", err)
	}
	return c.tx.Transaction(func(tx *gorm.DB) error {
		fleet, err := models.FindEnabledRunnerFleetForOrganization(tx, c.organizationID, fleetID)
		if err != nil {
			return err
		}
		if err := fleet.RequireAdmission(tx); err != nil {
			return err
		}
		if c.cursor != nil {
			if err := fleet.RequireCursorSupport(); err != nil {
				return err
			}
			if err := c.cursor.Reserve(tx, id, fleet.RunnerVersion, spec.Authorization); err != nil {
				return err
			}
		}
		if err := fleet.RequireComputeCredit(tx, c.organizationID); err != nil {
			return err
		}
		encrypted, err := encryption.ForDB(tx, c.encryptor).Encrypt(
			context.Background(),
			payload,
			[]byte(id.String()),
		)
		if err != nil {
			return fmt.Errorf("encrypt runner task payload: %w", err)
		}

		now := time.Now()
		task := &models.RunnerTask{
			ID:                id,
			OrganizationID:    c.organizationID,
			FleetID:           fleet.ID,
			Backend:           models.RunnerTaskBackendIntegrated,
			State:             models.RunnerTaskStatePending,
			PayloadCiphertext: encrypted,
			QueuedAt:          now,
			CreatedAt:         now,
			UpdatedAt:         now,
		}
		return tx.Create(task).Error
	})
}

func (c *RunnerTaskContext) Find(rawID string) (*core.RunnerTask, error) {
	if c.snapshotID != "" && rawID == c.snapshotID {
		return c.snapshot, c.snapshotError
	}
	task, err := c.find(rawID)
	if err != nil {
		return nil, err
	}

	var exitCode *int
	if task.ExitCode != nil {
		value := int(*task.ExitCode)
		exitCode = &value
	}
	errorMessage := ""
	if task.ErrorMessage != nil {
		errorMessage = *task.ErrorMessage
	}
	result := json.RawMessage(nil)
	if len(task.Result) > 0 {
		result = append(result, task.Result...)
	}
	return &core.RunnerTask{
		ID:           task.ID.String(),
		State:        task.State,
		Result:       result,
		ExitCode:     exitCode,
		ErrorMessage: errorMessage,
		ReservedAt:   task.ReservedAt,
		StartedAt:    task.StartedAt,
		FinishedAt:   task.FinishedAt,
	}, nil
}

func (c *RunnerTaskContext) RequestCancel(rawID string) error {
	if rawID == c.snapshotID {
		c.snapshotID = ""
		c.snapshot = nil
		c.snapshotError = nil
	}
	task, err := c.find(rawID)
	if err != nil {
		return err
	}
	if err := task.RequestCancel(c.tx, time.Now()); err != nil {
		return err
	}
	if task.RunnerID != nil {
		_ = runnercontrol.Publish(runnercontrol.Notification{
			RunnerID: task.RunnerID.String(),
		})
	}
	return nil
}

func (c *RunnerTaskContext) find(rawID string) (*models.RunnerTask, error) {
	id, err := uuid.Parse(rawID)
	if err != nil {
		return nil, fmt.Errorf("invalid runner task ID: %w", err)
	}
	task, err := models.FindRunnerTask(c.tx, id)
	if err != nil {
		return nil, err
	}
	if task.OrganizationID != c.organizationID {
		return nil, models.ErrRunnerTaskNotFound
	}
	return task, nil
}

var _ core.RunnerTaskContext = (*RunnerTaskContext)(nil)

// WithSnapshot keeps task status and dependent completion data consistent within one hook.
func (c *RunnerTaskContext) WithSnapshot(rawID string) *RunnerTaskContext {
	if rawID == "" {
		return c
	}
	c.snapshot, c.snapshotError = c.Find(rawID)
	c.snapshotID = rawID
	return c
}

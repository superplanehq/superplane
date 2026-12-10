package contexts

import (
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"

	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type claudeSubscriptionContext struct {
	tx *gorm.DB

	organizationID uuid.UUID
	factoryID      uuid.UUID
	runID          uuid.UUID
}

// NewClaudeSubscriptionContext returns nil outside Factory canvases, where no
// task owner can fund a run.
func NewClaudeSubscriptionContext(tx *gorm.DB, canvas *models.Canvas, runID uuid.UUID) core.ClaudeSubscriptionContext {
	if canvas == nil || canvas.FactoryID == nil {
		return nil
	}
	return &claudeSubscriptionContext{
		tx: tx,

		organizationID: canvas.OrganizationID,
		factoryID:      *canvas.FactoryID,
		runID:          runID,
	}
}

func (c *claudeSubscriptionContext) Reserve(taskID uuid.UUID, model string) (core.ClaudeSubscriptionLease, error) {
	lease, err := models.ReserveClaudeRunLease(c.tx, c.organizationID, c.factoryID, c.runID, taskID, model, time.Now())
	if err != nil {
		return core.ClaudeSubscriptionLease{}, err
	}
	return core.ClaudeSubscriptionLease{ConnectionID: lease.ConnectionID, CredentialVersion: lease.CredentialVersion}, nil
}

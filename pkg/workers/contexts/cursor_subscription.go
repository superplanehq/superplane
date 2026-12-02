package contexts

import (
	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type cursorSubscriptionContext struct {
	tx     *gorm.DB
	canvas *models.Canvas
	runID  uuid.UUID
}

func NewCursorSubscriptionContext(tx *gorm.DB, canvas *models.Canvas, runID uuid.UUID) core.CursorSubscriptionContext {
	return &cursorSubscriptionContext{tx: tx, canvas: canvas, runID: runID}
}

func (c *cursorSubscriptionContext) RequireOwner() error {
	if c.canvas == nil {
		return models.ErrCursorOwnerRequired
	}
	_, err := models.CursorConnectionForRun(c.tx, c.canvas.OrganizationID, c.canvas.FactoryID, c.runID)
	return err
}

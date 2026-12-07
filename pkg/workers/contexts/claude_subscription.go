package contexts

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type claudeSubscriptionContext struct {
	tx             *gorm.DB
	encryptor      crypto.Encryptor
	organizationID uuid.UUID
	factoryID      uuid.UUID
	runID          uuid.UUID
}

// NewClaudeSubscriptionContext returns nil outside Factory canvases, where no
// task owner can fund a run.
func NewClaudeSubscriptionContext(tx *gorm.DB, canvas *models.Canvas, runID uuid.UUID, encryptor crypto.Encryptor) core.ClaudeSubscriptionContext {
	if canvas == nil || canvas.FactoryID == nil {
		return nil
	}
	return &claudeSubscriptionContext{
		tx:             tx,
		encryptor:      encryptor,
		organizationID: canvas.OrganizationID,
		factoryID:      *canvas.FactoryID,
		runID:          runID,
	}
}

func (c *claudeSubscriptionContext) Credentials() (core.ClaudeSubscriptionCredentials, error) {
	if c.encryptor == nil {
		return core.ClaudeSubscriptionCredentials{}, fmt.Errorf("claude subscription encryptor is not configured")
	}
	connection, err := models.ClaudeSubscriptionOwnerConnection(c.tx, c.organizationID, c.factoryID, c.runID, time.Now())
	if err != nil {
		return core.ClaudeSubscriptionCredentials{}, err
	}
	token, err := c.encryptor.Decrypt(context.Background(), connection.TokenCiphertext, []byte(connection.ID.String()))
	if err != nil {
		return core.ClaudeSubscriptionCredentials{}, fmt.Errorf("decrypt claude subscription token: %w", err)
	}
	return core.ClaudeSubscriptionCredentials{
		ConnectionID:      connection.ID,
		OwnerUserID:       connection.OwnerUserID,
		CredentialVersion: connection.CredentialVersion,
		Token:             string(token),
	}, nil
}

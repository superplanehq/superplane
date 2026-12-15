package organizations

import (
	"context"
	"encoding/binary"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"gorm.io/gorm"
)

// AcquireCreationLock serializes organization creation for one account.
// Waiting requests release their database connections between attempts.
func AcquireCreationLock(ctx context.Context, accountID uuid.UUID) (*gorm.DB, error) {
	lockKey := int64(binary.BigEndian.Uint64(accountID[:8])) // #nosec G115 -- PostgreSQL uses a signed 64-bit advisory key.

	for {
		tx := database.DB(ctx).Begin()
		if tx.Error != nil {
			return nil, tx.Error
		}

		var locked bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(?)", lockKey).Scan(&locked).Error; err != nil {
			tx.Rollback()
			return nil, err
		}
		if locked {
			return tx, nil
		}
		if err := tx.Rollback().Error; err != nil {
			return nil, err
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

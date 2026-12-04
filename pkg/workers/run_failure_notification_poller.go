package workers

import (
	"context"
	"errors"
	"time"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

const (
	runFailureNotificationPollInterval = 5 * time.Second
	runFailureNotificationRetryDelay   = time.Minute
	runFailureNotificationBatchSize    = 100
)

func (w *RunFinalizer) runFailureNotificationPoller(ctx context.Context) {
	ticker := time.NewTicker(runFailureNotificationPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := w.sweepRunFailureNotifications(ctx, time.Now()); err != nil {
				w.logger.WithError(err).Error("Failed to process pending run failure notifications")
			}
		}
	}
}

func (w *RunFinalizer) sweepRunFailureNotifications(ctx context.Context, now time.Time) error {
	db := database.DB(ctx)
	started := time.Now()
	for range runFailureNotificationBatchSize {
		var notification *models.FactoryRunFailureNotification
		err := db.Transaction(func(tx *gorm.DB) error {
			var err error
			notification, err = models.LockNextFactoryRunFailureNotification(tx, now)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := messages.PublishQueuedFactoryRunFailure(notification); err != nil {
				w.logger.WithError(err).WithField("run_id", notification.RunID).
					WithField("work_order_id", notification.WorkOrderID).Warn("Failed to publish run failure notification")
				return notification.RetryAt(tx, now.Add(runFailureNotificationRetryDelay))
			}
			// If commit fails after RabbitMQ accepts the message, delivery can repeat.
			return notification.Delete(tx)
		})
		if err != nil || notification == nil {
			return err
		}
		if time.Since(started) >= runFailureNotificationPollInterval {
			return nil
		}
	}
	return nil
}

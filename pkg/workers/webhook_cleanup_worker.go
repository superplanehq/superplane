package workers

import (
	"context"
	"errors"
	"time"

	"golang.org/x/sync/semaphore"
	"gorm.io/gorm"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/telemetry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
)

const (
	factoryConfigurationWebhookDeliveryRetention        = 30 * 24 * time.Hour
	factoryConfigurationWebhookDeliveryCleanupBatchSize = 1000
)

type WebhookCleanupWorker struct {
	semaphore *semaphore.Weighted
	registry  *registry.Registry
	encryptor crypto.Encryptor
	baseURL   string
	logger    *log.Entry
}

func NewWebhookCleanupWorker(encryptor crypto.Encryptor, registry *registry.Registry, baseURL string) *WebhookCleanupWorker {
	return &WebhookCleanupWorker{
		registry:  registry,
		encryptor: encryptor,
		semaphore: semaphore.NewWeighted(25),
		baseURL:   baseURL,
		logger:    log.WithFields(log.Fields{"worker": "WebhookCleanupWorker"}),
	}
}

func (w *WebhookCleanupWorker) Start(ctx context.Context) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tickStart := time.Now()
			w.releaseRetiredDatadogMonitors()
			if err := models.DeleteExpiredFactoryConfigurationWebhookDeliveries(database.DB(ctx), tickStart.Add(-factoryConfigurationWebhookDeliveryRetention), factoryConfigurationWebhookDeliveryCleanupBatchSize); err != nil {
				w.logger.WithError(err).Error("failed to delete expired configuration webhook deliveries")
			}

			webhooks, err := models.ListDeletedWebhooks()
			if err != nil {
				w.logger.Errorf("Error finding workflow nodes ready to be processed: %v", err)
			}

			telemetry.RecordWebhookCleanupWorkerWebhooksCount(context.Background(), len(webhooks))

			for _, webhook := range webhooks {
				if err := w.semaphore.Acquire(context.Background(), 1); err != nil {
					w.logger.Errorf("Error acquiring semaphore: %v", err)
					continue
				}

				go func(webhook models.Webhook) {
					defer w.semaphore.Release(1)

					logger := logging.WithWebhook(w.logger, webhook)
					if err := w.LockAndProcessWebhook(logger, webhook); err != nil {
						logger.Errorf("Error processing webhook: %v", err)
					}
				}(webhook)
			}

			telemetry.RecordWebhookCleanupWorkerTickDuration(context.Background(), time.Since(tickStart))
		}
	}
}

func (w *WebhookCleanupWorker) LockAndProcessWebhook(logger *log.Entry, webhook models.Webhook) error {
	start := time.Now()
	outcome := executorOutcomeSuccess
	reason := executorReasonNone
	defer func() {
		telemetry.RecordWebhookCleanupWorkerWebhookProcessing(
			context.Background(),
			time.Since(start),
			outcome,
			reason,
		)
	}()

	var syncWebhook *models.Webhook
	err := database.Conn().Transaction(func(tx *gorm.DB) error {
		r, err := models.LockDeletedWebhook(tx, webhook.ID)
		if err != nil {
			logger.Info("Webhook already being processed - skipping")
			outcome = executorOutcomeSkipped
			reason = executorReasonLocked
			return nil
		}

		logger.Info("Processing webhook")
		if r.IsConfigurationSync() && r.AppInstallationID != nil {
			// Reuse the provisioning lease: cleanup has the same one-minute API timeout.
			if err := r.MarkProvisioning(tx.Unscoped()); err != nil {
				return err
			}
			syncWebhook, err = models.LockUnscopedWebhook(tx, r.ID)
			return err
		}
		return w.processWebhook(tx, logger, r)
	})
	if err == nil && syncWebhook != nil {
		err = w.cleanupConfigurationSyncWebhook(logger, syncWebhook)
	}
	if err != nil {
		logger.Errorf("Error processing webhook: %v", err)
		outcome = executorOutcomeFailed
		reason = classifyProcessError(err)
	}

	return err
}

func (w *WebhookCleanupWorker) processWebhook(tx *gorm.DB, logger *log.Entry, webhook *models.Webhook) error {
	if webhook.AppInstallationID != nil {
		return w.processAppInstallationWebhook(tx, logger, webhook)
	}

	return webhook.HardDelete(tx)
}

func (w *WebhookCleanupWorker) processAppInstallationWebhook(tx *gorm.DB, logger *log.Entry, webhook *models.Webhook) error {
	instance, err := models.FindMaybeDeletedIntegrationInTransaction(tx, *webhook.AppInstallationID)
	if err != nil {
		return err
	}

	if _, err := w.registry.GetIntegration(instance.AppName); err != nil {
		return webhook.HardDelete(tx)
	}

	handler, err := w.registry.GetWebhookHandler(instance.AppName)
	if err != nil {
		return err
	}

	integrationContext := contexts.NewIntegrationContext(tx, nil, instance, w.encryptor, w.registry, nil)
	err = handler.Cleanup(core.WebhookHandlerContext{
		HTTP:        w.registry.HTTPContextInTransaction(tx),
		Integration: integrationContext,
		Webhook:     contexts.NewWebhookContext(tx, webhook, w.encryptor, w.baseURL),
		Logger:      logging.WithIntegration(logger, *instance),
	})

	if err != nil {
		if webhook.IsConfigurationSync() {
			return err
		}
		logger.Errorf("Best-effort cleanup failed for webhook: %v", err)
	}

	// Cleanup clears the mirrored registration id, so a refresh hook still in
	// flight stops retrying against a webhook that no longer exists. Return a
	// persist error so this transaction rolls back and retries instead of
	// deleting the webhook while the mirrored id still points at it.
	if persistErr := integrationContext.PersistMetadata(); persistErr != nil {
		logger.Errorf("Error persisting integration metadata after webhook cleanup: %v", persistErr)
		return persistErr
	}

	return webhook.HardDelete(tx)
}

// cleanupConfigurationSyncWebhook runs provider calls after the claim transaction commits.
func (w *WebhookCleanupWorker) cleanupConfigurationSyncWebhook(logger *log.Entry, webhook *models.Webhook) error {
	db := database.DB(context.Background())
	cleanupErr := w.runConfigurationSyncCleanup(db, logger, webhook)
	finalizeErr := db.Transaction(func(tx *gorm.DB) error {
		current, err := models.LockUnscopedWebhook(tx, webhook.ID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		// An expired attempt cannot finish or release a replacement worker's claim.
		if current.State != models.WebhookStateProvisioning || current.UpdatedAt == nil ||
			!current.UpdatedAt.Equal(*webhook.UpdatedAt) {
			return nil
		}
		if cleanupErr != nil {
			return current.Ready(tx.Unscoped())
		}
		return current.HardDelete(tx)
	})
	return errors.Join(cleanupErr, finalizeErr)
}

func (w *WebhookCleanupWorker) runConfigurationSyncCleanup(db *gorm.DB, logger *log.Entry, webhook *models.Webhook) error {
	instance, err := models.FindMaybeDeletedIntegrationInTransaction(db, *webhook.AppInstallationID)
	if err != nil {
		return err
	}
	if _, err := w.registry.GetIntegration(instance.AppName); err != nil {
		return nil
	}
	handler, err := w.registry.GetWebhookHandler(instance.AppName)
	if err != nil {
		return err
	}
	return handler.Cleanup(core.WebhookHandlerContext{
		HTTP:        w.registry.HTTPContext(),
		Integration: contexts.NewIntegrationContext(db, nil, instance, w.encryptor, w.registry, nil),
		Webhook:     contexts.NewWebhookContext(db, webhook, w.encryptor, w.baseURL),
		Logger:      logging.WithIntegration(logger, *instance),
	})
}

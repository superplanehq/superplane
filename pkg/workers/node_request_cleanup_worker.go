package workers

import (
	"context"
	"fmt"
	"time"

	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
)

const (
	nodeRequestCleanupTickEvery           = 1 * time.Minute
	nodeRequestCleanupRetentionDays       = 7
	nodeRequestCleanupDeleteBatchSize     = 500
	nodeRequestCleanupMaxDeletesPerTick   = 5000
	nodeRequestCleanupPauseBetweenBatches = 50 * time.Millisecond
	expiredRecordCleanupBatch             = 500
	hostedModelCallOutcomeRetention       = 25 * time.Hour
	hostedModelCallOutcomeCleanupBatches  = 10
	slackRunnerOperationRetention         = 24 * time.Hour
)

// deleteExpiredHostedModelCallOutcomesBatch is replaced in tests so a model
// status failure can be forced without stopping the rest of the tick.
var deleteExpiredHostedModelCallOutcomesBatch = models.DeleteExpiredHostedModelCallOutcomesBatch

// NodeRequestCleanupWorker deletes old rows that otherwise grow without bound.
// It removes completed workflow node requests, expired webhook receipts,
// expired organization invitation sends, hosted model call samples,
// SSO provider sessions that can no longer end access, and expired
// Global Token Revocation token ids.
type NodeRequestCleanupWorker struct {
	logger              *log.Entry
	retentionDays       int
	deleteBatchSize     int
	maxDeletesPerTick   int
	pauseBetweenBatches time.Duration
}

func NewNodeRequestCleanupWorker() *NodeRequestCleanupWorker {
	return &NodeRequestCleanupWorker{
		logger:              log.WithFields(log.Fields{"worker": "NodeRequestCleanupWorker"}),
		retentionDays:       nodeRequestCleanupRetentionDays,
		deleteBatchSize:     nodeRequestCleanupDeleteBatchSize,
		maxDeletesPerTick:   nodeRequestCleanupMaxDeletesPerTick,
		pauseBetweenBatches: nodeRequestCleanupPauseBetweenBatches,
	}
}

func (w *NodeRequestCleanupWorker) Start(ctx context.Context) {
	ticker := time.NewTicker(nodeRequestCleanupTickEvery)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.tick(ctx)
		}
	}
}

func (w *NodeRequestCleanupWorker) tick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}

	w.deleteExpiredHostedModelCallOutcomes()
	w.deleteExpiredSentryWebhookReceipts()
	w.deleteExpiredDatadogWebhookReceipts()
	w.deleteExpiredLinearWebhookReceipts()
	if err := models.DeleteExpiredSlackEvents(database.DB(ctx), time.Now().Add(-48*time.Hour), expiredRecordCleanupBatch); err != nil {
		w.logger.WithError(err).Error("Failed to clean up Slack event receipts")
	}
	w.deleteExpiredOrganizationInvitationSends()
	w.deleteUnusedSSOIdentitySessions()
	w.deleteExpiredSSOLogoutReplays()
	if _, err := models.DeleteExpiredCLIWorkspaceOnboardings(database.DB(ctx), time.Now(), expiredRecordCleanupBatch); err != nil {
		w.logger.Errorf("Error cleaning expired CLI workspace requests: %v", err)
	}
	if _, err := models.DeleteExpiredCLIDeviceSessions(database.DB(ctx), time.Now(), expiredRecordCleanupBatch); err != nil {
		w.logger.Errorf("Error cleaning expired CLI sign-ins: %v", err)
	}
	if err := models.DeleteExpiredCLIRefreshTokens(database.DB(ctx), time.Now(), expiredRecordCleanupBatch); err != nil {
		w.logger.Errorf("Error cleaning expired CLI refresh tokens: %v", err)
	}
	if config.MCPRegistrationRetentionEnabled() {
		if _, err := models.DeleteExpiredMCPOAuthClients(database.DB(ctx), time.Now(), expiredRecordCleanupBatch); err != nil {
			w.logger.Errorf("Error cleaning expired MCP client registrations: %v", err)
		}
	}
	w.deleteExpiredSlackRunnerOperations(ctx)

	startedAt := time.Now()
	olderThan := startedAt.AddDate(0, 0, -w.retentionDays)
	deleted, err := w.cleanCompletedRequests(olderThan, w.maxDeletesPerTick)
	if err != nil {
		w.logger.Errorf("Error cleaning completed node requests: %v", err)
		return
	}

	if deleted == 0 {
		return
	}

	logger := w.logger.WithFields(log.Fields{
		"deleted":     deleted,
		"older_than":  olderThan.UTC().Format(time.RFC3339),
		"duration_ms": time.Since(startedAt).Milliseconds(),
	})

	if deleted >= int64(w.maxDeletesPerTick) {
		logger.Warn("Node request cleanup reached the per-tick limit; more completed requests may remain")
		return
	}

	logger.Info("Deleted completed node requests")
}

func (w *NodeRequestCleanupWorker) deleteExpiredSlackRunnerOperations(ctx context.Context) {
	cutoff := time.Now().Add(-slackRunnerOperationRetention)
	deleted, err := models.DeleteExpiredSlackRunnerOperations(database.DB(ctx), cutoff, expiredRecordCleanupBatch)
	if err != nil {
		w.logger.Errorf("Error cleaning Slack runner operations: %v", err)
		return
	}
	if deleted > 0 {
		w.logger.WithField("deleted", deleted).Info("Deleted expired Slack runner operations")
	}
}

func (w *NodeRequestCleanupWorker) deleteExpiredHostedModelCallOutcomes() {
	// A panic here must not stop the other cleanups in this tick.
	defer func() {
		if recovered := recover(); recovered != nil {
			w.logger.WithField("step", "hosted_model_call_outcomes").
				WithField("panic", recovered).
				Warn("panic deleting expired hosted model call outcomes")
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	before := time.Now().Add(-hostedModelCallOutcomeRetention)
	db := database.Conn().WithContext(ctx)
	var deleted int64
	for batch := 0; batch < hostedModelCallOutcomeCleanupBatches; batch++ {
		if err := ctx.Err(); err != nil {
			w.logger.WithField("step", "hosted_model_call_outcomes").WithError(err).
				Warn("failed to delete expired hosted model call outcomes")
			return
		}
		n, err := deleteExpiredHostedModelCallOutcomesBatch(db, before, expiredRecordCleanupBatch)
		if err != nil {
			w.logger.WithField("step", "hosted_model_call_outcomes").WithError(err).
				Warn("failed to delete expired hosted model call outcomes")
			return
		}
		deleted += n
		if n < int64(expiredRecordCleanupBatch) {
			break
		}
		if w.pauseBetweenBatches > 0 && batch+1 < hostedModelCallOutcomeCleanupBatches {
			time.Sleep(w.pauseBetweenBatches)
		}
	}
	if deleted == 0 {
		return
	}
	w.logger.WithField("step", "hosted_model_call_outcomes").
		Infof("Deleted %d expired hosted model call outcomes", deleted)
}

func (w *NodeRequestCleanupWorker) deleteExpiredSentryWebhookReceipts() {
	cutoff := time.Now().UTC().Add(-models.SentryWebhookReceiptRetention)
	deleted, err := models.DeleteExpiredSentryWebhookReceipts(database.Conn(), cutoff, expiredRecordCleanupBatch)
	if err != nil {
		w.logger.Errorf("Error cleaning Sentry webhook receipts: %v", err)
		return
	}
	if deleted == 0 {
		return
	}

	w.logger.WithFields(log.Fields{
		"deleted":    deleted,
		"older_than": cutoff.Format(time.RFC3339),
	}).Info("Deleted expired Sentry webhook receipts")
}

func (w *NodeRequestCleanupWorker) deleteExpiredLinearWebhookReceipts() {
	cutoff := time.Now().UTC().Add(-models.LinearWebhookReceiptRetention)
	deleted, err := models.DeleteExpiredLinearWebhookReceipts(database.Conn(), cutoff, expiredRecordCleanupBatch)
	if err != nil {
		w.logger.Errorf("Error cleaning Linear webhook receipts: %v", err)
		return
	}
	if deleted == 0 {
		return
	}

	w.logger.WithFields(log.Fields{
		"deleted":    deleted,
		"older_than": cutoff.Format(time.RFC3339),
	}).Info("Deleted expired Linear webhook receipts")
}

func (w *NodeRequestCleanupWorker) deleteExpiredDatadogWebhookReceipts() {
	cutoff := time.Now().UTC().Add(-models.DatadogWebhookReceiptRetention)
	deleted, err := models.DeleteExpiredDatadogWebhookReceipts(database.Conn(), cutoff, expiredRecordCleanupBatch)
	if err != nil {
		w.logger.Errorf("Error cleaning Datadog webhook receipts: %v", err)
		return
	}
	if deleted == 0 {
		return
	}

	w.logger.WithFields(log.Fields{
		"deleted":    deleted,
		"older_than": cutoff.Format(time.RFC3339),
	}).Info("Deleted expired Datadog webhook receipts")
}

func (w *NodeRequestCleanupWorker) deleteUnusedSSOIdentitySessions() {
	now := time.Now()
	cutoff := now.Add(-authentication.AccountSessionMaxAge())
	deleted, err := models.DeleteUnusedSSOIdentitySessions(database.Conn(), cutoff, now, expiredRecordCleanupBatch)
	if err != nil {
		w.logger.Errorf("Error cleaning SSO identity sessions: %v", err)
		return
	}
	if deleted == 0 {
		return
	}
	w.logger.WithFields(log.Fields{
		"deleted":    deleted,
		"older_than": cutoff.Format(time.RFC3339),
	}).Info("Deleted unused SSO identity sessions")
}

func (w *NodeRequestCleanupWorker) deleteExpiredSSOLogoutReplays() {
	deleted, err := models.DeleteExpiredSSOLogoutReplays(database.Conn(), time.Now(), expiredRecordCleanupBatch)
	if err != nil {
		w.logger.Errorf("Error cleaning SSO logout replays: %v", err)
		return
	}
	if deleted == 0 {
		return
	}
	w.logger.WithField("deleted", deleted).Info("Deleted expired SSO logout replays")
}

func (w *NodeRequestCleanupWorker) deleteExpiredOrganizationInvitationSends() {
	cutoff := time.Now().UTC().Add(-models.OrganizationInvitationSendRetention)
	deleted, err := models.DeleteExpiredOrganizationInvitationSends(database.Conn(), cutoff, expiredRecordCleanupBatch)
	if err != nil {
		w.logger.Errorf("Error cleaning organization invitation sends: %v", err)
		return
	}
	if deleted == 0 {
		return
	}

	w.logger.WithFields(log.Fields{
		"deleted":    deleted,
		"older_than": cutoff.Format(time.RFC3339),
	}).Info("Deleted expired organization invitation sends")
}

func (w *NodeRequestCleanupWorker) cleanCompletedRequests(olderThan time.Time, limit int) (int64, error) {
	totalDeleted := int64(0)

	for totalDeleted < int64(limit) {
		budget := w.deleteBatchSize
		remaining := limit - int(totalDeleted)
		if budget > remaining {
			budget = remaining
		}

		var deleted int64
		err := database.Conn().Transaction(func(tx *gorm.DB) error {
			count, err := models.DeleteExpiredCompletedNodeRequests(tx, olderThan, budget)
			if err != nil {
				return err
			}
			deleted = count
			return nil
		})
		if err != nil {
			return totalDeleted, fmt.Errorf("delete expired completed node requests: %w", err)
		}

		totalDeleted += deleted
		if deleted == 0 {
			return totalDeleted, nil
		}

		if w.pauseBetweenBatches > 0 {
			time.Sleep(w.pauseBetweenBatches)
		}
	}

	return totalDeleted, nil
}

package workers

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func Test__NodeRequestCleanupWorker_DeletesExpiredCompletedRequests(t *testing.T) {
	r := support.Setup(t)
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{
				NodeID: "node-1",
				Type:   models.NodeTypeComponent,
				Ref: datatypes.NewJSONType(models.NodeRef{
					Component: &models.ComponentRef{Name: "noop"},
				}),
			},
		},
		[]models.Edge{},
	)

	expired := createNodeRequestForCleanup(t, canvas.ID, "node-1", models.NodeExecutionRequestStateCompleted, time.Now().AddDate(0, 0, -8))
	recent := createNodeRequestForCleanup(t, canvas.ID, "node-1", models.NodeExecutionRequestStateCompleted, time.Now().AddDate(0, 0, -2))
	pending := createNodeRequestForCleanup(t, canvas.ID, "node-1", models.NodeExecutionRequestStatePending, time.Now().AddDate(0, 0, -8))

	worker := NewNodeRequestCleanupWorker()
	worker.pauseBetweenBatches = 0

	deleted, err := worker.cleanCompletedRequests(time.Now().AddDate(0, 0, -worker.retentionDays), worker.maxDeletesPerTick)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)

	assert.Equal(t, int64(0), countNodeRequestsByID(t, expired.ID))
	assert.Equal(t, int64(1), countNodeRequestsByID(t, recent.ID))
	assert.Equal(t, int64(1), countNodeRequestsByID(t, pending.ID))
}

func Test__NodeRequestCleanupWorker_RespectsPerTickBudget(t *testing.T) {
	r := support.Setup(t)
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{
				NodeID: "node-1",
				Type:   models.NodeTypeComponent,
				Ref: datatypes.NewJSONType(models.NodeRef{
					Component: &models.ComponentRef{Name: "noop"},
				}),
			},
		},
		[]models.Edge{},
	)

	for i := 0; i < 5; i++ {
		createNodeRequestForCleanup(t, canvas.ID, "node-1", models.NodeExecutionRequestStateCompleted, time.Now().AddDate(0, 0, -10))
	}

	worker := NewNodeRequestCleanupWorker()
	worker.pauseBetweenBatches = 0
	worker.deleteBatchSize = 2
	worker.maxDeletesPerTick = 3

	deleted, err := worker.cleanCompletedRequests(time.Now().AddDate(0, 0, -worker.retentionDays), worker.maxDeletesPerTick)
	require.NoError(t, err)
	assert.Equal(t, int64(3), deleted)

	var remaining int64
	require.NoError(t, database.Conn().Model(&models.CanvasNodeRequest{}).
		Where("workflow_id = ? AND state = ?", canvas.ID, models.NodeExecutionRequestStateCompleted).
		Count(&remaining).Error)
	assert.Equal(t, int64(2), remaining)
}

func Test__NodeRequestCleanupWorker_DeletesExpiredHostedModelCallOutcomes(t *testing.T) {
	support.Setup(t)
	db := database.DB(t.Context())
	t.Cleanup(func() {
		_ = db.Where("runner_task_id IN ?", []string{"model-status-old", "model-status-new"}).
			Delete(&models.HostedModelCallOutcome{}).Error
	})

	now := time.Now()
	inputs := make([]models.HostedModelCallOutcomeInput, 0, expiredRecordCleanupBatch+2)
	for sequence := 1; sequence <= expiredRecordCleanupBatch+1; sequence++ {
		inputs = append(inputs, models.HostedModelCallOutcomeInput{
			Provider:     models.UsageProviderOpenAI,
			Model:        "gpt-5",
			Outcome:      models.HostedModelCallOutcomeAttempt1,
			OccurredAt:   now.Add(-26 * time.Hour),
			RunnerTaskID: "model-status-old",
			Sequence:     sequence,
		})
	}
	inputs = append(inputs, models.HostedModelCallOutcomeInput{
		Provider:     models.UsageProviderOpenAI,
		Model:        "gpt-5",
		Outcome:      models.HostedModelCallOutcomeAttempt1,
		OccurredAt:   now.Add(-time.Hour),
		RunnerTaskID: "model-status-new",
		Sequence:     1,
	})
	require.NoError(t, models.InsertHostedModelCallOutcomes(db, inputs))

	previous := deleteExpiredHostedModelCallOutcomesBatch
	var batches []int64
	deleteExpiredHostedModelCallOutcomesBatch = func(tx *gorm.DB, before time.Time, limit int) (int64, error) {
		deleted, err := previous(tx, before, limit)
		batches = append(batches, deleted)
		return deleted, err
	}
	t.Cleanup(func() { deleteExpiredHostedModelCallOutcomesBatch = previous })

	worker := NewNodeRequestCleanupWorker()
	worker.pauseBetweenBatches = 0
	worker.tick(context.Background())
	assert.Equal(t, []int64{int64(expiredRecordCleanupBatch), 1}, batches)

	var oldCount int64
	require.NoError(t, db.Model(&models.HostedModelCallOutcome{}).Where("runner_task_id = ?", "model-status-old").Count(&oldCount).Error)
	assert.Zero(t, oldCount)

	var newCount int64
	require.NoError(t, db.Model(&models.HostedModelCallOutcome{}).Where("runner_task_id = ?", "model-status-new").Count(&newCount).Error)
	assert.Equal(t, int64(1), newCount)
}

func Test__NodeRequestCleanupWorker_ContinuesAfterHostedModelCallOutcomeCleanupFails(t *testing.T) {
	support.Setup(t)
	previous := deleteExpiredHostedModelCallOutcomesBatch
	t.Cleanup(func() { deleteExpiredHostedModelCallOutcomesBatch = previous })

	failures := []struct {
		name string
		fn   func(*gorm.DB, time.Time, int) (int64, error)
	}{
		{
			name: "error",
			fn: func(*gorm.DB, time.Time, int) (int64, error) {
				return 0, errors.New("model status cleanup failed")
			},
		},
		{
			name: "panic",
			fn: func(*gorm.DB, time.Time, int) (int64, error) {
				panic("model status cleanup panic")
			},
		},
	}
	for _, failure := range failures {
		t.Run(failure.name, func(t *testing.T) {
			expired := createSentryReceiptForCleanup(t, time.Now().UTC().Add(-models.SentryWebhookReceiptRetention-time.Hour))
			calls := 0
			deleteExpiredHostedModelCallOutcomesBatch = func(tx *gorm.DB, before time.Time, limit int) (int64, error) {
				calls++
				return failure.fn(tx, before, limit)
			}

			worker := NewNodeRequestCleanupWorker()
			worker.pauseBetweenBatches = 0
			worker.tick(context.Background())

			assert.Equal(t, 1, calls)
			assert.Zero(t, countSentryReceiptsByID(t, expired))
		})
	}
}

func Test__NodeRequestCleanupWorker_DeletesExpiredSentryWebhookReceipts(t *testing.T) {
	support.Setup(t)
	now := time.Now().UTC()
	expiredAt := now.Add(-models.SentryWebhookReceiptRetention - time.Hour)

	expired := createSentryReceiptForCleanup(t, expiredAt)
	recent := createSentryReceiptForCleanup(t, now.Add(-time.Hour))

	worker := NewNodeRequestCleanupWorker()
	worker.deleteExpiredSentryWebhookReceipts()

	assert.Equal(t, int64(0), countSentryReceiptsByID(t, expired))
	assert.Equal(t, int64(1), countSentryReceiptsByID(t, recent))
}

func Test__NodeRequestCleanupWorker_DeletesExpiredLinearWebhookReceipts(t *testing.T) {
	support.Setup(t)
	now := time.Now().UTC()
	expiredAt := now.Add(-models.LinearWebhookReceiptRetention - time.Hour)

	expired := createLinearReceiptForCleanup(t, expiredAt)
	recent := createLinearReceiptForCleanup(t, now.Add(-time.Hour))

	worker := NewNodeRequestCleanupWorker()
	worker.deleteExpiredLinearWebhookReceipts()

	assert.Equal(t, int64(0), countLinearReceiptsByID(t, expired))
	assert.Equal(t, int64(1), countLinearReceiptsByID(t, recent))
}

func Test__NodeRequestCleanupWorker_DeletesExpiredDatadogWebhookReceipts(t *testing.T) {
	support.Setup(t)
	now := time.Now().UTC()
	expiredAt := now.Add(-models.DatadogWebhookReceiptRetention - time.Hour)

	expired := createDatadogReceiptForCleanup(t, expiredAt)
	recent := createDatadogReceiptForCleanup(t, now.Add(-time.Hour))

	worker := NewNodeRequestCleanupWorker()
	worker.deleteExpiredDatadogWebhookReceipts()

	assert.Equal(t, int64(0), countDatadogReceiptsByID(t, expired))
	assert.Equal(t, int64(1), countDatadogReceiptsByID(t, recent))
}

func Test__NodeRequestCleanupWorker_DeletesSlackOperationsAfterRetention(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	integration := models.NewIntegration(uuid.New(), r.Organization.ID, "slack", "slack-retention", nil)
	require.NoError(t, db.Create(integration).Error)
	now := time.Now().UTC()
	for _, tc := range []struct {
		key      string
		deadline time.Time
	}{
		{"slack-runner-operation:expired", now.Add(-48 * time.Hour)},
		{"slack-runner-operation:recent", now.Add(-time.Hour)},
		{"slack-runner-operation:active", now.Add(time.Hour)},
		{"review-check:other", now.Add(-48 * time.Hour)},
	} {
		payload, err := json.Marshal(map[string]time.Time{"deadline": tc.deadline})
		require.NoError(t, err)
		require.NoError(t, models.UpdateOrderedPublication(db, integration.ID, tc.key, func(record *core.OrderedPublication) error {
			record.Payload = payload
			return nil
		}))
	}

	NewNodeRequestCleanupWorker().tick(t.Context())

	records, err := models.ListOrderedPublications(db, integration.ID, "")
	require.NoError(t, err)
	var keys []string
	for _, record := range records {
		keys = append(keys, record.Key)
	}
	require.ElementsMatch(t, []string{"slack-runner-operation:recent", "slack-runner-operation:active", "review-check:other"}, keys)
}

func TestNodeRequestCleanupWorkerExpiresOnlyProvisionalMCPClientsInBatches(t *testing.T) {
	support.Setup(t)
	db := database.DB(t.Context())
	now := time.Now()
	expired, unexpired := now.Add(-time.Hour), now.Add(time.Hour)
	clients := make([]models.MCPOAuthClient, 0, expiredRecordCleanupBatch+3)
	addClient := func(name string, expiry *time.Time) {
		client := models.NewMCPOAuthClient(name, name, []string{"http://127.0.0.1/callback"})
		client.CreatedAt = now.Add(-25 * time.Hour)
		client.ProvisionalExpiresAt = expiry
		clients = append(clients, *client)
	}
	for range expiredRecordCleanupBatch + 1 {
		addClient(uuid.NewString(), &expired)
	}
	addClient("unexpired", &unexpired)
	addClient("legacy", nil)
	require.NoError(t, db.Create(&clients).Error)

	worker := NewNodeRequestCleanupWorker()
	var count int64
	t.Setenv("SUPERPLANE_MCP_REGISTRATION_RETENTION", "no")
	worker.tick(t.Context())
	require.NoError(t, db.Model(&models.MCPOAuthClient{}).Count(&count).Error)
	require.EqualValues(t, expiredRecordCleanupBatch+3, count)

	t.Setenv("SUPERPLANE_MCP_REGISTRATION_RETENTION", "yes")
	worker.tick(t.Context())
	require.NoError(t, db.Model(&models.MCPOAuthClient{}).Count(&count).Error)
	require.EqualValues(t, 3, count)

	worker.tick(t.Context())
	var remaining []string
	require.NoError(t, db.Model(&models.MCPOAuthClient{}).Pluck("client_id", &remaining).Error)
	require.ElementsMatch(t, []string{"legacy", "unexpired"}, remaining)
}

func Test__NodeRequestCleanupWorker_DeletesExpiredOrganizationInvitationSends(t *testing.T) {
	r := support.Setup(t)
	now := time.Now().UTC()

	expiredAt := now.Add(-models.OrganizationInvitationSendRetention - time.Hour)
	require.NoError(t, models.RecordOrganizationInvitationSend(database.Conn(), r.Organization.ID, "expired@example.com", expiredAt))
	require.NoError(t, models.RecordOrganizationInvitationSend(database.Conn(), r.Organization.ID, "recent@example.com", now))

	worker := NewNodeRequestCleanupWorker()
	worker.deleteExpiredOrganizationInvitationSends()

	assert.Equal(t, int64(0), countOrganizationInvitationSendsByEmail(t, "expired@example.com"))
	assert.Equal(t, int64(1), countOrganizationInvitationSendsByEmail(t, "recent@example.com"))
}

func countOrganizationInvitationSendsByEmail(t *testing.T, email string) int64 {
	t.Helper()

	var count int64
	require.NoError(t, database.Conn().Model(&models.OrganizationInvitationSend{}).Where("email = ?", email).Count(&count).Error)
	return count
}

func createLinearReceiptForCleanup(t *testing.T, receivedAt time.Time) uuid.UUID {
	t.Helper()

	id, err := models.CreateLinearWebhookReceipt(database.Conn(), models.LinearWebhookReceipt{
		ReceivedAt:     receivedAt,
		IntegrationID:  uuid.New(),
		OrganizationID: uuid.New(),
		WebhookID:      uuid.New(),
		HTTPStatus:     200,
		Outcome:        models.LinearWebhookOutcomeAccepted,
	})
	require.NoError(t, err)
	require.NoError(t, database.Conn().Model(&models.LinearWebhookReceipt{}).Where("id = ?", id).Update("received_at", receivedAt).Error)
	return id
}

func countLinearReceiptsByID(t *testing.T, id uuid.UUID) int64 {
	t.Helper()

	var count int64
	require.NoError(t, database.Conn().Model(&models.LinearWebhookReceipt{}).Where("id = ?", id).Count(&count).Error)
	return count
}

func createDatadogReceiptForCleanup(t *testing.T, receivedAt time.Time) uuid.UUID {
	t.Helper()

	id, err := models.CreateDatadogWebhookReceipt(database.Conn(), models.DatadogWebhookReceipt{
		ReceivedAt:     receivedAt,
		IntegrationID:  uuid.New(),
		OrganizationID: uuid.New(),
		HTTPStatus:     200,
		Outcome:        models.DatadogWebhookOutcomeAccepted,
	})
	require.NoError(t, err)
	require.NoError(t, database.Conn().Model(&models.DatadogWebhookReceipt{}).Where("id = ?", id).Update("received_at", receivedAt).Error)
	return id
}

func countDatadogReceiptsByID(t *testing.T, id uuid.UUID) int64 {
	t.Helper()

	var count int64
	require.NoError(t, database.Conn().Model(&models.DatadogWebhookReceipt{}).Where("id = ?", id).Count(&count).Error)
	return count
}

func createSentryReceiptForCleanup(t *testing.T, receivedAt time.Time) uuid.UUID {
	t.Helper()

	id, err := models.CreateSentryWebhookReceipt(database.Conn(), models.SentryWebhookReceipt{
		ReceivedAt: receivedAt,
		HTTPStatus: 200,
		Outcome:    models.SentryWebhookOutcomeAccepted,
	})
	require.NoError(t, err)
	require.NoError(t, database.Conn().Model(&models.SentryWebhookReceipt{}).Where("id = ?", id).Update("received_at", receivedAt).Error)
	return id
}

func countSentryReceiptsByID(t *testing.T, id uuid.UUID) int64 {
	t.Helper()

	var count int64
	require.NoError(t, database.Conn().Model(&models.SentryWebhookReceipt{}).Where("id = ?", id).Count(&count).Error)
	return count
}

func createNodeRequestForCleanup(t *testing.T, workflowID uuid.UUID, nodeID, state string, updatedAt time.Time) *models.CanvasNodeRequest {
	t.Helper()

	request := &models.CanvasNodeRequest{
		ID:         uuid.New(),
		WorkflowID: workflowID,
		NodeID:     nodeID,
		Type:       models.NodeRequestTypeInvokeAction,
		Spec: datatypes.NewJSONType(models.NodeExecutionRequestSpec{
			InvokeAction: &models.InvokeAction{
				ActionName: "emitEvent",
				Parameters: map[string]any{},
			},
		}),
		State:     state,
		RunAt:     updatedAt,
		CreatedAt: updatedAt,
		UpdatedAt: updatedAt,
	}
	require.NoError(t, database.Conn().Create(request).Error)

	// GORM may rewrite timestamps on create; force the retention cutoff value.
	require.NoError(t, database.Conn().Model(request).Update("updated_at", updatedAt).Error)
	return request
}

func countNodeRequestsByID(t *testing.T, id uuid.UUID) int64 {
	t.Helper()

	var count int64
	require.NoError(t, database.Conn().Model(&models.CanvasNodeRequest{}).
		Where("id = ?", id).
		Count(&count).Error)
	return count
}

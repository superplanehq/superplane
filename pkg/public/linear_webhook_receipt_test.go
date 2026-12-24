package public

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"gorm.io/datatypes"
)

const linearReceiptTestSecret = "direct-linear-webhook-secret"

func Test__HandleWebhook_RecordsLinearReceipt(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	r.Registry.Integrations["linear"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		Triggers: []core.Trigger{&linear.OnIssue{}},
	})
	server := linearAppWebhookServer(t, r)
	integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "linear", "linear-receipts", nil)
	require.NoError(t, err)

	body := []byte(fmt.Sprintf(`{
		"webhookTimestamp": %d,
		"action": "create",
		"type": "Issue",
		"actor": {"email": "ada@example.com"},
		"url": "https://linear.app/acme/issue/ENG-142/deploy-pipeline-fails",
		"data": {
			"id": "2174add1-f7c8-44e3-bbf3-2d60b5ea8bc9",
			"identifier": "ENG-142",
			"description": "secret-description",
			"team": {"key": "ENG"}
		}
	}`, time.Now().UnixMilli()))

	signature := linearSignature(body, linearReceiptTestSecret)
	webhookID, canvasID, nodeID := linearReceiptFixture(t, r, integration.ID, "create")
	otherHook, otherCanvas, otherNode := linearReceiptFixture(t, r, integration.ID, "create")

	t.Run("does not store oversized or unreadable deliveries", func(t *testing.T) {
		oversized := append(bytes.Clone(body), bytes.Repeat([]byte(" "), MaxEventSize-len(body)+1)...)
		response := postLinearWebhook(server, webhookID, bytes.NewReader(oversized), signature)
		require.Equal(t, http.StatusRequestEntityTooLarge, response.Code)
		assert.Empty(t, linearReceipts(t, webhookID))

		response = postLinearWebhook(server, webhookID, io.MultiReader(bytes.NewReader(body), iotest.ErrReader(errors.New("body read failed"))), signature)
		require.Equal(t, http.StatusBadRequest, response.Code)
		assert.Empty(t, linearReceipts(t, webhookID))
	})

	t.Run("caps diagnostic receipts across hooks and still links a verified delivery", func(t *testing.T) {
		windowStart := time.Now().Add(-time.Hour)
		_, err := models.CreateLinearWebhookReceipt(database.Conn(), models.LinearWebhookReceipt{
			IntegrationID: integration.ID, OrganizationID: r.Organization.ID, WebhookID: webhookID,
			ReceivedAt: windowStart.Add(-time.Minute), Outcome: models.LinearWebhookOutcomeRejected, HTTPStatus: http.StatusForbidden,
		})
		require.NoError(t, err)

		response := postLinearWebhook(server, webhookID, bytes.NewReader(body), "")
		require.Equal(t, http.StatusForbidden, response.Code)
		assert.Contains(t, response.Body.String(), "missing Linear-Signature header")
		require.Len(t, linearReceipts(t, webhookID), 2)

		var group sync.WaitGroup
		start := make(chan struct{})
		webhooks := []uuid.UUID{webhookID, otherHook}
		invalidSignature := linearSignature(body, "wrong-secret")
		for i := range 16 {
			group.Go(func() {
				<-start
				response := postLinearWebhook(server, webhooks[i%len(webhooks)], bytes.NewReader(body), invalidSignature)
				assert.Equal(t, http.StatusForbidden, response.Code)
				assert.Contains(t, response.Body.String(), "invalid webhook signature")
			})
		}
		close(start)
		group.Wait()

		var receipts []models.LinearWebhookReceipt
		require.NoError(t, database.Conn().Where("integration_id = ? AND received_at >= ?", integration.ID, windowStart).Find(&receipts).Error)
		require.Len(t, receipts, 10)
		for _, receipt := range receipts {
			assert.NotEqual(t, uuid.Nil, receipt.ID)
			assert.Contains(t, webhooks, receipt.WebhookID)
			assert.Equal(t, r.Organization.ID, receipt.OrganizationID)
			assert.Equal(t, models.LinearWebhookOutcomeRejected, receipt.Outcome)
			assert.Equal(t, http.StatusForbidden, receipt.HTTPStatus)
			assert.Empty(t, receipt.EventType)
			assert.Empty(t, receipt.Action)
			assert.Empty(t, receipt.IssueIdentifier)
			assert.Empty(t, receipt.IssueID)
			assert.Empty(t, receipt.TeamKey)
			assert.Empty(t, receipt.WorkspaceKey)
			assert.Empty(t, receipt.DeliveryKey)
			assert.Empty(t, receipt.TaskIDs)
			assert.Zero(t, receipt.SubscriptionCount)
		}
		receiptCount := len(linearReceipts(t, webhookID))
		staleBody := linearIssueWebhookBody(t, time.Now().Add(-9*time.Hour).UnixMilli())
		response = postLinearWebhook(server, webhookID, bytes.NewReader(staleBody), linearSignature(staleBody, linearReceiptTestSecret))
		require.Equal(t, http.StatusForbidden, response.Code)
		assert.Len(t, linearReceipts(t, webhookID), receiptCount)
		support.VerifyCanvasNodeEventsCount(t, canvasID, nodeID, 0)
		support.VerifyCanvasNodeEventsCount(t, otherCanvas, otherNode, 0)

		response = postLinearWebhook(server, webhookID, bytes.NewReader(body), signature)
		require.Equal(t, http.StatusOK, response.Code)
		response = postLinearWebhook(server, webhookID, bytes.NewReader(body), signature)
		require.Equal(t, http.StatusOK, response.Code)

		var accepted []models.LinearWebhookReceipt
		require.NoError(t, database.Conn().Where("webhook_id = ? AND outcome = ?", webhookID, models.LinearWebhookOutcomeAccepted).Find(&accepted).Error)
		require.Len(t, accepted, 1)
		receipt := accepted[0]
		assert.Equal(t, http.StatusOK, receipt.HTTPStatus)
		assert.Equal(t, "Issue", receipt.EventType)
		assert.Equal(t, "create", receipt.Action)
		assert.Equal(t, "ENG-142", receipt.IssueIdentifier)
		assert.Equal(t, "ENG", receipt.TeamKey)
		assert.Equal(t, "acme", receipt.WorkspaceKey)
		assert.NotEmpty(t, receipt.DeliveryKey)
		assert.Equal(t, 1, receipt.SubscriptionCount)
		assert.NotContains(t, receipt.IssueIdentifier+receipt.IssueID+receipt.TeamKey, "secret-description")
		assert.NotContains(t, receipt.IssueIdentifier+receipt.IssueID, "ada@example.com")

		var events []models.CanvasEvent
		require.NoError(t, database.Conn().Where("workflow_id = ? AND node_id = ?", canvasID, nodeID).Find(&events).Error)
		require.Len(t, events, 1)
		envelope, ok := events[0].Data.Data().(map[string]any)
		require.True(t, ok)
		payload, ok := envelope["data"].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, receipt.ID.String(), payload[linear.ReceiptField])
	})

	t.Run("records an ignored call", func(t *testing.T) {
		webhookID, canvasID, nodeID := linearReceiptFixture(t, r, integration.ID, "update")
		response := postLinearWebhook(server, webhookID, bytes.NewReader(body), signature)
		require.Equal(t, http.StatusOK, response.Code)

		receipt := requireLinearReceipt(t, webhookID)
		assert.Equal(t, models.LinearWebhookOutcomeIgnored, receipt.Outcome)
		assert.Equal(t, "ENG-142", receipt.IssueIdentifier)
		support.VerifyCanvasNodeEventsCount(t, canvasID, nodeID, 0)
	})

	t.Run("rolls back a failed delivery and admits the retry", func(t *testing.T) {
		webhookID, canvasID, nodeID := linearReceiptFixture(t, r, integration.ID, "create")
		integration := r.Registry.Integrations["linear"]
		r.Registry.Integrations["linear"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			Triggers: []core.Trigger{impl.NewDummyTrigger(impl.DummyTriggerOptions{
				Name: "linear.onIssue",
				HandleWebhookFunc: func(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
					code, response, err := (&linear.OnIssue{}).HandleWebhook(ctx)
					if err != nil {
						return code, response, err
					}
					return http.StatusInternalServerError, nil, errors.New("admission failed after event emission")
				},
			})},
		})
		t.Cleanup(func() { r.Registry.Integrations["linear"] = integration })

		response := postLinearWebhook(server, webhookID, bytes.NewReader(body), signature)
		require.Equal(t, http.StatusInternalServerError, response.Code)
		support.VerifyCanvasNodeEventsCount(t, canvasID, nodeID, 0)
		assert.Equal(t, models.LinearWebhookOutcomeFailed, requireLinearReceipt(t, webhookID).Outcome)

		r.Registry.Integrations["linear"] = integration
		response = postLinearWebhook(server, webhookID, bytes.NewReader(body), signature)
		require.Equal(t, http.StatusOK, response.Code)
		support.VerifyCanvasNodeEventsCount(t, canvasID, nodeID, 1)
	})

	t.Run("leaves other integrations unchanged", func(t *testing.T) {
		integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "github", "github-receipt", nil)
		require.NoError(t, err)
		webhookID := uuid.New()
		require.NoError(t, database.Conn().Create(&models.Webhook{
			ID:                webhookID,
			State:             models.WebhookStateReady,
			Secret:            []byte("secret"),
			AppInstallationID: &integration.ID,
		}).Error)

		response := postLinearWebhook(server, webhookID, bytes.NewReader(body), signature)
		require.Equal(t, http.StatusNotFound, response.Code)
		assert.Empty(t, linearReceipts(t, webhookID))
	})
}

func linearReceiptFixture(t *testing.T, r *support.ResourceRegistry, integrationID uuid.UUID, action string) (uuid.UUID, uuid.UUID, string) {
	t.Helper()

	webhook := &models.Webhook{
		ID:                uuid.New(),
		State:             models.WebhookStateReady,
		Secret:            []byte{},
		AppInstallationID: &integrationID,
	}
	require.NoError(t, database.Conn().Create(webhook).Error)
	require.NoError(t, contexts.NewWebhookContext(database.Conn(), webhook, r.Encryptor, "").SetSecret([]byte(linearReceiptTestSecret)))

	nodeID := "trigger-1"
	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{
				NodeID:        nodeID,
				Name:          nodeID,
				Type:          models.NodeTypeTrigger,
				Ref:           datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "linear.onIssue"}}),
				Configuration: datatypes.NewJSONType(map[string]any{"team": "team-1", "actions": []string{action}}),
			},
		},
		nil,
	)
	require.NoError(t, database.Conn().
		Model(&models.CanvasNode{}).
		Where("workflow_id = ?", canvas.ID).
		Where("node_id = ?", nodeID).
		Updates(map[string]any{"webhook_id": webhook.ID, "app_installation_id": integrationID}).
		Error)

	return webhook.ID, canvas.ID, nodeID
}

func postLinearWebhook(server *Server, webhookID uuid.UUID, body io.Reader, signature string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/webhooks/"+webhookID.String(), body)
	request.Header.Set(linear.EventHeader, linear.IssueResourceType)
	if signature != "" {
		request.Header.Set(linear.SignatureHeader, signature)
	}
	response := httptest.NewRecorder()
	server.Router.ServeHTTP(response, request)
	return response
}

func requireLinearReceipt(t *testing.T, webhookID uuid.UUID) models.LinearWebhookReceipt {
	t.Helper()
	receipts := linearReceipts(t, webhookID)
	require.Len(t, receipts, 1)
	return receipts[0]
}

func linearReceipts(t *testing.T, webhookID uuid.UUID) []models.LinearWebhookReceipt {
	t.Helper()
	var receipts []models.LinearWebhookReceipt
	require.NoError(t, database.Conn().Where("webhook_id = ?", webhookID).Find(&receipts).Error)
	return receipts
}

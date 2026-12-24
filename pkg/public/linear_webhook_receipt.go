package public

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

func linearReceiptIntegration(ctx context.Context, webhook *models.Webhook) (*models.Integration, error) {
	if webhook.AppInstallationID == nil {
		return nil, nil
	}

	integration, err := models.FindUnscopedIntegrationInTransaction(database.DB(ctx), *webhook.AppInstallationID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if integration.AppName != "linear" {
		return nil, nil
	}
	return integration, nil
}

func (s *Server) handleDirectLinearWebhook(w http.ResponseWriter, r *http.Request, integration *models.Integration, webhook *models.Webhook, body []byte) {
	code, err := s.admitDirectLinearWebhook(r, integration, webhook, body)
	if err != nil {
		logging.ForIntegration(*integration).WithError(err).WithField("webhook_id", webhook.ID.String()).Error("failed to admit direct Linear webhook delivery")
		message := http.StatusText(code)
		if code == http.StatusForbidden {
			message = err.Error()
		}
		http.Error(w, message, code)
		return
	}
	w.WriteHeader(code)
}

func (s *Server) admitDirectLinearWebhook(r *http.Request, integration *models.Integration, webhook *models.Webhook, body []byte) (int, error) {
	code, err := s.verifyDirectLinearWebhook(r, webhook, body)
	if err != nil {
		if code == http.StatusForbidden {
			storeRejectedLinearWebhookReceipt(r.Context(), integration, webhook.ID)
		}
		return code, err
	}

	deliveryKey := linear.DeliveryKey(body)
	if r.Header.Get(linear.EventHeader) == linear.AttachmentResourceType {
		event, err := linear.ParseAppEvent(r.Header, body)
		if err != nil {
			return http.StatusBadRequest, err
		}
		r = s.prepareLinearAttachment(r, integration, event, []uuid.UUID{webhook.ID}, deliveryKey)
	}
	return s.admitLinearDelivery(r, integration, webhook, body, deliveryKey)
}

func (s *Server) verifyDirectLinearWebhook(r *http.Request, webhook *models.Webhook, body []byte) (int, error) {
	signature := r.Header.Get(linear.SignatureHeader)
	if strings.TrimSpace(signature) == "" {
		return http.StatusForbidden, errors.New("missing Linear-Signature header")
	}
	secret, err := contexts.NewWebhookContext(database.DB(r.Context()), webhook, s.encryptor, "").GetSecret()
	if err != nil {
		return http.StatusInternalServerError, err
	}
	if !linear.SignatureMatches(signature, body, secret) {
		return http.StatusForbidden, errors.New("invalid webhook signature")
	}
	if err := linear.ValidateWebhookTimestamp(body); err != nil {
		return http.StatusForbidden, err
	}
	return http.StatusOK, nil
}

func newLinearWebhookReceipt(integration *models.Integration, webhook *models.Webhook, headers http.Header, body []byte, deliveryKey string) models.LinearWebhookReceipt {
	summary := linear.SummarizeWebhook(headers, body)
	return models.LinearWebhookReceipt{
		IntegrationID:   integration.ID,
		OrganizationID:  integration.OrganizationID,
		WebhookID:       webhook.ID,
		EventType:       summary.EventType,
		Action:          summary.Action,
		IssueIdentifier: summary.IssueIdentifier,
		IssueID:         summary.IssueID,
		TeamKey:         summary.TeamKey,
		WorkspaceKey:    summary.WorkspaceKey,
		Outcome:         models.LinearWebhookOutcomePending,
		DeliveryKey:     deliveryKey,
	}
}

func storeRejectedLinearWebhookReceipt(ctx context.Context, integration *models.Integration, webhookID uuid.UUID) {
	if err := integration.StoreRejectedLinearWebhookReceipt(database.DB(ctx), webhookID); err != nil {
		logging.ForIntegration(*integration).WithError(err).Error("failed to store rejected Linear webhook receipt")
	}
}

func linearWebhookOutcome(status, emitted int) string {
	switch {
	case status == http.StatusForbidden:
		return models.LinearWebhookOutcomeRejected
	case status == http.StatusNotFound:
		return models.LinearWebhookOutcomeNoSubscription
	case status >= http.StatusOK && status < http.StatusMultipleChoices:
		if emitted == 0 {
			return models.LinearWebhookOutcomeIgnored
		}
		return models.LinearWebhookOutcomeAccepted
	default:
		return models.LinearWebhookOutcomeFailed
	}
}

type linearReceiptEvents struct {
	inner     core.EventContext
	receiptID uuid.UUID
}

func (e *linearReceiptEvents) Emit(payloadType string, payload any) error {
	if payloadMap, ok := payload.(map[string]any); ok {
		payloadMap[linear.ReceiptField] = e.receiptID.String()
	}
	return e.inner.Emit(payloadType, payload)
}

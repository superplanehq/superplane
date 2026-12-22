package public

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/mitchellh/mapstructure"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

// HandleLinearAppWebhook receives events from a Linear OAuth application webhook.
// One URL serves every workspace that authorized the application. SuperPlane
// verifies the signing secret, then runs the triggers that listen to that team.
func (s *Server) HandleLinearAppWebhook(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxEventSize)
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "invalid webhook payload", http.StatusBadRequest)
		return
	}

	event, err := linear.ParseAppEvent(r.Header, body)
	if err != nil {
		http.Error(w, "invalid webhook payload", http.StatusBadRequest)
		return
	}

	integrations, err := models.ListLinearIntegrationsForAppWebhook(
		database.DB(r.Context()),
		event.OrganizationID,
		event.WorkspaceKey,
	)
	if err != nil {
		log.WithError(err).Error("failed to list Linear integrations for an application webhook")
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	matched := s.linearIntegrationsForSignature(r, integrations, body)
	if len(matched) == 0 {
		// Linear requires HTTP 200. Acknowledge without revealing connection status or running triggers.
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := linear.ValidateWebhookTimestamp(body); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}

	status := http.StatusOK
	for i := range matched {
		code := s.deliverLinearAppWebhook(r, &matched[i], event, body)
		if code >= http.StatusInternalServerError {
			status = code
			continue
		}
		if code >= http.StatusBadRequest && code != http.StatusNotFound && status < http.StatusBadRequest {
			status = code
		}
	}

	if status >= http.StatusBadRequest {
		http.Error(w, http.StatusText(status), status)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) linearIntegrationsForSignature(r *http.Request, integrations []models.Integration, body []byte) []models.Integration {
	signature := r.Header.Get(linear.SignatureHeader)
	matched := make([]models.Integration, 0, len(integrations))
	for i := range integrations {
		secret := s.linearWebhookSecret(r, &integrations[i])
		if !linear.SignatureMatches(signature, body, []byte(secret)) {
			continue
		}
		matched = append(matched, integrations[i])
	}
	return matched
}

func (s *Server) linearWebhookSecret(r *http.Request, integration *models.Integration) string {
	integrationContext := contexts.NewIntegrationContext(database.DB(r.Context()), nil, integration, s.encryptor, s.registry, nil)
	return linear.AppWebhookSigningSecret(integrationContext)
}

type linearAppSubscription struct {
	webhook models.Webhook
	config  linear.WebhookConfiguration
}

func (s *Server) deliverLinearAppWebhook(r *http.Request, integration *models.Integration, event linear.AppEvent, body []byte) int {
	webhooks, err := models.ListIntegrationWebhooks(database.DB(r.Context()), integration.ID)
	if err != nil {
		log.WithError(err).WithField("integration_id", integration.ID.String()).Error("failed to list Linear webhooks")
		return http.StatusInternalServerError
	}

	metadata := linear.Metadata{}
	_ = mapstructure.Decode(integration.Metadata.Data(), &metadata)

	ready := make([]linearAppSubscription, 0, len(webhooks))
	configs := make([]linear.WebhookConfiguration, 0, len(webhooks))
	for i := range webhooks {
		webhook := webhooks[i]
		if webhook.State != models.WebhookStateReady || !linear.IsAppLevelWebhook(webhook.Metadata.Data()) {
			continue
		}

		config := linear.WebhookConfiguration{}
		if err := mapstructure.Decode(webhook.Configuration.Data(), &config); err != nil {
			log.WithError(err).WithField("webhook_id", webhook.ID.String()).Error("failed to read Linear webhook configuration")
			return http.StatusInternalServerError
		}
		ready = append(ready, linearAppSubscription{webhook: webhook, config: config})
		configs = append(configs, config)
	}

	if linear.EventNeedsTeamLookup(event, configs, metadata.Teams) {
		integrationContext := contexts.NewIntegrationContext(database.DB(r.Context()), nil, integration, s.encryptor, s.registry, nil)
		event, err = linear.ResolveEventTeam(s.registry.HTTPContext(), integrationContext, event, metadata.Teams)
		if err != nil {
			log.WithError(err).WithField("integration_id", integration.ID.String()).Error("failed to resolve the Linear issue team")
			return http.StatusInternalServerError
		}
	}

	ready = slices.DeleteFunc(ready, func(subscription linearAppSubscription) bool {
		return !linear.SubscriptionMatches(subscription.config, event, metadata.Teams)
	})
	if len(ready) == 0 {
		return http.StatusOK
	}
	deliveryKey := linear.DeliveryKey(body)
	if event.ResourceType == linear.AttachmentResourceType {
		r = s.prepareLinearAppAttachment(r, integration, event, ready, deliveryKey)
	}

	status := http.StatusOK
	for i := range ready {
		webhook := ready[i].webhook
		code, err := s.admitLinearAppDelivery(r, integration, &webhook, body, deliveryKey)
		if err != nil {
			log.WithError(err).WithField("webhook_id", webhook.ID.String()).Error("failed to admit Linear webhook delivery")
		}

		if code >= http.StatusInternalServerError {
			status = code
			continue
		}
		if code >= http.StatusBadRequest && code != http.StatusNotFound && status < http.StatusBadRequest {
			status = code
		}
	}
	return status
}

func (s *Server) prepareLinearAppAttachment(r *http.Request, integration *models.Integration, event linear.AppEvent, subscriptions []linearAppSubscription, deliveryKey string) *http.Request {
	if !event.NeedsAttachmentIssue() || event.Action == "" || r.Header.Get(linear.EventHeader) != linear.AttachmentResourceType {
		return r.WithContext(event.AttachmentContext(r.Context()))
	}

	db := database.DB(r.Context())
	// The precheck only controls enrichment. Admission still checks duplicates under the lock.
	needed, err := linearAttachmentEnrichmentNeeded(db, subscriptions, deliveryKey, event.Action)
	if err == nil && needed {
		integrationContext := contexts.NewIntegrationContext(db, nil, integration, s.encryptor, s.registry, nil)
		event, err = event.ResolveAttachmentIssue(s.registry.HTTPContext(), integrationContext)
	}
	if err != nil {
		log.WithError(err).WithField("integration_id", integration.ID.String()).Warn("skipping Linear attachment issue enrichment")
	}
	return r.WithContext(event.AttachmentContext(r.Context()))
}

func linearAttachmentEnrichmentNeeded(db *gorm.DB, subscriptions []linearAppSubscription, deliveryKey, action string) (bool, error) {
	attachmentTriggerName := (&linear.OnIssueAttachment{}).Name()
	for _, subscription := range subscriptions {
		webhookID := subscription.webhook.ID
		processed, err := models.LinearWebhookDeliveryProcessed(db, webhookID, deliveryKey)
		if err != nil {
			return false, fmt.Errorf("check Linear delivery for webhook %s: %w", webhookID, err)
		}
		if processed {
			continue
		}

		nodes, err := models.FindActiveWebhookNodesInTransaction(db, webhookID)
		if err != nil {
			return false, fmt.Errorf("find active nodes for webhook %s: %w", webhookID, err)
		}
		for _, node := range nodes {
			trigger := node.Ref.Data().Trigger
			if node.Type != models.NodeTypeTrigger || trigger == nil || trigger.Name != attachmentTriggerName {
				continue
			}
			config := linear.OnIssueAttachmentConfiguration{}
			if err := mapstructure.Decode(node.Configuration.Data(), &config); err != nil || !config.AcceptsAction(action) {
				continue
			}
			paused, err := contexts.SkipPausedIntakeFeed(db, node.WorkflowID)
			if err != nil {
				return false, err
			}
			if !paused {
				return true, nil
			}
		}
	}
	return false, nil
}

func (s *Server) admitLinearAppDelivery(r *http.Request, integration *models.Integration, webhook *models.Webhook, body []byte, deliveryKey string) (int, error) {
	receipt := newLinearWebhookReceipt(integration, webhook, r.Header, body, deliveryKey)
	status := http.StatusInternalServerError
	var newEvents []models.CanvasEvent
	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		if err := models.LockLinearWebhookDelivery(tx, webhook.ID, deliveryKey); err != nil {
			return fmt.Errorf("lock delivery: %w", err)
		}
		processed, err := models.LinearWebhookDeliveryProcessed(tx, webhook.ID, deliveryKey)
		if err != nil || processed {
			return err
		}

		receiptID, err := models.CreateLinearWebhookReceipt(tx, receipt)
		if err != nil {
			return fmt.Errorf("store receipt: %w", err)
		}
		nodes, err := models.FindActiveWebhookNodesInTransaction(tx, webhook.ID)
		if err != nil {
			return fmt.Errorf("find active subscription nodes: %w", err)
		}
		receipt.SubscriptionCount = len(nodes)
		track := &linearWebhookTrack{id: receiptID}
		onNewEvents := func(events []models.CanvasEvent) {
			newEvents = append(newEvents, events...)
		}
		for _, node := range nodes {
			if node.Type != models.NodeTypeTrigger {
				return fmt.Errorf("Linear subscription node %s is not a trigger", node.NodeID)
			}
			code, _, _, err := s.executeTriggerNode(tx, r, body, node, track, onNewEvents)
			if err != nil {
				if code >= http.StatusBadRequest && code < http.StatusInternalServerError {
					status = code
				}
				storeWebhookServerError(r, webhook, node, status, err, integration.OrganizationID.String())
				return fmt.Errorf("run Linear trigger %s: %w", node.NodeID, err)
			}
		}
		if len(nodes) == 0 {
			return models.UpdateLinearWebhookReceiptResult(tx, receiptID, http.StatusNotFound, models.LinearWebhookOutcomeNoSubscription, 0)
		}
		return models.UpdateLinearWebhookReceiptResult(tx, receiptID, http.StatusOK, linearWebhookOutcome(http.StatusOK, len(newEvents)), len(nodes))
	})
	if err != nil {
		// The admission rolled back. Store diagnostics without claiming the delivery.
		receipt.HTTPStatus = status
		receipt.Outcome = linearWebhookOutcome(status, 0)
		if _, receiptErr := models.CreateLinearWebhookReceipt(database.DB(context.WithoutCancel(r.Context())), receipt); receiptErr != nil {
			log.WithError(receiptErr).WithField("webhook_id", webhook.ID.String()).Error("failed to store Linear webhook failure receipt")
		}
		return status, err
	}

	for i := range newEvents {
		if err := messages.PublishCanvasEventCreatedMessage(&newEvents[i]); err != nil {
			log.WithError(err).WithField("event_id", newEvents[i].ID).Warn("Linear webhook notification failed; the event router will poll it")
		}
	}
	return http.StatusOK, nil
}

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
	hostedWithoutConnection := len(integrations) == 0 && linear.SignatureMatches(r.Header.Get(linear.SignatureHeader), body, []byte(linear.HostedWebhookSecret()))
	if len(matched) == 0 && !hostedWithoutConnection {
		if len(integrations) == 0 {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		// A connection that still creates webhooks through the API has no
		// signing secret. Accept the call so Linear does not disable the
		// application webhook, and do not run any trigger.
		if !s.linearIntegrationHasWebhookSecret(r, integrations) {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Error(w, "invalid signature", http.StatusForbidden)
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

func (s *Server) linearIntegrationHasWebhookSecret(r *http.Request, integrations []models.Integration) bool {
	for i := range integrations {
		if s.linearWebhookSecret(r, &integrations[i]) != "" {
			return true
		}
	}
	return false
}

func (s *Server) linearWebhookSecret(r *http.Request, integration *models.Integration) string {
	integrationContext := contexts.NewIntegrationContext(database.DB(r.Context()), nil, integration, s.encryptor, s.registry, nil)
	return linear.AppWebhookSigningSecret(integrationContext)
}

func (s *Server) deliverLinearAppWebhook(r *http.Request, integration *models.Integration, event linear.AppEvent, body []byte) int {
	webhooks, err := models.ListIntegrationWebhooks(database.DB(r.Context()), integration.ID)
	if err != nil {
		log.WithError(err).WithField("integration_id", integration.ID.String()).Error("failed to list Linear webhooks")
		return http.StatusInternalServerError
	}

	metadata := linear.Metadata{}
	_ = mapstructure.Decode(integration.Metadata.Data(), &metadata)

	type readyWebhook struct {
		webhook models.Webhook
		config  linear.WebhookConfiguration
	}
	ready := make([]readyWebhook, 0, len(webhooks))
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
		ready = append(ready, readyWebhook{webhook: webhook, config: config})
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

	ready = slices.DeleteFunc(ready, func(subscription readyWebhook) bool {
		return !linear.SubscriptionMatches(subscription.config, event, metadata.Teams)
	})
	if len(ready) == 0 {
		return http.StatusOK
	}
	if event.ResourceType == linear.AttachmentResourceType {
		integrationContext := contexts.NewIntegrationContext(database.DB(r.Context()), nil, integration, s.encryptor, s.registry, nil)
		ctx, err := event.PrepareAttachment(r.Context(), s.registry.HTTPContext(), integrationContext)
		if err != nil {
			log.WithError(err).WithField("integration_id", integration.ID.String()).Warn("skipping Linear attachment issue enrichment")
		}
		r = r.WithContext(ctx)
	}

	status := http.StatusOK
	deliveryKey := linear.DeliveryKey(body)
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

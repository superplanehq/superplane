package public

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/integrations/slack"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

func (s *Server) HandleSlackAppEvent(w http.ResponseWriter, r *http.Request) {
	app := config.LoadSlackAppConfig()
	body, ok := readSlackAppRequest(w, r, app)
	if !ok {
		return
	}
	var event slack.AppEvent
	if err := json.Unmarshal(body, &event); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if event.Type == "url_verification" && event.Challenge != "" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, event.Challenge)
		return
	}
	if event.AppID != app.AppID {
		w.WriteHeader(http.StatusForbidden)
		return
	}

	eventType, _ := event.Event["type"].(string)
	if event.Type != "event_callback" || eventType != "app_mention" && eventType != "app_uninstalled" && eventType != "tokens_revoked" {
		w.WriteHeader(http.StatusOK)
		return
	}
	if event.EventID == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
	defer cancel()

	teamIDs, err := event.WorkspaceIDs(ctx, s.registry.HTTPContext(), app)
	if err == nil && len(teamIDs) > 0 {
		err = s.deliverSlackAppEvent(r.WithContext(ctx), event, eventType, teamIDs)
	}
	if err != nil {
		log.WithField("slack_event_id", event.EventID).WithError(err).Error("Slack event delivery failed")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *Server) deliverSlackAppEvent(r *http.Request, event slack.AppEvent, eventType string, teamIDs []string) error {
	var newEvents []models.CanvasEvent
	err := database.DB(r.Context()).Transaction(func(tx *gorm.DB) error {
		first, err := models.RecordSlackEvent(tx, event.AppID, event.EventID)
		if err != nil || !first {
			return err
		}
		integrations, err := models.ListSlackOAuthWorkspaces(tx, event.AppID, teamIDs)
		if err != nil {
			return err
		}
		for _, integration := range integrations {
			if eventType != "app_mention" {
				if err := s.handleSlackLifecycle(tx, &integration, event, eventType); err != nil {
					return err
				}
				continue
			}
			ctx := s.slackDeliveryContext(tx, nil, r, &integration, func(events []models.CanvasEvent) {
				newEvents = append(newEvents, events...)
			})
			if err := (&slack.Slack{}).DispatchEvent(ctx, eventType, event.Event); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && len(newEvents) > 0 {
		go notifySlackWorkflowEvents(newEvents)
	}
	return err
}

func (s *Server) handleSlackLifecycle(tx *gorm.DB, integration *models.Integration, event slack.AppEvent, eventType string) error {
	if eventType == "tokens_revoked" && !event.RevokedBot() {
		return nil
	}
	current, err := models.LockSlackIntegration(tx, integration.ID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	metadata := slack.OAuthMetadata(current.Metadata.Data())
	if event.EventTime < metadata.OAuthInstalledAt || current.State != models.IntegrationStateReady {
		return nil
	}
	connection := contexts.NewIntegrationContext(tx, nil, current, s.encryptor, s.registry, nil)
	if err := connection.SetSecret(slack.OAuthBotToken, []byte("")); err != nil {
		return err
	}
	metadata.URL = ""
	connection.SetMetadata(metadata)
	connection.Error("Slack removed access to this integration. Reconnect Slack to continue.")
	return tx.Save(current).Error
}

func (s *Server) HandleSlackAppInteraction(w http.ResponseWriter, r *http.Request) {
	app := config.LoadSlackAppConfig()
	body, ok := readSlackAppRequest(w, r, app)
	if !ok {
		return
	}
	payload, err := slack.DecodeInteraction(body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if payload.APIAppID != app.AppID {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	teamID, _ := payload.Team["id"].(string)
	if teamID == "" {
		w.WriteHeader(http.StatusOK)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2500*time.Millisecond)
	defer cancel()
	db := database.DB(ctx)
	integration, err := models.FindSlackOAuthWorkspace(db, app.AppID, teamID)
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && (integration.DeletedAt.Valid || integration.State != models.IntegrationStateReady) {
		w.WriteHeader(http.StatusOK)
		return
	}
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	(&slack.Slack{}).DispatchInteraction(s.slackDeliveryContext(db, w, r.WithContext(ctx), integration, nil), payload)
}

func (s *Server) slackDeliveryContext(tx *gorm.DB, w http.ResponseWriter, r *http.Request, integration *models.Integration, onEvents func([]models.CanvasEvent)) core.HTTPRequestContext {
	return core.HTTPRequestContext{
		Logger: logging.ForIntegration(*integration), Request: r, Response: w,
		HTTP: s.registry.HTTPContextInTransaction(tx), OrganizationID: integration.OrganizationID.String(),
		BaseURL: s.BaseURL, WebhooksBaseURL: s.WebhooksBaseURL,
		Integration: contexts.NewIntegrationContext(tx, nil, integration, s.encryptor, s.registry, onEvents),
	}
}

func readSlackAppRequest(w http.ResponseWriter, r *http.Request, app config.SlackAppConfig) ([]byte, bool) {
	if !app.Enabled() {
		w.WriteHeader(http.StatusNotFound)
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxEventSize))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return nil, false
	}
	if err := slack.VerifyRequestSignature(r.Header, body, []byte(app.SigningSecret)); err != nil {
		w.WriteHeader(http.StatusForbidden)
		return nil, false
	}
	return body, true
}

func notifySlackWorkflowEvents(events []models.CanvasEvent) {
	for i := range events {
		if err := messages.PublishCanvasEventCreatedMessage(&events[i]); err != nil {
			log.WithError(err).WithField("event_id", events[i].ID).Warn("Slack event notification failed. The event router will poll it.")
		}
	}
}

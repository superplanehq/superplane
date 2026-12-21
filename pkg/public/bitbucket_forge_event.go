package public

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/models"
)

func (s *Server) deliverBitbucketForgeEvent(r *http.Request, installationID string, event forgeDeliveryBody) error {
	repositoryUUID := strings.Trim(event.Repository.UUID, "{}")
	webhooks, err := models.ListBitbucketForgeWebhooks(database.DB(r.Context()), installationID, repositoryUUID)
	if err != nil {
		return err
	}
	var deliveryError error
	for _, webhook := range webhooks {
		if webhook.IsConfigurationSync() {
			if event.EventType != "avi:bitbucket:push:repository" || event.Push == nil || event.Push.Closed || event.Push.Mainbranch == nil {
				continue
			}
			configuration, err := webhook.ConfigurationSyncConfig()
			if err != nil {
				return err
			}
			if configuration.Provider != models.ProviderBitbucket || configuration.InstallationExternalID != installationID || !strings.EqualFold(configuration.RepositoryExternalID, repositoryUUID) {
				continue
			}
			payload, err := json.Marshal(event)
			if err != nil {
				return err
			}
			delivery := fmt.Sprintf("%x", sha256.Sum256(payload))
			if err := models.EnqueueFactoryConfigurationWebhookDelivery(database.DB(r.Context()), &webhook, event.Push.Ref, delivery, time.Now()); err != nil {
				return err
			}
			continue
		}
		if event.EventType == "avi:bitbucket:push:repository" {
			continue
		}

		var config bitbucket.WebhookConfiguration
		if err := mapstructure.Decode(webhook.Configuration.Data(), &config); err != nil {
			return err
		}
		if !slices.Contains(config.EventTypes, bitbucket.ForgeEventKey(event.EventType)) {
			continue
		}
		var metadata bitbucket.BitbucketWebhook
		if err := mapstructure.Decode(webhook.Metadata.Data(), &metadata); err != nil {
			return err
		}
		repositoryFullName := metadata.RepositoryFullNameFor(event.Repository.UUID)
		if repositoryFullName == "" {
			return fmt.Errorf("missing repository name for webhook %s", webhook.ID)
		}
		var normalized map[string]any
		if bitbucket.IsForgeBuildEvent(event.EventType) {
			normalized = bitbucket.ForgeBuildStatusPayload(event.Timestamp, event.Repository.UUID, repositoryFullName, event.BuildStatus, event.Actor)
		} else {
			normalized = bitbucket.ForgePullRequestPayload(event.EventType, event.Timestamp, event.Repository.UUID, repositoryFullName, event.PullRequest, event.Actor)
			if event.Comment != nil {
				normalized["comment"] = event.Comment
			}
		}
		payload, err := json.Marshal(normalized)
		if err != nil {
			return err
		}
		secret, err := s.encryptor.Decrypt(r.Context(), webhook.Secret, []byte(webhook.ID.String()))
		if err != nil {
			return err
		}
		// Only verified Forge invocations reach this bridge; keep repository HMAC checks intact.
		mac := hmac.New(sha256.New, secret)
		_, _ = mac.Write(payload)
		request := httptest.NewRequest(http.MethodPost, r.URL.String(), bytes.NewReader(payload)).WithContext(r.Context())
		request.Header.Set("X-Event-Key", bitbucket.ForgeEventKey(event.EventType))
		request.Header.Set("X-Hub-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		request = mux.SetURLVars(request, map[string]string{"webhookID": webhook.ID.String()})
		response := httptest.NewRecorder()
		s.HandleWebhook(response, request)
		if response.Code >= http.StatusBadRequest && response.Code != http.StatusNotFound {
			deliveryError = fmt.Errorf("webhook %s returned status %d", webhook.ID, response.Code)
		}
	}
	return deliveryError
}

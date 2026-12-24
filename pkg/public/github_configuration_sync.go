package public

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
)

func (s *Server) handleConfigurationSyncWebhook(w http.ResponseWriter, r *http.Request, webhook *models.Webhook, body []byte) {
	secret, err := s.encryptor.Decrypt(r.Context(), webhook.Secret, []byte(webhook.ID.String()))
	if err != nil {
		http.Error(w, "error authenticating request", http.StatusInternalServerError)
		return
	}
	signature := r.Header.Get("X-Hub-Signature-256")
	if !strings.HasPrefix(signature, "sha256=") || crypto.VerifySignature(secret, body, strings.TrimPrefix(signature, "sha256=")) != nil {
		http.Error(w, "invalid signature", http.StatusForbidden)
		return
	}
	if r.Header.Get("X-GitHub-Event") != "push" {
		w.WriteHeader(http.StatusOK)
		return
	}
	var push struct {
		Installation *struct {
			ID int64 `json:"id"`
		} `json:"installation"`
		Repository struct {
			ID int64 `json:"id"`
		} `json:"repository"`
		Ref     string `json:"ref"`
		Deleted bool   `json:"deleted"`
	}
	if err := json.Unmarshal(body, &push); err != nil {
		http.Error(w, "invalid webhook payload", http.StatusBadRequest)
		return
	}
	config, err := webhook.ConfigurationSyncConfig()
	if err != nil {
		http.Error(w, "invalid webhook configuration", http.StatusInternalServerError)
		return
	}
	if push.Deleted || config.Provider == models.ProviderBitbucket || push.Repository.ID != config.RepositoryID || (push.Installation != nil && push.Installation.ID != config.InstallationID) || !strings.HasPrefix(push.Ref, "refs/heads/") {
		w.WriteHeader(http.StatusOK)
		return
	}
	branch := strings.TrimPrefix(push.Ref, "refs/heads/")
	if err := enqueueConfigurationWebhookPush(r.Context(), webhook, branch, r.Header.Get("X-GitHub-Delivery")); err != nil {
		log.WithError(err).Error("failed to queue GitHub configuration sync")
		http.Error(w, "failed to queue configuration sync", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func enqueueConfigurationWebhookPush(ctx context.Context, webhook *models.Webhook, branch, delivery string) error {
	factoryIDs, err := models.EnqueueFactoryConfigurationWebhookDelivery(database.DB(ctx), webhook, branch, delivery, time.Now())
	if err != nil {
		return err
	}
	for _, factoryID := range factoryIDs {
		messages.PublishFactoryConfigurationSourceUpdated(factoryID)
	}
	return nil
}

package public

import (
	"context"
	"errors"
	"fmt"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/services"
	"gorm.io/gorm"
)

func sendAccountAlerts(ctx context.Context, webhook string) {
	client := services.NewDiscordWebhookClient(webhook)
	if !client.Enabled() {
		return
	}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if err := deliverAccountAlert(database.DB(ctx), client, now); err != nil {
				log.WithError(err).Error("account alert delivery failed")
			}
		}
	}
}

func deliverAccountAlert(db *gorm.DB, client *services.DiscordWebhookClient, now time.Time) error {
	event, err := models.ClaimAbuseAlert(db, now)
	if err != nil || event == nil {
		return err
	}
	content := fmt.Sprintf("SuperPlane account %s — %s\nIncident %s at %s UTC\n%s", event.AccountID, event.Action, event.ID, event.CreatedAt.UTC().Format(time.DateTime), event.Evidence)
	if err := client.SendAccountAlert(content); err != nil {
		// Transport errors can contain the full webhook URL.
		return errors.New("Discord rejected account alert " + event.ID.String())
	}
	return event.MarkDelivered(db)
}

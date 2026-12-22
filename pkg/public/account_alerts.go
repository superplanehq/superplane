package public

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/services"
	"gorm.io/gorm"
)

func sendAccountAlerts(ctx context.Context, webhook, baseURL string) {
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
			if err := deliverAccountAlert(database.DB(ctx), client, baseURL, now); err != nil {
				log.WithError(err).Error("account alert delivery failed")
			}
		}
	}
}

func deliverAccountAlert(db *gorm.DB, client *services.DiscordWebhookClient, baseURL string, now time.Time) error {
	event, err := models.ClaimAbuseAlert(db, now)
	if err != nil || event == nil {
		return err
	}
	account, err := models.FindActiveAccount(db.Unscoped(), event.AccountID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	content := formatAccountAlert(baseURL, account, event)
	if err := client.SendAccountAlert(content); err != nil {
		// Transport errors can contain the full webhook URL.
		return errors.New("Discord rejected account alert " + event.ID.String())
	}
	return event.MarkDelivered(db)
}

func formatAccountAlert(baseURL string, account *models.Account, event *models.AccountAbuseEvent) string {
	action := map[string]string{
		"throttle":                 "Request limit reached",
		"restriction":              "Account requests restricted",
		"investigation":            "Review requested · No access change",
		"temporary suspension":     "Account suspended temporarily",
		"pending review":           "Account suspended pending review",
		"administrator suspension": "Administrator suspended the account",
		"confirmed abuse":          "Account suspended for confirmed abuse",
		"permanent ban":            "Account permanently banned",
	}[event.Action]
	if action == "" {
		action = event.Action
	}

	environment, project := "SuperPlane", ""
	var links []string
	base, err := url.Parse(baseURL)
	if err == nil && base.Hostname() != "" && (base.Scheme == "https" || base.Scheme == "http") {
		environment = base.Hostname()
		switch environment {
		case "app.superplane.com":
			environment, project = "Production", "superplane-production"
		case "staging.superplane.com":
			environment, project = "Staging", "superplane-stg"
		}
		admin := base.JoinPath("admin/accounts")
		admin.RawQuery = "search=" + event.AccountID.String()
		links = append(links, "[View account](<"+admin.String()+">)")
	}
	if project != "" {
		query := fmt.Sprintf(`jsonPayload.account_id="%s" AND timestamp>="%s" AND timestamp<="%s"`,
			event.AccountID, event.CreatedAt.Add(-5*time.Minute).UTC().Format(time.RFC3339), event.CreatedAt.Add(5*time.Minute).UTC().Format(time.RFC3339))
		logs := "https://console.cloud.google.com/logs/query;query=" + url.PathEscape(query) + "?project=" + project
		links = append(links, "[View request logs](<"+logs+">)")
	}
	person := strings.Join(strings.Fields(account.Name+" "+account.Email), " ")
	if person == "" {
		person = "Account unavailable"
	}
	// Keep user-controlled names inside one Discord code span.
	person = strings.ReplaceAll(person, "`", "'")
	return fmt.Sprintf("**%s · %s**\n`%.400s` · <t:%d:F>\n%s\n%s\nAccount `%s` · Incident `%s`",
		environment, action, person, event.CreatedAt.Unix(), event.Evidence, strings.Join(links, " · "), event.AccountID, event.ID)
}

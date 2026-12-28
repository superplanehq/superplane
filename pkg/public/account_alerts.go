package public

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/services"
	"gorm.io/gorm"
)

func sendAccountAlerts(ctx context.Context, webhook, baseURL string, rules *models.AccountAbuseRules) {
	client := services.NewDiscordWebhookClient(webhook)
	if !client.Enabled() {
		return
	}
	if rules != nil && rules.HostedUsage != nil {
		go monitorHostedUsage(ctx, *rules.HostedUsage)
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
			if rules != nil && rules.HostedUsage != nil {
				if err := deliverHostedUsageAlert(database.DB(ctx), client, baseURL, now); err != nil {
					log.WithError(err).Error("hosted usage alert delivery failed")
				}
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

	environment, links := alertLinks(baseURL, "account", event.AccountID, event.CreatedAt, 5*time.Minute)
	person := discordIdentity(account.Name + " " + account.Email)
	return fmt.Sprintf("**%s · %s**\n`%.400s` · <t:%d:F>\n%s\n%s\nAccount `%s` · Incident `%s`",
		environment, action, person, event.CreatedAt.Unix(), event.Evidence, links, event.AccountID, event.ID)
}

func monitorHostedUsage(ctx context.Context, rules models.HostedUsageRules) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := rules.QueueAlerts(database.DB(checkCtx), time.Now())
		cancel()
		if err != nil {
			log.WithError(err).Error("hosted usage check failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func deliverHostedUsageAlert(db *gorm.DB, client *services.DiscordWebhookClient, baseURL string, now time.Time) error {
	alert, err := models.ClaimHostedUsageAlert(db, now)
	if err != nil || alert == nil {
		return err
	}
	org, err := models.FindOrganizationByIDInTransaction(db, alert.OrganizationID.String())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return alert.MarkDelivered(db)
	}
	if err != nil {
		return err
	}
	environment, links := alertLinks(baseURL, "organization", org.ID, alert.ObservedAt, time.Hour)
	content := fmt.Sprintf("**%s · High hosted usage · No access change**\n`%.400s` · Hour ending <t:%d:F>\n"+
		"**Hosted AI charges recorded** $%.2f · %d tokens\nRunner agents report the full amount when tasks finish.\n"+
		"**Hosted runners** %d runner minutes · %d running at the time of the check\n%s",
		environment, discordIdentity(org.Name), alert.ObservedAt.Unix(), float64(alert.ModelCostMicros)/1e6,
		alert.ModelTokens, alert.RunnerSeconds/60, alert.RunningTasks, links)
	if err := client.SendAccountAlert(content); err != nil {
		return errors.New("Discord rejected hosted usage alert for organization " + org.ID.String())
	}
	return alert.MarkDelivered(db)
}

func discordIdentity(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return "Name unavailable"
	}
	// Keep user-controlled names inside one Discord code span.
	return strings.ReplaceAll(name, "`", "'")
}

func alertLinks(baseURL, subject string, id uuid.UUID, at time.Time, lookback time.Duration) (string, string) {
	base, err := url.Parse(baseURL)
	if err != nil || base.Hostname() == "" || (base.Scheme != "https" && base.Scheme != "http") {
		return "SuperPlane", ""
	}
	environment, project := base.Hostname(), ""
	switch environment {
	case "app.superplane.com":
		environment, project = "Production", "superplane-production"
	case "staging.superplane.com":
		environment, project = "Staging", "superplane-stg"
	}
	admin := base.JoinPath("admin/organizations", url.PathEscape(id.String()))
	if subject == "account" {
		admin = base.JoinPath("admin/accounts")
		admin.RawQuery = "search=" + id.String()
	}
	links := "[View " + subject + "](<" + admin.String() + ">)"
	if project != "" {
		filter := fmt.Sprintf(`jsonPayload.organization_id="%s"`, id)
		if subject == "account" {
			filter = fmt.Sprintf(`(jsonPayload.account_id="%[1]s" OR jsonPayload.target_account_id="%[1]s"`+
				` OR jsonPayload.admin_account_id="%[1]s" OR jsonPayload.attempted_account_id="%[1]s"`+
				` OR jsonPayload.support_admin_account_id="%[1]s")`, id)
		}
		query := fmt.Sprintf(`%s AND timestamp>="%s" AND timestamp<="%s"`,
			filter, at.Add(-lookback).UTC().Format(time.RFC3339), at.Add(5*time.Minute).UTC().Format(time.RFC3339))
		logs := "https://console.cloud.google.com/logs/query;query=" + url.PathEscape(query) + "?project=" + project
		links += " · [View logs](<" + logs + ">)"
	}
	return environment, links
}

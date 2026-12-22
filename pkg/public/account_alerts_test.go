package public

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/services"
	"github.com/superplanehq/superplane/test/support"
)

func TestAbuseAlertSurvivesFailedDelivery(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	rules, err := models.ParseAccountAbuseRules(`{"internalAttempts":1}`)
	require.NoError(t, err)
	now := time.Now()
	_, err = rules.Record(db, r.Account.ID, models.AbuseObservation{Internal: true}, now)
	require.NoError(t, err)
	messages := make(chan string, 2)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var payload struct {
			Content  string
			Mentions struct {
				Parse []string `json:"parse"`
			} `json:"allowed_mentions"`
		}
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if payload.Mentions.Parse == nil || len(payload.Mentions.Parse) > 0 {
			t.Error("account alerts must disable Discord mentions")
		}
		messages <- payload.Content
		if len(messages) == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer receiver.Close()
	client := services.NewDiscordWebhookClient(receiver.URL)
	require.Error(t, deliverAccountAlert(db, client, "https://staging.superplane.com", now.Add(time.Second)))
	require.NoError(t, deliverAccountAlert(db, client, "https://staging.superplane.com", now.Add(2*time.Minute)))
	require.Len(t, messages, 2)
	first := <-messages
	require.Contains(t, first, r.Account.ID.String())
	require.Contains(t, first, "internal network")
	require.Contains(t, first, "Staging")
	require.Contains(t, first, "Account suspended temporarily")
	require.Contains(t, first, r.Account.Email)
	require.Contains(t, first, r.Account.Name)
	require.Contains(t, first, "https://staging.superplane.com/admin/accounts?search="+r.Account.ID.String())
	require.Contains(t, first, "console.cloud.google.com/logs/query")
	require.Contains(t, first, "project=superplane-stg")
	require.NotContains(t, first, "superplane-production")
	require.Equal(t, first, <-messages)
	event, err := models.ClaimAbuseAlert(db, now.Add(time.Hour))
	require.NoError(t, err)
	require.Nil(t, event)
}

func TestAccountAlertProductionLinks(t *testing.T) {
	account := &models.Account{ID: uuid.New(), Name: "Ada`\n@everyone", Email: "ada@example.com"}
	event := &models.AccountAbuseEvent{AccountID: account.ID, Action: "administrator suspension", CreatedAt: time.Now()}
	alert := formatAccountAlert("https://app.superplane.com/", account, event)
	require.Contains(t, alert, "Production")
	require.Contains(t, alert, "https://app.superplane.com/admin/accounts?search="+account.ID.String())
	require.Contains(t, alert, "project=superplane-production")
	decoded, err := url.PathUnescape(alert)
	require.NoError(t, err)
	id := account.ID.String()
	_, filter, found := strings.Cut(decoded, ";query=(")
	require.True(t, found)
	fields, window, found := strings.Cut(filter, ") AND ")
	require.True(t, found)
	require.ElementsMatch(t, []string{
		`jsonPayload.account_id="` + id + `"`,
		`jsonPayload.target_account_id="` + id + `"`,
		`jsonPayload.admin_account_id="` + id + `"`,
		`jsonPayload.attempted_account_id="` + id + `"`,
		`jsonPayload.support_admin_account_id="` + id + `"`,
	}, strings.Split(fields, " OR "))
	require.Contains(t, window, `timestamp>="`+event.CreatedAt.Add(-5*time.Minute).UTC().Format(time.RFC3339)+`"`)
	require.Contains(t, window, `timestamp<="`+event.CreatedAt.Add(5*time.Minute).UTC().Format(time.RFC3339)+`"`)
	require.NotContains(t, alert, "\n@everyone")
	require.NotContains(t, formatAccountAlert("https://example.com", account, event), "console.cloud.google.com")
}

func TestHostedUsageNotification(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	now := time.Now().UTC()
	alert := models.HostedUsageAlert{OrganizationID: r.Organization.ID, ObservedAt: now,
		ModelCostMicros: 125300000, ModelTokens: 24500, RunnerSeconds: 900, RunningTasks: 2, NotifyAfter: &now}
	require.NoError(t, db.Create(&alert).Error)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var payload struct{ Content string }
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		for _, part := range []string{"Staging", r.Organization.Name, "AI charges recorded", "$125.30", "24500 tokens", "when tasks finish", "15 runner minutes",
			"2 running", "https://staging.superplane.com/admin/organizations/" + r.Organization.ID.String(), "No access change"} {
			if !strings.Contains(payload.Content, part) {
				t.Errorf("missing %q in alert %q", part, payload.Content)
			}
		}
		if strings.Contains(payload.Content, "target_account_id") || !strings.Contains(payload.Content, "jsonPayload.organization_id") {
			t.Error("usage links must filter on the organization only")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	client := services.NewDiscordWebhookClient(receiver.URL)
	require.NoError(t, deliverHostedUsageAlert(db, client, "https://staging.superplane.com", now.Add(time.Second)))
	pending, err := models.ClaimHostedUsageAlert(db, now.Add(time.Hour))
	require.NoError(t, err)
	require.Nil(t, pending)
}

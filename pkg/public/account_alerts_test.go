package public

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	event := &models.AccountAbuseEvent{AccountID: account.ID, Action: "throttle", CreatedAt: time.Now()}
	alert := formatAccountAlert("https://app.superplane.com/", account, event)
	require.Contains(t, alert, "Production")
	require.Contains(t, alert, "https://app.superplane.com/admin/accounts?search="+account.ID.String())
	require.Contains(t, alert, "project=superplane-production")
	require.Contains(t, alert, "jsonPayload.account_id")
	require.NotContains(t, alert, "\n@everyone")
	require.NotContains(t, formatAccountAlert("https://example.com", account, event), "console.cloud.google.com")
}

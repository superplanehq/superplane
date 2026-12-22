package public

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
		var payload struct{ Content string }
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Error(err)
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
	require.Error(t, deliverAccountAlert(db, client, now.Add(time.Second)))
	require.NoError(t, deliverAccountAlert(db, client, now.Add(2*time.Minute)))
	require.Len(t, messages, 2)
	first := <-messages
	require.Contains(t, first, r.Account.ID.String())
	require.Contains(t, first, "internal network")
	require.Contains(t, first, "blocked destinations 1")
	require.Equal(t, first, <-messages)
	event, err := models.ClaimAbuseAlert(db, now.Add(time.Hour))
	require.NoError(t, err)
	require.Nil(t, event)
}

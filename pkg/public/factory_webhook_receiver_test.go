package public

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	factorycomponent "github.com/superplanehq/superplane/pkg/components/factory"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	webhooktrigger "github.com/superplanehq/superplane/pkg/triggers/webhook"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func Test__HandleWebhook_FactoryWebhookAuthenticatesOnceForEveryListener(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	server, err := NewServer(
		r.Encryptor, r.Registry, jwt.NewSigner("test"), support.NewOIDCProvider(), "",
		"http://localhost", "http://localhost", "test", "/app/templates", r.AuthService, false, nil,
	)
	require.NoError(t, err)

	db := database.Conn()
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	webhookID := uuid.New()
	secret, encrypted, err := crypto.NewRandomKey(t.Context(), encryption.ForDB(db, r.Encryptor), webhookID.String())
	require.NoError(t, err)
	webhook := models.NewFactoryWebhook(webhookID, r.Organization.ID, factory.ID, "Jira",
		models.WebhookAuthenticationConfig{Authentication: models.WebhookAuthenticationBearer}, encrypted)
	require.NoError(t, webhook.Create(db))

	post := func(token string, body string) int {
		return execRequest(server, requestParams{
			method: "POST", path: "/webhooks/" + webhookID.String(), body: []byte(body), authToken: token,
		}).Code
	}
	assert.Equal(t, http.StatusAccepted, post(secret, `{"issue":"ENG-1"}`), "a webhook with no automation accepts the request")
	assert.Equal(t, http.StatusUnauthorized, post("wrong", `{"issue":"ENG-1"}`))
	assert.Equal(t, http.StatusBadRequest, post(secret, `not json`))

	canvasIDs := make([]uuid.UUID, 0, 2)
	for range 2 {
		canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
			NodeID: "webhook", Name: "Webhook", Type: models.NodeTypeTrigger,
			Ref:           datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: factorycomponent.OnWebhookTriggerName}}),
			Configuration: datatypes.NewJSONType(map[string]any{"webhook": webhookID.String()}),
		}}, nil)
		require.NoError(t, db.Model(&models.CanvasNode{}).
			Where("workflow_id = ? AND node_id = ?", canvas.ID, "webhook").
			Update("webhook_id", webhookID).Error)
		canvasIDs = append(canvasIDs, canvas.ID)
	}

	assert.Equal(t, http.StatusUnauthorized, post("wrong", `{"issue":"ENG-1"}`))
	for _, canvasID := range canvasIDs {
		support.VerifyCanvasNodeEventsCount(t, canvasID, "webhook", 0)
	}

	require.Equal(t, http.StatusOK, post(secret, `{"issue":"ENG-1"}`))
	for _, canvasID := range canvasIDs {
		support.VerifyCanvasNodeEventsCount(t, canvasID, "webhook", 1)
		var event models.CanvasEvent
		require.NoError(t, db.Where("workflow_id = ? AND node_id = ?", canvasID, "webhook").First(&event).Error)
		payload := event.Data.Data().(map[string]any)["data"].(map[string]any)
		assert.Equal(t, map[string]any{"issue": "ENG-1"}, payload["body"])
		headers := payload["headers"].(map[string]any)
		assert.NotContains(t, headers["Authorization"], "Bearer "+secret, "the token must not be stored in the event")
	}
}

func Test__HandleWebhook_MasksSignaturesInStoredEvents(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	server, err := NewServer(
		r.Encryptor, r.Registry, jwt.NewSigner("test"), support.NewOIDCProvider(), "",
		"http://localhost", "http://localhost", "test", "/app/templates", r.AuthService, false, nil,
	)
	require.NoError(t, err)

	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	const body = `{"issue":"ENG-1"}`
	const customHeader = "x-test-signature"
	for _, tc := range []struct {
		name         string
		trigger      string
		header       string
		repeatHeader bool
	}{
		{name: "classic default", trigger: "webhook"},
		{name: "classic custom", trigger: "webhook", header: customHeader},
		{name: "workspace default", trigger: factorycomponent.OnWebhookTriggerName},
		{name: "workspace custom with repeated header", trigger: factorycomponent.OnWebhookTriggerName, header: customHeader, repeatHeader: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			webhookID := uuid.New()
			secret, encrypted, err := crypto.NewRandomKey(t.Context(), encryption.ForDB(db, r.Encryptor), webhookID.String())
			require.NoError(t, err)
			webhook := models.Webhook{ID: webhookID, State: models.WebhookStateReady, Secret: encrypted}
			config := map[string]any{
				"authentication":  models.WebhookAuthenticationSignature,
				"signatureHeader": tc.header,
			}
			if tc.trigger == factorycomponent.OnWebhookTriggerName {
				webhook = models.NewFactoryWebhook(webhookID, r.Organization.ID, factory.ID, tc.name,
					models.WebhookAuthenticationConfig{Authentication: models.WebhookAuthenticationSignature, HeaderName: tc.header}, encrypted)
				config = map[string]any{"webhook": webhookID.String()}
			}
			require.NoError(t, webhook.Create(db))

			canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
				NodeID: "webhook", Name: "Webhook", Type: models.NodeTypeTrigger,
				Ref:           datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: tc.trigger}}),
				Configuration: datatypes.NewJSONType(config),
			}}, nil)
			require.NoError(t, db.Model(&models.CanvasNode{}).
				Where("workflow_id = ? AND node_id = ?", canvas.ID, "webhook").
				Update("webhook_id", webhookID).Error)

			header := tc.header
			if header == "" {
				header = webhooktrigger.DefaultSignatureHeader
			}
			post := func(signature string) int {
				req := httptest.NewRequest(http.MethodPost, "/webhooks/"+webhookID.String(), strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Add(header, "sha256="+signature)
				if tc.repeatHeader {
					req.Header.Add(header, "sha256="+signature)
				}
				res := httptest.NewRecorder()
				server.Router.ServeHTTP(res, req)
				return res.Code
			}

			require.Equal(t, http.StatusForbidden, post(crypto.Sign([]byte(secret), []byte(`{"issue":"ENG-2"}`))))
			support.VerifyCanvasNodeEventsCount(t, canvas.ID, "webhook", 0)

			require.Equal(t, http.StatusOK, post(crypto.Sign([]byte(secret), []byte(body))))
			var events []models.CanvasEvent
			require.NoError(t, db.Where("workflow_id = ? AND node_id = ?", canvas.ID, "webhook").Find(&events).Error)
			require.Len(t, events, 1)
			payload := events[0].Data.Data().(map[string]any)["data"].(map[string]any)
			assert.Equal(t, map[string]any{"issue": "ENG-1"}, payload["body"])
			headers := payload["headers"].(map[string]any)
			assert.Equal(t, []any{"application/json"}, headers["Content-Type"])
			values, ok := headers[http.CanonicalHeaderKey(header)].([]any)
			require.True(t, ok, "stored signature header must be a list")
			assert.True(t, len(values) == 1 && values[0] == "********", "stored signature header must contain only one mask")
		})
	}
}

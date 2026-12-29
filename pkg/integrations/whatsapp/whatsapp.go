package whatsapp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
)

const (
	setupInstructions = `
## Setup

1. **Create a Meta app**:
   - In the [Meta for Developers dashboard](https://developers.facebook.com/apps/), create an app and add the **WhatsApp** product.
   - In **WhatsApp → API Setup**, connect your WhatsApp Business phone number and copy the **Phone Number ID**.

2. **Create an access token**:
   - In **Business Settings → Users → System users**, create a system user with your WhatsApp Business account assigned.
   - Generate a token with the **whatsapp_business_messaging** permission and copy it.

3. **Configure the webhook**:
   - In **WhatsApp → Configuration**, set the callback URL to the webhook URL shown after you save this integration.
   - Set the **Verify Token** to the value you enter below, and subscribe to the **messages** webhook field.

4. **Add the app secret**:
   - Copy the app secret from **App Settings → Basic**. SuperPlane uses it to verify the signature of every webhook request.
`
	webhookInstructionsTemplate = `
## Finish WhatsApp Webhook Setup

1. Open **WhatsApp → Configuration** in the Meta app dashboard.
2. Set **Callback URL** to:
` + "`%s`" + `
3. Set **Verify Token** to the value you configured in SuperPlane.
4. Click **Verify and save**, then subscribe to the **messages** webhook field.

Incoming messages now trigger workflows that use the **Message Received** trigger.
`
	signatureHeader = "X-Hub-Signature-256"
)

func init() {
	registry.RegisterIntegration("whatsapp", &WhatsApp{})
}

// WhatsApp implements the WhatsApp Business integration.
type WhatsApp struct{}

// Metadata stores details of the connected WhatsApp Business phone number.
type Metadata struct {
	DisplayPhoneNumber string `json:"displayPhoneNumber,omitempty" mapstructure:"displayPhoneNumber,omitempty"`
	VerifiedName       string `json:"verifiedName,omitempty" mapstructure:"verifiedName,omitempty"`
}

func (w *WhatsApp) Name() string {
	return "whatsapp"
}

func (w *WhatsApp) Label() string {
	return "WhatsApp Business"
}

func (w *WhatsApp) Icon() string {
	return "whatsapp"
}

func (w *WhatsApp) Description() string {
	return "Send and receive WhatsApp Business messages"
}

func (w *WhatsApp) Instructions() string {
	return setupInstructions
}

func (w *WhatsApp) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:        "phoneNumberId",
			Label:       "Phone Number ID",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Description: "The WhatsApp Business phone number ID from WhatsApp → API Setup",
		},
		{
			Name:        "accessToken",
			Label:       "Access Token",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Sensitive:   true,
			Description: "Meta access token with the whatsapp_business_messaging permission",
		},
		{
			Name:        "webhookVerifyToken",
			Label:       "Webhook Verify Token",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Sensitive:   true,
			Description: "Verify token that you enter in the WhatsApp webhook configuration",
		},
		{
			Name:        "appSecret",
			Label:       "App Secret",
			Type:        configuration.FieldTypeString,
			Required:    false,
			Sensitive:   true,
			Description: "Meta app secret used to verify the X-Hub-Signature-256 webhook signature",
		},
	}
}

func (w *WhatsApp) Actions() []core.Action {
	return []core.Action{
		&SendMessage{},
	}
}

func (w *WhatsApp) Triggers() []core.Trigger {
	return []core.Trigger{
		&OnMessageReceived{},
	}
}

func (w *WhatsApp) Sync(ctx core.SyncContext) error {
	config := Configuration{}
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	config.PhoneNumberID = strings.TrimSpace(config.PhoneNumberID)
	config.AccessToken = strings.TrimSpace(config.AccessToken)
	config.WebhookVerifyToken = strings.TrimSpace(config.WebhookVerifyToken)

	if config.PhoneNumberID == "" {
		return errors.New("phoneNumberId is required")
	}
	if config.AccessToken == "" {
		return errors.New("accessToken is required")
	}
	if config.WebhookVerifyToken == "" {
		return errors.New("webhookVerifyToken is required")
	}

	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return err
	}

	phoneNumber, err := client.GetPhoneNumber()
	if err != nil {
		return fmt.Errorf("failed to verify WhatsApp credentials: %w", err)
	}

	ctx.Integration.SetMetadata(Metadata{
		DisplayPhoneNumber: phoneNumber.DisplayPhoneNumber,
		VerifiedName:       phoneNumber.VerifiedName,
	})

	if ctx.WebhooksBaseURL != "" {
		webhookURL := fmt.Sprintf(
			"%s/api/v1/integrations/%s/messages",
			strings.TrimSuffix(ctx.WebhooksBaseURL, "/"),
			ctx.Integration.ID(),
		)
		ctx.Integration.NewBrowserAction(core.BrowserAction{
			OpenInNewTab: true,
			Description:  fmt.Sprintf(webhookInstructionsTemplate, webhookURL),
			URL:          "https://developers.facebook.com/apps/",
			Method:       http.MethodGet,
		})
	}

	ctx.Integration.Ready()
	return nil
}

func (w *WhatsApp) Cleanup(ctx core.IntegrationCleanupContext) error {
	return nil
}

func (w *WhatsApp) HandleRequest(ctx core.HTTPRequestContext) {
	switch ctx.Request.Method {
	case http.MethodGet:
		w.handleVerification(ctx)
	case http.MethodPost:
		w.handleEvent(ctx)
	default:
		ctx.Response.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (w *WhatsApp) handleVerification(ctx core.HTTPRequestContext) {
	query := ctx.Request.URL.Query()
	if query.Get("hub.mode") != "subscribe" {
		ctx.Logger.Errorf("invalid webhook verification mode: %q", query.Get("hub.mode"))
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}

	verifyToken, err := ctx.Integration.GetConfig("webhookVerifyToken")
	if err != nil || strings.TrimSpace(string(verifyToken)) == "" {
		ctx.Logger.Errorf("webhook verify token is not configured")
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return
	}

	receivedToken := query.Get("hub.verify_token")
	if !hmac.Equal([]byte(receivedToken), []byte(strings.TrimSpace(string(verifyToken)))) {
		ctx.Logger.Errorf("webhook verification token mismatch")
		ctx.Response.WriteHeader(http.StatusForbidden)
		return
	}

	challenge := query.Get("hub.challenge")
	if challenge == "" {
		ctx.Logger.Errorf("missing hub.challenge in webhook verification")
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}

	ctx.Response.WriteHeader(http.StatusOK)
	if _, err := ctx.Response.Write([]byte(challenge)); err != nil {
		ctx.Logger.Errorf("error writing webhook challenge: %v", err)
	}
}

func (w *WhatsApp) handleEvent(ctx core.HTTPRequestContext) {
	body, err := io.ReadAll(http.MaxBytesReader(ctx.Response, ctx.Request.Body, config.MaxWebhookPayloadSize))
	if err != nil {
		ctx.Logger.Errorf("error reading request body: %v", err)
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			ctx.Response.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}

	appSecret := ""
	if value, err := ctx.Integration.GetConfig("appSecret"); err == nil {
		appSecret = strings.TrimSpace(string(value))
	}

	if appSecret != "" {
		if err := verifySignature(ctx.Request.Header.Get(signatureHeader), body, []byte(appSecret)); err != nil {
			ctx.Logger.Errorf("webhook signature verification failed: %v", err)
			ctx.Response.WriteHeader(http.StatusForbidden)
			return
		}
	}

	payload := WebhookPayload{}
	if err := json.Unmarshal(body, &payload); err != nil {
		ctx.Logger.Errorf("error parsing webhook payload: %v", err)
		ctx.Response.WriteHeader(http.StatusBadRequest)
		return
	}

	if payload.Object != "" && payload.Object != "whatsapp_business_account" {
		ctx.Logger.Infof("ignoring webhook object: %s", payload.Object)
		ctx.Response.WriteHeader(http.StatusOK)
		return
	}

	phoneNumberID := ""
	if value, err := ctx.Integration.GetConfig("phoneNumberId"); err == nil {
		phoneNumberID = strings.TrimSpace(string(value))
	}

	events := extractMessageEvents(payload, phoneNumberID)
	if len(events) == 0 {
		ctx.Response.WriteHeader(http.StatusOK)
		return
	}

	subscriptions, err := ctx.Integration.ListSubscriptions()
	if err != nil {
		ctx.Logger.Errorf("error listing subscriptions: %v", err)
		ctx.Response.WriteHeader(http.StatusInternalServerError)
		return
	}

	for _, event := range events {
		for _, subscription := range subscriptions {
			if err := subscription.SendMessage(event); err != nil {
				ctx.Logger.Errorf("error sending message to subscription: %v", err)
			}
		}
	}

	ctx.Response.WriteHeader(http.StatusOK)
}

func (w *WhatsApp) ListResources(resourceType string, ctx core.ListResourcesContext) ([]core.IntegrationResource, error) {
	return []core.IntegrationResource{}, nil
}

func (w *WhatsApp) Hooks() []core.Hook {
	return []core.Hook{}
}

func (w *WhatsApp) HandleHook(ctx core.IntegrationHookContext) error {
	return nil
}

// Configuration holds the integration connection settings.
type Configuration struct {
	PhoneNumberID      string `json:"phoneNumberId" mapstructure:"phoneNumberId"`
	AccessToken        string `json:"accessToken" mapstructure:"accessToken"`
	WebhookVerifyToken string `json:"webhookVerifyToken" mapstructure:"webhookVerifyToken"`
	AppSecret          string `json:"appSecret" mapstructure:"appSecret"`
}

func verifySignature(signature string, body, secret []byte) error {
	if signature == "" {
		return errors.New("missing signature")
	}

	if !strings.HasPrefix(signature, "sha256=") {
		return errors.New("invalid signature format")
	}

	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	expected := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return errors.New("signature mismatch")
	}

	return nil
}

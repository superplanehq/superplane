package teams

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/mitchellh/mapstructure"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__Teams__Sync(t *testing.T) {
	s := &Teams{}

	t.Run("metadata already set and installed -> ready", func(t *testing.T) {
		integrationCtx := &contexts.IntegrationContext{
			Metadata: Metadata{AppID: "test-app-id", Installed: true},
			Configuration: map[string]any{
				"appId":       "test-app-id",
				"appPassword": "test-password",
			},
		}

		err := s.Sync(core.SyncContext{Integration: integrationCtx})

		require.NoError(t, err)
		assert.Equal(t, "ready", integrationCtx.State)
	})

	t.Run("no credentials -> browser action", func(t *testing.T) {
		integrationCtx := &contexts.IntegrationContext{}

		err := s.Sync(core.SyncContext{Integration: integrationCtx})

		require.NoError(t, err)
		require.NotNil(t, integrationCtx.BrowserAction)
		assert.Contains(t, integrationCtx.BrowserAction.URL, "portal.azure.com")
	})

	t.Run("valid credentials offer the manifest and confirmation makes Teams ready", func(t *testing.T) {
		withDefaultTransport(t, func(req *http.Request) (*http.Response, error) {
			assert.Contains(t, req.URL.String(), "oauth2/v2.0/token")
			return jsonResponse(http.StatusOK, `{
				"access_token": "test-token",
				"token_type": "Bearer",
				"expires_in": 3600
			}`), nil
		})

		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"appId":       "test-app-id",
				"appPassword": "test-password",
			},
		}

		ctx := core.SyncContext{Integration: integrationCtx, Configuration: integrationCtx.Configuration}
		err := s.Sync(ctx)

		require.NoError(t, err)

		// Not ready yet — user hasn't installed the Teams app (installed=false)
		assert.NotEqual(t, "ready", integrationCtx.State)

		// A BrowserAction with the manifest ZIP download should be set
		require.NotNil(t, integrationCtx.BrowserAction)
		assert.Contains(t, integrationCtx.BrowserAction.URL, "data:application/zip;base64,")
		assert.Contains(t, integrationCtx.BrowserAction.Description, "Finish Azure Setup")
		assert.Contains(t, integrationCtx.BrowserAction.Description, "webhook URL")

		metadata, ok := integrationCtx.Metadata.(Metadata)
		require.True(t, ok)
		assert.Equal(t, "test-app-id", metadata.AppID)
		assert.False(t, metadata.Installed)

		integrationCtx.Configuration["installed"] = "true"
		require.NoError(t, s.Sync(ctx))
		assert.Equal(t, "ready", integrationCtx.State)
		require.NotNil(t, integrationCtx.BrowserAction, "ready installations can still download the manifest")
	})

	t.Run("invalid credentials -> error", func(t *testing.T) {
		withDefaultTransport(t, func(req *http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusUnauthorized, `{"error": "invalid_client"}`), nil
		})

		integrationCtx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"appId":       "bad-app-id",
				"appPassword": "bad-password",
			},
		}

		err := s.Sync(core.SyncContext{Integration: integrationCtx})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to verify credentials")
	})
}

func Test__Teams__HandleRequest__RejectsMalformedAuthorizationWithoutReadingBody(t *testing.T) {
	withDefaultTransport(t, func(req *http.Request) (*http.Response, error) {
		return nil, fmt.Errorf("unexpected HTTP request: %s", req.URL)
	})

	for _, tc := range []struct {
		name string
		auth string
	}{
		{name: "missing header"},
		{name: "wrong scheme", auth: "Basic dGVzdDp0ZXN0"},
		{name: "empty credential", auth: "Bearer "},
		{name: "credential with spaces", auth: "Bearer token extra"},
		{name: "credential with a tab", auth: "Bearer token\textra"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := &countingReader{Reader: strings.NewReader(`{"type":"message","text":"hello"}`)}
			req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/test/messages", body)
			if tc.auth != "" {
				req.Header.Set("Authorization", tc.auth)
			}
			resp := httptest.NewRecorder()
			(&Teams{}).HandleRequest(core.HTTPRequestContext{
				Logger:      logrus.NewEntry(logrus.New()),
				Request:     req,
				Response:    resp,
				Integration: &contexts.IntegrationContext{Metadata: Metadata{AppID: "test-app-id"}},
			})

			assert.Equal(t, http.StatusUnauthorized, resp.Code)
			assert.Zero(t, body.reads)
		})
	}
}

func Test__Teams__HandleRequest__ActivitySize(t *testing.T) {
	const appID = "test-app-id"
	const message = `{"type":"message","id":"test-message","text":"hello"}`
	const keysURL = "https://bot-framework.test/keys"

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.RegisteredClaims{
		Issuer:    "https://api.botframework.com",
		Audience:  jwt.ClaimStrings{appID},
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	})
	token.Header["kid"] = "test-key"
	signedToken, err := token.SignedString(key)
	require.NoError(t, err)

	keys, err := json.Marshal(JWKS{Keys: []JWK{{
		KID: "test-key",
		Kty: "RSA",
		N:   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}})
	require.NoError(t, err)

	lookups := 0
	withDefaultTransport(t, func(req *http.Request) (*http.Response, error) {
		lookups++
		switch req.URL.String() {
		case botFrameworkOpenIDURL:
			return jsonResponse(http.StatusOK, `{"jwks_uri":"`+keysURL+`"}`), nil
		case keysURL:
			return jsonResponse(http.StatusOK, string(keys)), nil
		default:
			return nil, fmt.Errorf("unexpected HTTP request: %s", req.URL)
		}
	})

	deliver := func(req *http.Request) (int, []any) {
		subscription := &recordingSubscription{}
		req.Header.Set("Authorization", "Bearer "+signedToken)
		resp := httptest.NewRecorder()
		(&Teams{}).HandleRequest(core.HTTPRequestContext{
			Logger:   logrus.NewEntry(logrus.New()),
			Request:  req,
			Response: resp,
			Integration: &activityIntegration{
				IntegrationContext: contexts.IntegrationContext{Metadata: Metadata{AppID: appID}},
				subscription:       subscription,
			},
		})
		return resp.Code, subscription.messages
	}

	t.Run("oversized activity with unknown content length is rejected before dispatch", func(t *testing.T) {
		// Pad valid JSON so the same activity would dispatch without the limit.
		body := &countingReader{Reader: strings.NewReader(message + strings.Repeat(" ", config.MaxWebhookPayloadSize))}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/test/messages", body)
		require.EqualValues(t, -1, req.ContentLength)
		status, messages := deliver(req)

		assert.Equal(t, http.StatusRequestEntityTooLarge, status)
		assert.LessOrEqual(t, body.bytesRead, config.MaxWebhookPayloadSize+1)
		assert.Empty(t, messages)
		assert.Zero(t, lookups)
	})

	t.Run("small authenticated activity reaches the subscription", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/test/messages", strings.NewReader(message))
		status, messages := deliver(req)

		assert.Equal(t, http.StatusOK, status)
		require.Len(t, messages, 1)
		event, ok := messages[0].(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "test-message", event["id"])
		assert.Equal(t, "hello", event["text"])
	})
}

type countingReader struct {
	io.Reader
	reads     int
	bytesRead int
}

func (r *countingReader) Read(p []byte) (int, error) {
	r.reads++
	n, err := r.Reader.Read(p)
	r.bytesRead += n
	return n, err
}

type activityIntegration struct {
	contexts.IntegrationContext
	subscription *recordingSubscription
}

func (c *activityIntegration) ListSubscriptions() ([]core.IntegrationSubscriptionContext, error) {
	return []core.IntegrationSubscriptionContext{c.subscription}, nil
}

type recordingSubscription struct {
	messages []any
}

func (s *recordingSubscription) Configuration() any {
	return SubscriptionConfiguration{EventTypes: []string{"message"}}
}

func (s *recordingSubscription) SendMessage(message any) error {
	s.messages = append(s.messages, message)
	return nil
}

func Test__Teams__HasBotMention(t *testing.T) {
	t.Run("bot mentioned -> true", func(t *testing.T) {
		activity := Activity{
			Recipient: ChannelAccount{ID: "28:bot-id"},
			Entities: []Entity{
				{
					Type:      "mention",
					Mentioned: &ChannelAccount{ID: "28:bot-id"},
				},
			},
		}

		assert.True(t, hasBotMention(activity))
	})

	t.Run("other user mentioned -> false", func(t *testing.T) {
		activity := Activity{
			Recipient: ChannelAccount{ID: "28:bot-id"},
			Entities: []Entity{
				{
					Type:      "mention",
					Mentioned: &ChannelAccount{ID: "29:other-user"},
				},
			},
		}

		assert.False(t, hasBotMention(activity))
	})

	t.Run("no mentions -> false", func(t *testing.T) {
		activity := Activity{
			Recipient: ChannelAccount{ID: "28:bot-id"},
			Entities:  []Entity{},
		}

		assert.False(t, hasBotMention(activity))
	})
}

func Test__Teams__SubscriptionApplies(t *testing.T) {
	t.Run("mention subscription matches mention event", func(t *testing.T) {
		config := SubscriptionConfiguration{EventTypes: []string{"mention"}}
		configMap := map[string]any{}
		b, _ := json.Marshal(config)
		_ = json.Unmarshal(b, &configMap)

		assert.True(t, containsEventType(configMap, "mention"))
		assert.False(t, containsEventType(configMap, "message"))
	})

	t.Run("message subscription matches message event", func(t *testing.T) {
		config := SubscriptionConfiguration{EventTypes: []string{"message"}}
		configMap := map[string]any{}
		b, _ := json.Marshal(config)
		_ = json.Unmarshal(b, &configMap)

		assert.True(t, containsEventType(configMap, "message"))
		assert.False(t, containsEventType(configMap, "mention"))
	})
}

// containsEventType is a test helper to check subscription config.
func containsEventType(configMap map[string]any, eventType string) bool {
	c := SubscriptionConfiguration{}
	if err := mapstructure.Decode(configMap, &c); err != nil {
		return false
	}

	for _, t := range c.EventTypes {
		if t == eventType {
			return true
		}
	}

	return false
}

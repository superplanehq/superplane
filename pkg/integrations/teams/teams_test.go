package teams

import (
	"bytes"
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
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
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

func Test__Teams__HandleRequest__MessageActivity(t *testing.T) {
	const appID = "test-app-id"
	const activityID = "test-message"
	const conversationID = "19:test-channel"
	const messageText = "private-message-marker"
	const senderName = "private-sender-name-marker"
	const senderID = "private-sender-id-marker"
	const message = `{
		"type":"message",
		"id":"` + activityID + `",
		"conversation":{"id":"` + conversationID + `"},
		"from":{"id":"` + senderID + `","name":"` + senderName + `"},
		"text":"` + messageText + `"
	}`
	key := newTeamsSigningKey(t)
	signedToken := signTeamsJWT(t, jwt.SigningMethodRS256, key, "https://api.botframework.com", appID, "test-key")
	source := useTeamsKeySource(t, time.Now, teamsJWKS(t, "test-key", key))

	deliver := func(req *http.Request, subscription *recordingSubscription) (int, string) {
		var logs bytes.Buffer
		logger := logrus.New()
		logger.SetOutput(&logs)
		req.Header.Set("Authorization", "Bearer "+signedToken)
		resp := httptest.NewRecorder()
		(&Teams{}).HandleRequest(core.HTTPRequestContext{
			Logger:   logrus.NewEntry(logger),
			Request:  req,
			Response: resp,
			Integration: &activityIntegration{
				IntegrationContext: contexts.IntegrationContext{Metadata: Metadata{AppID: appID}},
				subscription:       subscription,
			},
		})
		return resp.Code, logs.String()
	}

	t.Run("oversized activity with unknown content length is rejected before dispatch", func(t *testing.T) {
		// Pad valid JSON so the same activity would dispatch without the limit.
		body := &countingReader{Reader: strings.NewReader(message + strings.Repeat(" ", config.MaxWebhookPayloadSize))}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/test/messages", body)
		require.EqualValues(t, -1, req.ContentLength)
		subscription := &recordingSubscription{}
		status, _ := deliver(req, subscription)

		assert.Equal(t, http.StatusRequestEntityTooLarge, status)
		assert.LessOrEqual(t, body.bytesRead, config.MaxWebhookPayloadSize+1)
		assert.Empty(t, subscription.messages)
		source.requireCalls(t, 0)
	})

	for _, tc := range []struct {
		name         string
		subscription *recordingSubscription
	}{
		{name: "receipt log excludes message content without a subscription"},
		{name: "receipt log excludes message content and the workflow receives it", subscription: &recordingSubscription{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/test/messages", strings.NewReader(message))
			status, logs := deliver(req, tc.subscription)

			require.Equal(t, http.StatusOK, status)
			assert.Contains(t, logs, activityID)
			assert.Contains(t, logs, conversationID)
			assert.NotContains(t, logs, messageText)
			assert.NotContains(t, logs, senderName)
			assert.NotContains(t, logs, senderID)

			if tc.subscription == nil {
				return
			}

			require.Len(t, tc.subscription.messages, 1)
			events := &contexts.EventContext{}
			err := (&OnMessage{}).OnIntegrationMessage(core.IntegrationMessageContext{
				Configuration: map[string]any{"channel": conversationID},
				Message:       tc.subscription.messages[0],
				Logger:        logrus.NewEntry(logrus.New()),
				Events:        events,
			})
			require.NoError(t, err)
			require.Len(t, events.Payloads, 1)
			assert.Equal(t, "teams.channel.message", events.Payloads[0].Type)
			event, ok := events.Payloads[0].Data.(map[string]any)
			require.True(t, ok)
			assert.Equal(t, activityID, event["id"])
			assert.Equal(t, messageText, event["text"])
			from, ok := event["from"].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, senderName, from["name"])
		})
	}
}

func Test__Teams__HandleRequest__MalformedJWTDoesNotFetchKeys(t *testing.T) {
	const appID = "test-app-id"
	const issuer = "https://api.botframework.com"
	key := newTeamsSigningKey(t)
	signed := signTeamsJWT(t, jwt.SigningMethodRS256, key, issuer, appID, "test-key")
	unsigned := signed[:strings.LastIndexByte(signed, '.')]
	for _, tc := range []struct {
		name  string
		token string
	}{
		{name: "malformed token", token: "malformed"},
		{name: "bad signature encoding", token: unsigned + ".!"},
		{name: "empty signature", token: unsigned + "."},
		{name: "unsupported algorithm", token: signTeamsJWT(t, jwt.SigningMethodHS256, []byte("test-key"), issuer, appID, "test-key")},
		{name: "missing key ID", token: signTeamsJWT(t, jwt.SigningMethodRS256, key, issuer, appID, nil)},
		{name: "empty key ID", token: signTeamsJWT(t, jwt.SigningMethodRS256, key, issuer, appID, "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := useTeamsKeySource(t, time.Now, teamsJWKS(t, "test-key", key))
			assert.Equal(t, http.StatusUnauthorized, deliverTeamsJWT(appID, tc.token))
			source.requireCalls(t, 0)
		})
	}
}

func Test__Teams__HandleRequest__SharesKeysButChecksEachAudience(t *testing.T) {
	const issuer = "https://api.botframework.com"
	const kid = "test-key"
	key := newTeamsSigningKey(t)
	now := time.Now()
	source := useTeamsKeySource(t, func() time.Time { return now }, teamsJWKS(t, kid, key))
	first := signTeamsJWT(t, jwt.SigningMethodRS256, key, issuer, "first-app", kid)
	second := signTeamsJWT(t, jwt.SigningMethodRS256, key, issuer, "second-app", kid)
	badIssuer := signTeamsJWT(t, jwt.SigningMethodRS256, key, "https://wrong-issuer.test", "first-app", kid)
	badSignature := signTeamsJWT(t, jwt.SigningMethodRS256, newTeamsSigningKey(t), issuer, "first-app", kid)

	require.Equal(t, http.StatusOK, deliverTeamsJWT("first-app", first))
	now = now.Add(time.Minute) // A cooldown must not hide a refresh on an invalid signature.
	assert.Equal(t, http.StatusOK, deliverTeamsJWT("second-app", second))
	assert.Equal(t, http.StatusUnauthorized, deliverTeamsJWT("second-app", first))
	assert.Equal(t, http.StatusUnauthorized, deliverTeamsJWT("first-app", badIssuer))
	assert.Equal(t, http.StatusUnauthorized, deliverTeamsJWT("first-app", badSignature))
	source.requireCalls(t, 1)
}

func Test__Teams__HandleRequest__CoalescesRefreshForDistinctKeyIDs(t *testing.T) {
	const appID = "test-app-id"
	const issuer = "https://api.botframework.com"
	oldKey := newTeamsSigningKey(t)
	newKey := newTeamsSigningKey(t)

	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		source := useTeamsKeySource(t, func() time.Time { return now }, teamsJWKS(t, "old", oldKey))
		oldToken := signTeamsJWT(t, jwt.SigningMethodRS256, oldKey, issuer, appID, "old")
		rotated := signTeamsJWT(t, jwt.SigningMethodRS256, newKey, issuer, appID, "rotated")
		missing := signTeamsJWT(t, jwt.SigningMethodRS256, newKey, issuer, appID, "missing")
		require.Equal(t, http.StatusOK, deliverTeamsJWT(appID, oldToken))
		assert.Equal(t, http.StatusUnauthorized, deliverTeamsJWT(appID, rotated))
		source.requireCalls(t, 1)
		now = now.Add(time.Minute)

		release := make(chan struct{})
		releaseKeys := sync.OnceFunc(func() { close(release) })
		defer releaseKeys()
		source.beforeKeys = func(req *http.Request) {
			select {
			case <-req.Context().Done():
			case <-release:
			}
		}
		source.keys = teamsJWKS(t, "rotated", newKey)

		missingResult := make(chan int, 1)
		go func() { missingResult <- deliverTeamsJWT(appID, missing) }()
		synctest.Wait()
		source.requireCalls(t, 2)
		rotatedResult := make(chan int, 1)
		go func() { rotatedResult <- deliverTeamsJWT(appID, rotated) }()
		knownResult := make(chan int, 1)
		go func() { knownResult <- deliverTeamsJWT(appID, oldToken) }()
		synctest.Wait()
		require.Len(t, knownResult, 1, "a known key must not wait for the refresh")
		assert.Equal(t, http.StatusOK, <-knownResult)
		assert.Empty(t, rotatedResult, "the rotated key must wait for the refresh")
		source.requireCalls(t, 2)

		// A long refresh must start the cooldown at completion, not at the first miss.
		now = now.Add(time.Minute)
		releaseKeys()
		assert.Equal(t, http.StatusUnauthorized, <-missingResult)
		assert.Equal(t, http.StatusOK, <-rotatedResult)
		assert.Equal(t, http.StatusUnauthorized, deliverTeamsJWT(appID, missing))
		assert.Equal(t, http.StatusUnauthorized, deliverTeamsJWT(appID, oldToken))
		source.requireCalls(t, 2)
	})
}

func Test__Teams__HandleRequest__FailedRefreshPreservesKeysUntilExpiry(t *testing.T) {
	const appID = "test-app-id"
	const issuer = "https://api.botframework.com"
	oldKey := newTeamsSigningKey(t)
	newKey := newTeamsSigningKey(t)
	oldToken := signTeamsJWT(t, jwt.SigningMethodRS256, oldKey, issuer, appID, "old")
	rotated := signTeamsJWT(t, jwt.SigningMethodRS256, newKey, issuer, appID, "rotated")
	rotatedKeys := teamsJWKS(t, "rotated", newKey)

	for _, tc := range []struct {
		name   string
		status int
		keys   string
	}{
		{name: "HTTP error with a valid body", status: http.StatusServiceUnavailable, keys: rotatedKeys},
		{name: "invalid JSON", status: http.StatusOK, keys: rotatedKeys + "!"},
		{name: "no usable keys", status: http.StatusOK, keys: `{"keys":[{"kid":"rotated","kty":"RSA","n":"","e":"AQAB"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			now := start
			source := useTeamsKeySource(t, func() time.Time { return now }, teamsJWKS(t, "old", oldKey))
			require.Equal(t, http.StatusOK, deliverTeamsJWT(appID, oldToken))
			now = start.Add(24*time.Hour - time.Second)
			source.status, source.keys = tc.status, tc.keys
			assert.Equal(t, http.StatusUnauthorized, deliverTeamsJWT(appID, rotated))
			assert.Equal(t, http.StatusUnauthorized, deliverTeamsJWT(appID, rotated))
			assert.Equal(t, http.StatusOK, deliverTeamsJWT(appID, oldToken))
			source.requireCalls(t, 2)

			now = start.Add(24 * time.Hour)
			assert.Equal(t, http.StatusUnauthorized, deliverTeamsJWT(appID, oldToken))
			source.requireCalls(t, 2)
			now = now.Add(time.Minute)
			assert.Equal(t, http.StatusUnauthorized, deliverTeamsJWT(appID, oldToken))
			source.requireCalls(t, 3)

			now = now.Add(time.Minute)
			source.status, source.keys = http.StatusOK, rotatedKeys
			assert.Equal(t, http.StatusOK, deliverTeamsJWT(appID, rotated))
			source.requireCalls(t, 4)
		})
	}
}

func newTeamsSigningKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return key
}

func signTeamsJWT(t *testing.T, method jwt.SigningMethod, key any, issuer, appID string, kid any) string {
	t.Helper()
	token := jwt.NewWithClaims(method, jwt.RegisteredClaims{
		Issuer:    issuer,
		Audience:  jwt.ClaimStrings{appID},
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	})
	if kid != nil {
		token.Header["kid"] = kid
	}
	signed, err := token.SignedString(key)
	require.NoError(t, err)
	return signed
}

func teamsJWKS(t *testing.T, kid string, key *rsa.PrivateKey) string {
	t.Helper()
	keys, err := json.Marshal(JWKS{Keys: []JWK{{
		KID: kid,
		Kty: "RSA",
		N:   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}})
	require.NoError(t, err)
	return string(keys)
}

type teamsKeySource struct {
	keys           string
	status         int
	beforeKeys     func(*http.Request)
	discoveryCalls atomic.Int32
	keyCalls       atomic.Int32
}

func useTeamsKeySource(t *testing.T, now func() time.Time, keys string) *teamsKeySource {
	t.Helper()
	source := &teamsKeySource{keys: keys, status: http.StatusOK}
	original := botFrameworkSigningKeys
	botFrameworkSigningKeys = &signingKeyCache{
		httpClient: &http.Client{Transport: roundTripFunc(source.roundTrip), Timeout: 10 * time.Second},
		now:        now,
	}
	t.Cleanup(func() { botFrameworkSigningKeys = original })
	return source
}

func (s *teamsKeySource) roundTrip(req *http.Request) (*http.Response, error) {
	const keysURL = "https://bot-framework.test/keys"
	switch req.URL.String() {
	case botFrameworkOpenIDURL:
		s.discoveryCalls.Add(1)
		return jsonResponse(http.StatusOK, `{"jwks_uri":"`+keysURL+`"}`), nil
	case keysURL:
		s.keyCalls.Add(1)
		if s.beforeKeys != nil {
			s.beforeKeys(req)
		}
		return jsonResponse(s.status, s.keys), nil
	default:
		return nil, fmt.Errorf("unexpected HTTP request: %s", req.URL)
	}
}

func (s *teamsKeySource) requireCalls(t *testing.T, want int) {
	t.Helper()
	require.EqualValues(t, want, s.discoveryCalls.Load(), "discovery requests")
	require.EqualValues(t, want, s.keyCalls.Load(), "key-set requests")
}

func deliverTeamsJWT(appID, signedToken string) int {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/test/messages", strings.NewReader(`{"type":"conversationUpdate"}`))
	req.Header.Set("Authorization", "Bearer "+signedToken)
	resp := httptest.NewRecorder()
	(&Teams{}).HandleRequest(core.HTTPRequestContext{
		Logger:      logrus.NewEntry(logrus.New()),
		Request:     req,
		Response:    resp,
		Integration: &contexts.IntegrationContext{Metadata: Metadata{AppID: appID}},
	})
	return resp.Code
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
	if c.subscription == nil {
		return nil, nil
	}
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

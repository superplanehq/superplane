package aws

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__AWS__HandleRequest(t *testing.T) {
	const (
		apiKey    = "test-eventbridge-key"
		bodyLimit = 2 << 20
	)
	// This supported delivery exceeds the generic trigger webhook cap (512 KiB).
	event := `{"source":"test.events","detail-type":"Example","region":"us-east-1","detail":{"text":"` +
		strings.Repeat("a", 768<<10) + `"}}`
	oversized := event + strings.Repeat(" ", bodyLimit+1024-len(event))

	for _, tc := range []struct {
		name          string
		apiKey        string
		body          string
		unknownLength bool
		lookupError   error
		wantStatus    int
		wantMessages  int
		maxBytesRead  int
	}{
		{name: "supported delivery", apiKey: apiKey, body: event, wantStatus: http.StatusOK, wantMessages: 1, maxBytesRead: len(event)},
		{name: "overflow with unknown length", apiKey: apiKey, body: oversized, unknownLength: true, wantStatus: http.StatusRequestEntityTooLarge, maxBytesRead: bodyLimit + 1},
		{name: "overflow with known length", apiKey: apiKey, body: oversized, wantStatus: http.StatusRequestEntityTooLarge, maxBytesRead: bodyLimit + 1},
		{name: "overflow takes precedence over subscription lookup failure", apiKey: apiKey, body: oversized, unknownLength: true, lookupError: errors.New("lookup failed"), wantStatus: http.StatusRequestEntityTooLarge, maxBytesRead: bodyLimit + 1},
		{name: "missing key", body: oversized, wantStatus: http.StatusBadRequest},
		{name: "incorrect key", apiKey: "incorrect", body: oversized, wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			integration := &eventBridgeWebhookIntegration{lookupError: tc.lookupError}
			require.NoError(t, integration.SetSecret(EventBridgeConnectionSecretName, []byte(apiKey)))

			body := strings.NewReader(tc.body)
			request := httptest.NewRequest(http.MethodPost, "/events", body)
			if tc.unknownLength {
				request.ContentLength = -1
			}
			if tc.apiKey != "" {
				request.Header.Set(APIKeyHeaderName, tc.apiKey)
			}
			response := httptest.NewRecorder()
			(&AWS{}).HandleRequest(core.HTTPRequestContext{
				Integration: integration,
				Request:     request,
				Response:    response,
				Logger:      logrus.NewEntry(logrus.New()),
			})

			assert.Equal(t, tc.wantStatus, response.Code)
			assert.Equal(t, tc.wantMessages, integration.messagesSent)
			assert.LessOrEqual(t, len(tc.body)-body.Len(), tc.maxBytesRead)
		})
	}
}

type eventBridgeWebhookIntegration struct {
	contexts.IntegrationContext
	lookupError  error
	messagesSent int
}

func (i *eventBridgeWebhookIntegration) ListSubscriptions() ([]core.IntegrationSubscriptionContext, error) {
	if i.lookupError != nil {
		return nil, i.lookupError
	}
	return []core.IntegrationSubscriptionContext{i}, nil
}

func (i *eventBridgeWebhookIntegration) Configuration() any {
	return map[string]any{"source": "test.events", "detail-type": "Example", "region": "us-east-1"}
}

func (i *eventBridgeWebhookIntegration) SendMessage(any) error {
	i.messagesSent++
	return nil
}

package gcp

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/artifactregistry"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/cloudbuild"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/pubsub"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__GCP__HandleRequest(t *testing.T) {
	const (
		token     = "test-pubsub-token"
		bodyLimit = 16 << 20
	)
	padding := strings.Repeat(" ", bodyLimit+1024)
	for _, route := range []struct {
		path       string
		secretName string
		config     map[string]any
		data       string
	}{
		{"/events", PubSubSecretName, map[string]any{"serviceName": "compute.googleapis.com"}, `{"protoPayload":{"serviceName":"compute.googleapis.com"}}`},
		{"/cloud-build-events", CloudBuildSecretName, map[string]any{"type": cloudbuild.SubscriptionType}, `{"id":"test-build","status":"SUCCESS"}`},
		{"/artifact-push-events", ArtifactPushSecretName, map[string]any{"type": artifactregistry.ArtifactPushSubscriptionType}, `{"action":"INSERT","tag":"test-image"}`},
		{"/artifact-analysis-events", ContainerAnalysisSecretName, map[string]any{"type": artifactregistry.ArtifactAnalysisSubscriptionType}, `{"kind":"VULNERABILITY"}`},
		{"/pubsub-events", PubSubSecretName, map[string]any{"type": pubsub.OnMessageSubscriptionType, "gcpSubName": "test-subscription"}, `"` + strings.Repeat("a", 9_999_998) + `"`},
	} {
		t.Run(strings.TrimPrefix(route.path, "/"), func(t *testing.T) {
			delivery := `{"message":{"data":"` + base64.StdEncoding.EncodeToString([]byte(route.data)) +
				`","messageId":"test-message"},"subscription":"projects/test-project/subscriptions/test-subscription"}`
			oversized := delivery + padding[:bodyLimit+1024-len(delivery)]
			for _, tc := range []struct {
				name          string
				token         string
				body          string
				unknownLength bool
				wantStatus    int
				wantMessages  int
				maxBytesRead  int
			}{
				{name: "supported delivery", token: token, body: delivery, wantStatus: http.StatusOK, wantMessages: 1, maxBytesRead: len(delivery)},
				{name: "overflow with unknown length", token: token, body: oversized, unknownLength: true, wantStatus: http.StatusRequestEntityTooLarge, maxBytesRead: bodyLimit + 1},
				{name: "overflow with known length", token: token, body: oversized, wantStatus: http.StatusRequestEntityTooLarge, maxBytesRead: bodyLimit + 1},
				{name: "missing token", body: oversized, wantStatus: http.StatusBadRequest},
				{name: "incorrect token", token: "incorrect", body: oversized, wantStatus: http.StatusForbidden},
			} {
				t.Run(tc.name, func(t *testing.T) {
					integration := &pubSubWebhookIntegration{config: route.config}
					require.NoError(t, integration.SetSecret(route.secretName, []byte(token)))

					query := url.Values{"gcpSubName": {"test-subscription"}}
					if tc.token != "" {
						query.Set("token", tc.token)
					}
					body := strings.NewReader(tc.body)
					request := httptest.NewRequest(http.MethodPost, route.path+"?"+query.Encode(), body)
					if tc.unknownLength {
						request.ContentLength = -1
					}
					response := httptest.NewRecorder()
					(&GCP{}).HandleRequest(core.HTTPRequestContext{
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
		})
	}
}

type pubSubWebhookIntegration struct {
	contexts.IntegrationContext
	config       map[string]any
	messagesSent int
}

func (i *pubSubWebhookIntegration) ListSubscriptions() ([]core.IntegrationSubscriptionContext, error) {
	return []core.IntegrationSubscriptionContext{i}, nil
}

func (i *pubSubWebhookIntegration) Configuration() any {
	return i.config
}

func (i *pubSubWebhookIntegration) SendMessage(any) error {
	i.messagesSent++
	return nil
}

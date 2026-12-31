package sns

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/aws/common"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__OnTopicMessage__Setup(t *testing.T) {
	trigger := &OnTopicMessage{}

	t.Run("valid configuration -> requests webhook endpoint", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{
				{
					StatusCode: http.StatusOK,
					Body: io.NopCloser(strings.NewReader(`
						<GetTopicAttributesResponse>
						  <GetTopicAttributesResult>
							<Attributes>
							  <entry><key>DisplayName</key><value>Orders Events</value></entry>
							</Attributes>
						  </GetTopicAttributesResult>
						</GetTopicAttributesResponse>
					`)),
				},
			},
		}

		metadataContext := &contexts.MetadataContext{}
		integration := &contexts.IntegrationContext{
			CurrentSecrets: map[string]core.IntegrationSecret{
				"accessKeyId":     {Name: "accessKeyId", Value: []byte("key")},
				"secretAccessKey": {Name: "secretAccessKey", Value: []byte("secret")},
				"sessionToken":    {Name: "sessionToken", Value: []byte("token")},
			},
		}

		err := trigger.Setup(core.TriggerContext{
			Configuration: map[string]any{
				"region":   "us-east-1",
				"topicArn": "arn:aws:sns:us-east-1:123456789012:orders-events",
			},
			HTTP:        httpContext,
			Metadata:    metadataContext,
			Integration: integration,
		})

		require.NoError(t, err)
		require.Len(t, httpContext.Requests, 1)
		require.Len(t, integration.WebhookRequests, 1)

		metadata, ok := metadataContext.Metadata.(OnTopicMessageMetadata)
		require.True(t, ok)
		assert.Equal(t, "us-east-1", metadata.Region)
		assert.Equal(t, "arn:aws:sns:us-east-1:123456789012:orders-events", metadata.TopicArn)

		webhookConfig, ok := integration.WebhookRequests[0].(common.WebhookConfiguration)
		require.True(t, ok)
		assert.Equal(t, "us-east-1", webhookConfig.Region)
		assert.Equal(t, common.WebhookTypeSNS, webhookConfig.Type)
		require.NotNil(t, webhookConfig.SNS)
		assert.Equal(t, "arn:aws:sns:us-east-1:123456789012:orders-events", webhookConfig.SNS.TopicArn)
	})

	t.Run("existing matching metadata -> no subscribe call", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{}

		metadataContext := &contexts.MetadataContext{
			Metadata: OnTopicMessageMetadata{
				Region:   "us-east-1",
				TopicArn: "arn:aws:sns:us-east-1:123456789012:orders-events",
			},
		}

		integration := &contexts.IntegrationContext{
			CurrentSecrets: map[string]core.IntegrationSecret{
				"accessKeyId":     {Name: "accessKeyId", Value: []byte("key")},
				"secretAccessKey": {Name: "secretAccessKey", Value: []byte("secret")},
				"sessionToken":    {Name: "sessionToken", Value: []byte("token")},
			},
		}
		err := trigger.Setup(core.TriggerContext{
			Configuration: map[string]any{
				"region":   "us-east-1",
				"topicArn": "arn:aws:sns:us-east-1:123456789012:orders-events",
			},
			HTTP:        httpContext,
			Metadata:    metadataContext,
			Integration: integration,
		})

		require.NoError(t, err)
		require.Len(t, httpContext.Requests, 0)
		require.Len(t, integration.WebhookRequests, 0)
	})
}

func Test__OnTopicMessage__HandleWebhook(t *testing.T) {
	trigger := &OnTopicMessage{}

	t.Run("notification admission", func(t *testing.T) {
		key, certPEM := createTestSigningCert(t)
		now := time.Now()
		current := now.UTC().Format(time.RFC3339Nano)
		for _, tc := range []struct {
			name      string
			messageID string
			timestamp string
			status    int
		}{
			{"current", "msg-123", current, http.StatusOK},
			{"end of retry schedule", "msg-123", now.Add(-60 * time.Minute).UTC().Format(time.RFC3339Nano), http.StatusOK},
			{"within clock tolerance", "msg-123", now.Add(4 * time.Minute).UTC().Format(time.RFC3339Nano), http.StatusOK},
			{"expired", "msg-123", now.Add(-91 * time.Minute).UTC().Format(time.RFC3339Nano), http.StatusBadRequest},
			{"malformed timestamp", "msg-123", "invalid", http.StatusBadRequest},
			{"too far in future", "msg-123", now.Add(6 * time.Minute).UTC().Format(time.RFC3339Nano), http.StatusBadRequest},
			{"blank message ID", " \t", current, http.StatusBadRequest},
		} {
			t.Run(tc.name, func(t *testing.T) {
				message := signedTestNotification(t, key, tc.messageID, tc.timestamp)
				events := &notificationEventRecorder{}
				status, err := deliverTestNotification(testMessageBody(t, message), certPEM, events)
				require.Equal(t, tc.status, status)
				if tc.status != http.StatusOK {
					require.Error(t, err)
					assert.Empty(t, events.Payloads)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, []contexts.Payload{{Type: "aws.sns.topic.message", Data: message}}, events.Payloads)
			})
		}
	})

	t.Run("notification requires deduplicated emission", func(t *testing.T) {
		key, certPEM := createTestSigningCert(t)
		message := signedTestNotification(t, key, "msg-123", time.Now().UTC().Format(time.RFC3339Nano))
		events := &contexts.EventContext{}
		status, err := deliverTestNotification(testMessageBody(t, message), certPEM, events)
		require.Error(t, err)
		assert.Equal(t, http.StatusInternalServerError, status)
		assert.Empty(t, events.Payloads)
	})

	t.Run("subscription confirmation for different topic -> ignored", func(t *testing.T) {
		privateKey, certPEM := createTestSigningCert(t)
		message := signTestMessage(t, trigger, SubscriptionMessage{
			Type:             "SubscriptionConfirmation",
			MessageID:        "msg-456",
			TopicArn:         "arn:aws:sns:us-east-1:123456789012:different-topic",
			Message:          "confirm",
			SubscribeURL:     "https://sns.us-east-1.amazonaws.com/?Action=ConfirmSubscription",
			Timestamp:        time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339),
			Token:            "token-123",
			SigningCertURL:   testSigningCertURL,
			SignatureVersion: "2",
		}, privateKey)

		body, err := json.Marshal(message)
		require.NoError(t, err)

		httpContext := &contexts.HTTPContext{
			Responses: []*http.Response{{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(certPEM)),
			}},
		}

		status, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body: body,
			Configuration: map[string]any{
				"region":   "us-east-1",
				"topicArn": "arn:aws:sns:us-east-1:123456789012:orders-events",
			},
			Events: &contexts.EventContext{},
			HTTP:   httpContext,
			Logger: log.NewEntry(log.New()),
		})

		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, status)
	})

	t.Run("confirmation for configured topic -> confirms subscription", func(t *testing.T) {
		privateKey, certPEM := createTestSigningCert(t)
		message := signTestMessage(t, trigger, SubscriptionMessage{
			Type:             "SubscriptionConfirmation",
			MessageID:        "msg-789",
			TopicArn:         "arn:aws:sns:us-east-1:123456789012:orders-events",
			Message:          "confirm",
			SubscribeURL:     "https://sns.us-east-1.amazonaws.com/?Action=ConfirmSubscription",
			Timestamp:        time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339),
			Token:            "token-456",
			SigningCertURL:   testSigningCertURL,
			SignatureVersion: "2",
		}, privateKey)

		body, err := json.Marshal(message)
		require.NoError(t, err)

		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(certPEM)),
			}, {
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(``)),
			}},
		}

		status, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body: body,
			Configuration: map[string]any{
				"region":   "us-east-1",
				"topicArn": "arn:aws:sns:us-east-1:123456789012:orders-events",
			},
			HTTP:   httpCtx,
			Events: &contexts.EventContext{},
			Logger: log.NewEntry(log.New()),
		})

		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, status)
		require.Len(t, httpCtx.Requests, 2)
		assert.Equal(t, testSigningCertURL, httpCtx.Requests[0].URL.String())
		assert.Equal(t, "https://sns.us-east-1.amazonaws.com/?Action=ConfirmSubscription", httpCtx.Requests[1].URL.String())
	})

	t.Run("unsupported message type -> bad request", func(t *testing.T) {
		status, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
			Body: []byte(`{
				"Type": "UnknownType",
				"TopicArn": "arn:aws:sns:us-east-1:123456789012:orders-events"
			}`),
			Configuration: map[string]any{
				"region":   "us-east-1",
				"topicArn": "arn:aws:sns:us-east-1:123456789012:orders-events",
			},
			Events: &contexts.EventContext{},
			Logger: log.NewEntry(log.New()),
		})

		require.Error(t, err)
		assert.Equal(t, http.StatusBadRequest, status)
	})
}

const testSigningCertURL = "https://sns.us-east-1.amazonaws.com/test.pem"
const testTopicArn = "arn:aws:sns:us-east-1:123456789012:orders-events"

type notificationEventRecorder struct {
	contexts.EventContext
}

func (e *notificationEventRecorder) EmitDeduplicated(payloadType string, payload any, _ string) error {
	return e.Emit(payloadType, payload)
}

func signedTestNotification(t *testing.T, key *rsa.PrivateKey, messageID, timestamp string) SubscriptionMessage {
	t.Helper()
	return signTestMessage(t, &OnTopicMessage{}, SubscriptionMessage{
		Type:           "Notification",
		MessageID:      messageID,
		TopicArn:       testTopicArn,
		Subject:        "order.created",
		Message:        `{"orderId":"ord_123"}`,
		Timestamp:      timestamp,
		SigningCertURL: testSigningCertURL,
	}, key)
}

func testMessageBody(t *testing.T, message SubscriptionMessage) []byte {
	t.Helper()
	body, err := json.Marshal(message)
	require.NoError(t, err)
	return body
}

func deliverTestNotification(body, certPEM []byte, events core.EventContext) (int, error) {
	status, _, err := (&OnTopicMessage{}).HandleWebhook(core.WebhookRequestContext{
		Body:          body,
		Configuration: map[string]any{"region": "us-east-1", "topicArn": testTopicArn},
		Events:        events,
		HTTP: &contexts.HTTPContext{Responses: []*http.Response{{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(certPEM)),
		}}},
		Logger: log.NewEntry(log.New()),
	})
	return status, err
}

func createTestSigningCert(t *testing.T) (*rsa.PrivateKey, []byte) {
	t.Helper()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	now := time.Now()
	serialNumber, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	require.NoError(t, err)

	template := x509.Certificate{
		SerialNumber:          serialNumber,
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
	require.NoError(t, err)

	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: derBytes,
	})

	return privateKey, certPEM
}

func signTestMessage(t *testing.T, trigger *OnTopicMessage, message SubscriptionMessage, privateKey *rsa.PrivateKey) SubscriptionMessage {
	t.Helper()

	if message.SignatureVersion == "" {
		message.SignatureVersion = "2"
	}

	stringToSign, err := trigger.buildStringToSign(message)
	require.NoError(t, err)

	sum := sha256.Sum256([]byte(stringToSign))
	signature, err := rsa.SignPKCS1v15(rand.Reader, privateKey, crypto.SHA256, sum[:])
	require.NoError(t, err)

	message.Signature = base64.StdEncoding.EncodeToString(signature)
	return message
}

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
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/aws/common"
	"github.com/superplanehq/superplane/pkg/models"
	workercontexts "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/contexts"
	"gorm.io/datatypes"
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

	t.Run("notification for configured topic -> persists only notification fields", func(t *testing.T) {
		r := support.Setup(t)
		canvas, nodes := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
			NodeID: "sns-trigger",
			Name:   "SNS trigger",
			Type:   models.NodeTypeTrigger,
			Ref:    datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: trigger.Name()}}),
		}}, nil)
		db := database.DB(t.Context())

		privateKey, certPEM := createTestSigningCert(t)
		message := signTestMessage(t, trigger, SubscriptionMessage{
			Type:             "Notification",
			MessageID:        "msg-123",
			TopicArn:         "arn:aws:sns:us-east-1:123456789012:orders-events",
			Subject:          "order.created",
			Message:          "{\"orderId\":\"ord_123\"}",
			Timestamp:        time.Now().UTC().Format(time.RFC3339),
			SigningCertURL:   testSigningCertURL,
			SignatureVersion: "2",
			UnsubscribeURL:   "https://example.invalid/dummy-unsubscribe",
			SubscribeURL:     "https://example.invalid/dummy-subscribe",
			Token:            "dummy-token",
			MessageAttributes: map[string]MessageAttribute{
				"eventType": {Type: "String", Value: "order.created"},
			},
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
			Events: workercontexts.NewEventContext(db, &nodes[0], nil, nil),
			HTTP:   httpContext,
			Logger: log.NewEntry(log.New()),
		})

		require.NoError(t, err)
		assert.Equal(t, http.StatusOK, status)
		events, err := models.ListCanvasEvents(db, canvas.ID, nodes[0].NodeID, 10, nil)
		require.NoError(t, err)
		require.Len(t, events, 1)
		envelope, ok := events[0].Data.Data().(map[string]any)
		require.True(t, ok)
		assert.Equal(t, "aws.sns.topic.message", envelope["type"])
		assert.Equal(t, map[string]any{
			"Type":      "Notification",
			"MessageId": "msg-123",
			"TopicArn":  "arn:aws:sns:us-east-1:123456789012:orders-events",
			"Subject":   "order.created",
			"Message":   `{"orderId":"ord_123"}`,
			"Timestamp": message.Timestamp,
			"MessageAttributes": map[string]any{
				"eventType": map[string]any{"Type": "String", "Value": "order.created"},
			},
		}, envelope["data"])
	})

	t.Run("subscription confirmation for different topic -> ignored", func(t *testing.T) {
		privateKey, certPEM := createTestSigningCert(t)
		message := signTestMessage(t, trigger, SubscriptionMessage{
			Type:             "SubscriptionConfirmation",
			MessageID:        "msg-456",
			TopicArn:         "arn:aws:sns:us-east-1:123456789012:different-topic",
			Message:          "confirm",
			SubscribeURL:     "https://sns.us-east-1.amazonaws.com/?Action=ConfirmSubscription",
			Timestamp:        "2026-01-10T10:00:00Z",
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
		assert.Len(t, httpContext.Requests, 1)
	})

	t.Run("confirmation for configured topic -> confirms subscription", func(t *testing.T) {
		privateKey, certPEM := createTestSigningCert(t)

		for _, tc := range []struct {
			name      string
			region    string
			topic     string
			endpoint  string
			awsStatus int
		}{
			{"accepted", "us-east-1", "arn:aws:sns:us-east-1:123456789012:orders-events", "https://sns.us-east-1.amazonaws.com/", http.StatusOK},
			{"accepted in China partition", "cn-north-1", "arn:aws-cn:sns:cn-north-1:123456789012:orders-events", "https://sns.cn-north-1.amazonaws.com.cn/", http.StatusOK},
			{"denied", "us-east-1", "arn:aws:sns:us-east-1:123456789012:orders-events", "https://sns.us-east-1.amazonaws.com/", http.StatusForbidden},
		} {
			t.Run(tc.name, func(t *testing.T) {
				message := signTestMessage(t, trigger, SubscriptionMessage{
					Type:             "SubscriptionConfirmation",
					MessageID:        "msg-789",
					TopicArn:         tc.topic,
					Message:          "confirm",
					SubscribeURL:     tc.endpoint + "?Token=dummy-url-token",
					Timestamp:        time.Now().UTC().Format(time.RFC3339),
					Token:            "token-456",
					SigningCertURL:   testSigningCertURL,
					SignatureVersion: "2",
				}, privateKey)
				body, err := json.Marshal(message)
				require.NoError(t, err)

				awsBody := `<ConfirmSubscriptionResponse/>`
				if tc.awsStatus == http.StatusForbidden {
					awsBody = `<ErrorResponse><Error><Code>AuthorizationError</Code><Message>` +
						message.Token + ` ` + message.SubscribeURL + `</Message></Error></ErrorResponse>`
				}

				var logs bytes.Buffer
				logger := log.New()
				logger.SetOutput(&logs)
				httpCtx := &contexts.HTTPContext{
					Responses: []*http.Response{{
						StatusCode: http.StatusOK,
						Body:       io.NopCloser(bytes.NewReader(certPEM)),
					}, {
						StatusCode: tc.awsStatus,
						Body:       io.NopCloser(strings.NewReader(awsBody)),
					}},
				}
				status, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
					Body: body,
					Configuration: map[string]any{
						"region":   tc.region,
						"topicArn": tc.topic,
					},
					HTTP:   httpCtx,
					Events: &contexts.EventContext{},
					Logger: log.NewEntry(logger),
					Integration: &contexts.IntegrationContext{CurrentSecrets: map[string]core.IntegrationSecret{
						"accessKeyId":     {Name: "accessKeyId", Value: []byte("key")},
						"secretAccessKey": {Name: "secretAccessKey", Value: []byte("secret")},
						"sessionToken":    {Name: "sessionToken", Value: []byte("session-token")},
					}},
				})

				if tc.awsStatus == http.StatusOK {
					assert.Equal(t, http.StatusOK, status)
					require.NoError(t, err)
				} else {
					assert.Equal(t, http.StatusInternalServerError, status)
					require.ErrorContains(t, err, "sns:ConfirmSubscription")
					assert.NotContains(t, err.Error(), message.Token)
					assert.NotContains(t, err.Error(), "dummy-url-token")
					assert.NotContains(t, logs.String(), message.Token)
					assert.NotContains(t, logs.String(), "dummy-url-token")
				}

				require.Len(t, httpCtx.Requests, 2)
				assert.Equal(t, testSigningCertURL, httpCtx.Requests[0].URL.String())
				request := httpCtx.Requests[1]
				assert.Equal(t, http.MethodPost, request.Method)
				assert.Equal(t, tc.endpoint, request.URL.String())
				authorization := request.Header.Get("Authorization")
				assert.Contains(t, authorization, "AWS4-HMAC-SHA256 Credential=key/")
				assert.Contains(t, authorization, "/"+tc.region+"/sns/aws4_request")
				assert.Equal(t, "session-token", request.Header.Get("X-Amz-Security-Token"))
				require.NoError(t, request.ParseForm())
				assert.Equal(t, "ConfirmSubscription", request.PostForm.Get("Action"))
				assert.Equal(t, message.TopicArn, request.PostForm.Get("TopicArn"))
				assert.Equal(t, message.Token, request.PostForm.Get("Token"))
				assert.Equal(t, "true", request.PostForm.Get("AuthenticateOnUnsubscribe"))
			})
		}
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

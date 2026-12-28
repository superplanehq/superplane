package jira

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

const testCustomerWebhookSecret = "synthetic-customer-webhook-secret"

func customerWebhookIntegration(metadata Metadata) *contexts.IntegrationContext {
	integration := newAuthorizedIntegrationWithMetadata(metadata)
	integration.Configuration = map[string]any{
		"clientId":     "synthetic-customer-client-id",
		"clientSecret": testCustomerWebhookSecret,
	}
	return integration
}

func jiraWebhookHeaders(t *testing.T, secret string) http.Header {
	t.Helper()
	return http.Header{"Authorization": {jiraWebhookBearer(t, jwt.SigningMethodHS256, secret, jwt.MapClaims{})}}
}

func jiraWebhookBearer(t *testing.T, method jwt.SigningMethod, secret string, claims jwt.MapClaims) string {
	t.Helper()
	token, err := jwt.NewWithClaims(method, claims).SignedString([]byte(secret))
	require.NoError(t, err)
	return "Bearer " + token
}

type unreadableJiraCredentials struct {
	core.IntegrationContext
	cause error
}

func (c unreadableJiraCredentials) GetConfig(name string) ([]byte, error) {
	if name == "clientSecret" {
		return nil, c.cause
	}
	return c.IntegrationContext.GetConfig(name)
}

func checkIssueWebhookAuthentication(t *testing.T, trigger *OnIssue, body []byte, metadata *contexts.MetadataContext) {
	t.Helper()
	const hostedSecret = "synthetic-hosted-webhook-secret"
	const rotatedSecret = "synthetic-rotated-webhook-secret"
	const readError = "synthetic-credential-read-error"
	t.Setenv(config.EnvJiraOAuthClientID, "synthetic-hosted-client-id")
	t.Setenv(config.EnvJiraOAuthClientSecret, hostedSecret)

	appBinding := Metadata{OAuthClientID: "synthetic-customer-client-id"}
	customer := customerWebhookIntegration(appBinding)
	rotated := customerWebhookIntegration(appBinding)
	rotated.Configuration["clientSecret"] = rotatedSecret
	differentApp := customerWebhookIntegration(appBinding)
	differentApp.Configuration["clientId"] = "synthetic-other-client-id"
	differentApp.Configuration["clientSecret"] = rotatedSecret
	// Distinct stored credentials must not take precedence for a hosted connection.
	hosted := customerWebhookIntegration(Metadata{HostedOAuth: true})
	invalidMetadata := customerWebhookIntegration(Metadata{})
	invalidMetadata.Metadata = map[string]any{"hostedOAuth": "invalid"}
	partial := customerWebhookIntegration(Metadata{})
	delete(partial.Configuration, "clientId")
	valid := jiraWebhookHeaders(t, testCustomerWebhookSecret).Get("Authorization")
	rotatedBearer := jiraWebhookHeaders(t, rotatedSecret).Get("Authorization")
	hostedBearer := jiraWebhookHeaders(t, hostedSecret).Get("Authorization")
	unsupported := jiraWebhookBearer(t, jwt.SigningMethodHS384, testCustomerWebhookSecret, jwt.MapClaims{})
	expired := jiraWebhookBearer(t, jwt.SigningMethodHS256, testCustomerWebhookSecret, jwt.MapClaims{"exp": time.Now().Add(-time.Hour).Unix()})
	epochExpiration := jiraWebhookBearer(t, jwt.SigningMethodHS256, testCustomerWebhookSecret, jwt.MapClaims{"exp": 0})
	future := time.Now().Add(time.Hour).Unix()
	notYetValid := jiraWebhookBearer(t, jwt.SigningMethodHS256, testCustomerWebhookSecret, jwt.MapClaims{"nbf": future})
	futureIssued := jiraWebhookBearer(t, jwt.SigningMethodHS256, testCustomerWebhookSecret, jwt.MapClaims{"iat": future})

	for _, testCase := range []struct {
		name          string
		authorization []string
		integration   core.IntegrationContext
		status        int
		reason        string
		mode          string
	}{
		{"hosted token", []string{hostedBearer}, hosted, http.StatusOK, "", ""},
		{"rotated secret for the same app", []string{rotatedBearer}, rotated, http.StatusOK, "", ""},
		{"secret for a different configured app", []string{rotatedBearer}, differentApp, http.StatusServiceUnavailable, "unavailable_credentials", "customer"},
		{"missing authorization", nil, customer, http.StatusForbidden, "missing_authorization", "customer"},
		{"duplicate authorization", []string{valid, valid}, customer, http.StatusForbidden, "malformed_authorization", "customer"},
		{"unsupported signing method", []string{unsupported}, customer, http.StatusForbidden, "unsupported_signing_method", "customer"},
		{"hosted token for customer app", []string{hostedBearer}, customer, http.StatusForbidden, "signature_mismatch", "customer"},
		{"expired token", []string{expired}, customer, http.StatusForbidden, "invalid_claims", "customer"},
		{"expiration at the Unix epoch", []string{epochExpiration}, customer, http.StatusForbidden, "invalid_claims", "customer"},
		{"token not yet valid", []string{notYetValid}, customer, http.StatusForbidden, "invalid_claims", "customer"},
		{"token issued in the future", []string{futureIssued}, customer, http.StatusForbidden, "invalid_claims", "customer"},
		{"unreadable customer secret with hosted token", []string{hostedBearer}, unreadableJiraCredentials{customer, errors.New(readError)}, http.StatusServiceUnavailable, "unavailable_credentials", "customer"},
		{"partial customer configuration", []string{valid}, partial, http.StatusServiceUnavailable, "unavailable_credentials", "customer"},
		{"invalid integration metadata", []string{valid}, invalidMetadata, http.StatusServiceUnavailable, "unavailable_credentials", ""},
		{"missing integration", []string{valid}, nil, http.StatusServiceUnavailable, "unavailable_credentials", ""},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := log.New()
			logger.SetOutput(&logs)
			logger.SetFormatter(&log.JSONFormatter{})
			events := &contexts.EventContext{}
			code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
				Body:          body,
				Events:        events,
				Metadata:      metadata,
				Configuration: map[string]any{"events": []string{"created"}},
				Headers:       http.Header{"Authorization": testCase.authorization},
				Integration:   testCase.integration,
				Logger:        logger.WithField("webhook_id", "jira-webhook-fixture"),
			})
			assert.Equal(t, testCase.status, code)
			if testCase.status == http.StatusOK {
				require.NoError(t, err)
				assert.Equal(t, 1, events.Count())
				return
			}

			assert.Zero(t, events.Count())
			require.Error(t, err)
			assert.NotContains(t, err.Error(), testCase.reason)
			for _, marker := range []string{testCustomerWebhookSecret, hostedSecret, readError} {
				assert.NotContains(t, err.Error(), marker)
				assert.NotContains(t, logs.String(), marker)
			}
			for _, authorization := range testCase.authorization {
				token := strings.TrimPrefix(authorization, "Bearer ")
				assert.NotContains(t, err.Error(), token)
				assert.NotContains(t, logs.String(), token)
			}

			var entry map[string]string
			require.NoError(t, json.Unmarshal(logs.Bytes(), &entry))
			assert.Equal(t, testCase.reason, entry["reason"])
			assert.Equal(t, testCase.mode, entry["connection_mode"])
			assert.Equal(t, "jira-webhook-fixture", entry["webhook_id"])
		})
	}
}

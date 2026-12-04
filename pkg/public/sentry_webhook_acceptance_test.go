package public

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	sentryintegration "github.com/superplanehq/superplane/pkg/integrations/sentry"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const issueWebhookBody = `{"action":"created","installation":{"uuid":"install-1"},"data":{"issue":{"id":"123","title":"Broken deploy","permalink":"https://sentry.io/issues/123/","project":{"slug":"payments"}}}}`

type slowSentryIntegration struct{ core.Integration }

func (slowSentryIntegration) HandleRequest(ctx core.HTTPRequestContext) {
	time.Sleep(3 * time.Second)
	ctx.Response.WriteHeader(http.StatusOK)
}

func sentryAdmissionServer(t *testing.T) (*support.ResourceRegistry, *Server) {
	t.Helper()
	t.Setenv(config.EnvSentryAppSlug, "superplane")
	t.Setenv(config.EnvSentryAppClientID, "cid")
	t.Setenv(config.EnvSentryAppClientSecret, "csecret")

	resources := support.Setup(t)
	server, err := NewServer(
		resources.Encryptor, resources.Registry, jwt.NewSigner("test-client-secret"), support.NewOIDCProvider(),
		"", "", "", "test", "/app/templates", resources.AuthService, false,
		nil,
	)
	require.NoError(t, err)
	return resources, server
}

func sentryAdmissionConnection(t *testing.T, resources *support.ResourceRegistry, metadata map[string]any) (*models.Integration, models.CanvasNode) {
	t.Helper()
	integration, err := models.CreateIntegration(uuid.New(), resources.Organization.ID, "sentry", support.RandomName("sentry"), map[string]any{})
	require.NoError(t, err)
	integration.Metadata = datatypes.NewJSONType(metadata)
	require.NoError(t, database.Conn().Save(integration).Error)

	_, nodes := support.CreateCanvas(t, resources.Organization.ID, resources.User, []models.CanvasNode{{
		NodeID:        "listener",
		Name:          "listener",
		Type:          models.NodeTypeTrigger,
		Ref:           datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "sentry.onIssue"}}),
		Configuration: datatypes.NewJSONType(map[string]any{}),
	}}, nil)
	_, err = models.CreateIntegrationSubscription(&nodes[0], integration, map[string]any{"resources": []string{"issue"}})
	require.NoError(t, err)
	return integration, nodes[0]
}

func signedSentryRequest(target string, body []byte, secret string) *http.Request {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	request := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	request.Header.Set("Sentry-Hook-Signature", hex.EncodeToString(mac.Sum(nil)))
	request.Header.Set("Sentry-Hook-Resource", "issue")
	return request
}

func sentryConnectionRequest(integration *models.Integration, body []byte, secret string) *http.Request {
	request := signedSentryRequest("/api/v1/integrations/"+integration.ID.String()+"/events", body, secret)
	return mux.SetURLVars(request, map[string]string{"integrationID": integration.ID.String()})
}

func sentryNodeEvents(t *testing.T, node models.CanvasNode) []models.CanvasEvent {
	t.Helper()
	var events []models.CanvasEvent
	require.NoError(t, database.Conn().Where("workflow_id = ? AND node_id = ?", node.WorkflowID, node.NodeID).Find(&events).Error)
	return events
}

func TestSentryHostedWebhookAdmitsWorkflowEvents(t *testing.T) {
	resources, server := sentryAdmissionServer(t)
	_, node := sentryAdmissionConnection(t, resources, map[string]any{"hostedApp": true, "installationUUID": "install-1"})
	original := resources.Registry.Integrations["sentry"]
	resources.Registry.Integrations["sentry"] = slowSentryIntegration{Integration: original}
	t.Cleanup(func() { resources.Registry.Integrations["sentry"] = original })

	started := time.Now()
	recorder := httptest.NewRecorder()
	server.HandleSentryAppWebhook(recorder, signedSentryRequest("/api/v1/sentry/app/webhook", []byte(issueWebhookBody), "csecret"))

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Less(t, time.Since(started), 2*time.Second)
	events := sentryNodeEvents(t, node)
	require.Len(t, events, 1)
	assert.Equal(t, models.CanvasEventStatePending, events[0].State)
	assert.Equal(t, "123", func() string {
		id, _ := sentryintegration.IssueIDFromEventData(events[0].Data.Data())
		return id
	}())
	receiptID, ok := sentryintegration.ReceiptIDFromEventData(events[0].Data.Data())
	require.True(t, ok)
	assert.Equal(t, receiptID.String(), recorder.Header().Get(sentryintegration.HeaderWebhookReceipt))
	var receipt models.SentryWebhookReceipt
	require.NoError(t, database.Conn().First(&receipt, receiptID).Error)
	assert.Equal(t, models.SentryWebhookOutcomeAccepted, receipt.Outcome)
}

func TestSentryHostedWebhookRecordsNoConnection(t *testing.T) {
	_, server := sentryAdmissionServer(t)

	recorder := httptest.NewRecorder()
	server.HandleSentryAppWebhook(recorder, signedSentryRequest("/api/v1/sentry/app/webhook", []byte(issueWebhookBody), "csecret"))

	require.Equal(t, http.StatusOK, recorder.Code)
	var receipt models.SentryWebhookReceipt
	require.NoError(t, database.Conn().Where("id = ?", recorder.Header().Get(sentryintegration.HeaderWebhookReceipt)).First(&receipt).Error)
	assert.Equal(t, models.SentryWebhookOutcomeNoConnection, receipt.Outcome)
	assert.Zero(t, receipt.IntegrationCount)
}

func TestSentryHostedWebhookRecordsSkippedEventWithoutLiveCanvas(t *testing.T) {
	resources, server := sentryAdmissionServer(t)
	_, node := sentryAdmissionConnection(t, resources, map[string]any{"hostedApp": true, "installationUUID": "install-1"})
	other, _ := support.CreateCanvas(t, resources.Organization.ID, resources.User, nil, nil)
	require.NoError(t, database.Conn().Model(&models.Canvas{}).
		Where("id = ?", node.WorkflowID).
		Update("live_version_id", other.LiveVersionID).Error)

	recorder := httptest.NewRecorder()
	server.HandleSentryAppWebhook(recorder, signedSentryRequest("/api/v1/sentry/app/webhook", []byte(issueWebhookBody), "csecret"))

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Empty(t, sentryNodeEvents(t, node))
	var receipt models.SentryWebhookReceipt
	require.NoError(t, database.Conn().Where("id = ?", recorder.Header().Get(sentryintegration.HeaderWebhookReceipt)).First(&receipt).Error)
	assert.Equal(t, "skipped", receipt.Outcome)
	assert.Equal(t, 1, receipt.IntegrationCount)
}

func TestSentryHostedWebhookRejectsBadSignature(t *testing.T) {
	resources, server := sentryAdmissionServer(t)
	_, node := sentryAdmissionConnection(t, resources, map[string]any{"hostedApp": true, "installationUUID": "install-1"})

	var receiptsBefore int64
	require.NoError(t, database.Conn().Model(&models.SentryWebhookReceipt{}).Count(&receiptsBefore).Error)
	bad := httptest.NewRecorder()
	server.HandleSentryAppWebhook(bad, signedSentryRequest("/api/v1/sentry/app/webhook", []byte(issueWebhookBody), "wrong"))
	assert.Equal(t, http.StatusBadRequest, bad.Code)
	assert.Empty(t, sentryNodeEvents(t, node))
	var receiptsAfter int64
	require.NoError(t, database.Conn().Model(&models.SentryWebhookReceipt{}).Count(&receiptsAfter).Error)
	assert.Equal(t, receiptsBefore, receiptsAfter)
}

func TestSentryWebhookCanceledDuringAdmission(t *testing.T) {
	resources, server := sentryAdmissionServer(t)
	metadata := map[string]any{"hostedApp": true, "installationUUID": "install-1"}
	_, firstNode := sentryAdmissionConnection(t, resources, metadata)
	_, secondNode := sentryAdmissionConnection(t, resources, metadata)
	transport := bindSentryWebhookTestClient(t)
	logs := captureSentryWebhookLogs(t)
	req := signedSentryRequest("/api/v1/sentry/app/webhook", []byte(issueWebhookBody), "csecret")
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()

	var receiptID uuid.UUID
	var canceledAfterEventInsert bool
	create := database.Conn().Callback().Create()
	const callback = "cancel_sentry_admission_after_event_insert"
	require.NoError(t, create.After("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Error != nil || tx.RowsAffected != 1 {
			return
		}
		switch row := tx.Statement.Dest.(type) {
		case *models.SentryWebhookReceipt:
			receiptID = row.ID
		case *models.CanvasEvent:
			if row.WorkflowID != firstNode.WorkflowID && row.WorkflowID != secondNode.WorkflowID {
				return
			}
			assert.NotEqual(t, uuid.Nil, receiptID, "receipt must be inserted before the event")
			// The second connection still needs to dispatch after cancellation.
			canceledAfterEventInsert = true
			cancel()
		}
	}))
	t.Cleanup(func() { require.NoError(t, create.Remove(callback)) })

	rec := httptest.NewRecorder()
	server.HandleSentryAppWebhook(rec, req.WithContext(ctx))

	require.True(t, canceledAfterEventInsert, "request did not reach the cancellation point")
	assert.Equal(t, statusClientClosedRequest, rec.Code)
	assert.Empty(t, rec.Header().Get(sentryintegration.HeaderWebhookReceipt))
	assert.Nil(t, transport.lastEvent)
	assert.Empty(t, sentryNodeEvents(t, firstNode))
	assert.Empty(t, sentryNodeEvents(t, secondNode))
	assert.ErrorIs(t, database.Conn().First(&models.SentryWebhookReceipt{}, receiptID).Error, gorm.ErrRecordNotFound)
	entry := sentryWebhookLogLine(t, logs.String(), "Sentry webhook request canceled")
	assert.Equal(t, "INFO", entry["severity"])
	assert.Equal(t, "issue", entry["hook_resource"])
	assert.EqualValues(t, statusClientClosedRequest, entry["status"])
}

func TestSentryDirectWebhookCanceledDuringAuthentication(t *testing.T) {
	resources, server := sentryAdmissionServer(t)
	integration, node := sentryAdmissionConnection(t, resources, map[string]any{})
	integrationCtx := contexts.NewIntegrationContext(database.Conn(), nil, integration, resources.Encryptor, resources.Registry, nil)
	require.NoError(t, integrationCtx.SetSecret("clientSecret", []byte("direct-secret")))
	transport := bindSentryWebhookTestClient(t)
	req := sentryConnectionRequest(integration, []byte(issueWebhookBody), "direct-secret")
	rec := httptest.NewRecorder()

	serveCanceledSentryWebhook(rec, req, server.HandleIntegrationRequest)

	assert.Equal(t, statusClientClosedRequest, rec.Code)
	assert.Nil(t, transport.lastEvent)
	assert.Empty(t, sentryNodeEvents(t, node))
}

func TestSentryDirectWebhookAdmitsOnlyVerifiedEvents(t *testing.T) {
	resources, server := sentryAdmissionServer(t)
	integration, node := sentryAdmissionConnection(t, resources, map[string]any{})
	integrationCtx := contexts.NewIntegrationContext(database.Conn(), nil, integration, resources.Encryptor, resources.Registry, nil)
	require.NoError(t, integrationCtx.SetSecret("clientSecret", []byte("direct-secret")))

	bad := httptest.NewRecorder()
	server.HandleIntegrationRequest(bad, sentryConnectionRequest(integration, []byte(issueWebhookBody), "csecret"))
	assert.Equal(t, http.StatusForbidden, bad.Code)
	assert.Empty(t, sentryNodeEvents(t, node))

	good := httptest.NewRecorder()
	server.HandleIntegrationRequest(good, sentryConnectionRequest(integration, []byte(issueWebhookBody), "direct-secret"))
	require.Equal(t, http.StatusOK, good.Code)
	events := sentryNodeEvents(t, node)
	require.Len(t, events, 1)
	_, ok := sentryintegration.ReceiptIDFromEventData(events[0].Data.Data())
	assert.True(t, ok)
}

func TestSentryDirectWebhookDoesNotWaitForIssueAPI(t *testing.T) {
	resources, server := sentryAdmissionServer(t)
	var apiCalls atomic.Int64
	issueAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		apiCalls.Add(1)
		time.Sleep(3 * time.Second)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(issueAPI.Close)

	integration, node := sentryAdmissionConnection(t, resources, map[string]any{})
	integration.Configuration = datatypes.NewJSONType(map[string]any{
		"baseUrl": issueAPI.URL, "userToken": "token",
	})
	require.NoError(t, database.Conn().Save(integration).Error)
	integrationCtx := contexts.NewIntegrationContext(database.Conn(), nil, integration, resources.Encryptor, resources.Registry, nil)
	require.NoError(t, integrationCtx.SetSecret("clientSecret", []byte("direct-secret")))

	started := time.Now()
	recorder := httptest.NewRecorder()
	server.HandleIntegrationRequest(recorder, sentryConnectionRequest(integration, []byte(issueWebhookBody), "direct-secret"))

	require.Equal(t, http.StatusOK, recorder.Code)
	assert.Less(t, time.Since(started), 2*time.Second)
	assert.Zero(t, apiCalls.Load())
	require.Len(t, sentryNodeEvents(t, node), 1)
}

func TestSentryDirectWebhookFailsAdmissionWhenEventCannotPersist(t *testing.T) {
	resources, server := sentryAdmissionServer(t)
	integration, node := sentryAdmissionConnection(t, resources, map[string]any{})
	integrationCtx := contexts.NewIntegrationContext(database.Conn(), nil, integration, resources.Encryptor, resources.Registry, nil)
	require.NoError(t, integrationCtx.SetSecret("clientSecret", []byte("direct-secret")))

	t.Setenv("SUPERPLANE_MAX_PAYLOAD_SIZE", "128")
	var receiptsBefore int64
	require.NoError(t, database.Conn().Model(&models.SentryWebhookReceipt{}).Count(&receiptsBefore).Error)
	recorder := httptest.NewRecorder()
	server.HandleIntegrationRequest(recorder, sentryConnectionRequest(integration, []byte(issueWebhookBody), "direct-secret"))

	assert.Equal(t, http.StatusInternalServerError, recorder.Code)
	assert.Empty(t, sentryNodeEvents(t, node))
	var receiptsAfter int64
	require.NoError(t, database.Conn().Model(&models.SentryWebhookReceipt{}).Count(&receiptsAfter).Error)
	assert.Equal(t, receiptsBefore, receiptsAfter)
}

func TestSentryHostedInstallWebhookStoresUnclaimedGrant(t *testing.T) {
	_, server := sentryAdmissionServer(t)
	installationUUID := uuid.NewString()
	body := []byte(`{"action":"created","installation":{"uuid":"` + installationUUID + `"},` +
		`"data":{"installation":{"uuid":"` + installationUUID + `","code":"grant-code","organization":{"slug":"acme"}}}}`)
	request := signedSentryRequest("/api/v1/sentry/app/webhook", body, "csecret")
	request.Header.Set("Sentry-Hook-Resource", "installation")

	recorder := httptest.NewRecorder()
	server.HandleSentryAppWebhook(recorder, request)

	require.Equal(t, http.StatusOK, recorder.Code)
	digest := sha256.Sum256([]byte("grant-code"))
	grant, err := models.FindSentryAppInstallGrant(database.Conn(), installationUUID, hex.EncodeToString(digest[:]), time.Now())
	require.NoError(t, err)
	require.NotNil(t, grant)
	assert.Equal(t, "acme", grant.OrganizationSlug)
	assert.Empty(t, grant.AccessToken)
}

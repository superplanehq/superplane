package public

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	workercontexts "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	sentrytest "github.com/superplanehq/superplane/test/support/sentry"
	"gorm.io/datatypes"
)

func Test__HandleLinearAppWebhook__DeliversIssueToTheTeamTrigger(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	const appSecret = "linear-app-webhook-secret"
	t.Setenv(config.EnvLinearOAuthClientID, "hosted-client")
	t.Setenv(config.EnvLinearOAuthClientSecret, "hosted-secret")
	t.Setenv(config.EnvLinearOAuthWebhookSecret, appSecret)

	r.Registry.Triggers["linear.onIssue"] = &linear.OnIssue{}
	server := linearAppWebhookServer(t, r)

	integration := readyLinearIntegration(t, r, "org-1", "acme")
	webhookID := readyLinearAppWebhook(t, r, integration, "team-1")

	now := time.Now()
	for _, tc := range []struct {
		name      string
		timestamp any
	}{
		{name: "stale", timestamp: now.Add(-9 * time.Hour).UnixMilli()},
		{name: "missing"},
		{name: "malformed", timestamp: "not a timestamp"},
		{name: "future", timestamp: now.Add(2 * time.Minute).UnixMilli()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := linearIssueWebhookBody(t, tc.timestamp)
			response := postLinearAppWebhook(server, body, linearSignature(body, appSecret))
			assert.Equal(t, http.StatusForbidden, response.Code)
		})
	}
	var events []models.CanvasEvent
	require.NoError(t, database.Conn().Where("node_id = ?", "trigger-1").Find(&events).Error)
	require.Empty(t, events)

	body := linearIssueWebhookBody(t, now.Add(-7*time.Hour-time.Minute).UnixMilli())
	response := postLinearAppWebhook(server, body, linearSignature(body, appSecret))
	require.Equal(t, http.StatusOK, response.Code)

	require.NoError(t, database.Conn().Where("node_id = ?", "trigger-1").Find(&events).Error)
	require.Len(t, events, 1)
	assert.Equal(t, "default", events[0].Channel)

	var receipts []models.LinearWebhookReceipt
	require.NoError(t, database.Conn().Where("webhook_id = ?", webhookID).Find(&receipts).Error)
	require.Len(t, receipts, 1)
	assert.Equal(t, models.LinearWebhookOutcomeAccepted, receipts[0].Outcome)

	otherTeam := []byte(`{
		"action": "create",
		"type": "Issue",
		"organizationId": "org-1",
		"url": "https://linear.app/acme/issue/OPS-1",
		"data": {"id": "issue-2", "teamId": "team-2", "team": {"id": "team-2", "key": "OPS"}}
	}`)
	otherTeam = withLinearTimestamp(t, otherTeam, now.UnixMilli())
	ignored := postLinearAppWebhook(server, otherTeam, linearSignature(otherTeam, appSecret))
	require.Equal(t, http.StatusOK, ignored.Code)
	require.NoError(t, database.Conn().Where("node_id = ?", "trigger-1").Find(&events).Error)
	assert.Len(t, events, 1)
}

func Test__HandleLinearAppWebhook__AcknowledgesUnverifiedDeliveries(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	t.Setenv(config.EnvLinearOAuthClientID, "hosted-client")
	t.Setenv(config.EnvLinearOAuthClientSecret, "hosted-secret")
	t.Setenv(config.EnvLinearOAuthWebhookSecret, "linear-app-webhook-secret")
	r.Registry.Integrations["linear"] = &linear.Linear{}
	r.Registry.Triggers["linear.onIssue"] = &linear.OnIssue{}
	server := linearAppWebhookServer(t, r)

	signedApp := readyLinearIntegration(t, r, "signed-app", "signed-app")
	readyLinearAppWebhook(t, r, signedApp, "team-1")

	// Custom OAuth credentials keep the legacy connection independent of the hosted app secret.
	legacy := readyLinearIntegration(t, r, "legacy", "legacy")
	clientSecret, err := r.Encryptor.Encrypt(t.Context(), []byte("legacy-client-secret"), []byte(legacy.ID.String()))
	require.NoError(t, err)
	metadata := legacy.Metadata.Data()
	delete(metadata, "hostedOAuth")
	require.NoError(t, database.DB(t.Context()).Model(legacy).Updates(map[string]any{
		"metadata": datatypes.NewJSONType(metadata),
		"configuration": datatypes.NewJSONType(map[string]any{
			"clientId":     "legacy-client",
			"clientSecret": base64.StdEncoding.EncodeToString(clientSecret),
		}),
	}).Error)
	readyLinearAppWebhook(t, r, legacy, "team-1")

	for _, workspace := range []string{"unknown", "legacy", "signed-app"} {
		body := []byte(fmt.Sprintf(`{
			"action": "create",
			"type": "Issue",
			"organizationId": %q,
			"data": {"id": "issue-1", "teamId": "team-1"}
		}`, workspace))
		for _, delivery := range []struct{ name, signature string }{
			{name: "missing signature"},
			{name: "nonmatching signature", signature: linearSignature(body, "wrong-secret")},
		} {
			t.Run(workspace+"/"+delivery.name, func(t *testing.T) {
				response := postLinearAppWebhook(server, body, delivery.signature)
				assert.Equal(t, http.StatusOK, response.Code)
				assert.Empty(t, response.Body.String())

				var events []models.CanvasEvent
				require.NoError(t, database.DB(t.Context()).Where("node_id = ?", "trigger-1").Find(&events).Error)
				assert.Empty(t, events)
			})
		}
	}
}

func Test__HandleLinearAppWebhook__DoesNotReplayAFilteredDelivery(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	const appSecret = "linear-app-webhook-secret"
	t.Setenv(config.EnvLinearOAuthClientID, "hosted-client")
	t.Setenv(config.EnvLinearOAuthClientSecret, "hosted-secret")
	t.Setenv(config.EnvLinearOAuthWebhookSecret, appSecret)

	r.Registry.Triggers["linear.onIssue"] = &linear.OnIssue{}
	server := linearAppWebhookServer(t, r)
	integration := readyLinearIntegration(t, r, "org-1", "acme")
	webhookID := readyLinearAppWebhook(t, r, integration, "team-1")

	body := withLinearTimestamp(t, []byte(`{
		"action": "update",
		"type": "Issue",
		"organizationId": "org-1",
		"url": "https://linear.app/acme/issue/ENG-1",
		"data": {"id": "issue-1", "teamId": "team-1"}
	}`), time.Now().UnixMilli())
	signature := linearSignature(body, appSecret)
	require.Equal(t, http.StatusOK, postLinearAppWebhook(server, body, signature).Code)
	receipt := requireLinearReceipt(t, webhookID)
	assert.Equal(t, models.LinearWebhookOutcomeIgnored, receipt.Outcome)
	assert.Equal(t, 1, receipt.SubscriptionCount)

	require.NoError(t, database.Conn().Model(&models.CanvasNode{}).Where("webhook_id = ?", webhookID).
		Update("configuration", datatypes.NewJSONType(map[string]any{"team": "team-1", "actions": []string{"update"}})).Error)
	require.Equal(t, http.StatusOK, postLinearAppWebhook(server, body, signature).Code)
	assert.Equal(t, receipt.ID, requireLinearReceipt(t, webhookID).ID)

	var events []models.CanvasEvent
	require.NoError(t, database.Conn().Where("node_id = ?", "trigger-1").Find(&events).Error)
	assert.Empty(t, events)
}

func Test__HandleLinearAppWebhook__ConcurrentCopies(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	const appSecret = "linear-app-webhook-secret"
	t.Setenv(config.EnvLinearOAuthClientID, "hosted-client")
	t.Setenv(config.EnvLinearOAuthClientSecret, "hosted-secret")
	t.Setenv(config.EnvLinearOAuthWebhookSecret, appSecret)

	server := linearAppWebhookServer(t, r)
	integration := readyLinearIntegration(t, r, "org-1", "acme")
	body := linearIssueWebhookBody(t, time.Now().UnixMilli())
	signature := linearSignature(body, appSecret)

	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	releaseFirst := sync.OnceFunc(func() { close(release) })
	defer releaseFirst()
	const blockingTrigger = "linear-blocking-trigger"
	r.Registry.Triggers[blockingTrigger] = impl.NewDummyTrigger(impl.DummyTriggerOptions{
		Name: blockingTrigger,
		HandleWebhookFunc: func(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
			code, response, err := (&linear.OnIssue{}).HandleWebhook(ctx)
			entered <- struct{}{}
			<-release
			return code, response, err
		},
	})
	webhookID := readyLinearSubscription(t, r, integration, linearSubscription{
		nodeID:        "trigger-1",
		teamID:        "team-1",
		resourceType:  linear.IssueResourceType,
		triggerName:   blockingTrigger,
		configuration: map[string]any{"team": "team-1", "actions": []string{"create"}},
	})
	responses := make(chan int, 2)
	post := func() { responses <- postLinearAppWebhook(server, body, signature).Code }
	go post()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first delivery did not reach the trigger")
	}
	go post()
	// Keep the first request open until the second reaches admission or the trigger.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var waiting bool
		assert.NoError(c, database.Conn().Raw(`SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE datname = current_database()
			AND wait_event_type = 'Lock' AND wait_event = 'advisory'
		)`).Scan(&waiting).Error)
		assert.True(c, waiting || len(entered) > 0)
	}, 5*time.Second, 10*time.Millisecond)
	releaseFirst()
	for range 2 {
		select {
		case code := <-responses:
			assert.Equal(t, http.StatusOK, code)
		case <-time.After(5 * time.Second):
			t.Fatal("delivery did not finish")
		}
	}

	receipt := requireLinearReceipt(t, webhookID)
	assert.Equal(t, models.LinearWebhookOutcomeAccepted, receipt.Outcome)
	var events []models.CanvasEvent
	require.NoError(t, database.Conn().Where("node_id = ?", "trigger-1").Find(&events).Error)
	require.Len(t, events, 1)
	payload := events[0].Data.Data().(map[string]any)["data"].(map[string]any)
	assert.Equal(t, receipt.ID.String(), payload[linear.ReceiptField])

	direct := execRequest(server, requestParams{
		method: "POST",
		path:   "/webhooks/" + webhookID.String(),
		body:   body,
		headers: map[string]string{
			linear.EventHeader:     linear.IssueResourceType,
			linear.SignatureHeader: signature,
		},
	})
	assert.Equal(t, http.StatusNotFound, direct.Code)
	require.NoError(t, database.Conn().Where("node_id = ?", "trigger-1").Find(&events).Error)
	assert.Len(t, events, 1)
}

func Test__HandleLinearAppWebhook__RoutesAttachmentByParentIssue(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	const appSecret = "linear-app-webhook-secret"
	t.Setenv(config.EnvLinearOAuthClientID, "hosted-client")
	t.Setenv(config.EnvLinearOAuthClientSecret, "hosted-secret")
	t.Setenv(config.EnvLinearOAuthWebhookSecret, appSecret)

	r.Registry.Triggers["linear.onIssueAttachment"] = &linear.OnIssueAttachment{}
	server := linearAppWebhookServer(t, r)

	body := linearAttachmentWebhookBody(t)
	var payload struct {
		OrganizationID string `json:"organizationId"`
	}
	require.NoError(t, json.Unmarshal(body, &payload))

	integration := readyLinearIntegration(t, r, payload.OrganizationID, "acme")
	readyLinearSubscription(t, r, integration, linearSubscription{
		nodeID:       "trigger-attachment",
		teamID:       "team-1",
		resourceType: linear.AttachmentResourceType,
		triggerName:  "linear.onIssueAttachment",
		configuration: map[string]any{
			"team":    "team-1",
			"actions": []string{"create"},
		},
	})

	response := postLinearAppEvent(server, linear.AttachmentResourceType, body, linearSignature(body, appSecret))
	require.Equal(t, http.StatusOK, response.Code)

	var events []models.CanvasEvent
	require.NoError(t, database.Conn().Where("node_id = ?", "trigger-attachment").Find(&events).Error)
	require.Len(t, events, 1)
}

func Test__HandleLinearAppWebhook__IgnoresAnAttachmentWithNoAttachmentTrigger(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	const appSecret = "linear-app-webhook-secret"
	t.Setenv(config.EnvLinearOAuthClientID, "hosted-client")
	t.Setenv(config.EnvLinearOAuthClientSecret, "hosted-secret")
	t.Setenv(config.EnvLinearOAuthWebhookSecret, appSecret)

	r.Registry.Triggers["linear.onIssue"] = &linear.OnIssue{}
	server := linearAppWebhookServer(t, r)

	integration := readyLinearIntegration(t, r, "org-1", "acme")
	readyLinearAppWebhook(t, r, integration, "team-1")

	body := []byte(`{
		"action": "create",
		"type": "Attachment",
		"organizationId": "org-1",
		"url": "https://linear.app/acme/issue/ENG-1",
		"data": {"id": "attachment-1", "issueId": "issue-1"}
	}`)
	body = withLinearTimestamp(t, body, time.Now().UnixMilli())

	response := postLinearAppEvent(server, linear.AttachmentResourceType, body, linearSignature(body, appSecret))
	require.Equal(t, http.StatusOK, response.Code)

	var events []models.CanvasEvent
	require.NoError(t, database.Conn().Where("node_id = ?", "trigger-1").Find(&events).Error)
	assert.Empty(t, events)
}

func Test__HandleLinearAppWebhook__AttachmentLookupLeavesTheDatabaseAvailable(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	const appSecret = "linear-app-webhook-secret"
	t.Setenv(config.EnvLinearOAuthClientID, "hosted-client")
	t.Setenv(config.EnvLinearOAuthClientSecret, "hosted-secret")
	t.Setenv(config.EnvLinearOAuthWebhookSecret, appSecret)

	pool, err := database.Conn().DB()
	require.NoError(t, err)
	var policyDBError error
	policyChecks := 0
	deliveryStarted := false
	r.Registry, err = registry.NewRegistry(r.Encryptor, registry.HTTPOptions{
		PolicyResolver: func() (registry.HTTPPolicy, error) {
			if !deliveryStarted {
				return registry.HTTPPolicy{}, nil
			}
			policyChecks++
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			policyDBError = pool.PingContext(ctx)
			return registry.HTTPPolicy{}, errors.New("policy unavailable")
		},
	})
	require.NoError(t, err)
	server := linearAppWebhookServer(t, r)
	integration := readyLinearIntegration(t, r, "org-1", "acme")
	integrationCtx := workercontexts.NewIntegrationContext(database.Conn(), nil, integration, r.Encryptor, r.Registry, nil)
	require.NoError(t, integrationCtx.SetSecret(linear.OAuthAccessToken, []byte("test-token")))
	webhookID := readyLinearSubscription(t, r, integration, linearSubscription{
		nodeID:        "trigger-attachment",
		teamID:        "team-1",
		resourceType:  linear.AttachmentResourceType,
		triggerName:   "linear.onIssueAttachment",
		configuration: map[string]any{"team": "team-1", "actions": []string{"create"}},
	})
	body := withLinearTimestamp(t, []byte(`{
		"action": "create",
		"type": "Attachment",
		"organizationId": "org-1",
		"data": {"id": "attachment-1", "issueId": "issue-1", "teamId": "team-1"}
	}`), time.Now().UnixMilli())
	maxOpen := pool.Stats().MaxOpenConnections
	pool.SetMaxOpenConns(1)
	defer pool.SetMaxOpenConns(maxOpen)

	deliveryStarted = true
	response := postLinearAppEvent(server, linear.AttachmentResourceType, body, linearSignature(body, appSecret))
	require.Equal(t, http.StatusOK, response.Code)
	assert.Equal(t, 1, policyChecks)
	assert.NoError(t, policyDBError, "the HTTP policy can check out the only database connection")

	var events []models.CanvasEvent
	require.NoError(t, database.Conn().Where("node_id = ?", "trigger-attachment").Find(&events).Error)
	require.Len(t, events, 1)
	attachment := events[0].Data.Data().(map[string]any)["data"].(map[string]any)["data"].(map[string]any)
	assert.Equal(t, "attachment-1", attachment["id"])
	assert.NotContains(t, attachment, "issue")

	t.Run("processed delivery", func(t *testing.T) {
		policyChecks = 0
		response := postLinearAppEvent(server, linear.AttachmentResourceType, body, linearSignature(body, appSecret))
		require.Equal(t, http.StatusOK, response.Code)
		assert.Zero(t, policyChecks)
		assert.Equal(t, models.LinearWebhookOutcomeAccepted, requireLinearReceipt(t, webhookID).Outcome)
	})

	t.Run("action excluded", func(t *testing.T) {
		policyChecks = 0
		update := withLinearTimestamp(t, []byte(`{
			"action": "update",
			"type": "Attachment",
			"organizationId": "org-1",
			"data": {"id": "attachment-1", "issueId": "issue-1", "teamId": "team-1"}
		}`), time.Now().UnixMilli())
		response := postLinearAppEvent(server, linear.AttachmentResourceType, update, linearSignature(update, appSecret))
		require.Equal(t, http.StatusOK, response.Code)
		assert.Zero(t, policyChecks)
		receipts := linearReceipts(t, webhookID)
		require.Len(t, receipts, 2)
		assert.ElementsMatch(t, []string{models.LinearWebhookOutcomeAccepted, models.LinearWebhookOutcomeIgnored}, []string{receipts[0].Outcome, receipts[1].Outcome})
	})
}

func Test__HandleLinearAppWebhook__DoesNotRepeatASuccessfulSubscription(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()

	const appSecret = "linear-app-webhook-secret"
	t.Setenv(config.EnvLinearOAuthClientID, "hosted-client")
	t.Setenv(config.EnvLinearOAuthClientSecret, "hosted-secret")
	t.Setenv(config.EnvLinearOAuthWebhookSecret, appSecret)

	r.Registry.Triggers["linear.onIssue"] = &linear.OnIssue{}
	server := linearAppWebhookServer(t, r)

	integration := readyLinearIntegration(t, r, "org-1", "acme")
	goodWebhook := readyLinearAppWebhook(t, r, integration, "team-1")
	const retryTrigger = "linear-retry-trigger"
	retryWebhook := readyLinearSubscription(t, r, integration, linearSubscription{
		nodeID:       "trigger-bad",
		teamID:       "team-1",
		resourceType: linear.IssueResourceType,
		triggerName:  retryTrigger,
		configuration: map[string]any{
			"team":    "team-1",
			"actions": []string{"create"},
		},
	})

	failedAfterEmit := false
	triggerError := errors.New("admission failed after event emission")
	r.Registry.Triggers[retryTrigger] = impl.NewDummyTrigger(impl.DummyTriggerOptions{
		Name: retryTrigger,
		HandleWebhookFunc: func(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
			code, response, err := (&linear.OnIssue{}).HandleWebhook(ctx)
			if err != nil {
				return code, response, err
			}
			failedAfterEmit = true
			return http.StatusInternalServerError, nil, triggerError
		},
	})
	body := linearIssueWebhookBody(t, time.Now().UnixMilli())

	transport := sentrytest.BindHub(t)
	first := postLinearAppWebhook(server, body, linearSignature(body, appSecret))
	require.Equal(t, http.StatusInternalServerError, first.Code)
	require.True(t, failedAfterEmit)
	assert.NotContains(t, first.Body.String(), triggerError.Error())

	var events []models.CanvasEvent
	require.NoError(t, database.Conn().Where("node_id IN ?", []string{"trigger-1", "trigger-bad"}).Find(&events).Error)
	require.Len(t, events, 1)
	assert.Equal(t, "trigger-1", events[0].NodeID)
	assert.Equal(t, models.LinearWebhookOutcomeFailed, requireLinearReceipt(t, retryWebhook).Outcome)
	var failedNode models.CanvasNode
	require.NoError(t, database.Conn().Where("webhook_id = ?", retryWebhook).First(&failedNode).Error)
	reports := transport.Events()
	if assert.Len(t, reports, 1) {
		report := reports[0]
		assert.Contains(t, sentrytest.ExceptionText(report), triggerError.Error())
		assert.Equal(t, retryWebhook.String(), report.Tags["webhook_id"])
		assert.Equal(t, failedNode.NodeID, report.Tags["node_id"])
		assert.Equal(t, failedNode.WorkflowID.String(), report.Tags["canvas_id"])
		assert.Equal(t, r.Organization.ID.String(), report.Tags["organization_id"])
		if report.Request != nil {
			assert.Empty(t, report.Request.Data)
		}
	}

	r.Registry.Triggers[retryTrigger] = &linear.OnIssue{}
	retry := postLinearAppWebhook(server, body, linearSignature(body, appSecret))
	require.Equal(t, http.StatusOK, retry.Code)
	require.NoError(t, database.Conn().Where("node_id IN ?", []string{"trigger-1", "trigger-bad"}).Find(&events).Error)
	require.Len(t, events, 2)
	assert.ElementsMatch(t, []string{"trigger-1", "trigger-bad"}, []string{events[0].NodeID, events[1].NodeID})

	assert.Equal(t, models.LinearWebhookOutcomeAccepted, requireLinearReceipt(t, goodWebhook).Outcome)
	receipts := linearReceipts(t, retryWebhook)
	require.Len(t, receipts, 2)
	assert.ElementsMatch(t, []string{models.LinearWebhookOutcomeFailed, models.LinearWebhookOutcomeAccepted}, []string{receipts[0].Outcome, receipts[1].Outcome})
}

func readyLinearIntegration(t *testing.T, r *support.ResourceRegistry, organizationID, urlKey string) *models.Integration {
	t.Helper()

	integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "linear", "linear-"+uuid.NewString()[:8], nil)
	require.NoError(t, err)
	require.NoError(t, database.Conn().Model(integration).Updates(map[string]any{
		"state": models.IntegrationStateReady,
		"metadata": datatypes.NewJSONType(map[string]any{
			"organizationId": organizationID,
			"urlKey":         urlKey,
			"hostedOAuth":    true,
			"teams":          []map[string]any{{"id": "team-1", "key": "ENG", "name": "Engineering"}},
		}),
	}).Error)
	return integration
}

type linearSubscription struct {
	nodeID        string
	teamID        string
	resourceType  string
	triggerName   string
	configuration map[string]any
}

func readyLinearAppWebhook(t *testing.T, r *support.ResourceRegistry, integration *models.Integration, teamID string) uuid.UUID {
	t.Helper()
	return readyLinearSubscription(t, r, integration, linearSubscription{
		nodeID:        "trigger-1",
		teamID:        teamID,
		resourceType:  linear.IssueResourceType,
		triggerName:   "linear.onIssue",
		configuration: map[string]any{"team": teamID, "actions": []string{"create"}},
	})
}

func readyLinearSubscription(t *testing.T, r *support.ResourceRegistry, integration *models.Integration, spec linearSubscription) uuid.UUID {
	t.Helper()

	webhookID := uuid.New()
	require.NoError(t, database.Conn().Create(&models.Webhook{
		ID:                webhookID,
		State:             models.WebhookStateReady,
		Secret:            []byte("not-the-app-secret"),
		AppInstallationID: &integration.ID,
		Configuration: datatypes.NewJSONType[any](map[string]any{
			"teamId":       spec.teamID,
			"resourceType": spec.resourceType,
		}),
		Metadata: datatypes.NewJSONType[any](map[string]any{"appLevel": true}),
	}).Error)

	canvas, _ := support.CreateCanvas(
		t,
		r.Organization.ID,
		r.User,
		[]models.CanvasNode{
			{
				NodeID:        spec.nodeID,
				Name:          spec.nodeID,
				Type:          models.NodeTypeTrigger,
				Ref:           datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: spec.triggerName}}),
				Configuration: datatypes.NewJSONType(spec.configuration),
			},
		},
		nil,
	)
	require.NoError(t, database.Conn().
		Model(&models.CanvasNode{}).
		Where("workflow_id = ?", canvas.ID).
		Where("node_id = ?", spec.nodeID).
		Updates(map[string]any{
			"webhook_id":          webhookID,
			"app_installation_id": integration.ID,
		}).
		Error)
	return webhookID
}

func linearAppWebhookServer(t *testing.T, r *support.ResourceRegistry) *Server {
	t.Helper()
	signer := jwt.NewSigner("test")
	server, err := NewServer(
		r.Encryptor,
		r.Registry,
		signer,
		support.NewOIDCProvider(),
		"",
		"http://localhost",
		"http://localhost",
		"test",
		"/app/templates",
		r.AuthService, false,
		nil,
	)
	require.NoError(t, err)
	return server
}

func linearAttachmentWebhookBody(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../integrations/linear/example_data_on_issue_attachment.json")
	require.NoError(t, err)

	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(raw, &envelope))
	require.NotEmpty(t, envelope.Data)
	return withLinearTimestamp(t, envelope.Data, time.Now().UnixMilli())
}

func linearIssueWebhookBody(t *testing.T, timestamp any) []byte {
	t.Helper()
	return withLinearTimestamp(t, []byte(`{
		"action": "create",
		"type": "Issue",
		"organizationId": "org-1",
		"url": "https://linear.app/acme/issue/ENG-1",
		"data": {"id": "issue-1", "identifier": "ENG-1", "teamId": "team-1", "team": {"id": "team-1", "key": "ENG"}}
	}`), timestamp)
}

func withLinearTimestamp(t *testing.T, raw []byte, timestamp any) []byte {
	t.Helper()
	var body map[string]any
	require.NoError(t, json.Unmarshal(raw, &body))
	if timestamp != nil {
		body["webhookTimestamp"] = timestamp
	}
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	return encoded
}

func postLinearAppWebhook(server *Server, body []byte, signature string) *httptest.ResponseRecorder {
	return postLinearAppEvent(server, linear.IssueResourceType, body, signature)
}

func postLinearAppEvent(server *Server, eventType string, body []byte, signature string) *httptest.ResponseRecorder {
	headers := map[string]string{linear.EventHeader: eventType}
	if signature != "" {
		headers[linear.SignatureHeader] = signature
	}

	return execRequest(server, requestParams{
		method:  "POST",
		path:    "/linear/webhook",
		body:    body,
		headers: headers,
	})
}

func linearSignature(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

package contexts

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/pulls"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"gorm.io/datatypes"
)

func TestManualCustomAutomationIgnoresPullRequestWebhooks(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	canvas, nodes := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{
		{
			NodeID: "on-pull-request",
			Type:   models.NodeTypeTrigger,
			Ref: datatypes.NewJSONType(models.NodeRef{
				Trigger: &models.TriggerRef{Name: "github.onPullRequest"},
			}),
			Metadata: datatypes.NewJSONType(map[string]any{
				models.FactoryAppTemplateMetadataKey: map[string]any{
					"id":        models.FactoryAppTemplateCustomAutomationID,
					"startMode": "manual",
				},
			}),
		},
	}, nil)
	node := nodes[0]
	events := NewEventContext(db, &node, nil, nil)

	require.NoError(t, events.Emit("github.pullRequest", map[string]any{
		"pullRequest": map[string]any{"id": "tracked-pr"},
		"workOrder":   map[string]any{"id": r.User.String()},
		"pull_request": map[string]any{
			"head": map[string]any{"sha": "abc123"},
		},
	}))
	require.NoError(t, events.Emit("factory.customAutomation", map[string]any{"manual": true}))
	require.NoError(t, events.Emit("factory.customAutomation", map[string]any{"manual": true}))

	var count int64
	require.NoError(t, db.Model(&models.CanvasEvent{}).Where("workflow_id = ?", canvas.ID).Count(&count).Error)
	assert.EqualValues(t, 2, count)
}

func TestCustomAutomationGitHubPullRequestActivityStartsWithoutATask(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, "Workspace", "", "")
	require.NoError(t, err)
	integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, models.ProviderGitHub, "GitHub", nil)
	require.NoError(t, err)
	require.NoError(t, db.Model(integration).Update("state", models.IntegrationStateReady).Error)
	host, repository, integrationID := models.ProviderGitHub, "acme/app", integration.ID.String()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSProvider: &host, AppRepository: &repository, VCSIntegrationID: &integrationID}))
	config := map[string]any{"workspaceActivity": true, "repository": repository, "actions": []any{"opened", "closed"}}
	canvas, nodes := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "github-pr-activity", Type: models.NodeTypeTrigger, AppInstallationID: &integration.ID,
		Ref:           datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "github.onPullRequest"}}),
		Configuration: datatypes.NewJSONType(config),
		Metadata:      datatypes.NewJSONType(models.FactoryAppTemplateMetadataFor(models.FactoryAppTemplateCustomAutomationID, 1, host)),
	}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	require.NoError(t, canvas.SetColumnKey(db, models.CanvasColumnKeyVerify))
	var admitted []models.CanvasEvent
	node := nodes[0]
	const secret = "test-webhook-secret"
	deliver := func(action, repo string, valid bool) {
		t.Helper()
		body := []byte(fmt.Sprintf(`{"action":%q,"repository":{"full_name":%q},"pull_request":{"number":42,"head":{"sha":"same-head"}}}`, action, repo))
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		headers := http.Header{}
		headers.Set("X-GitHub-Event", "pull_request")
		headers.Set("X-GitHub-Delivery", action)
		if valid {
			headers.Set("X-Hub-Signature-256", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		}
		code, _, err := (&pulls.OnPullRequest{}).HandleWebhook(core.WebhookRequestContext{
			Body: body, Headers: headers, Configuration: config, Logger: logrus.NewEntry(logrus.New()),
			Webhook: &testcontexts.NodeWebhookContext{Secret: secret},
			Events:  NewEventContext(db, &node, nil, func(events []models.CanvasEvent) { admitted = append(admitted, events...) }),
		})
		if valid {
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, code)
		} else {
			require.Error(t, err)
			require.Equal(t, http.StatusForbidden, code)
		}
	}
	deliver("opened", repository, false)
	deliver("opened", "acme/other", true)
	deliver("synchronize", repository, true)
	wrongIntegration := uuid.New()
	node.AppInstallationID = &wrongIntegration
	deliver("opened", repository, true)
	require.Empty(t, admitted)
	node.AppInstallationID = &integration.ID
	deliver("opened", repository, true)
	deliver("opened", repository, true)
	deliver("closed", repository, true)
	require.Len(t, admitted, 2)
	for i, expected := range []string{"opened", "closed"} {
		event := &admitted[i]
		run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, event)
		require.NoError(t, err)
		assert.Empty(t, run.FactoryContext.Data().WorkOrderID)
		persisted, err := models.FindCanvasEventInTransaction(db, event.ID)
		require.NoError(t, err)
		payload := models.RootEventSourcePayload(persisted.Data.Data()).(map[string]any)
		assert.Equal(t, expected, payload["body"].(map[string]any)["action"])
	}
}

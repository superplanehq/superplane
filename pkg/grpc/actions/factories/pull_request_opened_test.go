package factories

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/pulls"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"gorm.io/datatypes"
)

func TestCustomAutomationPullRequestOpenedWebhook(t *testing.T) {
	r := support.Setup(t)
	for _, provider := range []string{models.ProviderGitHub, models.ProviderBitbucket} {
		t.Run(provider, func(t *testing.T) {
			db := database.DB(t.Context())
			factory := seedHandOffFactory(t, r, db)
			integration := createReadyOnboardingIntegration(t, r.Organization.ID, provider)
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSProvider: &provider, VCSIntegrationID: &integration}))
			canvas := support.CreateFactoryCanvas(t, r, factory.ID, "PR opened")
			require.NoError(t, canvas.SetColumnKey(db, models.CanvasColumnKeyVerify))
			metadata := map[string]any{"id": models.FactoryAppTemplateCustomAutomationID, "startMode": models.FactoryCustomAutomationPROpenedMode}
			node := models.CanvasNode{
				WorkflowID: canvas.ID, NodeID: "opened", Name: "On PR opened", Type: models.NodeTypeTrigger, State: models.CanvasNodeStateReady,
				Ref:               datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: prFeedbackTriggerComponent(provider)}}),
				AppInstallationID: new(uuid.MustParse(integration)), Metadata: datatypes.NewJSONType(map[string]any{models.FactoryAppTemplateMetadataKey: metadata}),
			}
			require.NoError(t, db.Create(&node).Error)
			pageURL := "https://github.com/acme/app/pull/42"
			if provider == models.ProviderBitbucket {
				pageURL = "https://bitbucket.org/acme/app/pull-requests/42"
			}
			deliver := func(repository string, number int, draft, opened bool) {
				t.Helper()
				var body []byte
				headers := http.Header{}
				var trigger core.Trigger = &pulls.OnPullRequest{}
				signature := "X-Hub-Signature-256"
				config := map[string]any{"repository": models.WorkspaceRepositoriesExpression}
				if provider == models.ProviderGitHub {
					action := "ready_for_review"
					if opened {
						action = "opened"
					}
					body = fmt.Appendf(nil, `{"action":%q,"repository":{"full_name":%q},"pull_request":{"number":%d,"draft":%t,"title":"Review changes","html_url":%q,"body":null}}`, action, repository, number, draft, pageURL)
					headers.Set("X-GitHub-Event", "pull_request")
					config["actions"] = []string{"opened", "ready_for_review"}
				} else {
					action := "updated"
					if opened {
						action = "created"
					}
					body = fmt.Appendf(nil, `{"repository":{"full_name":%q},"pullrequest":{"id":%d,"draft":%t,"title":"Review changes","links":{"html":{"href":%q}}}}`, repository, number, draft, pageURL)
					headers.Set("X-Event-Key", "pullrequest:"+action)
					config["actions"] = []string{"created", "updated"}
					trigger = &bitbucket.OnPullRequest{}
					signature = "X-Hub-Signature"
				}
				mac := hmac.New(sha256.New, []byte("test-secret"))
				mac.Write(body)
				headers.Set(signature, fmt.Sprintf("sha256=%x", mac.Sum(nil)))
				code, _, err := trigger.HandleWebhook(core.WebhookRequestContext{
					NodeID: node.NodeID, Configuration: config, Headers: headers, Body: body,
					Logger:  log.NewEntry(log.New()),
					Webhook: &testcontexts.NodeWebhookContext{Secret: "test-secret"},
					Factory: contexts.NewFactoryContext(db, canvas, nil),
				})
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, code)
			}
			deliver("acme/app", 42, true, true)
			deliver("acme/app", 42, false, false)
			deliver("acme/removed", 42, false, true)
			assert.Zero(t, countCanvasEvents(t, canvas.ID))
			metadata["includeDrafts"] = false
			require.NoError(t, db.Save(&node).Error)
			deliver("acme/app", 42, true, true)
			assert.Zero(t, countCanvasEvents(t, canvas.ID))
			deliver("acme/app", 41, false, true)
			assert.EqualValues(t, 1, countCanvasEvents(t, canvas.ID))
			metadata["includeDrafts"] = true
			require.NoError(t, db.Save(&node).Error)
			deliver("acme/app", 42, true, false)
			assert.EqualValues(t, 1, countCanvasEvents(t, canvas.ID))
			deliver("acme/app", 42, true, true)
			deliver("ACME/App", 42, true, true)
			assert.EqualValues(t, 2, countCanvasEvents(t, canvas.ID))
			var event models.CanvasEvent
			require.NoError(t, db.Where("workflow_id = ? AND dedup_key = ?", canvas.ID, "opened|"+provider+"|acme/app|42").First(&event).Error)
			payload := models.RootEventSourcePayload(event.Data.Data()).(map[string]any)
			pr := payload["pr"].(map[string]any)
			assert.Equal(t, pageURL, pr["url"])
			assert.Equal(t, provider, pr["provider"])
			assert.Equal(t, json.Number("42"), pr["number"])
			assert.Equal(t, "acme/app", pr["repository"])
			assert.Equal(t, "Review changes", pr["title"])
			assert.Equal(t, "", pr["description"])
			assert.NotContains(t, payload, "workOrder")
			mismatched := createReadyOnboardingIntegration(t, r.Organization.ID, provider)
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &mismatched}))
			deliver("acme/app", 43, false, true)
			assert.EqualValues(t, 2, countCanvasEvents(t, canvas.ID))
			order, err := factory.CreateWorkOrder(db, "Already tracked", "", &r.User, nil, nil)
			require.NoError(t, err)
			_, err = order.CreatePullRequest(db, models.FactoryPullRequestParams{Provider: provider, URL: pageURL})
			require.NoError(t, err)
			_, err = runner.ResolveArtifactRunContext(db, event.RunID)
			assert.ErrorIs(t, err, runner.ErrArtifactRunScopeNotFound)
		})
	}
}

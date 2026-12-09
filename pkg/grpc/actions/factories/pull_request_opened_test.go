package factories

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automations"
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
			stage := models.CanvasColumnKeyImplement
			if provider == models.ProviderBitbucket {
				stage = "custom-" + uuid.NewString()
			}
			require.NoError(t, canvas.SetColumnKey(db, stage))
			metadata := map[string]any{"id": models.FactoryAppTemplateCustomAutomationID, "startMode": models.FactoryCustomAutomationPROpenedMode}
			node := models.CanvasNode{
				WorkflowID: canvas.ID, NodeID: "opened", Name: "On PR opened", Type: models.NodeTypeTrigger, State: models.CanvasNodeStateReady,
				Ref:               datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: prFeedbackTriggerComponent(provider)}}),
				AppInstallationID: new(uuid.MustParse(integration)), Metadata: datatypes.NewJSONType(map[string]any{models.FactoryAppTemplateMetadataKey: metadata}),
			}
			require.NoError(t, db.Create(&node).Error)
			pageURL := "https://github.com/acme/app/pull/"
			if provider == models.ProviderBitbucket {
				pageURL = "https://bitbucket.org/acme/app/pull-requests/"
			}
			deliver := func(repository string, number int, draft, opened bool) {
				t.Helper()
				var body []byte
				headers := http.Header{}
				var trigger core.Trigger = &pulls.OnPullRequest{}
				signature := "X-Hub-Signature-256"
				config := map[string]any{"repository": models.WorkspaceRepositoriesExpression}
				url := fmt.Sprintf("%s%d", pageURL, number)
				if provider == models.ProviderGitHub {
					action := "ready_for_review"
					if opened {
						action = "opened"
					}
					body = fmt.Appendf(nil, `{"action":%q,"repository":{"full_name":%q},"pull_request":{"number":%d,"draft":%t,"title":"Review changes","html_url":%q,"body":null}}`, action, repository, number, draft, url)
					headers.Set("X-GitHub-Event", "pull_request")
					config["actions"] = []string{"opened", "ready_for_review"}
				} else {
					action := "updated"
					if opened {
						action = "created"
					}
					body = fmt.Appendf(nil, `{"repository":{"full_name":%q},"pullrequest":{"id":%d,"draft":%t,"title":"Review changes","links":{"html":{"href":%q}}}}`, repository, number, draft, url)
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
			require.NotEqual(t, uuid.Nil, event.RunID)
			payload := models.RootEventSourcePayload(event.Data.Data()).(map[string]any)
			pr := payload["pr"].(map[string]any)
			assert.Equal(t, pageURL+"42", pr["url"])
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
			_, err = order.CreatePullRequest(db, models.FactoryPullRequestParams{Provider: provider, URL: pageURL + "43"})
			require.NoError(t, err)
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integration}))
			deliver("acme/app", 43, false, true)
			assert.EqualValues(t, 3, countCanvasEvents(t, canvas.ID))
			var trackedEvent models.CanvasEvent
			require.NoError(t, db.Where("workflow_id = ? AND dedup_key = ?", canvas.ID, "opened|"+provider+"|acme/app|43").First(&trackedEvent).Error)
			_, err = runner.ResolveArtifactRunContext(db, trackedEvent.RunID)
			assert.ErrorIs(t, err, runner.ErrArtifactRunScopeNotFound)
			var reloaded models.FactoryWorkOrder
			require.NoError(t, db.First(&reloaded, "id = ?", order.ID).Error)
			assert.Equal(t, order.State, reloaded.State)
			var orders, associations int64
			require.NoError(t, db.Model(&models.FactoryWorkOrder{}).Where("factory_id = ?", factory.ID).Count(&orders).Error)
			require.NoError(t, db.Model(&models.FactoryPullRequest{}).Where("factory_id = ?", factory.ID).Count(&associations).Error)
			assert.EqualValues(t, 1, orders)
			assert.EqualValues(t, 1, associations)
		})
	}
}

func TestCustomAutomationPullRequestUpdateRequiresTaskInStage(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integration := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integration}))
	support.AssignOpenSystemTrial(t, r.Organization.ID)
	upsertHostedOnboardingProvider(t, db)
	line, err := factory.CreateLine(db, "Delivery", nil)
	require.NoError(t, err)
	stageID := uuid.New()
	stage := "custom-" + stageID.String()
	require.NoError(t, line.UpdateConfiguration(db, nil, nil, nil, append(line.StagesValue(),
		models.FactoryLineStage{ID: stageID, Key: stage, Name: "QA", Kind: models.FactoryLineStagePhase})))
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: onboardingDeps(r)}}
	for _, placement := range []string{models.CanvasColumnKeyBacklog, stage} {
		created, err := service.Create(onboardingContext(r), automations.Placement{
			OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: placement,
		}, r.User, "apiVersion: v2\nkind: Automation\nname: PR updates "+placement+"\ntriggers: [{uses: pull_request_updated}]\nsteps: [{name: Inspect, bash: 'git status'}]\n")
		require.NoError(t, err)
		canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, created.ID)
		require.NoError(t, err)
		order, err := factory.CreateWorkOrder(db, "Tracked changes", "", &r.User, nil, nil)
		require.NoError(t, err)
		if placement == models.CanvasColumnKeyBacklog {
			events, err := contexts.CreateWorkOrderEventsOnCanvas(db, factory, order, canvas.ID)
			require.NoError(t, err)
			require.Empty(t, events, "task entry cannot start a PR update automation")
		}
		url := "https://github.com/acme/app/pull/42"
		if placement == stage {
			url = "https://github.com/acme/app/pull/43"
		}
		pr, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{Provider: models.ProviderGitHub, URL: url})
		require.NoError(t, err)
		node, err := models.FindCanvasNode(db, canvas.ID, customAutomationPRUpdatedTriggerID)
		require.NoError(t, err)
		emit := func(taskID uuid.UUID, sha string) (*models.CanvasEvent, bool) {
			t.Helper()
			event, created, err := contexts.CreateFactoryPullRequestEvent(db, node, "github.pullRequest", map[string]any{
				"repository": map[string]any{"full_name": "acme/app"},
				"workOrder":  map[string]any{"id": taskID}, "pullRequest": map[string]any{"id": pr.ID},
				"pull_request": map[string]any{"head": map[string]any{"sha": sha}},
			})
			require.NoError(t, err)
			return event, created
		}
		_, admitted := emit(uuid.New(), "first-revision")
		require.False(t, admitted, "a missing task does not qualify")
		if placement == stage {
			_, admitted = emit(order.ID, "first-revision")
			require.False(t, admitted, "a task in Backlog does not qualify for QA")
			require.NoError(t, order.TransitionOnDispatch(db, &r.User))
			now := time.Now()
			require.NoError(t, db.Create(&models.FactoryWorkOrderLineDispatch{
				ID: uuid.New(), OrganizationID: r.Organization.ID, FactoryID: factory.ID, WorkOrderID: order.ID,
				LineID: line.ID, LineName: line.Name, Steps: line.Steps, Stages: line.Stages,
				State: models.FactoryWorkOrderLineDispatchStateFinished, Result: models.CanvasRunResultPassed,
				CurrentStageKey: stage, CreatedAt: now, UpdatedAt: now, FinishedAt: &now,
			}).Error)
		}
		event, admitted := emit(order.ID, "first-revision")
		require.True(t, admitted)
		run, err := models.FindCanvasRunInTransaction(db, canvas.ID, event.RunID)
		require.NoError(t, err)
		require.Equal(t, order.ID.String(), run.FactoryContext.Data().WorkOrderID)
		require.Equal(t, placement, run.FactoryContext.Data().StageKey)
		duplicate, admitted := emit(order.ID, "first-revision")
		require.False(t, admitted)
		require.Equal(t, event.RunID, duplicate.RunID)
		_, admitted = emit(order.ID, "second-revision")
		require.True(t, admitted)
		assert.EqualValues(t, 2, countCanvasEvents(t, canvas.ID))
	}
}

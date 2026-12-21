package factories

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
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
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/pulls"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/protobuf/encoding/protojson"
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

			selected, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
				Repository: "acme/selected", Access: models.FactoryContextRepoAccessWrite, VCSProvider: provider,
			})
			require.NoError(t, err)
			deliver("acme/selected", 44, false, true)
			require.EqualValues(t, 4, countCanvasEvents(t, canvas.ID), "all includes newly eligible repositories")
			metadata["repositories"] = []string{"ACME/Selected"}
			require.NoError(t, db.Save(&node).Error)
			deliver("acme/app", 45, false, true)
			require.EqualValues(t, 4, countCanvasEvents(t, canvas.ID), "an unselected repository creates no root event")
			deliver("acme/selected", 45, false, true)
			require.EqualValues(t, 5, countCanvasEvents(t, canvas.ID))
			var selectedEvent models.CanvasEvent
			require.NoError(t, db.Where("workflow_id = ? AND dedup_key = ?", canvas.ID, "opened|"+provider+"|acme/selected|45").First(&selectedEvent).Error)
			_, err = models.FindCanvasRunInTransaction(db, canvas.ID, selectedEvent.RunID)
			require.NoError(t, err)
			metadata["repositories"] = []string{"ACME/Selected", "acme/app"}
			require.NoError(t, db.Save(&node).Error)
			require.NoError(t, selected.Delete(db))
			deliver("acme/selected", 46, false, true)
			require.EqualValues(t, 5, countCanvasEvents(t, canvas.ID), "a removed selection is no longer eligible")
			deliver("acme/app", 46, false, true)
			require.EqualValues(t, 6, countCanvasEvents(t, canvas.ID), "remaining selections still match")
			metadata["repositories"] = []string{"ACME/Selected"}
			require.NoError(t, db.Save(&node).Error)
			deliver("acme/app", 47, false, true)
			require.EqualValues(t, 6, countCanvasEvents(t, canvas.ID), "no eligible selections must not fall back to all")
			_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
				Repository: "acme/selected", Access: models.FactoryContextRepoAccessWrite, VCSProvider: provider,
			})
			require.NoError(t, err)
			deliver("acme/selected", 47, false, true)
			require.EqualValues(t, 7, countCanvasEvents(t, canvas.ID), "a restored repository matches the saved selection again")
		})
	}
}

func TestCustomAutomationPullRequestOpenedPreservesOmittedRepositories(t *testing.T) {
	r := support.Setup(t)
	seedAutomationTestFleets(t, "e1-large-amd64")
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integration := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integration}))
	r.Registry.Integrations[models.ProviderGitHub] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		Triggers: []core.Trigger{impl.NewDummyIntegrationTrigger(impl.DummyIntegrationTriggerOptions{Name: "github.onPullRequest"})},
	})
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	settings := &pb.FactoryCustomAutomation_Settings{
		Agent: &pb.FactoryAppTemplateAgent{Component: "runnerClaudeCode"},
		Triggers: []*pb.FactoryCustomAutomation_StartTrigger{{
			StartMode: pb.FactoryCustomAutomation_START_MODE_PR_OPENED, Repositories: []string{"acme/app"},
		}, {StartMode: pb.FactoryCustomAutomation_START_MODE_MANUAL}, {
			StartMode: pb.FactoryCustomAutomation_START_MODE_SCHEDULED,
			Schedule:  &pb.FactoryCustomAutomation_Schedule{CronExpression: "0 9 * * *", UtcOffset: 0},
		}},
		SkipSetupCommands:      new(false),
		SkipRepositoryCheckout: new(false),
		Steps:                  []*pb.FactoryCustomAutomation_Step{{Name: "Inspect", Type: pb.FactoryCustomAutomation_Step_TYPE_BASH, Command: "git status"}},
	}
	created, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), ColumnKey: models.CanvasColumnKeyVerify, Name: "PR opened", Settings: settings,
	})
	require.NoError(t, err)
	for _, tc := range []struct {
		name, trigger string
		want          []string
		wantError     string
		stored        any
	}{
		{name: "omitted", trigger: `{}`, want: []string{"acme/app"}},
		{name: "empty array", trigger: `{"repositories":[]}`, want: []string{"acme/app"}},
		{name: "conflicting selection", trigger: `{"allRepositories":true,"repositories":["acme/app"]}`, wantError: "Choose all workspace repositories or select at least one repository"},
		{name: "empty explicit selection", trigger: `{"allRepositories":false}`, wantError: "Choose all workspace repositories or select at least one repository"},
		{name: "malformed selection", trigger: `{"repositories":["app"]}`, wantError: "Enter a full repository name"},
		{name: "duplicate selection", trigger: `{"repositories":["acme/app","ACME/App"]}`, wantError: "Select each repository once"},
		{name: "empty saved selection", trigger: `{}`, stored: []string{}, wantError: "The saved repository selection is invalid"},
		{name: "unreadable saved selection", trigger: `{}`, stored: "acme/app", wantError: "The saved repository selection is invalid"},
		{name: "unavailable saved selection", trigger: `{}`, stored: []string{"acme/removed"}, wantError: `Repository "acme/removed" is not available in this workspace`},
		{name: "explicit replacement", trigger: `{"allRepositories":false,"repositories":["ACME/App"]}`, stored: "acme/app", want: []string{"ACME/App"}},
		{name: "explicit all", trigger: `{"allRepositories":true}`, stored: []string{}, want: nil},
		{name: "omitted after all", trigger: `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, uuid.MustParse(created.GetCustomAutomation().GetAutomation().GetId()))
			require.NoError(t, err)
			live, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
			require.NoError(t, err)
			for i := range live.Nodes {
				if live.Nodes[i].ComponentName() == "schedule" {
					live.Nodes[i].Configuration["timezone"] = "invalid offset"
				}
				template, _ := live.Nodes[i].Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any)
				if tc.stored != nil && template["startMode"] == models.FactoryCustomAutomationPROpenedMode {
					template["repositories"] = tc.stored
				}
			}
			require.NoError(t, db.Model(live).Update("nodes", datatypes.NewJSONSlice(live.Nodes)).Error)
			trigger := &pb.FactoryCustomAutomation_StartTrigger{}
			require.NoError(t, protojson.Unmarshal([]byte(tc.trigger), trigger))
			trigger.StartMode = pb.FactoryCustomAutomation_START_MODE_PR_OPENED
			settings.Triggers[0] = trigger
			updated, err := UpdateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryCustomAutomationRequest{
				FactoryId: factory.ID.String(), AutomationId: created.GetCustomAutomation().GetAutomation().GetId(),
				Name: "Renamed PR opened", Settings: settings,
			})
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				published, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, canvas)
				require.NoError(t, err)
				require.Equal(t, live.ID, published.ID)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, updated.GetCustomAutomation().GetSettings().GetTriggers()[0].GetRepositories())
			require.Equal(t, "0 9 * * *", updated.GetCustomAutomation().GetSettings().GetTriggers()[2].GetSchedule().GetCronExpression())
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

func TestCustomAutomationPullRequestOpenedRepositoryAccess(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, models.ProviderGitHub)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))
	_, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
		Repository: "personal/app", Access: models.FactoryContextRepoAccessWrite, VCSProvider: models.ProviderGitHub,
	})
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "PR opened")
	require.NoError(t, canvas.SetColumnKey(db, models.CanvasColumnKeyVerify))
	template := map[string]any{"id": models.FactoryAppTemplateCustomAutomationID, "startMode": models.FactoryCustomAutomationPROpenedMode, "onlyOrgMembers": true}
	node := models.CanvasNode{
		WorkflowID: canvas.ID, NodeID: "opened", Name: "On PR opened", Type: models.NodeTypeTrigger, State: models.CanvasNodeStateReady,
		Ref:               datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "github.onPullRequest"}}),
		AppInstallationID: new(uuid.MustParse(integrationID)), Metadata: datatypes.NewJSONType(map[string]any{models.FactoryAppTemplateMetadataKey: template}),
	}
	require.NoError(t, db.Create(&node).Error)
	integration := &testcontexts.IntegrationContext{
		NewSetupFlow:      true,
		CurrentProperties: map[string]any{common.PropertyAuthMethod: common.AuthMethodPAT, common.PropertyOwner: "acme", common.PropertyOwnerType: common.OwnerTypeOrganization},
		CurrentSecrets:    map[string]core.IntegrationSecret{common.SecretPAT: {Name: common.SecretPAT, Value: []byte("test-token")}},
	}
	deliver := func(t *testing.T, number int, action, repository, ownerType, author, sender, association string, draft bool, check contexts.PullRequestAccessCheck) {
		t.Helper()
		owner, _, _ := strings.Cut(repository, "/")
		body := fmt.Appendf(nil, `{"action":%q,"repository":{"full_name":%q,"owner":{"login":%q,"type":%q}},"sender":{"login":%q},"pull_request":{"number":%d,"state":"open","draft":%t,"html_url":"https://github.com/%s/pull/%d","user":{"login":%q},"author_association":%q,"head":{"repo":{"full_name":"fork-owner/app"}},"base":{"repo":{"full_name":%q}}}}`, action, repository, owner, ownerType, sender, number, draft, repository, number, author, association, repository)
		mac := hmac.New(sha256.New, []byte("test-secret"))
		mac.Write(body)
		headers := http.Header{}
		headers.Set("X-GitHub-Event", "pull_request")
		headers.Set("X-Hub-Signature-256", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		loaded, err := models.FindCanvasNode(db, canvas.ID, node.NodeID)
		require.NoError(t, err)
		code, _, err := (&pulls.OnPullRequest{}).HandleWebhook(core.WebhookRequestContext{
			NodeID: node.NodeID, Configuration: map[string]any{"actions": []string{"opened"}}, Headers: headers, Body: body,
			Logger: log.NewEntry(log.New()), Webhook: &testcontexts.NodeWebhookContext{Secret: "test-secret"},
			Events:   contexts.NewEventContext(db, loaded, nil, nil).WithPullRequestAccessCheck(check),
			Metadata: contexts.NewNodeMetadataContext(db, loaded),
		})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, code)
	}
	response := func(code int, body string) *http.Response {
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}
	}
	assertCounts := func(t *testing.T, want int) {
		t.Helper()
		require.EqualValues(t, want, countCanvasEvents(t, canvas.ID))
		runs, err := models.CountCanvasRuns(db, canvas.ID, models.CanvasRunFilters{})
		require.NoError(t, err)
		require.EqualValues(t, want, runs)
	}
	for i, tc := range []struct {
		name, repo, ownerType, author, association, body, warning string
		code                                                      int
	}{
		{"external author", "acme/app", "Organization", "external", "NONE", `{"permission":"none"}`, "triage or higher", 200},
		{"public read access", "acme/app", "Organization", "outside", "COLLABORATOR", `{"permission":"read","role_name":"read"}`, "triage or higher", 200},
		{"member without repository access", "acme/app", "Organization", "member", "MEMBER", `{"permission":"none"}`, "triage or higher", 200},
		{"missing author", "acme/app", "Organization", "", "NONE", "", "no valid GitHub login", 0},
		{"permissions", "acme/app", "Organization", "member", "MEMBER", `{}`, "repository permissions", 403},
		{"rate limit", "acme/app", "Organization", "member", "MEMBER", `{}`, "rate limit", 429},
		{"upstream", "acme/app", "Organization", "member", "MEMBER", `{}`, "request failed", 502},
		{"invalid response", "acme/app", "Organization", "member", "MEMBER", `{}`, "request failed", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			number := 42 + i
			httpContext := &testcontexts.HTTPContext{}
			if tc.code != 0 {
				httpContext.Responses = []*http.Response{response(tc.code, tc.body)}
			}
			deliver(t, number, "opened", tc.repo, tc.ownerType, tc.author, "member", tc.association, false, contexts.NewPullRequestAccessCheck(t.Context(), integration, httpContext))
			assertCounts(t, 0)
			loaded, err := models.FindCanvasNode(db, canvas.ID, node.NodeID)
			require.NoError(t, err)
			assert.Contains(t, loaded.Metadata.Data()[models.PROpenedMembershipWarningKey], fmt.Sprintf("%s PR #%d", tc.repo, number))
			assert.Contains(t, loaded.Metadata.Data()[models.PROpenedMembershipWarningKey], tc.warning)
			if tc.code == 0 {
				assert.Empty(t, httpContext.Requests)
				return
			}
			require.Len(t, httpContext.Requests, 1)
			assert.Equal(t, "/repos/acme/app/collaborators/"+tc.author+"/permission", httpContext.Requests[0].URL.Path)
		})
	}
	deliver(t, 42, "opened", "acme/app", "Organization", "member", "external", "MEMBER", false, nil)
	assertCounts(t, 0)
	deliver(t, 42, "opened", "acme/app", "Organization", "member", "external", "MEMBER", false,
		contexts.NewPullRequestAccessCheck(t.Context(), integration, repositoryPermissionTimeoutHTTP{}))
	assertCounts(t, 0)
	timedOut, err := models.FindCanvasNode(db, canvas.ID, node.NodeID)
	require.NoError(t, err)
	assert.Contains(t, timedOut.Metadata.Data()[models.PROpenedMembershipWarningKey], "timed out")
	for i, tc := range []struct {
		name, repository, ownerType, author, association, permission string
	}{
		{"outside collaborator", "acme/app", "Organization", "outside", "COLLABORATOR", `{"permission":"write"}`},
		{"triage role", "acme/app", "Organization", "triager", "NONE", `{"permission":"read","role_name":"triage"}`},
		{"maintain role", "acme/app", "Organization", "maintainer", "NONE", `{"permission":"maintain"}`},
		{"personal repository", "personal/app", "User", "personal", "OWNER", `{"permission":"admin"}`},
		{"unknown owner type", "acme/app", "", "outside", "NONE", `{"permission":"triage"}`},
		{"bot with access", "acme/app", "Organization", "automation[bot]", "NONE", `{"permission":"write"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			httpContext := &testcontexts.HTTPContext{Responses: []*http.Response{response(200, tc.permission)}}
			check := contexts.NewPullRequestAccessCheck(t.Context(), integration, httpContext)
			deliver(t, 60+i, "opened", tc.repository, tc.ownerType, tc.author, "external", tc.association, false, check)
			assertCounts(t, i+1)
			loaded, err := models.FindCanvasNode(db, canvas.ID, node.NodeID)
			require.NoError(t, err)
			assert.NotContains(t, loaded.Metadata.Data(), models.PROpenedMembershipWarningKey)
			require.Len(t, httpContext.Requests, 1)
			assert.Equal(t, "/repos/"+tc.repository+"/collaborators/"+tc.author+"/permission", httpContext.Requests[0].URL.Path)
		})
	}
	httpContext := &testcontexts.HTTPContext{Responses: []*http.Response{response(200, `{"permission":"write"}`)}}
	check := contexts.NewPullRequestAccessCheck(t.Context(), integration, httpContext)
	deliver(t, 70, "opened", "acme/app", "Organization", "member", "external", "NONE", true, check)
	assert.Empty(t, httpContext.Requests, "excluded drafts must not call GitHub")
	template["includeDrafts"] = true
	require.NoError(t, db.Save(&node).Error)
	deliver(t, 70, "opened", "acme/app", "Organization", "member", "external", "NONE", true, check)
	assertCounts(t, 7)

	for i, action := range []string{"labeled", "reopened"} {
		httpContext := &testcontexts.HTTPContext{Responses: []*http.Response{
			response(200, `{"permission":"read"}`), response(200, `{"permission":"read"}`),
			response(200, `{"permission":"read"}`), response(200, `{"permission":"read","role_name":"triage"}`),
			response(200, `{"permission":"read"}`), response(200, `{"permission":"write"}`),
		}}
		check := contexts.NewPullRequestAccessCheck(t.Context(), integration, httpContext)
		deliver(t, 80+i, action, "acme/app", "Organization", "external", "reader", "NONE", false, check)
		assertCounts(t, 7+i)
		deliver(t, 80+i, action, "acme/app", "Organization", "external", "maintainer", "NONE", false, check)
		assertCounts(t, 8+i)
		deliver(t, 80+i, action, "acme/app", "Organization", "external", "maintainer", "NONE", false, check)
		assertCounts(t, 8+i) // Repeated approvals cannot create another run.
		require.Len(t, httpContext.Requests, 6)
		assert.Equal(t, "/repos/acme/app/collaborators/maintainer/permission", httpContext.Requests[3].URL.Path)
	}
	deliver(t, 90, "synchronize", "acme/app", "Organization", "member", "member", "MEMBER", false, check)
	assertCounts(t, 9)

	template["onlyOrgMembers"] = false
	require.NoError(t, db.Save(&node).Error)
	deliver(t, 71, "opened", "acme/app", "Organization", "external", "external", "NONE", false, check)
	assertCounts(t, 10)
	require.Len(t, httpContext.Requests, 1)
	deliver(t, 91, "labeled", "acme/app", "Organization", "external", "member", "NONE", false, check)
	assertCounts(t, 10)
}

type repositoryPermissionTimeoutHTTP struct{}

func (repositoryPermissionTimeoutHTTP) Do(*http.Request) (*http.Response, error) {
	return nil, context.DeadlineExceeded
}

func TestCustomAutomationPullRequestOpenedRejectsAccessFilterOnBitbucket(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	provider := models.ProviderBitbucket
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, provider)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSProvider: &provider, VCSIntegrationID: &integrationID}))
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	_, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), ColumnKey: models.CanvasColumnKeyVerify, Name: "Repository access only",
		Settings: &pb.FactoryCustomAutomation_Settings{Triggers: []*pb.FactoryCustomAutomation_StartTrigger{{
			StartMode: pb.FactoryCustomAutomation_START_MODE_PR_OPENED, OnlyOrgMembers: new(true),
		}}},
	})
	require.ErrorContains(t, err, "Only GitHub repositories support this filter")
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: deps}}
	_, err = service.Create(ctx, automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyVerify}, r.User, `apiVersion: v2
kind: Automation
name: Repository access only
triggers:
  - uses: pull_request_opened
    config: {only_org_members: true}
steps:
  - name: Inspect
    bash: pwd
`)
	require.ErrorContains(t, err, "Only GitHub repositories support this filter")
}

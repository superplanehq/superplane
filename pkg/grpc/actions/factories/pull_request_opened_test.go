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

func TestCustomAutomationPullRequestOpenedMembership(t *testing.T) {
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
	deliver := func(t *testing.T, number int, repository, ownerType, author, sender, association string, draft bool, check contexts.PullRequestMembershipCheck) {
		t.Helper()
		owner, _, _ := strings.Cut(repository, "/")
		body := fmt.Appendf(nil, `{"action":"opened","repository":{"full_name":%q,"owner":{"login":%q,"type":%q}},"sender":{"login":%q},"pull_request":{"number":%d,"draft":%t,"html_url":"https://github.com/%s/pull/%d","user":{"login":%q},"author_association":%q,"head":{"repo":{"full_name":"fork-owner/app"}},"base":{"repo":{"full_name":%q}}}}`, repository, owner, ownerType, sender, number, draft, repository, number, author, association, repository)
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
			Events: contexts.NewEventContext(db, loaded, nil, nil).WithPullRequestMembershipCheck(check),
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
		{"external author", "acme/app", "Organization", "external", "NONE", `{}`, "did not confirm", 404},
		{"outside collaborator", "acme/app", "Organization", "outside", "COLLABORATOR", `{}`, "did not confirm", 404},
		{"pending", "acme/app", "Organization", "invited", "NONE", `{"state":"pending","user":{"login":"invited"},"organization":{"login":"acme"}}`, "pending", 200},
		{"missing author", "acme/app", "Organization", "", "NONE", "", "no valid GitHub login", 0},
		{"personal owner", "personal/app", "User", "member", "OWNER", "", "Personal GitHub repositories", 0},
		{"permissions", "acme/app", "Organization", "member", "MEMBER", `{}`, "Members: Read", 403},
		{"rate limit", "acme/app", "Organization", "member", "MEMBER", `{}`, "rate limit", 429},
		{"upstream", "acme/app", "Organization", "member", "MEMBER", `{}`, "request failed", 502},
		{"invalid response", "acme/app", "Organization", "member", "MEMBER", `{"state":"active"}`, "invalid membership response", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			number := 42 + i
			httpContext := &testcontexts.HTTPContext{}
			if tc.code != 0 {
				httpContext.Responses = []*http.Response{response(tc.code, tc.body)}
			}
			deliver(t, number, tc.repo, tc.ownerType, tc.author, "member", tc.association, false, contexts.NewPullRequestMembershipCheck(t.Context(), integration, httpContext))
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
			assert.Equal(t, "/orgs/acme/memberships/"+tc.author, httpContext.Requests[0].URL.Path)
		})
	}
	deliver(t, 42, "acme/app", "Organization", "member", "external", "MEMBER", false, nil)
	assertCounts(t, 0)
	deliver(t, 42, "acme/app", "Organization", "member", "external", "MEMBER", false,
		contexts.NewPullRequestMembershipCheck(t.Context(), integration, membershipTimeoutHTTP{}))
	assertCounts(t, 0)
	timedOut, err := models.FindCanvasNode(db, canvas.ID, node.NodeID)
	require.NoError(t, err)
	assert.Contains(t, timedOut.Metadata.Data()[models.PROpenedMembershipWarningKey], "timed out")
	active := `{"state":"active","user":{"login":"member"},"organization":{"login":"acme"}}`
	httpContext := &testcontexts.HTTPContext{Responses: []*http.Response{
		response(200, `{"owner":{"login":"acme","type":"Organization"}}`), response(200, active), response(200, active),
	}}
	check := contexts.NewPullRequestMembershipCheck(t.Context(), integration, httpContext)
	deliver(t, 42, "acme/app", "Organization", "member", "external", "MEMBER", true, check)
	assert.Empty(t, httpContext.Requests, "excluded drafts must not call GitHub")
	deliver(t, 42, "acme/app", "", "member", "external", "NONE", false, check)
	assertCounts(t, 1)
	loaded, err := models.FindCanvasNode(db, canvas.ID, node.NodeID)
	require.NoError(t, err)
	assert.NotContains(t, loaded.Metadata.Data(), models.PROpenedMembershipWarningKey)
	assert.Equal(t, template, loaded.Metadata.Data()[models.FactoryAppTemplateMetadataKey])
	template["includeDrafts"] = true
	require.NoError(t, db.Save(&node).Error)
	deliver(t, 70, "acme/app", "Organization", "member", "external", "NONE", true, check)
	assertCounts(t, 2)
	template["onlyOrgMembers"] = false
	require.NoError(t, db.Save(&node).Error)
	deliver(t, 71, "acme/app", "Organization", "external", "external", "NONE", false, check)
	assertCounts(t, 3)
	require.Len(t, httpContext.Requests, 3)
	assert.Equal(t, "/repos/acme/app", httpContext.Requests[0].URL.Path)
	assert.Equal(t, "/orgs/acme/memberships/member", httpContext.Requests[1].URL.Path)
}

type membershipTimeoutHTTP struct{}

func (membershipTimeoutHTTP) Do(*http.Request) (*http.Response, error) {
	return nil, context.DeadlineExceeded
}

func TestCustomAutomationPullRequestOpenedRejectsMembershipFilterOnBitbucket(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := seedHandOffFactory(t, r, db)
	provider := models.ProviderBitbucket
	integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, provider)
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSProvider: &provider, VCSIntegrationID: &integrationID}))
	ctx, deps := onboardingContext(r), onboardingDeps(r)
	_, err := CreateFactoryCustomAutomation(ctx, deps, r.Organization.ID.String(), &pb.CreateFactoryCustomAutomationRequest{
		FactoryId: factory.ID.String(), ColumnKey: models.CanvasColumnKeyVerify, Name: "Members only",
		Settings: &pb.FactoryCustomAutomation_Settings{Triggers: []*pb.FactoryCustomAutomation_StartTrigger{{
			StartMode: pb.FactoryCustomAutomation_START_MODE_PR_OPENED, OnlyOrgMembers: new(true),
		}}},
	})
	require.ErrorContains(t, err, "Only GitHub organization repositories support this filter")
	service := automations.Service{Backend: CanvasAutomationBackend{Deps: deps}}
	_, err = service.Create(ctx, automations.Placement{OrganizationID: r.Organization.ID, FactoryID: factory.ID, Stage: models.CanvasColumnKeyVerify}, r.User, `apiVersion: v2
kind: Automation
name: Members only
triggers:
  - uses: pull_request_opened
    config: {only_org_members: true}
steps:
  - name: Inspect
    bash: pwd
`)
	require.ErrorContains(t, err, "Only GitHub organization repositories support this filter")
}

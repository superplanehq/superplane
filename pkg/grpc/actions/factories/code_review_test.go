package factories

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
)

func productionReviewSource(t *testing.T) string {
	t.Helper()
	source, err := os.ReadFile("../../../../.superplane/automations/review-pull-request.yaml")
	require.NoError(t, err)
	return string(source)
}

func TestCodeReviewProductionSource(t *testing.T) {
	document, err := automationspec.Parse(productionReviewSource(t))
	require.NoError(t, err)
	require.NoError(t, validateAutomationCanvasPlacement(document, models.CanvasColumnKeyVerify))
	require.True(t, customReviewProducer(document))
}

func TestCodeReviewAutomaticFix(t *testing.T) {
	manual := &models.CanvasEvent{Data: models.NewJSONValue(map[string]any{
		"type": "factory.customAutomation", "data": map[string]any{"action": "opened"},
	})}
	require.False(t, automaticReviewFixAllowed(manual))
	for _, tc := range []struct {
		action, sender string
		allowed        bool
	}{
		{"opened", "", true}, // The attachment snapshot has no sender.
		{"ready_for_review", "User", true},
		{"synchronize", "User", true},
		{"synchronize", "Bot", false},
		{"synchronize", "", false},
		{"reopened", "User", false},
		{"", "", false},
	} {
		t.Run(tc.action+"-"+tc.sender, func(t *testing.T) {
			event := &models.CanvasEvent{Data: models.NewJSONValue(map[string]any{
				"type": "github.pullRequest",
				"data": map[string]any{"action": tc.action, "sender": map[string]any{"type": tc.sender}},
			})}
			require.Equal(t, tc.allowed, automaticReviewFixAllowed(event))
		})
	}
}

func TestCodeReviewRequiresCompleteFindings(t *testing.T) {
	input := CodeReviewInput{Phase: "complete", Head: "current"}
	require.Error(t, input.validate(), "an omitted result must not produce a clean score")
	input.Findings = []ReviewFinding{}
	require.NoError(t, input.validate())
	input.Findings = []ReviewFinding{{Severity: "medium", Category: "bug", Path: "main.go", Body: "Possible failure"}}
	require.Error(t, input.validate())
	input.Findings[0].Severity = "high"
	require.NoError(t, input.validate())
	input.Findings[0].Category = "style"
	require.Error(t, input.validate())
}

func installReviewSource(t *testing.T) (configurationFixture, *models.Canvas) {
	t.Helper()
	f := configurationCatalogFixture(t)
	support.AssignOpenSystemTrial(t, f.r.Organization.ID)
	upsertHostedOnboardingProvider(t, database.DB(t.Context()))
	bundle := f.export(t)
	addConfigurationLifecycleAutomation(t, bundle, "review", "Review pull request")
	editConfigurationManifest(t, bundle, func(manifest *factoryConfigurationManifest) {
		for _, template := range []string{reviewRequestTemplateID, prFeedbackDiscussionTemplateID} {
			entry := configurationCatalogEntry(t, template)
			entry.ID, entry.Name = strings.TrimPrefix(entry.Uses, "@superplane/"), "Consumer "+template
			entry.With = map[string]any{"template": map[string]any{"merge_confidence": map[string]any{"stage": "verify", "automation": "review"}}}
			manifest.Stages[2].Automations = append(manifest.Stages[2].Automations, entry)
		}
	})
	require.NotEmpty(t, f.plan(t, bundle).Diagnostics, "ordinary custom automations cannot authorize review or fixes")
	bundle.Files[len(bundle.Files)-1].Content = productionReviewSource(t)
	applyConfigurationBundle(t, f, bundle)
	return f, configurationCanvasByName(t, f, "Review pull request")
}

func TestFactoryReviewFeedbackLifecycle(t *testing.T) {
	f, producer := installReviewSource(t)
	db := database.DB(t.Context())
	order, err := f.factory.CreateWorkOrder(db, "Review", "", &f.r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, order.TransitionOnDispatch(db, &f.r.User))
	pr, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
		Provider: models.ProviderGitHub, Repository: "acme/app", Number: 42,
		URL: "https://github.com/acme/app/pull/42", State: models.FactoryPullRequestStateOpen,
	})
	require.NoError(t, err)
	trigger, err := producer.VerificationTrigger(db, pr.Provider, pr.Repository)
	require.NoError(t, err)
	require.NotNil(t, trigger)
	require.Contains(t, trigger.Configuration.Data()["actions"], "ready_for_review")
	items := map[uuid.UUID]*models.CanvasNodeQueueItem{}
	newRun := func(head string) uuid.UUID {
		t.Helper()
		event := support.EmitCanvasEventForNodeWithData(t, producer.ID, trigger.NodeID, "default", nil, map[string]any{
			"type": "github.pullRequest", "data": map[string]any{
				"pullRequest": map[string]any{"id": pr.ID.String()},
				"action":      "synchronize", "sender": map[string]any{"type": "User"},
				"pull_request": map[string]any{"head": map[string]any{"sha": head}},
			},
		})
		items[event.RunID] = &models.CanvasNodeQueueItem{RootEventID: event.ID, RunID: event.RunID, WorkflowID: producer.ID}
		return event.RunID
	}
	report := func(run uuid.UUID, head, phase, want string) {
		t.Helper()
		live := fmt.Sprintf(`{"state":"open","head":{"ref":"topic","sha":%q,"repo":{"full_name":"acme/app"}}}`, head)
		client, err := common.NewClient(mocks.IntegrationContextForNewSetupFlow(), &testcontexts.HTTPContext{
			ResponsesByPath: map[string][]*http.Response{
				"/repos/acme/app/pulls/42":        {mocks.GitHubResponse(200, live)},
				"/repos/acme/app/commits/" + head: {mocks.GitHubResponse(200, `{"commit":{"message":"a change"}}`)},
			},
		})
		require.NoError(t, err)
		input := CodeReviewInput{Phase: phase, Head: head}
		if phase == "complete" {
			input.Findings = []ReviewFinding{{Category: "bug", Severity: "high", Path: "file.go", Line: 1, Body: "Data loss"}}
		}
		target := AutomationPullRequest{PullRequest: pr, Client: client}
		status, err := target.ReportReview(t.Context(), f.factory, order, run, input)
		require.NoError(t, err)
		require.Equal(t, want, status)
	}
	original, next := newRun("original"), newRun("fixed")
	ready, err := items[original].AdmitCodeReview(db)
	require.NoError(t, err)
	require.True(t, ready)
	ready, err = items[next].AdmitCodeReview(db)
	require.NoError(t, err)
	require.False(t, ready)
	report(original, "original", "begin", "ready")
	report(original, "original", "complete", "reported")
	report(original, "original", "complete", "reported")
	var fixes []models.CanvasEvent
	require.NoError(t, db.Where("source_run_id = ?", original).Find(&fixes).Error)
	require.Len(t, fixes, 1)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", original).Update("state", models.CanvasRunStateFinished).Error)
	report(next, "fixed", "begin", "busy")
	fix, err := models.FindUnscopedCanvasRun(db, fixes[0].RunID)
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.CanvasEvent{
		WorkflowID: fix.WorkflowID, NodeID: codeReviewRunner, RunID: fix.ID, Channel: "passed", State: models.CanvasEventStatePending,
		Data: models.NewJSONValue(map[string]any{"data": map[string]any{"result": map[string]any{"fixSha": "fixed"}}}),
	}).Error)
	require.NoError(t, FinishCodeReviewFeedback(db, fix))
	ready, err = items[next].AdmitCodeReview(db)
	require.NoError(t, err)
	require.True(t, ready)
	report(next, "fixed", "begin", "ready")
	report(next, "fixed", "complete", "reported")
	var messages []models.AppMessage
	require.NoError(t, db.Where("canvas_id = ?", producer.ID).Find(&messages).Error)
	require.Len(t, messages, 1)
	require.Equal(t, &next, messages[0].SourceRunID)
	var payload struct {
		Confidence struct {
			Score int `json:"overallScore"`
		} `json:"mergeConfidence"`
	}
	require.NoError(t, json.Unmarshal(messages[0].Payload, &payload))
	require.Equal(t, 2, payload.Confidence.Score)
}

package factories

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	testcontexts "github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
	"gorm.io/gorm"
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
	_, _, err = f.line.RecordPassedStageWithoutRun(db, order, 0)
	require.NoError(t, err)
	pr, err := order.CreatePullRequest(db, models.FactoryPullRequestParams{
		Provider: models.ProviderGitHub, Repository: "acme/app", Number: 42,
		URL: "https://github.com/acme/app/pull/42", State: models.FactoryPullRequestStateOpen,
	})
	require.NoError(t, err)
	trigger, err := producer.VerificationTrigger(db, pr.Provider, pr.Repository)
	require.NoError(t, err)
	require.NotNil(t, trigger)
	require.Contains(t, trigger.Configuration.Data()["actions"], "ready_for_review")
	deliver := func(head string) {
		t.Helper()
		payload, err := pullRequestChecksEventData(pr, order, reviewGitHubSnapshot(head))
		require.NoError(t, err)
		payload["action"] = "synchronize"
		payload["sender"] = map[string]any{"type": "User"}
		emitChecksStartupWebhook(t, trigger, payload)
	}
	report := func(run uuid.UUID, head, phase, want string) {
		t.Helper()
		live := fmt.Sprintf(`{"state":"open","head":{"ref":"topic","sha":%q,"repo":{"full_name":"acme/app"}}}`, head)
		client, err := common.NewClient(mocks.IntegrationContextForNewSetupFlow(), &testcontexts.HTTPContext{
			ResponsesByPath: map[string][]*http.Response{"/repos/acme/app/pulls/42": {mocks.GitHubResponse(200, live)}},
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
	deliver("original")
	var originalEvent models.CanvasEvent
	require.NoError(t, db.Where("workflow_id = ?", producer.ID).First(&originalEvent).Error)
	original := originalEvent.RunID
	report(original, "original", "begin", "ready")
	report(original, "original", "complete", "reported")
	report(original, "original", "complete", "reported")
	var fixes []models.CanvasEvent
	require.NoError(t, db.Where("source_run_id = ?", original).Find(&fixes).Error)
	require.Len(t, fixes, 1)
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", original).Update("state", models.CanvasRunStateFinished).Error)
	deliver("fixed")
	require.EqualValues(t, 1, countCanvasEvents(t, producer.ID), "the fix webhook must not start an overlapping run")
	pending, err := models.ListPullRequestChecksStartRequests(db, pr.ID)
	require.NoError(t, err)
	var deferred *models.CanvasNodeRequest
	for i := range pending {
		if pending[i].Spec.Data().PullRequestChecksStart.ReviewHead == "fixed" {
			deferred = &pending[i]
		}
	}
	require.NotNil(t, deferred)
	useGitHub(t, reviewGitHubSnapshot("fixed"))
	events, err := ProcessPullRequestChecksStartRequest(t.Context(), IntakeDependencies{}, deferred.ID)
	require.NoError(t, err)
	require.Empty(t, events)
	fix, err := models.FindUnscopedCanvasRun(db, fixes[0].RunID)
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.CanvasEvent{
		WorkflowID: fix.WorkflowID, NodeID: CodeReviewPrepare, RunID: fix.ID, Channel: "passed", State: models.CanvasEventStatePending,
		Data: models.NewJSONValue(map[string]any{"data": map[string]any{"result": map[string]any{"fixSha": "fixed"}}}),
	}).Error)
	// The publisher never returned a success result. GitHub still has its commit.
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(fix).Update("state", models.CanvasRunStateFinished).Error; err != nil {
			return err
		}
		if err := FinishCodeReviewFeedback(tx, IntakeDependencies{}, fix); err != nil {
			return err
		}
		return models.WakeDeferredCodeReviews(tx, fix.ID)
	}))
	events, err = ProcessPullRequestChecksStartRequest(t.Context(), IntakeDependencies{}, deferred.ID)
	require.NoError(t, err)
	require.Len(t, events, 1)
	next := events[0].RunID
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

func reviewGitHubSnapshot(head string) *github.PullRequest {
	pr := checksStartupGitHubPullRequest()
	pr.Head.SHA = github.Ptr(head)
	pr.UpdatedAt = &github.Timestamp{Time: time.Now()}
	return pr
}

func TestFactoryExportRejectsReviewSourceWithoutGrant(t *testing.T) {
	f, producer := installReviewSource(t)
	db := database.DB(t.Context())
	source, err := models.FindAutomationSourceByArtifact(db, f.r.Organization.ID, producer.ID.String())
	require.NoError(t, err)
	source.Source = strings.ReplaceAll(source.Source, "report_pull_request_review", "list_pull_request_review_candidates")
	require.NoError(t, source.Save(db))
	_, err = ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{
		FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(),
	})
	require.ErrorContains(t, err, "Select an eligible review source")
}

func TestFactorySyncRepairsReviewTriggerWithUnchangedSource(t *testing.T) {
	f, producer := installReviewSource(t)
	db := database.DB(t.Context())
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(db, producer)
	require.NoError(t, err)
	trigger := findIntakeNode(version.Nodes, customAutomationTriggerID)
	require.NotNil(t, trigger)
	delete(trigger.Metadata[models.FactoryAppTemplateMetadataKey].(map[string]any), "reportsReviews")
	trigger.Configuration["actions"] = prFeedbackTriggerActions(models.ProviderGitHub)
	require.NoError(t, db.Save(version).Error)
	exported, err := ExportFactoryConfiguration(f.ctx, f.r.Organization.ID.String(), &pb.ExportFactoryConfigurationRequest{
		FactoryId: f.factory.ID.String(), LineId: f.line.ID.String(),
	})
	require.NoError(t, err)
	plan := f.plan(t, exported.Bundle)
	require.Empty(t, plan.Diagnostics)
	require.NotEmpty(t, plan.Changes)
	result, err := f.apply(exported.Bundle, plan.BaseStateToken)
	require.NoError(t, err)
	require.True(t, result.Changed)
	require.Empty(t, f.plan(t, exported.Bundle).Changes)
}

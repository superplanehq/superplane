package factories

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	canvasactions "github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/integrations/github/components/pulls"
	"github.com/superplanehq/superplane/pkg/models"
	workercontexts "github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/datatypes"
)

type reviewFindingsSettings struct {
	publish, body, comment bool
}

func (s reviewFindingsSettings) agent() map[string]any {
	return map[string]any{"publishReviewFindings": s.publish, "reviewFindingsBody": s.body, "reviewFindingsComment": s.comment}
}

func reviewFindingsConsumer(t *testing.T, f publicationFixture, settings reviewFindingsSettings, fallback string) *models.Canvas {
	t.Helper()
	return reviewRequestTestCanvasWith(t, f, reviewRequestTemplateID, factoryTemplateInput{
		appName:       reviewRequestTemplateID,
		installParams: map[string]string{"mergeConfidenceAppId": f.canvas.ID.String(), "fallbackReviewer": fallback},
		agentSettings: map[string]*factoryAgentSettings{reviewRequestAgentNodeID: {component: "runnerClaudeCode", configuration: settings.agent()}},
	})
}

func deliverReviewRequestReport(t *testing.T, f publicationFixture, consumer *models.Canvas, message map[string]any) *models.CanvasEvent {
	t.Helper()
	trigger, err := models.FindCanvasNode(f.db, consumer.ID, reviewRequestTriggerNodeID)
	require.NoError(t, err)
	onBroadcast, err := f.deps.Registry.GetTrigger("onBroadcast")
	require.NoError(t, err)
	var emitted []models.CanvasEvent
	sourceRun := uuid.MustParse(message["payload"].(map[string]any)["reportId"].(string))
	events := workercontexts.NewEventContext(f.db, trigger, nil, func(events []models.CanvasEvent) { emitted = append(emitted, events...) }).WithSourceRun(&sourceRun)
	require.NoError(t, onBroadcast.(core.AppTrigger).OnAppMessage(core.AppMessageContext{Message: message, Configuration: trigger.Configuration.Data(), Events: events}))
	require.Len(t, emitted, 1)
	root, err := models.FindCanvasEventInTransaction(f.db, emitted[0].ID)
	require.NoError(t, err)
	return root
}

func reviewFindingsExecution(t *testing.T, f publicationFixture, root *models.CanvasEvent, nodeID string) *models.CanvasNodeExecution {
	t.Helper()
	var execution models.CanvasNodeExecution
	require.NoError(t, f.db.Where("root_event_id = ? AND node_id = ?", root.ID, nodeID).First(&execution).Error)
	return &execution
}

// reviewSection returns the managed review section of the description.
func reviewSection(description string) string {
	_, section, found := strings.Cut(description, "<!-- superplane:review-request:start -->")
	if !found {
		return ""
	}
	section, _, _ = strings.Cut(section, "<!-- superplane:review-request:end -->")
	return strings.TrimSpace(section)
}

func onlyComment(t *testing.T, host *reviewRequestHTTP) (int64, string) {
	t.Helper()
	require.Len(t, host.comments, 1, "each pull request keeps one managed comment for the automation")
	for id, body := range host.comments {
		return id, body
	}
	return 0, ""
}

func TestReviewRequestFindingsPublishToSelectedDestinations(t *testing.T) {
	t.Setenv("BASE_URL", publicationTestBaseURL)
	for name, settings := range map[string]reviewFindingsSettings{
		"off":          {publish: false, body: true, comment: true},
		"body":         {publish: true, body: true},
		"comment":      {publish: true, comment: true},
		"both":         {publish: true, body: true, comment: true},
		"detailed":     {publish: true, body: true, comment: true},
		"off and none": {},
	} {
		t.Run(name, func(t *testing.T) {
			host := &reviewRequestHTTP{commitMessage: "  Improve reviewer selection  \n\nCommit details"}
			f, message := reviewRequestCompletedProducer(t, host, 2)
			mergeConfidence := host.description
			require.Contains(t, mergeConfidence, "superplane:merge-confidence:start")
			consumer := reviewFindingsConsumer(t, f, settings, "")
			root := deliverReviewRequestReport(t, f, consumer, message)
			scenario := "additional reviewer"
			if name == "detailed" {
				setReviewRequestInstructions(t, f, consumer, "Publish a detailed explanation of the decision and reviewer experience.")
				scenario = "detailed explanation"
			}
			outcome, agents, err := runReviewRequestGraph(t, f, consumer, root, host, scenario)
			require.NoError(t, err)
			require.Equal(t, 1, agents)
			require.Equal(t, "requested", outcome["request-reviewers"].(map[string]any)["status"])
			require.Equal(t, []pulls.ReviewerIdentity{{ID: 2, Login: "octocat"}, {ID: 3, Login: "fallback-user"}}, host.pendingReviewers, "reviewer requests do not depend on findings")

			publishBody, publishComment := settings.publish && settings.body, settings.publish && settings.comment
			section := reviewSection(host.description)
			if !publishBody {
				require.Empty(t, section)
				require.Equal(t, mergeConfidence, host.description)
			} else {
				require.True(t, strings.HasPrefix(host.description, "User description"), "user text is preserved")
				require.Contains(t, host.description, strings.TrimSpace(strings.TrimPrefix(mergeConfidence, "User description")), "the merge confidence section is preserved")
				require.Contains(t, section, "**Review required:** Security findings require human review.")
				require.Contains(t, section, "- **octocat:** Retained for security ownership.")
				require.Contains(t, section, "- **fallback-user:** Added to satisfy the platform review policy.")
				for _, evidence := range []string{"Eligibility checks", "Policy evaluation", "Eligible non-contributor", "Contribution history", "0123456789abcdef0123456789abcdef01234567", "Fallback"} {
					require.NotContains(t, section, evidence)
				}
				if name == "detailed" {
					require.Contains(t, section, "Subscription credential changes affect platform access and onboarding")
					require.Contains(t, section, "Previous authorization work provides relevant experience")
				}
				require.Contains(t, section, "Assessed commit: [Improve reviewer selection](https://github.com/acme/app/commit/abc)")
				require.Contains(t, section, "?run="+root.RunID.String())
			}
			if !publishComment {
				require.Empty(t, host.comments)
			} else {
				_, comment := onlyComment(t, host)
				marker := fmt.Sprintf("<!-- superplane:comment:review-request:%s -->\n", consumer.ID)
				require.True(t, strings.HasPrefix(comment, marker))
				require.Contains(t, comment, "**Review required:** Security findings require human review.")
				require.Contains(t, comment, "- **fallback-user:** Added to satisfy the platform review policy.")
				require.Contains(t, comment, "Assessed commit: [Improve reviewer selection](https://github.com/acme/app/commit/abc)")
				if publishBody {
					require.Equal(t, section, strings.TrimSpace(strings.TrimPrefix(comment, marker)), "both destinations publish the same decision")
				}
				if name == "comment" {
					require.Contains(t, comment, "[View Review request run](<"+f.workspaceRunURL(consumer, root.RunID)+">)")
				}
			}
			selection := outcome[reviewRequestAgentNodeID].(map[string]any)["result"].(map[string]any)
			require.Contains(t, selection["rationale"], "Policy evaluation")
			require.Contains(t, selection["reviewers"].([]any)[0].(map[string]any)["reason"], "Prior commit: 0123456789abcdef0123456789abcdef01234567")
			activity, err := models.FindPullRequestActivityByRunID(f.db, root.RunID)
			require.NoError(t, err)
			require.Contains(t, activity.Description, selection["rationale"])
			require.Contains(t, activity.Description, "Prior commit: 0123456789abcdef0123456789abcdef01234567")
			for node, enabled := range map[string]bool{reviewFindingsBodyNodeID: publishBody, reviewFindingsCommentNode: publishComment} {
				execution := reviewFindingsExecution(t, f, root, node)
				require.Equal(t, models.CanvasNodeExecutionResultPassed, execution.Result)
				expected := "skipped"
				if enabled {
					expected = "published"
				}
				require.Equal(t, expected, execution.Metadata.Data()["status"], node)
			}
		})
	}
}

// Findings and Publish PR check share the decision branches, so each decision
// is checked with the PR check off and on.
func TestReviewRequestFindingsExplainEachDecision(t *testing.T) {
	for _, publishCheck := range []bool{false, true} {
		for _, scenario := range []string{"concerning", "fallback", "favorable", "no candidate", "no suitable candidate", "malformed output", "agent failure", "reported lookup error", "stale report", "head moved", "escaped explanation"} {
			t.Run(fmt.Sprintf("publish_check=%t/%s", publishCheck, scenario), func(t *testing.T) {
				host := &reviewRequestHTTP{}
				score := 2.0
				if scenario == "favorable" {
					score = 5
				}
				f, message := reviewRequestCompletedProducer(t, host, score)
				fallback := ""
				if scenario == "fallback" || scenario == "malformed output" || scenario == "agent failure" {
					fallback = "fallback-user"
				}
				consumer := reviewFindingsConsumer(t, f, reviewFindingsSettings{publish: true, body: true, comment: true}, fallback)
				if publishCheck {
					setReviewRequestCheck(t, f, consumer, true, 2)
				}
				root := deliverReviewRequestReport(t, f, consumer, message)
				host.empty = scenario == "no candidate"
				host.movedHead = scenario == "stale report"
				_, _, err := runReviewRequestGraph(t, f, consumer, root, host, scenario)
				require.NoError(t, err)
				section := reviewSection(host.description)
				switch scenario {
				case "malformed output", "agent failure", "reported lookup error", "stale report", "head moved":
					// Errors and stale reports must never read as a valid no-review decision.
					require.Empty(t, section)
					require.Empty(t, host.comments)
					return
				}
				_, comment := onlyComment(t, host)
				require.Contains(t, comment, section)
				require.Contains(t, section, "Assessed commit: abc")
				switch scenario {
				case "concerning":
					require.Contains(t, section, "**Review required:**")
					require.Contains(t, section, "Security findings require human review.")
					require.NotContains(t, section, "fallback")
				case "fallback":
					require.Contains(t, section, "**Review required:**")
					require.Contains(t, section, "- **fallback-user:** Used the configured fallback because no suitable candidate was found.")
					require.Equal(t, 1, strings.Count(section, "fallback because"), "fallback handling is explained once")
				case "favorable":
					require.Contains(t, section, "**No review needed:**")
					require.Contains(t, section, "All checks are positive and policy permits no review.")
					require.NotContains(t, section, "No reviewer was requested.")
				case "no candidate", "no suitable candidate":
					require.Contains(t, section, "**No eligible reviewer:**")
					require.Contains(t, section, "Review remains required; no eligible candidate or fallback reviewer is available.")
				case "escaped explanation":
					require.Contains(t, section, "Review &#91;credentials&#93; &#124; &#64;team.")
					require.Contains(t, section, "Owns &#60;access&#62; &#38; &#64;security.")
				}
				if publishCheck {
					require.Equal(t, models.CanvasNodeExecutionResultPassed, reviewFindingsExecution(t, f, root, "pr-check-pending").Result)
				} else {
					require.Empty(t, host.statuses)
				}
			})
		}
	}
}

func TestReviewRequestFindingsRetryReconcilesManagedComment(t *testing.T) {
	host := &reviewRequestHTTP{}
	f, message := reviewRequestCompletedProducer(t, host, 2)
	consumer := reviewFindingsConsumer(t, f, reviewFindingsSettings{publish: true, comment: true}, "")
	root := deliverReviewRequestReport(t, f, consumer, message)
	// GitHub creates the comment, but the response is lost.
	host.commentFails, host.commentStatus, host.commentApplied = 1, 502, true
	_, agents, err := runReviewRequestGraph(t, f, consumer, root, host, "")
	require.NoError(t, err)
	require.Equal(t, 1, agents)
	execution := reviewFindingsExecution(t, f, root, reviewFindingsCommentNode)
	require.Equal(t, "retrying", execution.Metadata.Data()["status"])
	require.Contains(t, execution.Metadata.Data()["lastError"], "pull request comment")
	id, created := onlyComment(t, host)

	processReviewRequestPublication(t, f, host, execution)
	require.NoError(t, f.db.First(execution, "id = ?", execution.ID).Error)
	require.Equal(t, models.CanvasNodeExecutionResultPassed, execution.Result)
	require.Equal(t, "unchanged", execution.Metadata.Data()["status"], "the retry finds the comment through its marker")
	require.EqualValues(t, id, execution.Metadata.Data()["commentId"])
	reconciledID, reconciled := onlyComment(t, host)
	require.Equal(t, id, reconciledID)
	require.Equal(t, created, reconciled)
	require.Len(t, host.reviewerBodies, 1, "publication retries do not request reviewers again")
	require.Len(t, host.selectionEnvironments, 1, "publication retries do not select reviewers again")

	// A newer accepted decision updates the same comment in place.
	f, newer := emitReviewRequestReport(t, f, host, 3)
	newerRoot := deliverReviewRequestReport(t, f, consumer, newer)
	_, _, err = runReviewRequestGraph(t, f, consumer, newerRoot, host, "")
	require.NoError(t, err)
	updatedID, updated := onlyComment(t, host)
	require.Equal(t, id, updatedID)
	require.Contains(t, updated, newerRoot.RunID.String())
	require.Equal(t, 2, host.commentWrites)
}

func TestReviewRequestFindingsShowPartialFailure(t *testing.T) {
	for _, destination := range []string{"body", "comment", "activity"} {
		t.Run(destination, func(t *testing.T) {
			host := &reviewRequestHTTP{}
			f, message := reviewRequestCompletedProducer(t, host, 2)
			consumer := reviewFindingsConsumer(t, f, reviewFindingsSettings{publish: true, body: true, comment: true}, "")
			setReviewRequestCheck(t, f, consumer, true, 2)
			root := deliverReviewRequestReport(t, f, consumer, message)
			scenario := ""
			if destination == "activity" {
				scenario = "activity failure"
			}
			host.bodyFails = destination == "body"
			if destination == "comment" {
				host.commentFails, host.commentStatus = 1, 403
			}
			_, agents, err := runReviewRequestGraph(t, f, consumer, root, host, scenario)
			if destination == "activity" {
				require.ErrorContains(t, err, "activity update unavailable")
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, 1, agents)
			require.Len(t, host.reviewerBodies, 1, "the saved reviewer request is kept")
			require.Equal(t, models.CanvasNodeExecutionResultPassed, reviewFindingsExecution(t, f, root, "pr-check-apply").Result)
			for name, node := range map[string]string{"body": reviewFindingsBodyNodeID, "comment": reviewFindingsCommentNode, "activity": "review-outcome-activity"} {
				execution := reviewFindingsExecution(t, f, root, node)
				if name == destination {
					require.Equal(t, models.CanvasNodeExecutionResultFailed, execution.Result)
					require.NotEmpty(t, execution.ResultMessage)
					continue
				}
				require.Equal(t, models.CanvasNodeExecutionResultPassed, execution.Result, "other reporting destinations remain independent")
			}
		})
	}
}

func TestReviewRequestFindingsKeepNewestSourceAndAttempt(t *testing.T) {
	host := &reviewRequestHTTP{}
	f, older := reviewRequestCompletedProducer(t, host, 2)
	consumer := reviewFindingsConsumer(t, f, reviewFindingsSettings{publish: true, body: true, comment: true}, "")
	olderRoot := deliverReviewRequestReport(t, f, consumer, older)
	f, newer := emitReviewRequestReport(t, f, host, 3)
	newerRoot := deliverReviewRequestReport(t, f, consumer, newer)

	_, _, err := runReviewRequestGraph(t, f, consumer, newerRoot, host, "")
	require.NoError(t, err)
	newest := reviewSection(host.description)
	require.Contains(t, newest, newerRoot.RunID.String())
	_, newestComment := onlyComment(t, host)

	// The older report completes later on the same commit, with PR checks off.
	_, _, err = runReviewRequestGraph(t, f, consumer, olderRoot, host, "")
	require.NoError(t, err)
	var olderPublications int64
	require.NoError(t, f.db.Model(&models.CanvasNodeExecution{}).Where("root_event_id = ? AND node_id IN ?", olderRoot.ID, []string{reviewFindingsBodyNodeID, reviewFindingsCommentNode}).Count(&olderPublications).Error)
	require.Zero(t, olderPublications, "superseded reviewer selection must not reach publication")
	require.Equal(t, newest, reviewSection(host.description))
	_, comment := onlyComment(t, host)
	require.Equal(t, newestComment, comment)

	// A whole-run retry of the newer report is a newer attempt. An earlier
	// attempt that was accepted first cannot write after it.
	trigger, err := models.FindCanvasNode(f.db, consumer.ID, reviewRequestTriggerNodeID)
	require.NoError(t, err)
	firstRetry := retryReviewRequest(t, f, consumer, trigger, newerRoot)
	host.holdPublications = true
	_, _, err = runReviewRequestGraph(t, f, consumer, firstRetry, host, "")
	require.NoError(t, err)
	host.holdPublications = false
	held := reviewFindingsExecution(t, f, firstRetry, reviewFindingsBodyNodeID)
	retried := retryReviewRequest(t, f, consumer, trigger, newerRoot)
	_, _, err = runReviewRequestGraph(t, f, consumer, retried, host, "")
	require.NoError(t, err)
	latest := reviewSection(host.description)
	require.Contains(t, latest, retried.RunID.String())
	processReviewRequestPublication(t, f, host, held)
	require.NoError(t, f.db.First(held, "id = ?", held.ID).Error)
	require.Equal(t, "skipped", held.Metadata.Data()["status"])
	require.Equal(t, latest, reviewSection(host.description))
}

func TestReviewRequestFindingsSettingsChangesFencePendingWrites(t *testing.T) {
	for _, change := range []string{"disabled", "enabled again"} {
		t.Run(change, func(t *testing.T) {
			host := &reviewRequestHTTP{}
			f, message := reviewRequestCompletedProducer(t, host, 2)
			consumer := reviewFindingsConsumer(t, f, reviewFindingsSettings{publish: true, body: true}, "")
			root := deliverReviewRequestReport(t, f, consumer, message)
			host.holdPublications = true
			_, _, err := runReviewRequestGraph(t, f, consumer, root, host, "")
			require.NoError(t, err)
			host.holdPublications = false
			setReviewFindingsNode(t, f, consumer, false, 1)
			if change == "enabled again" {
				setReviewFindingsNode(t, f, consumer, true, 2)
			}
			execution := reviewFindingsExecution(t, f, root, reviewFindingsBodyNodeID)
			processReviewRequestPublication(t, f, host, execution)
			require.NoError(t, f.db.First(execution, "id = ?", execution.ID).Error)
			require.Equal(t, "skipped", execution.Metadata.Data()["status"], "obsolete attempts never write")
			require.Empty(t, reviewSection(host.description))
			if change == "disabled" {
				return
			}
			// Future attempts use the new activation.
			f, newer := emitReviewRequestReport(t, f, host, 3)
			newerRoot := deliverReviewRequestReport(t, f, consumer, newer)
			_, _, err = runReviewRequestGraph(t, f, consumer, newerRoot, host, "")
			require.NoError(t, err)
			require.Contains(t, reviewSection(host.description), newerRoot.RunID.String())
		})
	}
}

func retryReviewRequest(t *testing.T, f publicationFixture, consumer *models.Canvas, trigger *models.CanvasNode, original *models.CanvasEvent) *models.CanvasEvent {
	t.Helper()
	retry, err := canvasactions.ReemitTriggerEvent(t.Context(), f.db, consumer, trigger.NodeID, original.ID)
	require.NoError(t, err)
	root, err := models.FindCanvasEventInTransaction(f.db, uuid.MustParse(retry.EventId))
	require.NoError(t, err)
	return root
}

// setReviewFindingsNode saves a new live version like the settings editor.
func setReviewFindingsNode(t *testing.T, f publicationFixture, consumer *models.Canvas, enabled bool, generation int) {
	t.Helper()
	node, err := models.FindCanvasNode(f.db, consumer.ID, reviewFindingsBodyNodeID)
	require.NoError(t, err)
	configuration := node.Configuration.Data()
	configuration["enabled"], configuration["activationGeneration"] = enabled, generation
	require.NoError(t, f.db.Model(node).Update("configuration", datatypes.NewJSONType(configuration)).Error)
	version, err := models.FindLiveCanvasVersionByCanvasInTransaction(f.db, consumer)
	require.NoError(t, err)
	version.ID = uuid.New()
	findIntakeNode(version.Nodes, reviewFindingsBodyNodeID).Configuration = configuration
	require.NoError(t, f.db.Create(version).Error)
	require.NoError(t, f.db.Model(consumer).Update("live_version_id", version.ID).Error)
	consumer.LiveVersionID = &version.ID
}

func TestReviewRequestReconcilesRepeatedReportsBeforePublication(t *testing.T) {
	for _, publishCheck := range []bool{false, true} {
		t.Run(fmt.Sprint(publishCheck), func(t *testing.T) {
			host := &reviewRequestHTTP{alreadyAsked: true} // This pre-existing request must never be adopted.
			f, message := reviewRequestCompletedProducer(t, host, 2)
			consumer := reviewFindingsConsumer(t, f, reviewFindingsSettings{publish: true, body: true, comment: true}, "")
			setReviewRequestCheck(t, f, consumer, publishCheck, 2)
			run := func(scenario string) map[string]any {
				t.Helper()
				root := deliverReviewRequestReport(t, f, consumer, message)
				outcome, _, err := runReviewRequestGraph(t, f, consumer, root, host, scenario)
				require.NoError(t, err)
				return outcome
			}
			first := run("")
			require.Equal(t, "already_covered", first["request-reviewers"].(map[string]any)["status"])
			require.Empty(t, host.reviewerBodies)
			replacement := run("replacement")
			environment := host.selectionEnvironments[len(host.selectionEnvironments)-1]
			var previous, requested []pulls.ReviewerIdentity
			require.NoError(t, json.Unmarshal([]byte(environment["SUPERPLANE_REVIEW_REQUEST_PREVIOUS_SELECTION"]), &previous))
			require.Len(t, previous, 1)
			require.Equal(t, "octocat", previous[0].Login)
			require.NoError(t, json.Unmarshal([]byte(environment["SUPERPLANE_REVIEW_REQUEST_CURRENT_REVIEWERS"]), &requested))
			require.Contains(t, requested, pulls.ReviewerIdentity{ID: 2, Login: "octocat"})

			require.Equal(t, "requested", replacement["request-reviewers"].(map[string]any)["status"])
			require.Empty(t, host.reviewerRemovals, "pre-existing requests have no automation owner")
			require.Contains(t, reviewSection(host.description), "- **fallback-user:**")
			require.NotContains(t, reviewSection(host.description), "- **octocat:**")
			repeated := run("replacement")
			require.Equal(t, "already_covered", repeated["request-reviewers"].(map[string]any)["status"])
			require.Len(t, host.reviewerBodies, 1)
			published := reviewSection(host.description)
			failedRoot := deliverReviewRequestReport(t, f, consumer, message)
			failedOutcome, _, err := runReviewRequestGraph(t, f, consumer, failedRoot, host, "reported lookup error")
			require.NoError(t, err)
			require.NotContains(t, failedOutcome, "request-reviewers")
			require.Equal(t, published, reviewSection(host.description))
			require.Len(t, host.pendingReviewers, 1)
			failedRoot = deliverReviewRequestReport(t, f, consumer, message)
			host.discoveryError = true
			failedOutcome, _, err = runReviewRequestGraph(t, f, consumer, failedRoot, host, "")
			require.Error(t, err)
			require.NotContains(t, failedOutcome, "request-reviewers")
			host.discoveryError = false
			require.Equal(t, published, reviewSection(host.description))
			require.Len(t, host.pendingReviewers, 1)
			// Select the pre-existing reviewer again. Withdraw only our replacement.
			restored := run("")
			require.Equal(t, "already_covered", restored["request-reviewers"].(map[string]any)["status"])
			require.Equal(t, []string{"fallback-user"}, host.reviewerRemovals)
			require.Contains(t, reviewSection(host.description), "- **octocat:**")
			require.Empty(t, host.pendingReviewers)
			// Add an owned request again, then let an all-positive report withdraw it.
			run("replacement")
			f, message = emitReviewRequestReport(t, f, host, 5)
			unnecessary := run("favorable")
			require.Contains(t, unnecessary, "withdraw-reviewers")
			require.Empty(t, host.pendingReviewers)
			require.Contains(t, reviewSection(host.description), "**No review needed:**")
			require.Equal(t, []string{"fallback-user", "fallback-user"}, host.reviewerRemovals)
			if publishCheck {
				store := workercontexts.NewPublicationContext(f.db, consumer.OrganizationID, mustReviewCheckNode(t, f, consumer), nil)
				records, err := store.List("github.review-check/")
				require.NoError(t, err)
				require.Len(t, records, 1)
				integration := reviewRequestManagedIntegration{IntegrationContext: reviewRequestIntegration(), store: store}
				require.NoError(t, pulls.RefreshReviewCheck(core.IntegrationHookContext{Parameters: map[string]any{"key": records[0].Key}, Integration: integration, HTTP: host}))
				require.Equal(t, "success", host.statuses[len(host.statuses)-1].GetState())
			}
		})
	}
}

func TestReviewWithdrawalRequiresDurableExplanation(t *testing.T) {
	t.Setenv("BASE_URL", publicationTestBaseURL)
	for _, scenario := range []string{"published", "multiple reviewers", "comment retry", "lost comment response", "comment rejected", "head changes", "superseded", "uncertain delete", "partial withdrawal"} {
		t.Run(scenario, func(t *testing.T) {
			host := &reviewRequestHTTP{}
			f, message := reviewRequestCompletedProducer(t, host, 2)
			consumer := reviewFindingsConsumer(t, f, reviewFindingsSettings{}, "")
			setReviewRequestCheck(t, f, consumer, true, 2)
			selectionScenario := ""
			if scenario == "multiple reviewers" || scenario == "partial withdrawal" {
				selectionScenario = "additional reviewer"
			}
			_, agents, err := runReviewRequestGraph(t, f, consumer, deliverReviewRequestReport(t, f, consumer, message), host, selectionScenario)
			require.NoError(t, err)
			require.Equal(t, 1, agents)
			f, message = emitReviewRequestReport(t, f, host, 5)
			switch scenario {
			case "comment retry", "lost comment response":
				host.commentFails, host.commentStatus, host.commentApplied = 1, 503, scenario == "lost comment response"
			case "comment rejected":
				host.commentFails, host.commentStatus = 1, 403
			case "head changes", "superseded":
				host.holdPublications = true
			case "uncertain delete", "partial withdrawal":
				host.deleteFails, host.deleteApplied = 1, true
				if scenario == "partial withdrawal" {
					host.deleteFailLogin = "fallback-user"
				}
			}
			root := deliverReviewRequestReport(t, f, consumer, message)
			outcome, agents, err := runReviewRequestGraph(t, f, consumer, root, host, "favorable")
			require.Equal(t, 1, agents)
			if scenario == "uncertain delete" || scenario == "partial withdrawal" {
				require.Error(t, err)
				require.NotContains(t, outcome, "pr-check-unnecessary")
				// Retry reconciliation after the response was lost. The ledger must
				// retain earlier removals, including partial writes.
				root = deliverReviewRequestReport(t, f, consumer, message)
				outcome, _, err = runReviewRequestGraph(t, f, consumer, root, host, "favorable")
			}
			require.NoError(t, err)
			selection := outcome[reviewRequestAgentNodeID].(map[string]any)["result"].(map[string]any)
			if slices.Contains([]string{"comment retry", "lost comment response", "head changes", "superseded", "comment rejected"}, scenario) {
				require.NotContains(t, outcome, "pr-check-unnecessary")
				require.NotEqual(t, "success", host.statuses[len(host.statuses)-1].GetState())
				if scenario == "comment rejected" {
					return
				}
				comment := reviewFindingsExecution(t, f, root, "withdrawal-comment")
				if scenario == "head changes" {
					host.movedHead = true
				}
				if scenario == "superseded" {
					// A new policy decision requires review before the delayed comment finishes.
					_, _, err = runReviewRequestGraph(t, f, consumer, deliverReviewRequestReport(t, f, consumer, message), host, "favorable policy")
					require.NoError(t, err)
				}
				host.holdPublications = false
				processReviewRequestPublication(t, f, host, comment)
				outcome, resumedAgents, resumeErr := runReviewRequestGraph(t, f, consumer, root, host, "", comment)
				require.NoError(t, resumeErr)
				require.Zero(t, resumedAgents, "publication retries must not repeat selection")
				if scenario == "head changes" || scenario == "superseded" {
					require.NotEqual(t, "success", host.statuses[len(host.statuses)-1].GetState())
					return
				}
				require.Contains(t, outcome, "pr-check-unnecessary")
			}
			_, body := onlyComment(t, host)
			require.Contains(t, body, "**Review no longer required:** All checks are positive and policy permits no review.")
			require.Contains(t, body, "octocat")
			require.Contains(t, body, "Assessed commit: abc")
			require.Contains(t, body, "[View Review request run](<"+f.workspaceRunURL(consumer, root.RunID)+">)")
			rationale := selection["rationale"].(string)
			activity, err := models.FindPullRequestActivityByRunID(f.db, root.RunID)
			require.NoError(t, err)
			require.Contains(t, activity.Description, rationale, "the run keeps detailed evidence")
			for _, evidence := range []string{"Policy evaluation", "Eligibility checks", "Contributors", "Contribution history", "0123456789abcdef0123456789abcdef01234567", "Ownership research"} {
				require.Contains(t, rationale, evidence)
				require.NotContains(t, body, evidence)
			}
			require.NotContains(t, host.description, "superplane:review-request:start", "optional findings remain disabled")
			require.Equal(t, "success", host.statuses[len(host.statuses)-1].GetState())
			if scenario == "multiple reviewers" || scenario == "partial withdrawal" {
				require.Contains(t, body, "fallback-user")
			}
			require.Empty(t, host.pendingReviewers)
			require.Equal(t, 1, host.commentWrites, "a lost POST response must reuse the managed comment")
			if scenario == "published" {
				_, _, err = runReviewRequestGraph(t, f, consumer, deliverReviewRequestReport(t, f, consumer, message), host, "favorable")
				require.NoError(t, err)
				require.Equal(t, 1, host.commentWrites, "a confirmed explanation clears the publication obligation")
			}
		})
	}
}

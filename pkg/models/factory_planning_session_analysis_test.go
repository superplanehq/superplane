package models

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/database"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestFactory_AttachAnalysisSessionReusesEndedSession(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-reuse")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	require.NoError(t, session.SendUserMessage(db, "The retry lives in billing/retry.ts.", uuid.Nil))
	require.NoError(t, session.End(db))

	nextRun, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	again, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: nextRun.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, session.ID, again.ID)
	assert.Equal(t, PlanningSessionStateRunning, again.State)
	assert.Equal(t, nextRun.ID, *again.CanvasRunID)
	require.Len(t, again.Messages, 1)
	assert.Equal(t, "The retry lives in billing/retry.ts.", again.Messages[0].Text)
}

func TestFactory_AttachAnalysisSessionReconnectsRunningSessionWithoutRun(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-reconnect")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	initialRun, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: initialRun.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	require.NoError(t, session.SendUserMessage(db, "Use the existing retry helper.", uuid.Nil))
	require.NoError(t, session.DetachAgentRun(db))

	nextRun, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	reconnected, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: nextRun.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	assert.Equal(t, session.ID, reconnected.ID)
	assert.Equal(t, PlanningSessionStateRunning, reconnected.State)
	require.NotNil(t, reconnected.CanvasRunID)
	assert.Equal(t, nextRun.ID, *reconnected.CanvasRunID)
	require.Len(t, reconnected.Messages, 1)
	assert.Equal(t, "Use the existing retry helper.", reconnected.Messages[0].Text)
}

func TestFactory_AttachAnalysisSessionKeepsEarlierRefinementRunsInTaskHistory(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-history")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	attach := func() *CanvasRun {
		run, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
		require.NoError(t, err)
		_, err = factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
			Repository:  "acme/payments",
			CanvasID:    canvas.ID,
			CanvasRunID: run.ID,
			WorkOrderID: order.ID,
		})
		require.NoError(t, err)
		return run
	}
	first := attach()
	session, err := FindPlanningSessionByRun(db, first.ID)
	require.NoError(t, err)
	// A chat message after the first run finishes detaches it and starts a new run.
	require.NoError(t, session.DetachAgentRun(db))
	second := attach()

	subscription := true
	require.NoError(t, factoryModel.UpdateOnboarding(db, FactoryOnboardingPatch{CodexSubscription: &subscription}))
	runs, err := order.ListRuns(db)
	require.NoError(t, err)
	ids := make([]uuid.UUID, len(runs))
	for i := range runs {
		ids[i] = runs[i].ID
	}
	assert.ElementsMatch(t, []uuid.UUID{first.ID, second.ID}, ids)

	child, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(child).UpdateColumn("parent_run_id", first.ID).Error)
	grandchild, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(grandchild).UpdateColumn("parent_run_id", child.ID).Error)

	for _, run := range []*CanvasRun{first, child, grandchild, second} {
		restricted, err := IsAnalysisSessionRun(db, org.ID, run.ID)
		require.NoError(t, err)
		assert.True(t, restricted, "planning restrictions for run %s", run.ID)
	}
	unrelated, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	restricted, err := IsAnalysisSessionRun(db, org.ID, unrelated.ID)
	require.NoError(t, err)
	assert.False(t, restricted)
}

func TestFactoryPlanningSession_NeedsAnalysisRestart(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-restart")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	assert.False(t, session.NeedsAnalysisRestart(db))

	now := time.Now()
	require.NoError(t, db.Model(run).Updates(map[string]any{
		"state":       CanvasRunStateFinished,
		"result":      CanvasRunResultCancelled,
		"finished_at": &now,
		"updated_at":  &now,
	}).Error)
	assert.True(t, session.NeedsAnalysisRestart(db))

	require.NoError(t, session.End(db))
	assert.True(t, session.NeedsAnalysisRestart(db))
}

func TestFactoryWorkOrder_StatusTransitionEndsAnalysisSession(t *testing.T) {
	for _, test := range []struct {
		name              string
		state             string
		result            string
		expectedRunResult string
	}{
		{name: "start", state: FactoryWorkOrderStateOpen, expectedRunResult: CanvasRunResultPassed},
		{name: "archive", state: FactoryWorkOrderStateClosed, result: FactoryWorkOrderResultRejected},
	} {
		t.Run(test.name, func(t *testing.T) {
			require.NoError(t, database.TruncateTables())
			org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-transition-"+test.name)
			db := database.DB(t.Context())
			canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
			order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
			require.NoError(t, err)
			run, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
			require.NoError(t, err)
			session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
				Repository:  "acme/payments",
				CanvasID:    canvas.ID,
				CanvasRunID: run.ID,
				WorkOrderID: order.ID,
			})
			require.NoError(t, err)

			var automation *CanvasRun
			if test.state == FactoryWorkOrderStateClosed {
				automation, err = CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
				require.NoError(t, err)
				event := analysisWorkOrderCreatedEvent(canvas.ID, automation.ID, order.ID, true)
				event.ID = uuid.New()
				require.NoError(t, db.Create(event).Error)
			}

			changed, err := order.UpdateStatus(db, FactoryWorkOrderStatusUpdate{
				ToState: test.state,
				Result:  test.result,
				Actor:   &userID,
			})
			require.NoError(t, err)
			assert.True(t, changed)

			session, err = FindPlanningSession(db, org.ID, factoryModel.ID, session.ID)
			require.NoError(t, err)
			assert.Equal(t, PlanningSessionStateEnded, session.State)
			run, err = FindUnscopedCanvasRun(db, run.ID)
			require.NoError(t, err)
			assert.Equal(t, CanvasRunStateCancelling, run.State)
			assert.Equal(t, test.expectedRunResult, run.Result)
			if automation != nil {
				automation, err = FindUnscopedCanvasRun(db, automation.ID)
				require.NoError(t, err)
				assert.Equal(t, CanvasRunStateCancelling, automation.State)
			}
		})
	}
}

func TestAnalysisContinuationTextIncludesSpecScoreAndChat(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-continue")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	require.NoError(t, session.PublishSpec(db, "# Retry refunds\n\n## Executive summary\n\nStop double charges.\n", safeTestMarkdown))
	_, err = order.ReportCheck(db, FactoryWorkOrderCheckParams{
		Key:      PlanningClarityCheckKey,
		Name:     PlanningClarityCheckName,
		Score:    4,
		MaxScore: PlanningScoreMax,
		Format:   FactoryWorkOrderCheckFormatFraction,
		Level:    planningScoreLevel(4, PlanningScoreMax),
		Summary:  "One decision is still open.",
	})
	require.NoError(t, err)
	_, err = order.ReportCheck(db, FactoryWorkOrderCheckParams{
		Key:      PlanningConfidenceCheckKey,
		Name:     PlanningConfidenceCheckName,
		Score:    3,
		MaxScore: PlanningScoreMax,
		Format:   FactoryWorkOrderCheckFormatFraction,
		Level:    planningScoreLevel(3, PlanningScoreMax),
		Summary:  "This issue is a mixed fit for an agent.",
	})
	require.NoError(t, err)
	require.NoError(t, session.RecordAgentMessage(db, "I found the retry seam in billing/retry.go."))
	require.NoError(t, session.SendUserMessage(db, "Keep the existing retry helper.", uuid.Nil))

	text, err := AnalysisContinuationText(db, session)
	require.NoError(t, err)
	assert.Contains(t, text, "Continue this SuperPlane analysis session")
	assert.Contains(t, text, "Follow the task prompt")
	assert.Contains(t, text, "If no score is published yet, this turn is a plan turn")
	assert.Contains(t, text, "Publish the required scores before you ask or stop")
	assert.Contains(t, text, "Publish the specification only when this turn updates the plan")
	assert.Contains(t, text, "Publish the scores when the plan changes, a score would change, or the user asks to update a score")
	assert.Contains(t, text, "When every required score is 3, publish each required score on that plan turn")
	assert.Contains(t, text, "You may update a score without rewriting the specification")
	assert.NotContains(t, text, "Publish the specification and the scores only when this turn updates the plan")
	assert.Contains(t, text, "End an answer, and the first plan, with how to update the plan or the scores")
	assert.NotContains(t, text, "every turn")
	assert.Contains(t, text, "include the plan body on add_artifact")
	assert.NotContains(t, text, "propose_spec")
	assert.NotContains(t, text, "If Clarity is still 1 or 2")
	assert.Contains(t, text, "Stop double charges.")
	assert.Contains(t, text, "Current Clarity: 4/5\nOne decision is still open.")
	assert.Contains(t, text, "Current Confidence: 3/5\nThis issue is a mixed fit for an agent.")
	assert.Contains(t, text, "I found the retry seam in billing/retry.go.")
	assert.Contains(t, text, "Keep the existing retry helper.")
	assert.Equal(t, 1, strings.Count(text, "Keep the existing retry helper."))

	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: true, Confidence: false}))
	text, err = AnalysisContinuationText(db, session)
	require.NoError(t, err)
	assert.Contains(t, text, "Call add_artifact with the plan and add_checks with the scores")
	assert.Contains(t, text, "When every required score is 3, publish each required score on that plan turn")
	assert.NotContains(t, text, "Publish the Clarity score when the plan changes")
	assert.Contains(t, text, "Current Confidence: 3/5\nThis issue is a mixed fit for an agent.")
}

func TestAnalysisConversationWindowKeepsRecentMessagesWithHeadroom(t *testing.T) {
	messages := []PlanningSessionMessage{
		{Role: PlanningSessionMessageRoleUser, Text: "oldest context"},
		{Role: PlanningSessionMessageRoleAgent, Text: "older answer"},
		{Role: PlanningSessionMessageRoleUser, Text: "recent context"},
		{Role: PlanningSessionMessageRoleAgent, Text: "latest answer"},
	}
	hardLimit := analysisMessageContextCharacters(messages[1]) +
		analysisMessageContextCharacters(messages[2]) +
		analysisMessageContextCharacters(messages[3]) + 1

	window := analysisConversationWindow(messages, hardLimit)

	require.NotEmpty(t, window.Messages)
	assert.Equal(t, messages[len(messages)-len(window.Messages):], window.Messages)
	assert.Equal(t, len(messages)-len(window.Messages), window.Omitted)
	assert.LessOrEqual(t, analysisMessagesContextCharacters(window.Messages), hardLimit*analysisRewindRetentionPercent/100)
}

func TestAnalysisConversationWindowKeepsAllStoredMessagesWhenTheyFit(t *testing.T) {
	messages := []PlanningSessionMessage{
		{Role: PlanningSessionMessageRoleUser, Text: "first"},
		{Role: PlanningSessionMessageRoleAgent, Text: "second"},
	}

	window := analysisConversationWindow(messages, analysisMessagesContextCharacters(messages))

	assert.Equal(t, messages, window.Messages)
	assert.Zero(t, window.Omitted)
}

func TestAnalysisConversationWindowTruncatesOnlyTheRewindCopyOfAnOversizedLatestMessage(t *testing.T) {
	message := PlanningSessionMessage{Role: PlanningSessionMessageRoleUser, Text: strings.Repeat("context ", 100)}
	messages := []PlanningSessionMessage{message}

	window := analysisConversationWindow(messages, 120)

	require.Len(t, window.Messages, 1)
	assert.Contains(t, window.Messages[0].Text, analysisRewindTruncationMarker)
	assert.Equal(t, message.Text, messages[0].Text)
	assert.LessOrEqual(t, analysisMessagesContextCharacters(window.Messages), 120)
}

func TestAnalysisContinuationTextBoundsRewindWithoutDeletingHistory(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-history")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	for index := range 30 {
		message := fmt.Sprintf("message-%02d %s", index, strings.Repeat("context ", 300))
		if index%2 == 0 {
			require.NoError(t, session.SendUserMessage(db, message, uuid.Nil))
			continue
		}
		require.NoError(t, session.RecordAgentMessage(db, message))
	}

	history, err := ListPlanningSessionMessages(db, session.ID)
	require.NoError(t, err)
	require.Len(t, history, 30)
	rewind, err := AnalysisContinuationText(db, session)
	require.NoError(t, err)
	assert.NotContains(t, rewind, "message-00")
	assert.Contains(t, rewind, "message-29")
	assert.Contains(t, rewind, "older messages are not in this rewind")

	historyAfterRewind, err := ListPlanningSessionMessages(db, session.ID)
	require.NoError(t, err)
	assert.Equal(t, history, historyAfterRewind)
}

func TestFactory_AttachAnalysisSession(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-attach")
	db := database.DB(t.Context())
	canvas, _ := createPlanningCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)

	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, order.ID.String(), session.Draft().WorkOrderID)
	assert.Equal(t, run.ID, *session.CanvasRunID)

	again, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	assert.Equal(t, session.ID, again.ID)
}

func TestFactoryPlanningSession_ProposeConfidenceWithoutSpec(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-score-only")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	err = session.ProposeConfidence(db, 5, "The plan is ready.")
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
	assert.Contains(t, err.Error(), "confidence")

	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	assert.Empty(t, checks)
}

func TestFactoryPlanningSession_ProposeClarityAndConfidenceAreSeparateChecks(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-two-scores")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	err = session.ProposeClarity(db, 5, "The plan is ready.")
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
	err = session.ProposeConfidence(db, 5, "The plan is ready.")
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)

	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	assert.Empty(t, checks)
}

func TestFactoryPlanningSession_RejectsDisabledScores(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-score-off")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: false, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	err = session.ProposeClarity(db, 4, "The path is mapped.")
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
	err = session.ProposeConfidence(db, 3, "The change is a mixed fit.")
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)

	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: true, Confidence: false}))
	err = session.ProposeConfidence(db, 2, "The change still needs a test.")
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
	err = session.ProposeClarity(db, 5, "The plan is ready.")
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
}

func TestValidatePlanningScoreRejectsZero(t *testing.T) {
	err := validatePlanningScore(planningConfidenceScore, 0)
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
	assert.Contains(t, err.Error(), "confidence score must be 1 through 5")
}

func TestValidatePlanningScoreAcceptsOneAndFive(t *testing.T) {
	require.NoError(t, validatePlanningScore(planningClarityScore, 1))
	require.NoError(t, validatePlanningScore(planningClarityScore, 5))
}

func TestAnalysisConversationWindowSkipsPlanBanners(t *testing.T) {
	messages := []PlanningSessionMessage{
		{Role: PlanningSessionMessageRoleUser, Text: "Add refund retries."},
		{Role: PlanningSessionMessageRolePlan, Text: `{"score":4,"summary":"Clear"}`},
		{Role: PlanningSessionMessageRoleAgent, Text: "I updated the plan."},
	}

	window := analysisConversationWindow(messages, analysisMessagesContextCharacters(messages))

	assert.Equal(t, []PlanningSessionMessage{messages[0], messages[2]}, window.Messages)
	assert.Zero(t, window.Omitted)
	assert.NotContains(t, window.Messages, messages[1])
}

func TestFactoryPlanningSession_ProposeSpecAndConfidence(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-propose")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	body := "# Retry refunds\n\n## Executive summary\n\nStop double charges.\n"
	require.NoError(t, session.PublishSpec(db, body, safeTestMarkdown))
	err = session.ProposeConfidence(db, 4, "This issue is a good fit for an agent.")
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)

	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	assert.Equal(t, planningSpecArtifactKey(order.ID), *artifacts[0].Key)
	var data map[string]any
	require.NoError(t, json.Unmarshal(artifacts[0].Data, &data))
	assert.Equal(t, "plan.md", data["name"])
	assert.Equal(t, "plan.md", data["title"])
	assert.Contains(t, string(artifacts[0].Data), "Stop double charges.")

	require.NoError(t, session.PublishSpec(db, body+"\n## Problem\n\nThe retry is missing.\n", safeTestMarkdown))
	artifacts, err = order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	assert.Contains(t, string(artifacts[0].Data), "The retry is missing.")

	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	assert.Empty(t, checks)

	found, err := FindPlanningSessionByDraftWorkOrder(db, org.ID, factoryModel.ID, order.ID)
	require.NoError(t, err)
	assert.Equal(t, session.ID, found.ID)

	other, err := factoryModel.CreateWorkOrder(db, "Retry invoices", "Stop double invoices.", &userID, nil, nil)
	require.NoError(t, err)
	otherRun, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	otherSession, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: otherRun.ID,
		WorkOrderID: other.ID,
	})
	require.NoError(t, err)
	require.NoError(t, otherSession.PublishSpec(db, "# Retry invoices\n\n## Executive summary\n\nStop double invoices.\n", safeTestMarkdown))

	otherArtifacts, err := other.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, otherArtifacts, 1)
	assert.Equal(t, planningSpecArtifactKey(other.ID), *otherArtifacts[0].Key)
	assert.Contains(t, string(otherArtifacts[0].Data), "Stop double invoices.")
}

func TestFactoryPlanningSession_ProposeSpecDoesNotOverwriteTitleOnlyArtifact(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-title")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	_, err = order.CreateArtifact(db, FactoryWorkOrderArtifactParams{
		Type: FactoryWorkOrderArtifactTypeMarkdown,
		Data: map[string]any{
			"name":  PlanningSpecArtifactTitle,
			"title": PlanningSpecArtifactTitle,
			"body":  "# Retry refunds\n\n## Executive summary\n\nFirst write.\n",
		},
	})
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	require.NoError(t, session.PublishSpec(db, "# Retry refunds\n\n## Executive summary\n\nFollow-up write.\n", safeTestMarkdown))

	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, artifacts, 2)
	for _, artifact := range artifacts {
		if artifact.Key == nil {
			assert.Contains(t, string(artifact.Data), "First write.")
			continue
		}
		assert.Equal(t, planningSpecArtifactKey(order.ID), *artifact.Key)
		assert.Contains(t, string(artifact.Data), "Follow-up write.")
	}
}

func TestFactoryPlanningSession_ProposeSpecRestoresSignedFileURLs(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-spec-restore")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	file := mustReadyTaskFile(t, db, org.ID, factoryModel.ID, order.ID, userID, "shot.png", "image/png")
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	gcsURL := "https://storage.googleapis.com/superplane-prod-global/881b70a0-5c9e-47da-a4ca-395f402f3aea/orgs/" +
		org.ID.String() + "/workspaces/" + factoryModel.ID.String() + "/tasks/" + order.ID.String() + "/" + file.ID.String() +
		"?X-Goog-Algorithm=GOOG4-RSA-SHA256&sp_file=1"
	require.NoError(t, session.PublishSpec(db, "# Retry refunds\n\n## Executive summary\n\nSee ![shot.png]("+gcsURL+")\n", safeTestMarkdown))

	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	stored := string(artifacts[0].Data)
	assert.Contains(t, stored, "![shot.png]("+blob.FileRef(file.ID)+")")
	assert.NotContains(t, stored, "sp_file=1")

	reloaded, err := factoryModel.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, "Stop double charges.", reloaded.Description)
}

func TestFactoryPlanningSession_ProposeSpecAppendsMissingDescriptionFileRefs(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-spec-append")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	file := mustReadyTaskFile(t, db, org.ID, factoryModel.ID, order.ID, userID, "shot.png", "image/png")
	description := "See ![shot.png](" + blob.FileRef(file.ID) + ")"
	require.NoError(t, order.UpdateContent(db, nil, &description))
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	require.NoError(t, session.PublishSpec(db, "# Retry refunds\n\n## Executive summary\n\nStop double charges.\n", safeTestMarkdown))

	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	stored := string(artifacts[0].Data)
	assert.Contains(t, stored, "![shot.png]("+blob.FileRef(file.ID)+")")

	reloaded, err := factoryModel.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, description, reloaded.Description)
}

func TestFactoryPlanningSession_ProposeSpecEscapesMarkdownFilenames(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-spec-escape")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	file := mustReadyTaskFile(t, db, org.ID, factoryModel.ID, order.ID, userID, "shot](evil.com", "image/png")
	description := "See ![orig](" + blob.FileRef(file.ID) + ")"
	require.NoError(t, order.UpdateContent(db, nil, &description))
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	require.NoError(t, session.PublishSpec(db, "# Retry refunds\n\n## Executive summary\n\nStop double charges.\n", safeTestMarkdown))

	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	stored := string(artifacts[0].Data)
	assert.Contains(t, stored, "![shot__evil.com]("+blob.FileRef(file.ID)+")")
	assert.NotContains(t, stored, "shot](evil.com")
}

func TestFactoryPlanningSession_ProposeSpecDropsForeignSignedURLs(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-spec-drop")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)

	foreign := uuid.MustParse("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa")
	signed := "https://app.example/api/v1/public/files/" + foreign.String() + "?expires=1&sig=abc&sp_file=1"
	require.NoError(t, session.PublishSpec(db, "# Retry refunds\n\n## Executive summary\n\nSee ![x]("+signed+")\n", safeTestMarkdown))

	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	stored := string(artifacts[0].Data)
	assert.NotContains(t, stored, "sp_file=1")
	assert.NotContains(t, stored, blob.FileRef(foreign))
}

func TestFactory_MaybeAttachAnalysisSessionForSystemCreatedWorkOrder(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-event")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	canvas.Name = "Triage incoming tasks"
	require.NoError(t, db.Model(canvas).Update("name", canvas.Name).Error)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", nil, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)

	event := &CanvasEvent{
		WorkflowID: canvas.ID,
		NodeID:     FactoryAppBacklogTriggerID,
		RunID:      run.ID,
		Data: NewJSONValue(map[string]any{
			"type": workOrderCreatedPayloadType,
			"data": map[string]any{
				WorkOrderCreatedRefinementEnabledDataKey: true,
				"workOrder": map[string]any{
					"id":         order.ID.String(),
					"repository": "acme/payments",
				},
			},
		}),
	}
	require.NoError(t, MaybeAttachAnalysisSession(db, canvas, event, run))
	require.NoError(t, MaybeAttachAnalysisSession(db, canvas, event, run))

	_, err = FindPlanningSessionByRun(db, run.ID)
	assert.ErrorIs(t, err, ErrFactoryPlanningSessionNotFound)
	var links []FactoryWorkOrderRefinementRun
	require.NoError(t, db.Where("run_id = ?", run.ID).Find(&links).Error)
	require.Len(t, links, 1)
	assert.Equal(t, order.ID, links[0].WorkOrderID)
	child, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, db.Model(child).Update("parent_run_id", run.ID).Error)
	for _, runID := range []uuid.UUID{run.ID, child.ID} {
		readOnly, err := IsAnalysisSessionRun(db, org.ID, runID)
		require.NoError(t, err)
		assert.True(t, readOnly)
	}
}

func TestFactory_MaybeAttachAnalysisSessionLinksRejectedModelRun(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-model-rejected")
	db := database.DB(t.Context())
	connection, err := CreateCodexConnection(db, org.ID, userID, time.Now())
	require.NoError(t, err)
	require.NoError(t, connection.StoreUsage(db, nil, []CodexModel{{Model: "gpt-5.4"}}, time.Now()))
	require.NoError(t, db.Model(connection).Updates(map[string]any{
		"status": CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle"),
	}).Error)
	subscription := true
	require.NoError(t, factoryModel.UpdateOnboarding(db, FactoryOnboardingPatch{CodexSubscription: &subscription}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	version, err := FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	nodes := version.Nodes
	nodes = append(nodes, Node{
		ID:   "plan",
		Type: NodeTypeComponent,
		Ref:  NodeRef{Component: &ComponentRef{Name: "runnerCodex"}},
		Configuration: map[string]any{
			"credentials": map[string]any{"source": "subscription"},
			"model":       "gpt-6.1-terra",
		},
	})
	require.NoError(t, db.Model(version).Update("nodes", nodes).Error)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, []uuid.UUID{userID}, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	event := analysisWorkOrderCreatedEvent(canvas.ID, run.ID, order.ID, true)

	err = MaybeAttachAnalysisSession(db, canvas, event, run)
	require.ErrorIs(t, err, ErrSubscriptionModelUnavailable)
	assert.True(t, IsPermanentSubscriptionAdmissionError(err))
	assert.Contains(t, err.Error(), "gpt-6.1-terra")
	_, err = FindPlanningSessionByRun(db, run.ID)
	assert.ErrorIs(t, err, ErrFactoryPlanningSessionNotFound)
	runs, err := order.ListRuns(db)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, run.ID, runs[0].ID)
}

func TestFactory_AttachAnalysisSessionDoesNotLinkAnotherTasksRun(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-run-owner")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	first, err := factoryModel.CreateWorkOrder(db, "First task", "", &userID, nil, nil)
	require.NoError(t, err)
	second, err := factoryModel.CreateWorkOrder(db, "Second task", "", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	_, err = factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		CanvasID: canvas.ID, CanvasRunID: run.ID, WorkOrderID: first.ID,
	})
	require.NoError(t, err)
	// Older sessions can exist without a refinement-run link.
	require.NoError(t, db.Where("run_id = ?", run.ID).Delete(&FactoryWorkOrderRefinementRun{}).Error)
	var links []FactoryWorkOrderRefinementRun
	require.NoError(t, db.Where("run_id = ?", run.ID).Find(&links).Error)
	require.Empty(t, links)

	_, err = factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		CanvasID: canvas.ID, CanvasRunID: run.ID, WorkOrderID: second.ID,
	})
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
	require.NoError(t, db.Where("run_id = ?", run.ID).Find(&links).Error)
	assert.Empty(t, links)
}

func TestFactory_MaybeAttachAnalysisSessionRequiresFeatureAtCreation(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-flag-off")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	event := analysisWorkOrderCreatedEvent(canvas.ID, run.ID, order.ID, false)

	require.NoError(t, MaybeAttachAnalysisSession(db, canvas, event, run))
	_, err = FindPlanningSessionByRun(db, run.ID)
	assert.ErrorIs(t, err, ErrFactoryPlanningSessionNotFound)
}

func TestFactory_MaybeAttachAnalysisSessionRejectsCustomWorkOrderCanvas(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-custom")
	db := database.DB(t.Context())
	canvas, _ := createPlanningCanvas(t, org.ID, factoryModel.ID, userID)
	version, err := FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	nodes := version.Nodes
	nodes[0].ID = FactoryAppBacklogTriggerID
	nodes[0].Ref = NodeRef{Trigger: &TriggerRef{Name: "onWorkOrder"}}
	require.NoError(t, db.Model(version).Update("nodes", nodes).Error)
	createBacklogTriggerCanvasNode(t, db, canvas.ID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, FactoryAppBacklogTriggerID, CanvasRunStateStarted, "")
	require.NoError(t, err)
	event := analysisWorkOrderCreatedEvent(canvas.ID, run.ID, order.ID, true)

	require.NoError(t, MaybeAttachAnalysisSession(db, canvas, event, run))
	_, err = FindPlanningSessionByRun(db, run.ID)
	assert.ErrorIs(t, err, ErrFactoryPlanningSessionNotFound)
}

func TestFactoryPlanningSession_AnalysisFollowUpKeepsTheRequest(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-analysis-follow")
	db := database.DB(t.Context())
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &userID, nil, nil)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	require.NoError(t, session.BeginWait(db))
	require.NoError(t, session.SendUserMessage(db, "The retry lives in billing/retry.ts.", uuid.Nil))

	assert.Equal(t, "The retry lives in billing/retry.ts.", session.Wait().Text)
	assert.NotContains(t, session.Wait().Text, "propose_spec")
	assert.NotContains(t, session.Wait().Text, "propose_draft")
}

func TestWorkOrderReadyForAutoStart(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "auto-start-ready")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: false, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, &line.ID)
	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 3, 3),
		Spec:   "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestMarkdown,
	}))

	ready, err := WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.True(t, ready)

	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 2)}))
	ready, err = WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)

	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 3)}))
	order.State = FactoryWorkOrderStateOpen
	ready, err = WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)

	order.State = FactoryWorkOrderStateDraft
	require.NoError(t, session.ProposeSurvey(db, PlanningSessionSurvey{
		Questions: []PlanningSessionSurveyQuestion{{Prompt: "Which service?", Options: []string{"Payments"}}},
	}))
	ready, err = WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)
}

func TestPlannedWorkOrderReadyForAutoStart(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "planned-auto-start")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: false, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)
	runID := *session.CanvasRunID
	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 3, 3),
		Spec:   "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestMarkdown,
	}))

	ready, err := PlannedWorkOrderReadyForAutoStart(db, factoryModel, order, runID)
	require.NoError(t, err)
	assert.True(t, ready)

	otherRun, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	ready, err = PlannedWorkOrderReadyForAutoStart(db, factoryModel, order, otherRun.ID)
	require.NoError(t, err)
	assert.False(t, ready, "scores from another run do not count")

	chat, err := EnsureTaskChat(db, order)
	require.NoError(t, err)
	correction, err := chat.AppendMessage(db, TaskChatMessageInput{
		Kind: TaskChatMessageUser, Text: "Refund only card payments.", AuthorUserID: &userID,
	})
	require.NoError(t, err)
	ready, err = PlannedWorkOrderReadyForAutoStart(db, factoryModel, order, runID)
	require.NoError(t, err)
	assert.False(t, ready, "the run did not read the newer message")
	run, err := FindUnscopedCanvasRun(db, runID)
	require.NoError(t, err)
	require.NoError(t, db.Model(correction).Update("created_at", run.CreatedAt.Add(-time.Minute)).Error)
	ready, err = PlannedWorkOrderReadyForAutoStart(db, factoryModel, order, runID)
	require.NoError(t, err)
	assert.True(t, ready, "the run read the earlier message")
	_, err = chat.AppendMessage(db, TaskChatMessageInput{
		Kind: TaskChatMessageQuestion, Text: "Which service?", Data: []byte(`{"state":"open"}`),
	})
	require.NoError(t, err)
	ready, err = PlannedWorkOrderReadyForAutoStart(db, factoryModel, order, runID)
	require.NoError(t, err)
	assert.False(t, ready, "an open chat question blocks the start")
}

func TestWorkOrderReadyForAutoStartIgnoresEarlierScore(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "auto-start-earlier-score")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, &line.ID)
	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 3, 3),
		Spec:   "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestMarkdown,
	}))

	require.NoError(t, session.SendUserMessage(db, "The refund path changed.", userID))
	ready, err := WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)

	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 3)}))
	ready, err = WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.True(t, ready)

	nextRun, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, session.AttachAgentRun(db, nextRun.ID, ""))
	ready, err = WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)

	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 3)}))
	ready, err = WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.True(t, ready)
}

func TestWorkOrderReadyForAutoStartRequiresSpec(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "auto-start-spec")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: false, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, &line.ID)
	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 3)}))

	ready, err := WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)
}

func TestWorkOrderReadyForAutoStartRequiresClarityWhenEnabled(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "auto-start-clarity")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, &line.ID)
	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 2, 3),
		Spec:   "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestMarkdown,
	}))

	ready, err := WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)

	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 3)}))
	ready, err = WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)
}

func TestWorkOrderReadyForAutoStartBlocksWhenFirstScoreFallsOffRecentScores(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "auto-start-first-score-history")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, &line.ID)
	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 3, 2),
		Spec:   "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestMarkdown,
	}))
	for range MaxFactoryWorkOrderCheckRecentScores {
		require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 3)}))
	}

	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	var verifiability *FactoryWorkOrderCheck
	for i := range checks {
		if checks[i].Key == PlanningVerifiabilityCheckKey {
			verifiability = &checks[i]
			break
		}
	}
	require.NotNil(t, verifiability)
	assert.Equal(t, float64(PlanningReviewScoreMax), verifiability.Score)
	assert.NotContains(t, []float64(verifiability.RecentScores), float64(2))

	ready, err := WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)
}

func mustAnalysisOrder(
	t *testing.T,
	db *gorm.DB,
	factoryModel *Factory,
	canvasID, userID uuid.UUID,
	autoStartLineID *uuid.UUID,
) (*FactoryWorkOrder, *FactoryPlanningSession) {
	t.Helper()
	order, err := factoryModel.CreateWorkOrderWithAutoStart(db, "Retry refunds", "Stop double charges.", &userID, nil, nil, autoStartLineID)
	require.NoError(t, err)
	run, err := CreateCanvasRunInTransaction(db, canvasID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvasID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	return order, session
}

func mustReadyTaskFile(
	t *testing.T,
	db *gorm.DB,
	organizationID, factoryID, workOrderID, userID uuid.UUID,
	filename, contentType string,
) *File {
	t.Helper()
	file, err := CreatePendingFile(db, CreateFileParams{
		Scope:          blob.ScopeTask,
		OrganizationID: organizationID,
		FactoryID:      factoryID,
		WorkOrderID:    workOrderID,
		Filename:       filename,
		ContentType:    contentType,
		CreatedByID:    userID,
	})
	require.NoError(t, err)
	require.NoError(t, file.MarkReady(db, 12, "abc"))
	return file
}

func createAnalysisCanvas(t *testing.T, orgID, factoryID, userID uuid.UUID) *Canvas {
	t.Helper()
	canvas, _ := createPlanningCanvas(t, orgID, factoryID, userID)
	canvas.Name = "Backlog"
	db := database.DB(t.Context())
	require.NoError(t, db.Model(canvas).Update("name", canvas.Name).Error)
	version, err := FindLiveCanvasVersionInTransaction(db, canvas.ID)
	require.NoError(t, err)
	nodes := version.Nodes
	nodes[0].ID = FactoryAppBacklogTriggerID
	nodes[0].Ref = NodeRef{Trigger: &TriggerRef{Name: "onWorkOrder"}}
	nodes[0].Metadata = FactoryAppTemplateMetadata(FactoryAppTemplateBacklogID, 1)
	require.NoError(t, db.Model(version).Update("nodes", nodes).Error)
	createBacklogTriggerCanvasNode(t, db, canvas.ID)
	return canvas
}

func createBacklogTriggerCanvasNode(t *testing.T, db *gorm.DB, canvasID uuid.UUID) {
	t.Helper()
	var node CanvasNode
	require.NoError(t, db.Where("workflow_id = ? AND node_id = ?", canvasID, "start").First(&node).Error)
	node.NodeID = FactoryAppBacklogTriggerID
	node.Name = "On Task"
	node.Ref = datatypes.NewJSONType(NodeRef{Trigger: &TriggerRef{Name: "onWorkOrder"}})
	require.NoError(t, db.Create(&node).Error)
}

func analysisWorkOrderCreatedEvent(canvasID, runID, workOrderID uuid.UUID, refinementEnabled bool) *CanvasEvent {
	return &CanvasEvent{
		WorkflowID: canvasID,
		NodeID:     FactoryAppBacklogTriggerID,
		RunID:      runID,
		Data: NewJSONValue(map[string]any{
			"type": workOrderCreatedPayloadType,
			"data": map[string]any{
				WorkOrderCreatedRefinementEnabledDataKey: refinementEnabled,
				"workOrder": map[string]any{
					"id":         workOrderID.String(),
					"repository": "acme/payments",
				},
			},
		}),
	}
}

package models

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"gorm.io/gorm"
)

func TestFactoryPlanningSession_ProposeUpdateWritesScoresSpecAndSurvey(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-update-all")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)

	err := session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 2, 3),
		Spec:   "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestMarkdown,
		Survey: &PlanningSessionSurvey{
			Questions: []PlanningSessionSurveyQuestion{{Prompt: "Which service?", Options: []string{"Payments", "Billing"}}},
		},
	})
	require.NoError(t, err)

	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 3)
	byKey := map[string]FactoryWorkOrderCheck{}
	for _, check := range checks {
		byKey[check.Key] = check
	}
	assert.Equal(t, 3.0, byKey[PlanningClarityCheckKey].Score)
	assert.Equal(t, PlanningClarityCheckName, byKey[PlanningClarityCheckKey].Name)
	assert.Equal(t, 2.0, byKey[PlanningComplexityCheckKey].Score)
	assert.Equal(t, PlanningComplexityCheckName, byKey[PlanningComplexityCheckKey].Name)
	assert.Equal(t, 3.0, byKey[PlanningVerifiabilityCheckKey].Score)
	assert.Equal(t, PlanningVerifiabilityCheckName, byKey[PlanningVerifiabilityCheckKey].Name)
	assert.Equal(t, float64(PlanningReviewScoreMax), byKey[PlanningClarityCheckKey].MaxScore)
	assert.Equal(t, FactoryWorkOrderCheckLevelPositive, byKey[PlanningClarityCheckKey].Level)
	assert.Equal(t, FactoryWorkOrderCheckLevelCaution, byKey[PlanningComplexityCheckKey].Level)

	spec, err := order.PlanningSpecBody(db)
	require.NoError(t, err)
	assert.Contains(t, spec, "Stop double charges.")

	require.NoError(t, session.reloadMessages(db))
	assert.Equal(t, "Which service?", session.CurrentSurvey().Questions[0].Prompt)
}

func TestFactoryPlanningSession_ProposeUpdateRejectsSurveyForReadyPlan(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-update-ready-survey-rejected")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)
	survey := &PlanningSessionSurvey{
		Questions: []PlanningSessionSurveyQuestion{{
			Prompt:  "Would you like to proceed with this plan?",
			Options: []string{"Yes", "No"},
		}},
	}

	err := session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 3, 3),
		Spec:   "# Confirm billing plan deletion\n", RedactSpec: safeTestMarkdown,
		Survey: survey,
	})
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
	assert.Contains(t, err.Error(), "survey")
	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	assert.Empty(t, checks)
	spec, err := order.PlanningSpecBody(db)
	require.NoError(t, err)
	assert.Empty(t, spec)
	assert.Empty(t, session.CurrentSurvey().Questions)

	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 3, 3),
		Spec:   "# Confirm billing plan deletion\n", RedactSpec: safeTestMarkdown,
	}))
	err = session.ProposeUpdate(db, PlanningSessionUpdate{Survey: survey})
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
	assert.Contains(t, err.Error(), "survey")
	checks, err = order.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 3)
	for _, check := range checks {
		assert.Equal(t, 3.0, check.Score)
	}
	spec, err = order.PlanningSpecBody(db)
	require.NoError(t, err)
	assert.Contains(t, spec, "Confirm billing plan deletion")
	assert.Empty(t, session.CurrentSurvey().Questions)
}

func TestFactoryPlanningSession_ProposeUpdateWritesScoresAndSpecWhenWorkspaceIsHidden(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-update-hidden-workspace")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)
	require.NoError(t, factoryModel.SoftDelete(db))

	err := session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 2, 1),
		Spec:   "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestMarkdown,
	})
	require.NoError(t, err)

	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 3)
	byKey := map[string]FactoryWorkOrderCheck{}
	for _, check := range checks {
		byKey[check.Key] = check
	}
	assert.Equal(t, 3.0, byKey[PlanningClarityCheckKey].Score)
	assert.Equal(t, 2.0, byKey[PlanningComplexityCheckKey].Score)
	assert.Equal(t, 1.0, byKey[PlanningVerifiabilityCheckKey].Score)

	spec, err := order.PlanningSpecBody(db)
	require.NoError(t, err)
	assert.Contains(t, spec, "Stop double charges.")
}

func TestFactoryPlanningSession_ProposeUpdateStoresJSONEncodedSpecAsMarkdown(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-update-encoded-spec")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)

	err := session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 3, 3),
		Spec:   `"# Retry refunds\n\nStop double charges.\n"`, RedactSpec: safeTestMarkdown,
	})
	require.NoError(t, err)

	spec, err := order.PlanningSpecBody(db)
	require.NoError(t, err)
	assert.Equal(t, "# Retry refunds\n\nStop double charges.", strings.TrimSpace(spec))
	assert.NotContains(t, spec, `\n`)
}

func TestPlanningContinuationWithholdsUnverifiedSpec(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-spec-encoded-read")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)
	_, err := order.CreateArtifact(db, FactoryWorkOrderArtifactParams{
		Type: FactoryWorkOrderArtifactTypeMarkdown,
		Key:  planningSpecArtifactKey(order.ID),
		Data: map[string]any{
			"name": PlanningSpecArtifactTitle,
			"body": `"# Retry refunds\n\nStop double charges.\n"`,
		},
	})
	require.NoError(t, err)

	require.NoError(t, session.End(db))
	text, err := AnalysisContinuationText(db, session)
	require.NoError(t, err)
	assert.NotContains(t, text, "Stop double charges.")
}

func TestFactoryPlanningSession_ProposeUpdateRejectsPartialScores(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-update-partial")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	_, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)

	err := session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: &PlanningReviewScores{
			Clarity:    PlanningScoreValue{Score: 3, Summary: "Outcome is clear."},
			Complexity: PlanningScoreValue{Score: 3, Summary: "One run can finish."},
		},
	})
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
	assert.Contains(t, err.Error(), "verifiability")
}

func TestFactoryPlanningSession_ProposeUpdateRejectsFirstSurveyWithoutScores(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-update-first-survey")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	_, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)

	err := session.ProposeUpdate(db, PlanningSessionUpdate{
		Survey: &PlanningSessionSurvey{
			Questions: []PlanningSessionSurveyQuestion{{Prompt: "Which service?", Options: []string{"Payments", "Billing"}}},
		},
	})
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
	assert.Contains(t, err.Error(), "scores")
}

func TestFactoryPlanningSession_ProposeUpdateRejectsNonIntegerScore(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-update-fraction")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	_, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)

	err := session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(2.5, 2, 3)})
	require.ErrorIs(t, err, ErrFactoryPlanningSessionInvalid)
	assert.Contains(t, err.Error(), "clarity")
}

func TestFactoryPlanningSession_ProposeUpdateAllowsLaterSurveyOnly(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-update-later-survey")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	_, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)
	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(1, 2, 3)}))

	err := session.ProposeUpdate(db, PlanningSessionUpdate{
		Survey: &PlanningSessionSurvey{
			Questions: []PlanningSessionSurveyQuestion{{Prompt: "Which service?", Options: []string{"Payments", "Billing"}}},
		},
	})
	require.NoError(t, err)
	require.NoError(t, session.reloadMessages(db))
	assert.Equal(t, "Which service?", session.CurrentSurvey().Questions[0].Prompt)
}

func TestAnalysisContinuationTextUsesProposeUpdateWhenReviewIsOn(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-continue-review")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Confidence: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	_, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)
	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 2, 3),
		Spec:   "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestMarkdown,
	}))

	text, err := AnalysisContinuationText(db, session)
	require.NoError(t, err)
	assert.Contains(t, text, "Call add_artifact with the plan and add_checks with the scores")
	assert.Contains(t, text, "When every required score is 3")
	assert.Contains(t, text, "include the plan body on add_artifact")
	assert.Contains(t, text, "Ask with ask_user only when you need a decision")
	assert.Contains(t, text, "Current Clarity: 3/3")
	assert.Contains(t, text, "Current Complexity: 2/3")
	assert.Contains(t, text, "Current Verifiability: 3/3")
	assert.NotContains(t, text, "propose_spec")
	assert.NotContains(t, text, "Call survey only")
}

func TestFactoryPlanningSession_ProposeUpdateIgnoresConfidenceSetting(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "plan-update-confidence-off")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Confidence: false}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, nil)

	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 2, 3)}))

	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	assert.Len(t, checks, 3)
}

// Review scoring is not optional, so a stored Confidence=false from the
// legacy settings must not block review auto-start.
func TestWorkOrderReadyForAutoStartReviewRequiresAllThreeThrees(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "auto-start-review")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: false, Confidence: false}))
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
}

func TestWorkOrderReadyForAutoStartReviewBlocksLaterMaximumAfterLowFirstScore(t *testing.T) {
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, "auto-start-review-low-first")
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true, Clarity: false, Confidence: false}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, &line.ID)
	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{
		Scores: reviewScores(3, 3, 2),
		Spec:   "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestMarkdown,
	}))

	ready, err := WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)

	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 3)}))
	ready, err = WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)

	require.NoError(t, session.SendUserMessage(db, "The refund path changed.", userID))
	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 3)}))
	ready, err = WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)

	nextRun, err := CreateCanvasRunInTransaction(db, canvas.ID, "start", CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, session.AttachAgentRun(db, nextRun.ID, ""))
	require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 3)}))
	ready, err = WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	require.NoError(t, err)
	assert.False(t, ready)
}

func TestWorkOrderReadyForAutoStartReviewIgnoresLegacyClarityScale(t *testing.T) {
	t.Run("a maximum legacy clarity score does not block the first review scores", func(t *testing.T) {
		db, factoryModel, order, session := switchDraftToReviewPlanning(t, "auto-start-review-after-legacy-max", 5)
		require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 3)}))

		ready, err := WorkOrderReadyForAutoStart(db, factoryModel, order, session)
		require.NoError(t, err)
		assert.True(t, ready)
	})

	t.Run("a legacy score of 3 does not hide a low first review clarity score", func(t *testing.T) {
		db, factoryModel, order, session := switchDraftToReviewPlanning(t, "auto-start-review-after-legacy-three", 3)
		require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(1, 3, 3)}))
		require.NoError(t, session.ProposeUpdate(db, PlanningSessionUpdate{Scores: reviewScores(3, 3, 3)}))

		ready, err := WorkOrderReadyForAutoStart(db, factoryModel, order, session)
		require.NoError(t, err)
		assert.False(t, ready)
	})
}

func switchDraftToReviewPlanning(t *testing.T, slug string, legacyClarity float64) (*gorm.DB, *Factory, *FactoryWorkOrder, *FactoryPlanningSession) {
	t.Helper()
	require.NoError(t, database.TruncateTables())
	org, userID, factoryModel := setupFactoryWithUser(t, slug)
	db := database.DB(t.Context())
	require.NoError(t, factoryModel.UpdatePlanning(db, FactoryPlanning{Enabled: true}))
	canvas := createAnalysisCanvas(t, org.ID, factoryModel.ID, userID)
	line, err := factoryModel.CreateLine(db, "ship", nil)
	require.NoError(t, err)
	order, session := mustAnalysisOrder(t, db, factoryModel, canvas.ID, userID, &line.ID)
	require.NoError(t, order.StorePlanningSpec(db, "# Retry refunds\n\nStop double charges.\n", userID))
	_, err = order.ReportCheck(db, FactoryWorkOrderCheckParams{
		Key:      PlanningClarityCheckKey,
		Name:     PlanningClarityCheckName,
		Score:    legacyClarity,
		MaxScore: PlanningScoreMax,
		Summary:  "The task is defined.",
	})
	require.NoError(t, err)
	return db, factoryModel, order, session
}

func safeTestMarkdown(body string) string { return body }

func reviewScores(clarity, complexity, verifiability float64) *PlanningReviewScores {
	return &PlanningReviewScores{
		Clarity:       PlanningScoreValue{Score: clarity, Summary: "Outcome, scope, and done are defined."},
		Complexity:    PlanningScoreValue{Score: complexity, Summary: "One agent can finish this in one run."},
		Verifiability: PlanningScoreValue{Score: verifiability, Summary: "Existing tests cover the change."},
	}
}

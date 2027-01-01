package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	workOrderCreatedPayloadType              = "workOrder.created"
	WorkOrderCreatedRefinementEnabledDataKey = "taskRefinementEnabled"
)

const (
	PlanningSpecArtifactKey         = "spec"
	PlanningSpecArtifactTitle       = "plan.md"
	PlanningSpecArtifactCanvasRunID = "canvasRunId"

	// Clarity is how well the task is defined. Confidence is how likely a
	// coding agent completes the task in one run without steering.
	PlanningClarityCheckKey     = "clarity"
	PlanningClarityCheckName    = "Clarity score"
	PlanningConfidenceCheckKey  = "confidence"
	PlanningConfidenceCheckName = "Confidence score"
	PlanningScoreMax            = 5

	// Rewinds keep a contiguous recent suffix. When history exceeds the hard
	// limit, retain 80 percent so the next turn has room for new output.
	analysisRewindMessageCharacterLimit = 24_000
	analysisRewindRetentionPercent      = 80
	analysisRewindTruncationMarker      = "\n… middle omitted from this rewind …\n"

	// leftoverPlanningTaskRole is the role stored for tasks a refine session
	// split off before SuperPlane removed that path. Old rows stay in the
	// transcript table. They must not enter the rewind prompt.
	leftoverPlanningTaskRole = "task"
)

type analysisMessageWindow struct {
	Messages []PlanningSessionMessage
	Omitted  int
}

type AttachAnalysisSessionParams struct {
	Repository  string
	CanvasID    uuid.UUID
	CanvasRunID uuid.UUID
	WorkOrderID uuid.UUID
}

func (o *FactoryWorkOrder) capturePlanningCursorChoices(tx *gorm.DB, params AttachAnalysisSessionParams, override string) error {
	run, err := FindCanvasRunInTransaction(tx, params.CanvasID, params.CanvasRunID)
	if err != nil {
		return err
	}
	version, err := FindCanvasVersionInTransaction(tx, params.CanvasID, run.VersionID)
	if err != nil {
		return err
	}
	var snapshot FactoryRunContext
	if run.FactoryContext != nil {
		snapshot = run.FactoryContext.Data()
	}
	choices, err := o.cursorChoices(tx, version.Nodes, FactoryLineStartOptions{Model: override}, snapshot.CursorChoices)
	if err != nil || snapshot.CursorChoices != nil || len(choices) == 0 {
		return err
	}
	if snapshot.FactoryID == "" {
		// A planning canvas without a stage still appears in workspace
		// history when we save the requested model on its run.
		canvas, err := FindCanvasInTransaction(tx, o.OrganizationID, params.CanvasID)
		if err != nil {
			return err
		}
		snapshot.FactoryID, snapshot.WorkOrderID = o.FactoryID.String(), o.ID.String()
		snapshot.StageKey, snapshot.StageName = CanvasColumnKeyBacklog, "Backlog"
		snapshot.AutomationName, snapshot.Trigger = canvas.Name, "Automatic"
	}
	snapshot.CursorChoices = choices
	return tx.Model(run).UpdateColumn("factory_context", factoryRunContext(snapshot)).Error
}

func (f *Factory) AttachAnalysisSession(tx *gorm.DB, params AttachAnalysisSessionParams) (*FactoryPlanningSession, error) {
	if params.CanvasID == uuid.Nil || params.CanvasRunID == uuid.Nil || params.WorkOrderID == uuid.Nil {
		return nil, ErrFactoryPlanningSessionInvalid
	}
	order, err := f.planningRefineWorkOrder(tx, params.WorkOrderID)
	if err != nil {
		return nil, err
	}
	if order == nil {
		return nil, ErrFactoryPlanningSessionInvalid
	}

	if err := order.RequireExecutionOwner(tx, true); err != nil {
		return nil, err
	}
	existing, err := FindPlanningSessionByRun(tx, params.CanvasRunID)
	if err == nil && !analysisSessionMatchesWorkOrder(existing, params.WorkOrderID) {
		return nil, ErrFactoryPlanningSessionInvalid
	}
	if err != nil && !errors.Is(err, ErrFactoryPlanningSessionNotFound) {
		return nil, err
	}
	if err := order.RecordRefinementRun(tx, params.CanvasRunID); err != nil {
		return nil, err
	}
	override := ""
	if order.RefinementModel != nil {
		override = *order.RefinementModel
	}
	if f.SubscriptionProvider() == SubscriptionProviderCursor {
		if err := order.capturePlanningCursorChoices(tx, params, override); err != nil {
			return nil, err
		}
	} else if err := order.ValidateSubscriptionCanvasModels(tx, params.CanvasID, override); err != nil {
		return nil, err
	}
	if err := markAnalysisSessionRuns(tx, f.OrganizationID, params.CanvasRunID); err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}

	existing, err = FindPlanningSessionByDraftWorkOrder(tx, f.OrganizationID, f.ID, params.WorkOrderID)
	if err == nil {
		if err := existing.LockForUpdate(tx); err != nil {
			return nil, err
		}
		if existing.State != PlanningSessionStateEnded && existing.hasActiveAnalysisRun(tx) {
			return existing, nil
		}
		if err := existing.Reopen(tx); err != nil {
			return nil, err
		}
		if err := existing.AttachAgentRun(tx, params.CanvasRunID, existing.SelectableModelKey); err != nil {
			return nil, err
		}
		return existing, nil
	}
	if !errors.Is(err, ErrFactoryPlanningSessionNotFound) {
		return nil, err
	}

	now := time.Now()
	canvasID := params.CanvasID
	runID := params.CanvasRunID
	workOrderID := order.ID
	session := &FactoryPlanningSession{
		ID:               uuid.New(),
		OrganizationID:   f.OrganizationID,
		FactoryID:        f.ID,
		Repository:       strings.TrimSpace(params.Repository),
		Kind:             PlanningSessionKindWorkOrderAnalysis,
		State:            PlanningSessionStateRunning,
		CanvasID:         &canvasID,
		CanvasRunID:      &runID,
		DraftWorkOrderID: &workOrderID,
		HeartbeatAt:      now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(session)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return FindPlanningSessionByDraftWorkOrder(tx, f.OrganizationID, f.ID, params.WorkOrderID)
	}
	if err := session.attachRefineDraft(tx, order); err != nil {
		return nil, err
	}
	return session, nil
}

func analysisSessionMatchesWorkOrder(session *FactoryPlanningSession, workOrderID uuid.UUID) bool {
	return session.IsAnalysisSession() && session.DraftWorkOrderID != nil && *session.DraftWorkOrderID == workOrderID
}

// MissingPlanningScores checks the draft because a follow-up can answer a
// question without publishing the scores again. A Planning run links to its
// task directly. An older run can still belong to a planning session.
func (r *CanvasRun) MissingPlanningScores(tx *gorm.DB) (bool, error) {
	if r.State == CanvasRunStateCancelling {
		return false, nil
	}
	order, err := FindRefinementWorkOrder(tx, r.ID)
	if err != nil && !errors.Is(err, ErrFactoryWorkOrderNotFound) {
		return false, err
	}
	if order != nil {
		planning, err := isBacklogPlanningRun(tx, r)
		if err != nil {
			return false, err
		}
		if planning {
			return order.missingPlanningScores(tx)
		}
	}
	return r.missingPlanningSessionScores(tx)
}

func (o *FactoryWorkOrder) missingPlanningScores(tx *gorm.DB) (bool, error) {
	checks, err := o.ListChecks(tx)
	if err != nil {
		return false, err
	}
	return !hasPlanningReviewScores(checks), nil
}

func (r *CanvasRun) missingPlanningSessionScores(tx *gorm.DB) (bool, error) {
	if r.FactoryContext == nil || !r.FactoryContext.Data().PlanningSession {
		return false, nil
	}
	session, err := FindPlanningSessionByRun(tx, r.ID)
	if errors.Is(err, ErrFactoryPlanningSessionNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !session.IsAnalysisSession() || session.State == PlanningSessionStateEnded || session.DraftWorkOrderID == nil {
		return false, nil
	}
	order := FactoryWorkOrder{ID: *session.DraftWorkOrderID}
	return order.missingPlanningScores(tx)
}

// PublishSpec redacts the final Markdown after restoring file references.
func (s *FactoryPlanningSession) PublishSpec(tx *gorm.DB, body string, redact func(string) string) error {
	if redact == nil {
		return fmt.Errorf("%w: refinement plan credential protection is required", ErrFactoryPlanningSessionInvalid)
	}
	markdown := unwrapPlanningMarkdown(body)
	if markdown == "" {
		return fmt.Errorf("%w: spec body is required", ErrFactoryPlanningSessionInvalid)
	}
	return s.withLockedSession(tx, func(inner *gorm.DB) error {
		if err := s.guardOpen(); err != nil {
			return err
		}
		order, err := s.analysisWorkOrder(inner)
		if err != nil {
			return err
		}
		stored, err := order.PlanningSpecMarkdownForStorage(inner, markdown)
		if err != nil {
			return err
		}
		return upsertPlanningSpecArtifact(inner, order, redact(stored), s.CanvasRunID, nil)
	})
}

// unwrapPlanningMarkdown accepts a spec that an agent JSON-encoded twice.
// propose_plan nests markdown in one JSON object, and the model sometimes
// sends "\"# Title\\n\\nBody\"" instead of real line breaks.
func unwrapPlanningMarkdown(body string) string {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || trimmed[0] != '"' {
		return trimmed
	}
	var decoded string
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return trimmed
	}
	if strings.TrimSpace(decoded) == "" {
		return trimmed
	}
	return decoded
}

func (o *FactoryWorkOrder) PlanningSpecMarkdownForStorage(tx *gorm.DB, markdown string) (string, error) {
	restored, err := RestoreFileRefs(tx, o.OrganizationID, o.FactoryID, o.ID, markdown)
	if err != nil {
		return "", err
	}
	return appendMissingDescriptionFileRefs(tx, o, restored)
}

func appendMissingDescriptionFileRefs(tx *gorm.DB, order *FactoryWorkOrder, spec string) (string, error) {
	present := map[uuid.UUID]struct{}{}
	for _, id := range blob.FileIDsInMarkdown(spec) {
		present[id] = struct{}{}
	}
	var missing []uuid.UUID
	for _, id := range blob.FileIDsInMarkdown(order.Description) {
		if _, ok := present[id]; ok {
			continue
		}
		missing = append(missing, id)
	}
	if len(missing) == 0 {
		return spec, nil
	}

	files, err := ListFilesByIDs(tx, missing)
	if err != nil {
		return "", err
	}
	byID := map[uuid.UUID]File{}
	for _, file := range files {
		byID[file.ID] = file
	}

	var b strings.Builder
	b.WriteString(strings.TrimRight(spec, "\n"))
	appended := false
	for _, id := range missing {
		file, ok := byID[id]
		if !ok || !file.IsDispatchable(order.OrganizationID, order.FactoryID, order.ID) {
			continue
		}
		b.WriteString("\n\n")
		b.WriteString(markdownFileRef(file))
		appended = true
	}
	if !appended {
		return spec, nil
	}
	b.WriteByte('\n')
	return b.String(), nil
}

func markdownFileRef(file File) string {
	ref := blob.FileRef(file.ID)
	label := blob.MarkdownLinkLabel(file.Filename)
	if IsInlineMediaContentType(file.ContentType) {
		return fmt.Sprintf("![%s](%s)", label, ref)
	}
	return fmt.Sprintf("[%s](%s)", label, ref)
}

// planningScoreKind names one score a refine session publishes as a
// work-order check. The legacy scores run 1 through 5; the review
// sub-parameters run 1 through 3.
type planningScoreKind struct {
	key  string
	name string
	max  float64
}

var (
	planningClarityScore    = planningScoreKind{key: PlanningClarityCheckKey, name: PlanningClarityCheckName, max: PlanningScoreMax}
	planningConfidenceScore = planningScoreKind{key: PlanningConfidenceCheckKey, name: PlanningConfidenceCheckName, max: PlanningScoreMax}
)

// ProposeClarity is not part of the review scoring contract.
func (s *FactoryPlanningSession) ProposeClarity(tx *gorm.DB, score float64, summary string) error {
	return rejectLegacyPlanningScore("clarity")
}

// ProposeConfidence is not part of the review scoring contract. A new
// session accepts only Clarity, Complexity, and Verifiability.
func (s *FactoryPlanningSession) ProposeConfidence(tx *gorm.DB, score float64, summary string) error {
	return rejectLegacyPlanningScore("confidence")
}

func rejectLegacyPlanningScore(score string) error {
	return fmt.Errorf("%w: a lone %s score is not accepted; publish clarity, complexity, and verifiability from 1 through 3", ErrFactoryPlanningSessionInvalid, score)
}

func validatePlanningScore(kind planningScoreKind, score float64) error {
	if !isFiniteCheckNumber(score) || score < 1 || score > PlanningScoreMax {
		return fmt.Errorf("%w: %s score must be 1 through 5", ErrFactoryPlanningSessionInvalid, kind.key)
	}
	return nil
}

func reportPlanningScore(tx *gorm.DB, session *FactoryPlanningSession, order *FactoryWorkOrder, kind planningScoreKind, score float64, summary string) error {
	var run *factory.RunRef
	if session.CanvasRunID != nil {
		run = &factory.RunRef{ID: *session.CanvasRunID}
	}
	_, err := order.ReportCheck(tx, FactoryWorkOrderCheckParams{
		Key:      kind.key,
		Name:     kind.name,
		Score:    score,
		MaxScore: kind.max,
		Format:   FactoryWorkOrderCheckFormatFraction,
		Level:    planningScoreLevel(score, kind.max),
		Summary:  strings.TrimSpace(summary),
		Run:      run,
	})
	return err
}

func (s *FactoryPlanningSession) analysisWorkOrder(tx *gorm.DB) (*FactoryWorkOrder, error) {
	if s.DraftWorkOrderID == nil {
		return nil, ErrFactoryPlanningSessionNoDraft
	}
	return FindPlanningWorkOrder(tx, s.OrganizationID, s.FactoryID, *s.DraftWorkOrderID)
}

func planningSpecArtifactKey(orderID uuid.UUID) string {
	return PlanningSpecArtifactKey + ":" + orderID.String()
}

// FindPlanningSpecArtifact reads the plan written for this task.
// New writes use spec:<task id>. Older runner writes used <task id>:spec:<task id>.
func (o *FactoryWorkOrder) FindPlanningSpecArtifact(tx *gorm.DB) (*FactoryWorkOrderArtifact, error) {
	if o == nil {
		return nil, ErrFactoryWorkOrderNotFound
	}
	key := planningSpecArtifactKey(o.ID)
	artifact, err := o.FindArtifactByKey(tx, key)
	if err == nil || !errors.Is(err, ErrFactoryWorkOrderArtifactNotFound) {
		return artifact, err
	}
	return o.FindArtifactByKey(tx, o.ID.String()+":"+key)
}

func (o *FactoryWorkOrder) StorePlanningSpec(tx *gorm.DB, body string, author uuid.UUID) error {
	if o == nil {
		return ErrFactoryWorkOrderNotFound
	}
	return upsertPlanningSpecArtifact(tx, o, strings.TrimSpace(body), nil, &author)
}

func upsertPlanningSpecArtifact(tx *gorm.DB, order *FactoryWorkOrder, body string, runID, author *uuid.UUID) error {
	key := planningSpecArtifactKey(order.ID)
	data := map[string]any{
		"name":  PlanningSpecArtifactTitle,
		"title": PlanningSpecArtifactTitle,
		"body":  body,
	}
	if runID != nil && *runID != uuid.Nil {
		data[PlanningSpecArtifactCanvasRunID] = runID.String()
	}
	return tx.Transaction(func(tx *gorm.DB) error {
		if err := LockFactoryWorkOrder(tx, order.ID); err != nil {
			return err
		}
		existing, err := order.FindPlanningSpecArtifact(tx)
		if err != nil && !errors.Is(err, ErrFactoryWorkOrderArtifactNotFound) {
			return err
		}
		if existing != nil {
			key = *existing.Key
		}
		_, _, err = order.UpsertArtifact(tx, FactoryWorkOrderArtifactParams{
			Type:          FactoryWorkOrderArtifactTypeMarkdown,
			Key:           key,
			Data:          data,
			CreatedBy:     author,
			publishedPlan: author == nil,
		})
		return err
	})
}

// Review scores band at 3/2/1. The legacy 1 through 5 scores band at 4-5/3/1-2.
func planningScoreLevel(score, maxScore float64) string {
	if maxScore <= PlanningReviewScoreMax {
		if score >= 3 {
			return FactoryWorkOrderCheckLevelPositive
		}
		if score >= 2 {
			return FactoryWorkOrderCheckLevelCaution
		}
		return FactoryWorkOrderCheckLevelCritical
	}
	if score >= 4 {
		return FactoryWorkOrderCheckLevelPositive
	}
	if score >= 3 {
		return FactoryWorkOrderCheckLevelCaution
	}
	return FactoryWorkOrderCheckLevelCritical
}

func planningScoreCallSentence() string {
	const updateCue = "End an answer, and the first plan, with how to update the plan or the scores. "
	const reviewStartCue = "When every required score is 3, publish each required score on that plan turn. "
	const missingCue = "If no score is published yet, this turn is a plan turn. Publish the required scores before you ask or stop. "
	return missingCue + "Call add_artifact with the plan and add_checks with the scores. Ask with ask_user only when you need a decision. Publish the specification only when this turn updates the plan. Publish the scores when the plan changes, a score would change, or the user asks to update a score. " + reviewStartCue + updateCue
}

func AnalysisContinuationText(tx *gorm.DB, session *FactoryPlanningSession) (string, error) {
	if session == nil {
		return "", nil
	}
	messages := session.Messages
	if len(messages) == 0 {
		loaded, err := ListPlanningSessionMessages(tx, session.ID)
		if err != nil {
			return "", err
		}
		messages = loaded
	}
	artifacts, err := analysisContinuationArtifacts(tx, session)
	if err != nil {
		return "", err
	}
	if artifacts.spec == "" && artifacts.clarity.score == "" && artifacts.confidence.score == "" && artifacts.complexity.score == "" && artifacts.verifiability.score == "" && len(messages) == 0 {
		return "", nil
	}
	window := analysisConversationWindow(messages, analysisRewindMessageCharacterLimit)

	var b strings.Builder
	b.WriteString("Continue this SuperPlane analysis session. Do not greet as if the session is new. Follow the task prompt for tone, Clarity and Confidence rules, and specification shape. ")
	b.WriteString(planningScoreCallSentence())
	b.WriteString("If you write or update a specification this turn, include the plan body on add_artifact before you stop. Do not leave a written plan unpublished. Ask with ask_user only when you need a decision. You may update a score without rewriting the specification. Apply the latest user message.\n")
	if artifacts.spec != "" {
		b.WriteString("\nCurrent specification:\n\n")
		b.WriteString(artifacts.spec)
		b.WriteString("\n")
	}
	writePlanningScoreBlock(&b, "Clarity", artifacts.clarity)
	writePlanningScoreBlock(&b, "Complexity", artifacts.complexity)
	writePlanningScoreBlock(&b, "Verifiability", artifacts.verifiability)
	writePlanningScoreBlock(&b, "Confidence", artifacts.confidence)
	if len(window.Messages) > 0 {
		b.WriteString("\nRecent messages retained for this rewind:\n")
		if window.Omitted > 0 {
			fmt.Fprintf(
				&b,
				"\n%d older messages are not in this rewind. The current specification and scores above contain the durable task state.\n",
				window.Omitted,
			)
		}
		for _, message := range window.Messages {
			fmt.Fprintf(&b, "\n%s: %s\n", rewindMessageRole(message), rewindMessageText(message))
		}
	}
	b.WriteString("\nApply the latest user message. Do not rewrite the specification from scratch unless the new context requires it.\n")
	return b.String(), nil
}

func analysisConversationWindow(messages []PlanningSessionMessage, hardLimit int) analysisMessageWindow {
	filtered := filterPlanningRewindMessages(messages)
	turns := make([]ConversationTurn, len(filtered))
	for index, message := range filtered {
		turns[index] = ConversationTurn{Role: rewindMessageRole(message), Text: rewindMessageText(message)}
	}
	window := WindowConversation(turns, hardLimit, analysisRewindRetentionPercent)
	if len(window.Messages) == 0 {
		return analysisMessageWindow{Omitted: window.Omitted}
	}
	start := len(filtered) - len(window.Messages)
	if start < 0 {
		start = 0
	}
	kept := make([]PlanningSessionMessage, len(window.Messages))
	for index, turn := range window.Messages {
		message := filtered[start+index]
		message.Text = turn.Text
		kept[index] = message
	}
	return analysisMessageWindow{Messages: kept, Omitted: window.Omitted}
}

func filterPlanningRewindMessages(messages []PlanningSessionMessage) []PlanningSessionMessage {
	filtered := make([]PlanningSessionMessage, 0, len(messages))
	for _, message := range messages {
		if message.Role == PlanningSessionMessageRolePlan || message.Role == leftoverPlanningTaskRole {
			continue
		}
		filtered = append(filtered, message)
	}
	return filtered
}

func analysisMessagesContextCharacters(messages []PlanningSessionMessage) int {
	total := 0
	for _, message := range messages {
		total += analysisMessageContextCharacters(message)
	}
	return total
}

func analysisMessageContextCharacters(message PlanningSessionMessage) int {
	return analysisMessageEnvelopeCharacters(message) + len([]rune(rewindMessageText(message)))
}

func analysisMessageEnvelopeCharacters(message PlanningSessionMessage) int {
	return len([]rune(rewindMessageRole(message))) + len(": \n")
}

func rewindMessageRole(message PlanningSessionMessage) string {
	if message.Role == PlanningSessionMessageRoleAgent {
		return "Agent"
	}
	return "User"
}

func rewindMessageText(message PlanningSessionMessage) string {
	return strings.TrimSpace(message.Text)
}

func truncateAnalysisMessageForRewind(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= limit {
		return string(runes)
	}
	marker := []rune(analysisRewindTruncationMarker)
	if limit <= len(marker) {
		return string(runes[:max(0, limit)])
	}
	contentLimit := limit - len(marker)
	headLength := contentLimit / 2
	tailLength := contentLimit - headLength
	return string(runes[:headLength]) + analysisRewindTruncationMarker + string(runes[len(runes)-tailLength:])
}

func reversePlanningMessages(messages []PlanningSessionMessage) {
	for left, right := 0, len(messages)-1; left < right; left, right = left+1, right-1 {
		messages[left], messages[right] = messages[right], messages[left]
	}
}

type planningScoreText struct {
	score   string
	summary string
}

type analysisContinuationState struct {
	spec          string
	clarity       planningScoreText
	confidence    planningScoreText
	complexity    planningScoreText
	verifiability planningScoreText
}

func writePlanningScoreBlock(b *strings.Builder, label string, text planningScoreText) {
	if text.score == "" {
		return
	}
	b.WriteString("\nCurrent ")
	b.WriteString(label)
	b.WriteString(": ")
	b.WriteString(text.score)
	if text.summary != "" {
		b.WriteString("\n")
		b.WriteString(text.summary)
	}
	b.WriteString("\n")
}

func analysisContinuationArtifacts(tx *gorm.DB, session *FactoryPlanningSession) (analysisContinuationState, error) {
	var state analysisContinuationState
	if session.DraftWorkOrderID == nil {
		return state, nil
	}
	order, err := session.analysisWorkOrder(tx)
	if err != nil {
		if errors.Is(err, ErrFactoryPlanningSessionNoDraft) {
			return state, nil
		}
		return state, err
	}
	state.spec, err = order.PlanningSpecBody(tx)
	if err != nil {
		return state, err
	}
	checks, err := order.ListChecks(tx)
	if err != nil {
		return state, err
	}
	state.clarity = planningScoreTextFromChecks(checks, PlanningClarityCheckKey)
	state.confidence = planningScoreTextFromChecks(checks, PlanningConfidenceCheckKey)
	state.complexity = planningScoreTextFromChecks(checks, PlanningComplexityCheckKey)
	state.verifiability = planningScoreTextFromChecks(checks, PlanningVerifiabilityCheckKey)
	return state, nil
}

func WorkOrderReadyForAutoStart(
	tx *gorm.DB,
	factoryModel *Factory,
	order *FactoryWorkOrder,
	session *FactoryPlanningSession,
) (bool, error) {
	if factoryModel == nil || order == nil || session == nil {
		return false, nil
	}
	if order.State != FactoryWorkOrderStateDraft {
		return false, nil
	}
	if !factoryModel.PlanningEnabled {
		return false, nil
	}
	if len(session.CurrentSurvey().Questions) > 0 {
		return false, nil
	}
	checks, err := order.ListChecks(tx)
	if err != nil {
		return false, err
	}
	turn, err := currentPlanningTurn(tx, session)
	if err != nil {
		return false, err
	}
	if !turn.reportedReviewScores(checks) {
		return false, nil
	}
	firstReady, err := firstCheckReportsAtMaximum(tx, order.ID, planningReviewScoreKinds)
	if err != nil {
		return false, err
	}
	if !firstReady {
		return false, nil
	}
	spec, err := order.PlanningSpecBody(tx)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(spec) != "", nil
}

// PlannedWorkOrderReadyForAutoStart reports whether a finished Planning run
// left the draft ready for the workspace auto-start line. It applies to every
// workspace, with or without the task chat feature.
func PlannedWorkOrderReadyForAutoStart(tx *gorm.DB, factoryModel *Factory, order *FactoryWorkOrder, runID uuid.UUID) (bool, error) {
	if factoryModel == nil || order == nil || runID == uuid.Nil {
		return false, nil
	}
	if order.State != FactoryWorkOrderStateDraft || !factoryModel.PlanningEnabled {
		return false, nil
	}
	open, err := WorkOrderIDsWithOpenTaskChatQuestions(tx, []uuid.UUID{order.ID})
	if err != nil {
		return false, err
	}
	if open[order.ID] {
		return false, nil
	}
	newer, err := order.hasChatInputAfterRun(tx, runID)
	if err != nil || newer {
		return false, err
	}
	checks, err := order.ListChecks(tx)
	if err != nil {
		return false, err
	}
	if !(planningTurn{runID: runID}).reportedReviewScores(checks) {
		return false, nil
	}
	firstReady, err := firstCheckReportsAtMaximum(tx, order.ID, planningReviewScoreKinds)
	if err != nil || !firstReady {
		return false, err
	}
	spec, err := order.PlanningSpecBody(tx)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(spec) != "", nil
}

// hasChatInputAfterRun reports a user message or answer that the run did not
// read. The run reads the chat when it starts.
func (o *FactoryWorkOrder) hasChatInputAfterRun(tx *gorm.DB, runID uuid.UUID) (bool, error) {
	run, err := FindUnscopedCanvasRun(tx, runID)
	if err != nil {
		return false, err
	}
	var count int64
	err = tx.Model(&TaskChatMessage{}).
		Joins("JOIN task_chats ON task_chats.id = task_chat_messages.chat_id").
		Where("task_chats.work_order_id = ? AND task_chat_messages.kind IN ? AND task_chat_messages.created_at > ?",
			o.ID, []string{TaskChatMessageUser, TaskChatMessageAnswer}, run.CreatedAt).
		Count(&count).Error
	return count > 0, err
}

func firstCheckReportsAtMaximum(tx *gorm.DB, workOrderID uuid.UUID, kinds []planningScoreKind) (bool, error) {
	scores, err := firstReportedCheckScores(tx, workOrderID, kinds)
	if err != nil {
		return false, err
	}
	for _, kind := range kinds {
		score, ok := scores[kind.key]
		if !ok || score != kind.max {
			return false, nil
		}
	}
	return true, nil
}

func firstReportedCheckScores(tx *gorm.DB, workOrderID uuid.UUID, kinds []planningScoreKind) (map[string]float64, error) {
	scores := make(map[string]float64, len(kinds))
	for _, kind := range kinds {
		score, found, err := earliestCheckScore(tx, workOrderID, kind)
		if err != nil {
			return nil, err
		}
		if found {
			scores[kind.key] = score
		}
	}
	return scores, nil
}

func earliestCheckScore(tx *gorm.DB, workOrderID uuid.UUID, kind planningScoreKind) (float64, bool, error) {
	maxScore, err := json.Marshal(kind.max)
	if err != nil {
		return 0, false, err
	}
	var events []FactoryWorkOrderEvent
	err = tx.
		Where("work_order_id = ?", workOrderID).
		Where("type = ?", factory.EventTypeOrderCheckReported).
		Where("data->'check'->>'key' = ?", kind.key).
		Where("data->'check'->>'maxScore' = ?", string(maxScore)).
		Order("created_at ASC").
		Order("id ASC").
		Limit(1).
		Find(&events).Error
	if err != nil {
		return 0, false, err
	}
	if len(events) == 0 {
		return 0, false, nil
	}
	var payload factory.WorkOrderCheckReported
	if err := json.Unmarshal(events[0].Data, &payload); err != nil {
		return 0, false, err
	}
	if payload.Check == nil || payload.Check.Key != kind.key || payload.Check.MaxScore != kind.max {
		return 0, false, nil
	}
	return payload.Check.Score, true, nil
}

type planningTurn struct {
	runID        uuid.UUID
	latestUserAt time.Time
	hasUser      bool
}

func currentPlanningTurn(tx *gorm.DB, session *FactoryPlanningSession) (planningTurn, error) {
	var turn planningTurn
	if session.CanvasRunID == nil || *session.CanvasRunID == uuid.Nil {
		return turn, nil
	}
	turn.runID = *session.CanvasRunID
	var message PlanningSessionMessage
	err := tx.
		Where("session_id = ? AND role = ?", session.ID, PlanningSessionMessageRoleUser).
		Order("created_at DESC, id DESC").
		First(&message).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return turn, nil
	}
	if err != nil {
		return planningTurn{}, err
	}
	turn.latestUserAt = message.CreatedAt
	turn.hasUser = true
	return turn, nil
}

func (turn planningTurn) reportedReviewScores(checks []FactoryWorkOrderCheck) bool {
	for _, kind := range planningReviewScoreKinds {
		if !turn.reportedScore(checks, kind.key, kind.max) {
			return false
		}
	}
	return true
}

func (turn planningTurn) reportedScore(checks []FactoryWorkOrderCheck, key string, score float64) bool {
	if turn.runID == uuid.Nil {
		return false
	}
	for i := range checks {
		if checks[i].Key != key {
			continue
		}
		if checks[i].Score != score || checks[i].RunID == nil || *checks[i].RunID != turn.runID {
			return false
		}
		if turn.hasUser && !checks[i].UpdatedAt.After(turn.latestUserAt) {
			return false
		}
		return true
	}
	return false
}

func (o *FactoryWorkOrder) PlanningSpecBody(tx *gorm.DB) (string, error) {
	artifact, err := o.FindPlanningSpecArtifact(tx)
	if errors.Is(err, ErrFactoryWorkOrderArtifactNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return artifact.PublishedPlanBody(), nil
}

func planningScoreTextFromChecks(checks []FactoryWorkOrderCheck, key string) planningScoreText {
	for i := range checks {
		if checks[i].Key != key {
			continue
		}
		fraction := planningScoreNumberText(checks[i].Score) + "/" + planningScoreNumberText(checks[i].MaxScore)
		return planningScoreText{score: fraction, summary: strings.TrimSpace(checks[i].Summary)}
	}
	return planningScoreText{}
}

func planningScoreNumberText(value float64) string {
	text := strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.1f", value), "0"), ".")
	if text == "" {
		return "0"
	}
	return text
}

func FindPlanningWorkOrder(tx *gorm.DB, organizationID, factoryID, orderID uuid.UUID) (*FactoryWorkOrder, error) {
	var order FactoryWorkOrder
	err := tx.
		Where("organization_id = ? AND factory_id = ? AND id = ?", organizationID, factoryID, orderID).
		First(&order).
		Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrFactoryWorkOrderNotFound
		}
		return nil, err
	}
	return &order, nil
}

func FindPlanningSessionByDraftWorkOrder(
	tx *gorm.DB,
	organizationID, factoryID, workOrderID uuid.UUID,
) (*FactoryPlanningSession, error) {
	if workOrderID == uuid.Nil {
		return nil, ErrFactoryPlanningSessionNotFound
	}
	var session FactoryPlanningSession
	err := tx.
		Where(
			"organization_id = ? AND factory_id = ? AND draft_work_order_id = ? AND kind = ?",
			organizationID,
			factoryID,
			workOrderID,
			PlanningSessionKindWorkOrderAnalysis,
		).
		Order("created_at DESC").
		First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrFactoryPlanningSessionNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := session.reloadMessages(tx); err != nil {
		return nil, err
	}
	return &session, nil
}

func MaybeAttachAnalysisSession(tx *gorm.DB, canvas *Canvas, event *CanvasEvent, run *CanvasRun) error {
	if canvas == nil || event == nil || run == nil || canvas.FactoryID == nil {
		return nil
	}
	if event.WorkflowID != canvas.ID || run.WorkflowID != canvas.ID || event.NodeID != FactoryAppBacklogTriggerID || run.NodeID != FactoryAppBacklogTriggerID {
		return nil
	}
	if event.RunID != uuid.Nil && event.RunID != run.ID {
		return nil
	}
	version, err := FindCanvasVersionInTransaction(tx, canvas.ID, run.VersionID)
	if err != nil {
		return err
	}
	if !IsBacklogFactoryApp(version.Nodes, version.Edges) {
		return nil
	}
	created, ok := parseAnalysisWorkOrderCreatedEvent(event)
	if !ok || !created.RefinementEnabled {
		return nil
	}
	factoryModel, err := FindFactory(tx, canvas.OrganizationID, *canvas.FactoryID)
	if err != nil {
		return err
	}
	order, err := factoryModel.FindWorkOrder(tx, created.WorkOrderID)
	if err != nil {
		return err
	}
	if order.State != FactoryWorkOrderStateDraft {
		return nil
	}
	return factoryModel.AttachPlanningRun(tx, AttachAnalysisSessionParams{CanvasID: canvas.ID, CanvasRunID: run.ID, WorkOrderID: order.ID})
}

// AttachPlanningRun links a Planning run to its draft task. A planning run is
// finite. It writes the plan and asks in the task chat. It does not open a
// planning session or wait for the next message.
func (f *Factory) AttachPlanningRun(tx *gorm.DB, params AttachAnalysisSessionParams) error {
	if params.CanvasID == uuid.Nil || params.CanvasRunID == uuid.Nil {
		return ErrFactoryPlanningSessionInvalid
	}
	order, err := f.planningRefineWorkOrder(tx, params.WorkOrderID)
	if err != nil {
		return err
	}
	if order == nil {
		return ErrFactoryPlanningSessionInvalid
	}
	if err := order.LockForUpdate(tx); err != nil {
		return err
	}
	if order.State != FactoryWorkOrderStateDraft {
		return ErrFactoryWorkOrderInvalidState
	}
	if err := order.RequireExecutionOwner(tx, true); err != nil {
		return err
	}
	if err := order.RecordRefinementRun(tx, params.CanvasRunID); err != nil {
		return err
	}
	if err := markAnalysisSessionRuns(tx, f.OrganizationID, params.CanvasRunID); err != nil {
		return err
	}
	override := ""
	if order.RefinementModel != nil {
		override = *order.RefinementModel
	}
	if f.SubscriptionProvider() == SubscriptionProviderCursor {
		return order.capturePlanningCursorChoices(tx, params, override)
	}
	return order.ValidateSubscriptionCanvasModels(tx, params.CanvasID, override)
}

type analysisWorkOrderCreatedPayload struct {
	WorkOrderID       uuid.UUID
	Repository        string
	RefinementEnabled bool
}

func parseAnalysisWorkOrderCreatedEvent(event *CanvasEvent) (analysisWorkOrderCreatedPayload, bool) {
	raw, err := json.Marshal(event.Data.Data())
	if err != nil {
		return analysisWorkOrderCreatedPayload{}, false
	}
	var envelope struct {
		Type string `json:"type"`
		Data struct {
			RefinementEnabled bool `json:"taskRefinementEnabled"`
			WorkOrder         struct {
				ID         string `json:"id"`
				Repository string `json:"repository"`
			} `json:"workOrder"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return analysisWorkOrderCreatedPayload{}, false
	}
	if envelope.Type != workOrderCreatedPayloadType {
		return analysisWorkOrderCreatedPayload{}, false
	}
	id, err := uuid.Parse(strings.TrimSpace(envelope.Data.WorkOrder.ID))
	if err != nil {
		return analysisWorkOrderCreatedPayload{}, false
	}
	return analysisWorkOrderCreatedPayload{
		WorkOrderID:       id,
		Repository:        strings.TrimSpace(envelope.Data.WorkOrder.Repository),
		RefinementEnabled: envelope.Data.RefinementEnabled,
	}, true
}

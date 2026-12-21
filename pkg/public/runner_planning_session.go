package public

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/jackc/pgx/v5/pgconn"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/blob"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/database"
	factoryactions "github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	"github.com/superplanehq/superplane/pkg/productanalytics"
	"github.com/superplanehq/superplane/pkg/storedfiles"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	minPlanningHoldSeconds   = 1
	maxPlanningHoldSeconds   = 60
	maxPlanningActivityBytes = 256 * 1024
	maxPlanningUpdateBytes   = 512 * 1024
	maxPlanningSpecBytes     = 256 * 1024
	maxPlanningSurveyBytes   = 64 * 1024
	maxPlanningMessageBytes  = 256 * 1024
	maxPlanningScoreBytes    = 8 * 1024
)

type planningBodyLimits struct {
	update, spec, survey, agentMessage, score int64
}

func defaultPlanningBodyLimits() planningBodyLimits {
	return planningBodyLimits{
		update:       maxPlanningUpdateBytes,
		spec:         maxPlanningSpecBytes,
		survey:       maxPlanningSurveyBytes,
		agentMessage: maxPlanningMessageBytes,
		score:        maxPlanningScoreBytes,
	}
}

func decodePlanningBody(w http.ResponseWriter, r *http.Request, limit int64, dst any) bool {
	if r.ContentLength > limit {
		writePlanningBodyTooLarge(w, r)
		return false
	}
	// Count the entire body even though the decoder only reads the first JSON value.
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if isMaxBytesError(err) {
		writePlanningBodyTooLarge(w, r)
		return false
	}
	if err != nil || json.NewDecoder(bytes.NewReader(body)).Decode(dst) != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return false
	}
	return true
}

func writePlanningBodyTooLarge(w http.ResponseWriter, r *http.Request) {
	// Let net/http send the response before it drains the unread body.
	if r.ProtoMajor == 1 {
		w.Header().Set("Connection", "close")
	}
	http.Error(w, "Request body is too large", http.StatusRequestEntityTooLarge)
}

type planningSurveyRequest struct {
	Questions []models.PlanningSessionSurveyQuestion `json:"questions"`
}

type planningSpecRequest struct {
	Body string `json:"body"`
}

// planningScoreRequest is the body for both the Clarity and the Confidence
// score endpoints.
type planningScoreRequest struct {
	Score   float64 `json:"score"`
	Summary string  `json:"summary"`
}

type planningAgentMessageRequest struct {
	Text       string `json:"text"`
	ActivityID string `json:"activity_id"`
}

func (s *Server) handleRunnerPlanningActivity(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticatePlanningSessionRunner(w, r)
	if !ok {
		return
	}
	activityID, err := uuid.Parse(mux.Vars(r)["activity_id"])
	if err != nil {
		http.Error(w, "Invalid activity ID", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxPlanningActivityBytes)
	var snapshot models.PlanningSessionActivitySnapshot
	if err := json.NewDecoder(r.Body).Decode(&snapshot); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if snapshot.ActivityID != activityID.String() || snapshot.SchemaVersion != 2 || snapshot.Turn < 1 || snapshot.Sequence < 1 || snapshot.StartedAt < 1 {
		http.Error(w, "Invalid activity snapshot", http.StatusBadRequest)
		return
	}
	if !validPlanningActivityStatus(snapshot.Status) {
		http.Error(w, "Invalid activity status", http.StatusBadRequest)
		return
	}
	session, err := s.loadAnalysisPlanningSessionForRunner(r, scope)
	if err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	if strings.TrimSpace(snapshot.Provider) == "" {
		http.Error(w, "Invalid activity provider", http.StatusBadRequest)
		return
	}
	redact, ok := s.planningRedactor(w, r, scope)
	if !ok {
		return
	}
	redactPlanningActivity(&snapshot, redact)
	startedAt := time.UnixMilli(snapshot.StartedAt)
	var completedAt *time.Time
	if snapshot.CompletedAt != nil {
		value := time.UnixMilli(*snapshot.CompletedAt)
		completedAt = &value
	}
	now := time.Now()
	activity := models.PlanningSessionActivity{
		ID:            activityID,
		SessionID:     session.ID,
		SchemaVersion: snapshot.SchemaVersion,
		Provider:      snapshot.Provider,
		Status:        snapshot.Status,
		LastSequence:  snapshot.Sequence,
		Snapshot:      datatypes.NewJSONType(snapshot),
		StartedAt:     startedAt,
		CompletedAt:   completedAt,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	written, err := session.UpsertActivity(database.DB(r.Context()), activity)
	if err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	if written {
		messages.PublishPlanningBoardStatus(session)
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "stored"})
}

func validPlanningActivityStatus(status string) bool {
	return slices.Contains([]string{
		models.PlanningSessionActivityStatusRunning,
		models.PlanningSessionActivityStatusPassed,
		models.PlanningSessionActivityStatusFailed,
		models.PlanningSessionActivityStatusCancelled,
		models.PlanningSessionActivityStatusTimedOut,
		models.PlanningSessionActivityStatusInterrupted,
	}, status)
}

func (s *Server) authenticatePlanningSessionRunner(w http.ResponseWriter, r *http.Request) (*runneraction.PlanningSessionScope, bool) {
	token := bearerToken(r.Header.Get("Authorization"))
	if _, err := runneraction.ParseRunnerToken(s.jwt, token); err == nil {
		scope, ok := s.authenticateRunner(w, r, runneraction.ScopePlanWrite)
		if !ok {
			return nil, false
		}
		planning, ok := scope.PlanningSessionScope()
		if !ok {
			writeRunnerFlowMismatch(w)
			return nil, false
		}
		return planning, true
	}
	if token == "" {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return nil, false
	}
	scope, err := runneraction.ParsePlanningSessionToken(s.jwt, token)
	if err != nil {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return nil, false
	}
	db := database.DB(r.Context())
	isPlanningWait := r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/wait")
	run, runErr := models.FindUnscopedCanvasRun(db, scope.CanvasRunID)
	session, sessionErr := models.FindPlanningSession(db, scope.OrganizationID, scope.FactoryID, scope.SessionID)
	if r.Context().Err() != nil && isPlanningWait {
		_ = writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
		return nil, false
	}
	if runErr != nil || sessionErr != nil || session.CanvasRunID == nil || *session.CanvasRunID != scope.CanvasRunID || run.State == models.CanvasRunStateCancelling || run.State == models.CanvasRunStateFinished {
		http.Error(w, "Runner execution is inactive", http.StatusForbidden)
		return nil, false
	}
	// An ended session may report its terminal wait status, but cannot write more data.
	if session.State == models.PlanningSessionStateEnded && !isPlanningWait {
		http.Error(w, "Runner execution is inactive", http.StatusForbidden)
		return nil, false
	}
	return scope, true
}

func (s *Server) loadPlanningSessionForRunner(r *http.Request, scope *runneraction.PlanningSessionScope) (*models.FactoryPlanningSession, error) {
	db := database.DB(r.Context())
	session, err := models.FindPlanningSession(db, scope.OrganizationID, scope.FactoryID, scope.SessionID)
	if err != nil {
		return nil, err
	}
	if session.CanvasRunID == nil || *session.CanvasRunID != scope.CanvasRunID {
		return nil, models.ErrFactoryPlanningSessionNotFound
	}
	return session, nil
}

func (s *Server) loadAnalysisPlanningSessionForRunner(r *http.Request, scope *runneraction.PlanningSessionScope) (*models.FactoryPlanningSession, error) {
	session, err := s.loadPlanningSessionForRunner(r, scope)
	if err != nil {
		return nil, err
	}
	if !session.IsAnalysisSession() {
		return nil, models.ErrFactoryPlanningSessionInvalid
	}
	return session, nil
}

func (s *Server) handleRunnerPlanningWait(w http.ResponseWriter, r *http.Request) {
	// Authenticate once. An accepted long poll can outlive the presented token.
	runnerScope, _ := runneraction.ParseRunnerToken(s.jwt, bearerToken(r.Header.Get("Authorization")))
	scope, ok := s.authenticatePlanningSessionRunner(w, r)
	if !ok {
		return
	}
	hold := clampPlanningHoldSeconds(r.URL.Query().Get("hold_seconds"))
	deadline := time.Now().Add(time.Duration(hold) * time.Second)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		if r.Context().Err() != nil {
			writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
			return
		}
		session, err := s.loadAnalysisPlanningSessionForRunner(r, scope)
		if err != nil {
			writePlanningWaitError(w, r, session, err)
			return
		}
		if session.State == models.PlanningSessionStateEnded {
			writeJSON(w, http.StatusOK, map[string]any{"status": "ended"})
			return
		}
		if runnerScope != nil {
			if err := runneraction.ValidateRunnerScope(database.DB(r.Context()), runnerScope); err != nil {
				http.Error(w, "Runner execution is inactive", http.StatusForbidden)
				return
			}
		} else {
			run, err := models.FindUnscopedCanvasRun(database.DB(r.Context()), scope.CanvasRunID)
			if err != nil || run.State == models.CanvasRunStateCancelling || run.State == models.CanvasRunStateFinished {
				http.Error(w, "Runner execution is inactive", http.StatusForbidden)
				return
			}
		}
		if session.WaitState == models.PlanningWaitResolved {
			result, consumed, err := consumeResolvedWait(session, database.DB(r.Context()))
			if err != nil {
				if result.Kind != "" {
					restorePlanningWait(session, result)
				}
				writePlanningWaitError(w, r, session, err)
				return
			}
			if consumed {
				if r.Context().Err() != nil {
					restorePlanningWait(session, result)
					writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
					return
				}
				text, files, err := mintPlanningWait(r.Context(), session, result)
				if err != nil {
					restorePlanningWait(session, result)
					writePlanningWaitError(w, r, session, err)
					return
				}
				body, bodyErr := planningWaitMessageBody(r.Context(), session, result, text)
				if bodyErr != nil {
					restorePlanningWait(session, result)
					writePlanningWaitError(w, r, session, bodyErr)
					return
				}
				if len(files) > 0 {
					body["files"] = files
				}
				if err := writeJSON(w, http.StatusOK, body); err != nil {
					restorePlanningWait(session, result)
				}
				return
			}
		}
		if err := beginPlanningWaitAndNotify(database.DB(r.Context()), session); err != nil {
			writePlanningWaitError(w, r, session, err)
			return
		}
		if !time.Now().Before(deadline) {
			writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
			return
		}
		select {
		case <-r.Context().Done():
			writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
			return
		case <-ticker.C:
		}
	}
}

type planningReviewScoresRequest struct {
	Clarity       planningScoreRequest `json:"clarity"`
	Complexity    planningScoreRequest `json:"complexity"`
	Verifiability planningScoreRequest `json:"verifiability"`
}

type planningUpdateRequest struct {
	Scores *planningReviewScoresRequest `json:"scores"`
	Spec   string                       `json:"spec"`
	Survey *planningSurveyRequest       `json:"survey"`
}

func (s *Server) handleRunnerPlanningUpdate(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticatePlanningSessionRunner(w, r)
	if !ok {
		return
	}
	s.runnerPlanningUpdate(w, r, scope)
}

func (s *Server) runnerPlanningUpdate(w http.ResponseWriter, r *http.Request, scope *runneraction.PlanningSessionScope) {
	var req planningUpdateRequest
	if !decodePlanningBody(w, r, s.planningBodyLimits.update, &req) {
		return
	}
	session, err := s.loadAnalysisPlanningSessionForRunner(r, scope)
	if err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	db := database.DB(r.Context())
	redact, ok := s.planningRedactor(w, r, scope)
	if !ok {
		return
	}
	update := models.PlanningSessionUpdate{Spec: req.Spec, RedactSpec: redact}
	if req.Scores != nil {
		update.Scores = &models.PlanningReviewScores{
			Clarity:       models.PlanningScoreValue{Score: req.Scores.Clarity.Score, Summary: redact(req.Scores.Clarity.Summary)},
			Complexity:    models.PlanningScoreValue{Score: req.Scores.Complexity.Score, Summary: redact(req.Scores.Complexity.Summary)},
			Verifiability: models.PlanningScoreValue{Score: req.Scores.Verifiability.Score, Summary: redact(req.Scores.Verifiability.Summary)},
		}
	}
	if req.Survey != nil {
		redactPlanningSurvey(req.Survey.Questions, redact)
		update.Survey = &models.PlanningSessionSurvey{Questions: req.Survey.Questions}
	}
	hadSpec := messages.HasPlanningReadyPlan(db, session)
	if err := session.ProposeUpdate(db, update); err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	if update.Scores != nil {
		publishPlanningScore(session)
	}
	if strings.TrimSpace(update.Spec) != "" && !hadSpec {
		messages.PublishPlanningPlanReady(db, session)
	}
	messages.PublishPlanningBoardStatus(session)
	writeJSON(w, http.StatusOK, map[string]any{"status": "shown"})
}

func (s *Server) handleRunnerPlanningSpec(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticatePlanningSessionRunner(w, r)
	if !ok {
		return
	}
	var req planningSpecRequest
	if !decodePlanningBody(w, r, s.planningBodyLimits.spec, &req) {
		return
	}
	session, err := s.loadAnalysisPlanningSessionForRunner(r, scope)
	if err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	redact, ok := s.planningRedactor(w, r, scope)
	if !ok {
		return
	}
	if err := proposePlanningSpecAndNotify(database.DB(r.Context()), session, req.Body, redact); err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "shown"})
}

func (s *Server) handleRunnerPlanningClarity(w http.ResponseWriter, r *http.Request) {
	s.handleRunnerPlanningScore(w, r, (*models.FactoryPlanningSession).ProposeClarity)
}

func (s *Server) handleRunnerPlanningConfidence(w http.ResponseWriter, r *http.Request) {
	s.handleRunnerPlanningScore(w, r, (*models.FactoryPlanningSession).ProposeConfidence)
}

func (s *Server) handleRunnerPlanningScore(
	w http.ResponseWriter,
	r *http.Request,
	propose func(*models.FactoryPlanningSession, *gorm.DB, float64, string) error,
) {
	scope, ok := s.authenticatePlanningSessionRunner(w, r)
	if !ok {
		return
	}
	var req planningScoreRequest
	if !decodePlanningBody(w, r, s.planningBodyLimits.score, &req) {
		return
	}
	session, err := s.loadAnalysisPlanningSessionForRunner(r, scope)
	if err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	if err := propose(session, database.DB(r.Context()), req.Score, req.Summary); err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	publishPlanningScore(session)
	writeJSON(w, http.StatusOK, map[string]any{"status": "shown"})
}

func publishPlanningScore(session *models.FactoryPlanningSession) {
	if session == nil || session.DraftWorkOrderID == nil {
		return
	}
	err := messages.PublishFactoryWorkOrderUpdated(
		session.FactoryID.String(),
		session.DraftWorkOrderID.String(),
		factoryevents.EventTypeOrderCheckReported,
	)
	if err != nil {
		log.WithError(err).Warn("failed to publish planning score update")
	}
}

func (s *Server) handleRunnerPlanningSurvey(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticatePlanningSessionRunner(w, r)
	if !ok {
		return
	}
	var req planningSurveyRequest
	if !decodePlanningBody(w, r, s.planningBodyLimits.survey, &req) {
		return
	}
	session, err := s.loadAnalysisPlanningSessionForRunner(r, scope)
	if err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	redact, ok := s.planningRedactor(w, r, scope)
	if !ok {
		return
	}
	redactPlanningSurvey(req.Questions, redact)
	if err := session.ProposeSurvey(database.DB(r.Context()), models.PlanningSessionSurvey{
		Questions: req.Questions,
	}); err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	messages.PublishPlanningBoardStatus(session)
	writeJSON(w, http.StatusOK, map[string]any{"status": "shown"})
}

func (s *Server) handleRunnerPlanningAgentMessage(w http.ResponseWriter, r *http.Request) {
	scope, ok := s.authenticatePlanningSessionRunner(w, r)
	if !ok {
		return
	}
	var req planningAgentMessageRequest
	if !decodePlanningBody(w, r, s.planningBodyLimits.agentMessage, &req) {
		return
	}
	session, err := s.loadAnalysisPlanningSessionForRunner(r, scope)
	if err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	activityID, ok := parseOptionalActivityID(w, req.ActivityID)
	if !ok {
		return
	}
	redact, ok := s.planningRedactor(w, r, scope)
	if !ok {
		return
	}
	if err := session.RecordAgentMessageForActivity(database.DB(r.Context()), redact(req.Text), activityID); err != nil {
		writeRunnerPlanningError(w, r, session, err)
		return
	}
	messages.PublishPlanningBoardStatus(session)
	writeJSON(w, http.StatusOK, map[string]any{"status": "shown"})
}

// parseOptionalActivityID reads an optional activity id from a request body.
// It writes the 400 response itself and reports false when the id is malformed.
func parseOptionalActivityID(w http.ResponseWriter, raw string) (uuid.UUID, bool) {
	if strings.TrimSpace(raw) == "" {
		return uuid.Nil, true
	}
	activityID, err := uuid.Parse(raw)
	if err != nil {
		http.Error(w, "Invalid activity ID", http.StatusBadRequest)
		return uuid.Nil, false
	}
	return activityID, true
}

func beginPlanningWaitAndNotify(db *gorm.DB, session *models.FactoryPlanningSession) error {
	alreadyWaiting := session.WaitState == models.PlanningWaitPending || session.WaitState == models.PlanningWaitResolved
	if err := session.BeginWait(db); err != nil {
		return err
	}
	if alreadyWaiting || session.WaitState != models.PlanningWaitPending {
		return nil
	}
	messages.PublishPlanningBoardStatus(session)
	maybeAutoStartPlannedWorkOrder(db, session)
	if !hasOutstandingPlanningQuestion(session) {
		return nil
	}
	messages.PublishPlanningAgentQuestion(session)
	return nil
}

func maybeAutoStartPlannedWorkOrder(db *gorm.DB, session *models.FactoryPlanningSession) {
	if session == nil || session.DraftWorkOrderID == nil {
		return
	}
	factoryModel, err := models.FindFactory(db, session.OrganizationID, session.FactoryID)
	if err != nil {
		log.WithError(err).Warnf("auto-start skipped for session %s", session.ID)
		return
	}
	order, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	if err != nil {
		log.WithError(err).Warnf("auto-start skipped for work order %s", session.DraftWorkOrderID)
		return
	}
	ready, err := models.WorkOrderReadyForAutoStart(db, factoryModel, order, session)
	if err != nil {
		log.WithError(err).Warnf("auto-start readiness check failed for order %s", order.ID)
		return
	}
	if !ready || factoryModel.PlanningAutoStartLineID == nil {
		return
	}
	lineID := *factoryModel.PlanningAutoStartLineID
	claimed, err := order.ClaimAutoStart(db, lineID)
	if err != nil {
		log.WithError(err).Warnf("auto-start could not claim the line for order %s", order.ID)
		return
	}
	if !claimed {
		return
	}
	line, err := factoryModel.FindLine(db, lineID)
	if err != nil {
		log.WithError(err).Warnf("auto-start dispatch failed for order %s", order.ID)
		return
	}
	// Auto-start is a system action and preserves the draft's owners.
	_, dispatchedOrder, err := factoryactions.DispatchWorkOrderOnLine(db, factoryModel, order.ID, line, nil, 0, false, models.FactoryLineStartOptions{})
	if err != nil {
		log.WithError(err).Warnf("auto-start dispatch failed for order %s", order.ID)
		return
	}
	captureAutoStartedWorkOrder(db, dispatchedOrder)
}

func captureAutoStartedWorkOrder(db *gorm.DB, order *models.FactoryWorkOrder) {
	eventID := productanalytics.StableEventID(productanalytics.EventFactoryTaskStarted, order.ID.String(), order.UpdatedAt.UTC().String())
	if dispatch, err := order.FindActiveLineDispatch(db); err == nil {
		eventID = productanalytics.StableEventID(productanalytics.EventFactoryTaskStarted, dispatch.ID.String())
	}
	productanalytics.Capture(productanalytics.Event{
		Name:           productanalytics.EventFactoryTaskStarted,
		EventID:        eventID,
		DistinctID:     productanalytics.SyntheticDistinctID(order.OrganizationID.String(), productanalytics.ActorSystem, "factory"),
		OrganizationID: order.OrganizationID.String(),
		FactoryID:      order.FactoryID.String(),
		TaskID:         order.ID.String(),
		ActorType:      productanalytics.ActorSystem,
		Source:         productanalytics.SourceAutomation,
		Properties:     productanalytics.Properties{"run_kind": "initial"},
	})
}

func proposePlanningSpecAndNotify(db *gorm.DB, session *models.FactoryPlanningSession, body string, redact func(string) string) error {
	hadSpec := messages.HasPlanningReadyPlan(db, session)
	if err := session.PublishSpec(db, body, redact); err != nil {
		return err
	}
	if hadSpec {
		return nil
	}
	messages.PublishPlanningPlanReady(db, session)
	return nil
}

func hasOutstandingPlanningQuestion(session *models.FactoryPlanningSession) bool {
	return len(session.CurrentSurvey().Questions) > 0
}

func planningWaitMessageBody(
	ctx context.Context,
	session *models.FactoryPlanningSession,
	result models.PlanningWaitResult,
	text string,
) (map[string]any, error) {
	body := map[string]any{
		"status":         result.Kind,
		"text":           text,
		"work_order_id":  result.WorkOrderID,
		"work_order_key": result.WorkOrderKey,
	}
	if session == nil || !session.IsAnalysisSession() {
		return body, nil
	}
	continuation, err := models.AnalysisContinuationText(database.DB(ctx), session)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(continuation) != "" {
		body["continuation"] = continuation
	}
	return body, nil
}

func mintPlanningWait(ctx context.Context, session *models.FactoryPlanningSession, result models.PlanningWaitResult) (string, []map[string]any, error) {
	if result.Kind != models.PlanningWaitKindMessage {
		return result.Text, nil, nil
	}
	text := result.Text
	var payload []map[string]any
	if session != nil && session.DraftWorkOrderID != nil && len(blob.FileIDsInMarkdown(result.Text)) > 0 {
		rewritten, files, err := storedfiles.DescriptionForDispatch(
			ctx,
			database.DB(ctx),
			blob.Current(),
			session.OrganizationID,
			session.FactoryID,
			*session.DraftWorkOrderID,
			result.Text,
			blob.DispatchDownloadTTL(0),
		)
		if err != nil {
			return "", nil, err
		}
		rewritten, files = runneraction.RewriteLoopbackTaskFileURLs(rewritten, files)
		text = rewritten
		payload = make([]map[string]any, 0, len(files))
		for _, file := range files {
			payload = append(payload, file.Map())
		}
	}
	for _, hosted := range runneraction.HostedVideoAttachments(text) {
		payload = append(payload, hosted.RunnerFile())
	}
	if len(payload) == 0 {
		return text, nil, nil
	}
	return text, payload, nil
}

func consumeResolvedWait(session *models.FactoryPlanningSession, tx *gorm.DB) (models.PlanningWaitResult, bool, error) {
	result, err := session.ConsumeWait(tx)
	if errors.Is(err, models.ErrFactoryPlanningWaitIdle) {
		return models.PlanningWaitResult{}, false, nil
	}
	if err != nil {
		return result, false, err
	}
	return result, true, nil
}

func restorePlanningWait(session *models.FactoryPlanningSession, result models.PlanningWaitResult) {
	if err := session.RestoreWait(database.DB(context.Background()), result); err != nil {
		log.WithError(err).Error("failed to restore planning wait after a dropped write")
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.WithError(err).Error("failed to encode planning session runner response")
		return err
	}
	return nil
}

func isTransientPlanningWaitDBError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) {
		return true
	}
	if !isDroppedConnectionError(err) {
		return false
	}
	return strings.Contains(err.Error(), "pgproto3")
}

func isDroppedConnectionError(err error) bool {
	var opErr *net.OpError
	if errors.As(err, &opErr) && (errors.Is(opErr.Err, syscall.ECONNRESET) || errors.Is(opErr.Err, syscall.EPIPE)) {
		return true
	}
	message := err.Error()
	return strings.Contains(message, "connection reset by peer") ||
		strings.Contains(message, "broken pipe")
}

func writePlanningWaitError(w http.ResponseWriter, r *http.Request, session *models.FactoryPlanningSession, err error) {
	if isRunnerRequestCanceled(r, err) || isTransientPlanningWaitDBError(err) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "pending"})
		return
	}
	writeRunnerPlanningError(w, r, session, err)
}

func writeRunnerPlanningError(w http.ResponseWriter, r *http.Request, session *models.FactoryPlanningSession, err error) {
	switch {
	case errors.Is(err, models.ErrFactoryPlanningSessionInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, models.ErrFactoryPlanningSessionNotFound),
		errors.Is(err, gorm.ErrRecordNotFound):
		http.Error(w, "planning session not found", http.StatusNotFound)
	case errors.Is(err, models.ErrFactoryNotFound),
		errors.Is(err, models.ErrFactoryWorkOrderNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, models.ErrFactoryPlanningSessionEnded):
		http.Error(w, "planning session has ended", http.StatusConflict)
	case isRunnerRequestCanceled(r, err):
		log.WithError(err).WithField("route", resolveCriticalHTTPRoute(r)).Info("runner planning session client disconnected")
		w.WriteHeader(statusClientClosedRequest)
	default:
		log.WithError(err).Error("runner planning session failed")
		captureRunnerPlanningErrorToSentry(r, session, err)
		http.Error(w, "Lookup failed", http.StatusInternalServerError)
	}
}

func captureRunnerPlanningErrorToSentry(r *http.Request, session *models.FactoryPlanningSession, err error) {
	hub := sentry.CurrentHub()
	if hub == nil || hub.Client() == nil {
		return
	}
	hub.WithScope(func(scope *sentry.Scope) {
		applyRunnerPlanningErrorTags(scope, r, session, err)
		hub.CaptureException(err)
	})
}

func applyRunnerPlanningErrorTags(scope *sentry.Scope, r *http.Request, session *models.FactoryPlanningSession, err error) {
	if r != nil {
		if route := resolveCriticalHTTPRoute(r); route != "" {
			scope.SetTag("route", route)
		}
	}
	if session != nil {
		if session.ID != uuid.Nil {
			scope.SetTag("planning_session_id", session.ID.String())
		}
		if session.DraftWorkOrderID != nil && *session.DraftWorkOrderID != uuid.Nil {
			scope.SetTag("draft_work_order_id", session.DraftWorkOrderID.String())
		}
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code != "" {
		scope.SetTag("postgres_error_code", pgErr.Code)
	}
}

func clampPlanningHoldSeconds(raw string) int {
	hold := 45
	if raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err == nil {
			hold = parsed
		}
	}
	if hold < minPlanningHoldSeconds {
		return minPlanningHoldSeconds
	}
	if hold > maxPlanningHoldSeconds {
		return maxPlanningHoldSeconds
	}
	return hold
}

func bearerToken(header string) string {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(header, prefix))
}

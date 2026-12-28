package public

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"github.com/jackc/pgx/v5/pgconn"
	amqp "github.com/rabbitmq/amqp091-go"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/blob"
	"github.com/superplanehq/superplane/pkg/blob/filesystem"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/messages"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	factoryevents "github.com/superplanehq/superplane/pkg/models/factory"
	factorypb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/storedfiles"
	testencryption "github.com/superplanehq/superplane/test/encryption"
	"github.com/superplanehq/superplane/test/support"
	sentrytest "github.com/superplanehq/superplane/test/support/sentry"
	"google.golang.org/protobuf/encoding/protojson"
	"gorm.io/gorm"
)

func safeTestPlanBody(body string) string { return body }

func TestRunnerPlanningSessionDraftRouteIsRemoved(t *testing.T) {
	r := support.Setup(t)
	server, _, _, token := mustPlanningRunnerSession(t, r)

	draft := httptest.NewRequest(http.MethodPost, "/api/v1/runner/planning-sessions/drafts", bytes.NewReader([]byte(
		`{"title":"Retry refunds","description":"Stop double charges."}`,
	)))
	draft.Header.Set("Authorization", "Bearer "+token)
	draftRec := httptest.NewRecorder()
	server.Router.ServeHTTP(draftRec, draft)
	require.Equal(t, http.StatusNotFound, draftRec.Code, draftRec.Body.String())
}

func TestRunnerPlanningSessionSpecAndConfidence(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, factoryModel, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	order, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)

	const route = "/api/v1/runner/planning-sessions/specs"
	body := `{"body":"\"# Retry refunds\\n\\nStop double charges. fixture-provider-\\u0063redential\""}`
	specRec := runnerRequest(t, server, http.MethodPost, token, route, body)
	require.Equal(t, http.StatusForbidden, specRec.Code, specRec.Body.String())
	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.Empty(t, artifacts)
	bindPlanningPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, token))
	specRec = runnerRequest(t, server, http.MethodPost, token, route, body)
	require.Equal(t, http.StatusOK, specRec.Code, specRec.Body.String())

	assertLegacyPlanningScoreRejected(t, server, token, "/api/v1/runner/planning-sessions/clarity", "clarity")
	assertLegacyPlanningScoreRejected(t, server, token, "/api/v1/runner/planning-sessions/confidence", "confidence")

	artifacts, err = order.ListArtifacts(db)
	require.NoError(t, err)
	require.Len(t, artifacts, 1)
	assert.Equal(t, models.PlanningSpecArtifactKey+":"+order.ID.String(), *artifacts[0].Key)
	assert.Contains(t, string(artifacts[0].Data), "Stop double charges.")
	assert.NotContains(t, string(artifacts[0].Data), "fixture-provider-credential")

	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	assert.Empty(t, checks)
}

func TestRunnerPlanningSessionUpdateWritesScoresSpecAndSurvey(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, factoryModel, token := mustPlanningRunnerSession(t, r)
	bindPlanningPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, token))
	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	order, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)

	require.NoError(t, factoryModel.SoftDelete(db))

	published := []messages.FactoryWorkOrderNotificationMessage{}
	restore := messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		published = append(published, message)
		return nil
	})
	defer restore()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/runner/planning-sessions/updates", bytes.NewReader([]byte(`{
		"scores": {
			"clarity": {"score": 3, "summary": "Outcome, scope, and done are defined."},
			"complexity": {"score": 2, "summary": "One agent can finish this in one run."},
			"verifiability": {"score": 3, "summary": "Existing tests cover the change."}
		},
		"spec": "# Retry refunds\n\nStop double charges.\n",
		"survey": {"questions": [{"prompt": "Which service?", "options": ["Payments", "Billing"]}]}
	}`)))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	require.Len(t, checks, 3)
	reloaded, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	assert.Equal(t, "Which service?", reloaded.CurrentSurvey().Questions[0].Prompt)
	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	require.NotEmpty(t, artifacts)
	assert.Contains(t, string(artifacts[0].Data), "Stop double charges.")
	require.Len(t, published, 1)
	assert.Equal(t, factoryevents.EventTypeOrderPlanReady, published[0].EventType)
	assert.Equal(t, order.ID.String(), published[0].OrderID)
}

func TestRunnerPlanningSessionClarityWithoutSpec(t *testing.T) {
	r := support.Setup(t)
	server, session, factoryModel, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	order, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)

	assertLegacyPlanningScoreRejected(t, server, token, "/api/v1/runner/planning-sessions/clarity", "clarity")

	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	assert.Empty(t, artifacts)

	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	assert.Empty(t, checks)
}

func TestRunnerPlanningSessionBodyLimits(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, factoryModel, token := mustPlanningRunnerSession(t, r)
	globalToken := bindPlanningPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, token))
	server.planningBodyLimits = planningBodyLimits{update: 256, spec: 128, survey: 96, agentMessage: 64, score: 48}

	const prefix = "/api/v1/runner/planning-sessions/"
	const update = `{"spec":"# Retry refunds","scores":{"clarity":{"score":3,"summary":"Clear"},"complexity":{"score":2,"summary":"Small"},"verifiability":{"score":3,"summary":"Testable"}},"survey":{"questions":[{"prompt":"Priority?","options":["High","Low"]}]}}`
	const agentMessage = `{"text":"Ready."}`
	const agentMessagePath = prefix + "agent-messages"
	const score = `{"score":3,"summary":"Clear"}`

	send := func(method, path, token, body string, unknownLength bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if unknownLength {
			req.ContentLength = -1
		}
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		return rec
	}
	for _, route := range []struct {
		method, path, token, body string
		limit                     int
	}{
		{http.MethodPost, prefix + "updates", token, update, 256},
		{http.MethodPut, "/api/v1/runner/task/plan", globalToken, update, 256},
		{http.MethodPost, prefix + "specs", token, `{"body":"# Retry refunds"}`, 128},
		{http.MethodPost, prefix + "surveys", token, `{"questions":[{"prompt":"Priority?","options":["High","Low"]}]}`, 96},
		{http.MethodPost, agentMessagePath, token, agentMessage, 64},
		{http.MethodPost, prefix + "clarity", token, score, 48},
		{http.MethodPost, prefix + "confidence", token, score, 48},
	} {
		t.Run(route.path, func(t *testing.T) {
			body := route.body + strings.Repeat(" ", route.limit+1-len(route.body))
			for _, unknownLength := range []bool{false, true} {
				rec := send(route.method, route.path, route.token, body, unknownLength)
				assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code, "unknown length: %t, response: %s", unknownLength, rec.Body.String())
			}
		})
	}

	t.Run("rejects unfinished chunked upload", func(t *testing.T) {
		httpServer := httptest.NewServer(server.httpHandler())
		defer httpServer.Close()
		defer httpServer.CloseClientConnections()
		body, writer := io.Pipe()
		defer writer.Close()
		defer body.Close()
		// Send more than the limit without ending the upload.
		go io.WriteString(writer, agentMessage+strings.Repeat(" ", 64))
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		stop := context.AfterFunc(ctx, func() { _ = writer.CloseWithError(ctx.Err()) })
		defer stop()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, httpServer.URL+agentMessagePath, body)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)

		resp, err := httpServer.Client().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		assert.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
		assert.True(t, resp.Close)
	})

	for _, body := range []string{"", `{"text":`} {
		rec := send(http.MethodPost, agentMessagePath, token, body, false)
		assert.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	}

	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	order, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)
	artifacts, err := order.ListArtifacts(db)
	require.NoError(t, err)
	assert.Empty(t, artifacts)
	checks, err := order.ListChecks(db)
	require.NoError(t, err)
	assert.Empty(t, checks)
	reloaded, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	assert.Nil(t, reloaded.SurveyID)
	storedMessages, err := models.ListPlanningSessionMessages(db, session.ID)
	require.NoError(t, err)
	assert.Empty(t, storedMessages)

	body := agentMessage + strings.Repeat(" ", 64-len(agentMessage))
	rec := send(http.MethodPost, agentMessagePath, token, body, true)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	storedMessages, err = models.ListPlanningSessionMessages(db, session.ID)
	require.NoError(t, err)
	require.Len(t, storedMessages, 1)
	assert.Equal(t, "Ready.", storedMessages[0].Text)
}

func TestWriteRunnerPlanningError(t *testing.T) {
	sessionID := uuid.New()
	draftID := uuid.New()
	session := &models.FactoryPlanningSession{
		ID:               sessionID,
		DraftWorkOrderID: &draftID,
	}
	deadlock := fmt.Errorf("save score: %w", &pgconn.PgError{Code: "40P01", Message: "deadlock detected"})

	tests := []struct {
		name          string
		err           error
		session       *models.FactoryPlanningSession
		cancelRequest bool
		status        int
		body          string
		wantCapture   bool
		wantTags      map[string]string
		omitTags      []string
		wantMessage   string
	}{
		{
			name:    "invalid session",
			err:     models.ErrFactoryPlanningSessionInvalid,
			session: session,
			status:  http.StatusBadRequest,
			body:    models.ErrFactoryPlanningSessionInvalid.Error() + "\n",
		},
		{
			name:    "not found",
			err:     models.ErrFactoryPlanningSessionNotFound,
			session: session,
			status:  http.StatusNotFound,
			body:    "planning session not found\n",
		},
		{
			name:    "gorm not found",
			err:     gorm.ErrRecordNotFound,
			session: session,
			status:  http.StatusNotFound,
			body:    "planning session not found\n",
		},
		{
			name:    "ended",
			err:     models.ErrFactoryPlanningSessionEnded,
			session: session,
			status:  http.StatusConflict,
			body:    "planning session has ended\n",
		},
		{
			name:    "hidden workspace is not found",
			err:     models.ErrFactoryNotFound,
			session: session,
			status:  http.StatusNotFound,
			body:    models.ErrFactoryNotFound.Error() + "\n",
		},
		{
			name:    "missing task is not found",
			err:     models.ErrFactoryWorkOrderNotFound,
			session: session,
			status:  http.StatusNotFound,
			body:    models.ErrFactoryWorkOrderNotFound.Error() + "\n",
		},
		{
			name:        "no draft stays 500",
			err:         models.ErrFactoryPlanningSessionNoDraft,
			session:     session,
			status:      http.StatusInternalServerError,
			body:        "Lookup failed\n",
			wantCapture: true,
			wantTags: map[string]string{
				"route":               "/api/v1/runner/planning-sessions/clarity",
				"planning_session_id": sessionID.String(),
				"draft_work_order_id": draftID.String(),
			},
			wantMessage: models.ErrFactoryPlanningSessionNoDraft.Error(),
		},
		{
			name:        "rejected check stays 500",
			err:         fmt.Errorf("%w: key is required", models.ErrFactoryWorkOrderCheckInvalid),
			session:     session,
			status:      http.StatusInternalServerError,
			body:        "Lookup failed\n",
			wantCapture: true,
			wantTags: map[string]string{
				"route":               "/api/v1/runner/planning-sessions/clarity",
				"planning_session_id": sessionID.String(),
				"draft_work_order_id": draftID.String(),
			},
			wantMessage: models.ErrFactoryWorkOrderCheckInvalid.Error(),
		},
		{
			name:        "wrapped postgres error includes code",
			err:         deadlock,
			session:     session,
			status:      http.StatusInternalServerError,
			body:        "Lookup failed\n",
			wantCapture: true,
			wantTags: map[string]string{
				"route":               "/api/v1/runner/planning-sessions/clarity",
				"planning_session_id": sessionID.String(),
				"draft_work_order_id": draftID.String(),
				"postgres_error_code": "40P01",
			},
			wantMessage: "deadlock detected",
		},
		{
			name:        "nil session omits session tags",
			err:         errors.New("lookup timeout"),
			status:      http.StatusInternalServerError,
			body:        "Lookup failed\n",
			wantCapture: true,
			wantTags: map[string]string{
				"route": "/api/v1/runner/planning-sessions/clarity",
			},
			omitTags:    []string{"planning_session_id", "draft_work_order_id", "postgres_error_code"},
			wantMessage: "lookup timeout",
		},
		{
			name:          "driver-style wrapped cancellation on canceled request is 499",
			err:           fmt.Errorf("timeout: context already done: %w", context.Canceled),
			session:       session,
			cancelRequest: true,
			status:        statusClientClosedRequest,
		},
		{
			name:          "plain canceled error on canceled request is 499",
			err:           context.Canceled,
			session:       session,
			cancelRequest: true,
			status:        statusClientClosedRequest,
		},
		{
			name:        "canceled error with live request stays 500",
			err:         fmt.Errorf("lookup: %w", context.Canceled),
			session:     session,
			status:      http.StatusInternalServerError,
			body:        "Lookup failed\n",
			wantCapture: true,
			wantTags: map[string]string{
				"route":               "/api/v1/runner/planning-sessions/clarity",
				"planning_session_id": sessionID.String(),
				"draft_work_order_id": draftID.String(),
			},
			wantMessage: context.Canceled.Error(),
		},
		{
			name:        "deadline exceeded with live request stays 500",
			err:         fmt.Errorf("lookup: %w", context.DeadlineExceeded),
			session:     session,
			status:      http.StatusInternalServerError,
			body:        "Lookup failed\n",
			wantCapture: true,
			wantTags: map[string]string{
				"route":               "/api/v1/runner/planning-sessions/clarity",
				"planning_session_id": sessionID.String(),
				"draft_work_order_id": draftID.String(),
			},
			wantMessage: context.DeadlineExceeded.Error(),
		},
		{
			name:          "deadline exceeded after client disconnect is 499",
			err:           fmt.Errorf("lookup: %w", context.DeadlineExceeded),
			session:       session,
			cancelRequest: true,
			status:        statusClientClosedRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hook := logtest.NewGlobal()
			t.Cleanup(func() { hook.Reset() })
			transport := sentrytest.BindHub(t)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/runner/planning-sessions/clarity", nil)
			req.Pattern = "/api/v1/runner/planning-sessions/clarity"
			if tt.cancelRequest {
				ctx, cancel := context.WithCancel(req.Context())
				cancel()
				req = req.WithContext(ctx)
			}
			rec := httptest.NewRecorder()
			writeRunnerPlanningError(rec, req, tt.session, tt.err)
			require.Equal(t, tt.status, rec.Code)
			assert.Equal(t, tt.body, rec.Body.String())

			errorLogs := 0
			for _, entry := range hook.AllEntries() {
				if entry.Level == log.ErrorLevel {
					errorLogs++
				}
			}
			if tt.status >= http.StatusInternalServerError {
				assert.NotZero(t, errorLogs)
			} else {
				assert.Zero(t, errorLogs)
			}

			events := transport.Events()
			if !tt.wantCapture {
				assert.Empty(t, events)
				return
			}

			event := requireCapturedException(t, events)
			for key, value := range tt.wantTags {
				assert.Equal(t, value, event.Tags[key], "tag %s", key)
			}
			for _, key := range tt.omitTags {
				_, present := event.Tags[key]
				assert.False(t, present, "tag %s should be omitted", key)
			}
			assert.Contains(t, sentrytest.ExceptionText(event), tt.wantMessage)
		})
	}
}

func TestWritePlanningWaitError(t *testing.T) {
	sessionID := uuid.New()
	session := &models.FactoryPlanningSession{ID: sessionID}
	lookupCanceled := fmt.Errorf("lookup: %w", context.Canceled)

	t.Run("client disconnect returns pending", func(t *testing.T) {
		hook := logtest.NewGlobal()
		t.Cleanup(func() { hook.Reset() })
		transport := sentrytest.BindHub(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait", nil)
		ctx, cancel := context.WithCancel(req.Context())
		cancel()
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()

		writePlanningWaitError(rec, req, session, lookupCanceled)

		require.Equal(t, http.StatusOK, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "pending", body["status"])
		assert.Empty(t, transport.Events())
		for _, entry := range hook.AllEntries() {
			assert.NotEqual(t, log.ErrorLevel, entry.Level)
		}
	})

	t.Run("driver timeout on canceled request returns pending", func(t *testing.T) {
		hook := logtest.NewGlobal()
		t.Cleanup(func() { hook.Reset() })
		transport := sentrytest.BindHub(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait", nil)
		ctx, cancel := context.WithCancel(req.Context())
		cancel()
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()

		writePlanningWaitError(rec, req, session, fmt.Errorf("timeout: context already done: %w", context.Canceled))

		require.Equal(t, http.StatusOK, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "pending", body["status"])
		assert.Empty(t, transport.Events())
		for _, entry := range hook.AllEntries() {
			assert.NotEqual(t, log.ErrorLevel, entry.Level)
		}
	})

	t.Run("canceled error with live request stays 500", func(t *testing.T) {
		transport := sentrytest.BindHub(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait", nil)
		req.Pattern = "/api/v1/runner/planning-sessions/wait"
		rec := httptest.NewRecorder()

		writePlanningWaitError(rec, req, session, lookupCanceled)

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Equal(t, "Lookup failed\n", rec.Body.String())
		event := requireCapturedException(t, transport.Events())
		assert.Equal(t, sessionID.String(), event.Tags["planning_session_id"])
	})

	t.Run("dropped database connection returns pending", func(t *testing.T) {
		hook := logtest.NewGlobal()
		t.Cleanup(func() { hook.Reset() })
		transport := sentrytest.BindHub(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait", nil)
		rec := httptest.NewRecorder()
		lookupReset := fmt.Errorf("lookup: %w", errors.New("pgproto3.writeError: write failed: write tcp 10.96.2.5:43492->10.32.160.2:5432: write: connection reset by peer"))

		writePlanningWaitError(rec, req, session, lookupReset)

		require.Equal(t, http.StatusOK, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "pending", body["status"])
		assert.Empty(t, transport.Events())
		for _, entry := range hook.AllEntries() {
			assert.NotEqual(t, log.ErrorLevel, entry.Level)
		}
	})

	t.Run("wrapped postgres connection reset returns pending", func(t *testing.T) {
		hook := logtest.NewGlobal()
		t.Cleanup(func() { hook.Reset() })
		transport := sentrytest.BindHub(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait", nil)
		rec := httptest.NewRecorder()
		lookupReset := fmt.Errorf("pgproto3.writeError: write failed: %w", &net.OpError{
			Op:  "write",
			Net: "tcp",
			Err: syscall.ECONNRESET,
		})

		writePlanningWaitError(rec, req, session, lookupReset)

		require.Equal(t, http.StatusOK, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "pending", body["status"])
		assert.Empty(t, transport.Events())
		for _, entry := range hook.AllEntries() {
			assert.NotEqual(t, log.ErrorLevel, entry.Level)
		}
	})

	t.Run("bad database connection returns pending", func(t *testing.T) {
		hook := logtest.NewGlobal()
		t.Cleanup(func() { hook.Reset() })
		transport := sentrytest.BindHub(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait", nil)
		rec := httptest.NewRecorder()

		writePlanningWaitError(rec, req, session, fmt.Errorf("lookup: %w", driver.ErrBadConn))

		require.Equal(t, http.StatusOK, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "pending", body["status"])
		assert.Empty(t, transport.Events())
		for _, entry := range hook.AllEntries() {
			assert.NotEqual(t, log.ErrorLevel, entry.Level)
		}
	})

	t.Run("blob connection reset stays 500", func(t *testing.T) {
		transport := sentrytest.BindHub(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait", nil)
		req.Pattern = "/api/v1/runner/planning-sessions/wait"
		rec := httptest.NewRecorder()
		blobReset := fmt.Errorf("download url: %w", &net.OpError{
			Op:  "read",
			Net: "tcp",
			Err: syscall.ECONNRESET,
		})

		writePlanningWaitError(rec, req, session, blobReset)

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Equal(t, "Lookup failed\n", rec.Body.String())
		event := requireCapturedException(t, transport.Events())
		assert.Equal(t, sessionID.String(), event.Tags["planning_session_id"])
	})

	t.Run("deadlock with live request stays 500", func(t *testing.T) {
		transport := sentrytest.BindHub(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait", nil)
		req.Pattern = "/api/v1/runner/planning-sessions/wait"
		rec := httptest.NewRecorder()
		deadlock := fmt.Errorf("lookup: %w", &pgconn.PgError{Code: "40P01", Message: "deadlock detected"})

		writePlanningWaitError(rec, req, session, deadlock)

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Equal(t, "Lookup failed\n", rec.Body.String())
		event := requireCapturedException(t, transport.Events())
		assert.Equal(t, sessionID.String(), event.Tags["planning_session_id"])
	})

	t.Run("generic lookup error with live request stays 500", func(t *testing.T) {
		transport := sentrytest.BindHub(t)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait", nil)
		req.Pattern = "/api/v1/runner/planning-sessions/wait"
		rec := httptest.NewRecorder()

		writePlanningWaitError(rec, req, session, errors.New("lookup failed"))

		require.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.Equal(t, "Lookup failed\n", rec.Body.String())
		event := requireCapturedException(t, transport.Events())
		assert.Equal(t, sessionID.String(), event.Tags["planning_session_id"])
	})
}

func TestWriteRunnerPlanningErrorUsesMatchedRouteTemplate(t *testing.T) {
	transport := sentrytest.BindHub(t)
	activityID := uuid.New()
	path := "/api/v1/runner/planning-sessions/activities/" + activityID.String()
	router := mux.NewRouter()
	router.HandleFunc("/api/v1/runner/planning-sessions/activities/{activity_id}", func(w http.ResponseWriter, r *http.Request) {
		writeRunnerPlanningError(w, r, nil, errors.New("lookup timeout"))
	}).Methods(http.MethodPut)

	req := httptest.NewRequest(http.MethodPut, path, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusInternalServerError, rec.Code)
	event := requireCapturedException(t, transport.Events())
	assert.Equal(t, "/api/v1/runner/planning-sessions/activities/{activity_id}", event.Tags["route"])
}

func TestWriteRunnerPlanningErrorOmitsUnboundedPath(t *testing.T) {
	transport := sentrytest.BindHub(t)
	activityID := uuid.New()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/runner/planning-sessions/activities/"+activityID.String(), nil)
	rec := httptest.NewRecorder()
	writeRunnerPlanningError(rec, req, nil, errors.New("lookup timeout"))

	event := requireCapturedException(t, transport.Events())
	_, present := event.Tags["route"]
	assert.False(t, present)
}

func TestRunnerPlanningSessionSpecWithoutDraftReturnsLookupFailed(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	transport := sentrytest.BindHub(t)
	server, session, _, token := mustPlanningRunnerSession(t, r)
	bindPlanningPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, token))
	db := database.DB(t.Context())
	session.DraftWorkOrderID = nil
	require.NoError(t, db.Model(session).Updates(map[string]any{
		"draft_work_order_id": nil,
		"wait_work_order_id":  nil,
	}).Error)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/runner/planning-sessions/specs", bytes.NewReader([]byte(
		`{"body":"# Retry refunds\n\nStop double charges.\n"}`,
	)))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusInternalServerError, rec.Code, rec.Body.String())
	assert.Equal(t, "Lookup failed\n", rec.Body.String())

	event := requireCapturedException(t, transport.Events())
	assert.Equal(t, "/api/v1/runner/planning-sessions/specs", event.Tags["route"])
	assert.Equal(t, session.ID.String(), event.Tags["planning_session_id"])
	_, hasDraft := event.Tags["draft_work_order_id"]
	assert.False(t, hasDraft)
	assert.Contains(t, sentrytest.ExceptionText(event), models.ErrFactoryPlanningSessionNoDraft.Error())
}

func assertLegacyPlanningScoreRejected(t *testing.T, server *Server, token string, path string, score string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(
		`{"score":5,"summary":"The plan is ready."}`,
	)))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "a lone "+score+" score is not accepted")
}

func TestRunnerPlanningSessionSurvey(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, _, token := mustPlanningRunnerSession(t, r)
	bindPlanningPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, token))
	db := database.DB(t.Context())

	req := httptest.NewRequest(http.MethodPost, "/api/v1/runner/planning-sessions/surveys", bytes.NewReader([]byte(
		`{"questions":[{"prompt":"What is the priority?","options":["High","Low"],"recommended_option":"High"}]}`,
	)))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	reloaded, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	require.Len(t, reloaded.CurrentSurvey().Questions, 1)
	assert.Equal(t, "What is the priority?", reloaded.CurrentSurvey().Questions[0].Prompt)
	assert.Equal(t, []string{"High", "Low"}, reloaded.CurrentSurvey().Questions[0].Options)
	assert.Equal(t, "High", reloaded.CurrentSurvey().Questions[0].RecommendedOption)
}

func TestRunnerPlanningSessionRecordsAgentMessage(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, _, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())

	const route = "/api/v1/runner/planning-sessions/agent-messages"
	const body = `{"text":"I found the retry seam in billing/retry.go."}`
	updates := 0
	restore := messages.SetFactoryWorkOrderUpdatedPublisherForTest(func(string, string, string) error {
		updates++
		return nil
	})
	defer restore()
	rec := runnerRequest(t, server, http.MethodPost, token, route, body)
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	stored, err := models.ListPlanningSessionMessages(db, session.ID)
	require.NoError(t, err)
	assert.Empty(t, stored)
	assert.Zero(t, updates)

	bindPlanningPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, token))
	rec = runnerRequest(t, server, http.MethodPost, token, route, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	stored, err = models.ListPlanningSessionMessages(db, session.ID)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, models.PlanningSessionMessageRoleAgent, stored[0].Role)
	assert.Equal(t, "I found the retry seam in billing/retry.go.", stored[0].Text)
	assert.True(t, stored[0].Delivered)
}

func TestRunnerPlanningSessionStoresActivityAndLinksAgentMessage(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	r.Encryptor = testencryption.NewEncryptor()
	server, session, _, legacyToken := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	activityID := uuid.New()
	startedAt := time.Now().Add(-time.Second).UnixMilli()
	const credential = "fixture-marble-canoe"
	token := bindPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, legacyToken), api.TaskPayload{
		IsolateRefinementEnv: true,
		Files: []api.TaskFile{{
			Path:    runneraction.WorkspaceMCPConfigPath,
			Content: fmt.Sprintf(`{"servers":[{"url":"https://example.com/mcp","headers":{"X-Workspace-Access":%q}}]}`, credential),
		}},
	})

	body := fmt.Sprintf(`{
		"schema_version":2,
		"activity_id":%[1]q,
		"provider":"codex %[4]s",
		"turn":1,
		"sequence":4,
		"status":"passed",
		"started_at":%[2]d,
		"completed_at":%[3]d,
		"items":[
			{"type":"content","id":"content-1","kind":"assistant","text":"Content: %[4]s found."},
			{"type":"notice","id":"notice-1","text":"Notice: %[4]s found.","code":"note-%[4]s"},
			{"type":"tool","id":"tool-%[4]s","kind":"bash","name":"Inspect %[4]s","input":"Read %[4]s now.","status":"interrupted","provider_status":"future-%[4]s",
			 "output":"Result: %[4]s found.","output_streams":[
				{"stream":"stdout","text":"Started. %[5]s"},
				{"stream":"stderr","text":"Warning: %[4]s found."},
				{"stream":"stdout","text":"%[6]s Done."}
			 ]}
		]
	}`, activityID.String(), startedAt, time.Now().UnixMilli(), credential, credential[:10], credential[10:])
	activityPath := "/api/v1/runner/planning-sessions/activities/" + activityID.String()
	rec := runnerRequest(t, server, http.MethodPut, token, activityPath, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	messageBody := fmt.Sprintf(`{"text":"Ready: %s checked.","activity_id":%q}`, credential, activityID.String())
	rec = runnerRequest(t, server, http.MethodPost, token, "/api/v1/runner/planning-sessions/agent-messages", messageBody)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	activities, err := models.ListPlanningSessionActivities(db, session.ID)
	require.NoError(t, err)
	require.Len(t, activities, 1)
	assert.Equal(t, activityID, activities[0].ID)
	assert.Equal(t, int64(4), activities[0].LastSequence)
	assert.Equal(t, "codex [REDACTED]", activities[0].Provider)
	snapshot := activities[0].Snapshot.Data()
	assert.Equal(t, "codex [REDACTED]", snapshot.Provider)
	assert.Equal(t, "passed", snapshot.Status)
	require.Len(t, snapshot.Items, 3)
	assert.Equal(t, "Content: [REDACTED] found.", snapshot.Items[0].Text)
	assert.Equal(t, "Notice: [REDACTED] found.", snapshot.Items[1].Text)
	assert.Equal(t, "note-[REDACTED]", snapshot.Items[1].Code)
	tool := snapshot.Items[2]
	assert.Equal(t, "tool-[REDACTED]", tool.ID)
	assert.Equal(t, "bash", tool.Kind)
	assert.Equal(t, "Inspect [REDACTED]", tool.Name)
	assert.Equal(t, "Read [REDACTED] now.", tool.Input)
	assert.Equal(t, "Result: [REDACTED] found.", tool.Output)
	streamText := map[string]string{}
	for _, output := range tool.OutputStreams {
		streamText[output.Stream] += output.Text
	}
	assert.Equal(t, "Started. [REDACTED] Done.", streamText["stdout"])
	assert.Equal(t, "Warning: [REDACTED] found.", streamText["stderr"])
	stored, err := models.ListPlanningSessionMessages(db, session.ID)
	require.NoError(t, err)
	require.Len(t, stored, 1)
	assert.Equal(t, "Ready: [REDACTED] checked.", stored[0].Text)
	require.NotNil(t, stored[0].ActivityID)
	assert.Equal(t, activityID, *stored[0].ActivityID)

	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	accountToken, err := authentication.GenerateAccountToken(server.jwt, r.Account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)
	response := execRequest(server, requestParams{
		method:     http.MethodGet,
		path:       fmt.Sprintf("/api/v1/factories/%s/planning-sessions/%s", session.FactoryID, session.ID),
		authCookie: accountToken,
		headers:    map[string]string{"x-organization-id": session.OrganizationID.String()},
	})
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.NotContains(t, response.Body.String(), credential)
	var described factorypb.DescribePlanningSessionResponse
	require.NoError(t, protojson.Unmarshal(response.Body.Bytes(), &described))
	require.Len(t, described.GetSession().GetMessages(), 1)
	assert.Equal(t, "Ready: [REDACTED] checked.", described.GetSession().GetMessages()[0].GetText())
	assert.Equal(t, activityID.String(), described.GetSession().GetMessages()[0].GetActivityId())
	require.Len(t, described.GetSession().GetActivities(), 1)
	readActivity := described.GetSession().GetActivities()[0]
	assert.Equal(t, activityID.String(), readActivity.GetId())
	assert.EqualValues(t, 4, readActivity.GetLastSequence())
	require.Len(t, readActivity.GetItems(), 3)
	assert.Equal(t, "Result: [REDACTED] found.", readActivity.GetItems()[2].GetOutput())
	assert.Equal(t, "interrupted", readActivity.GetItems()[2].GetStatus())
	assert.Equal(t, "future-[REDACTED]", readActivity.GetItems()[2].GetProviderStatus())
	var stdout strings.Builder
	for _, output := range readActivity.GetItems()[2].GetOutputStreams() {
		if output.GetStream() == "stdout" {
			stdout.WriteString(output.GetText())
		}
	}
	assert.Equal(t, "Started. [REDACTED] Done.", stdout.String())

	require.NoError(t, session.End(db))
	denied := runnerRequest(t, server, http.MethodPut, legacyToken, activityPath, strings.Replace(body, `"sequence":4`, `"sequence":5`, 1))
	require.Equal(t, http.StatusForbidden, denied.Code)
	activities, err = models.ListPlanningSessionActivities(db, session.ID)
	require.NoError(t, err)
	require.Equal(t, int64(4), activities[0].LastSequence)
}

func TestRunnerPlanningSessionActivityPublishesBoardUpdate(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, _, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	activityID := uuid.New()
	startedAt := time.Now().UnixMilli()

	type boardUpdate struct {
		factoryID string
		orderID   string
		reason    string
	}
	published := []boardUpdate{}
	restore := messages.SetFactoryWorkOrderUpdatedPublisherForTest(func(factoryID, orderID, reason string) error {
		published = append(published, boardUpdate{factoryID: factoryID, orderID: orderID, reason: reason})
		return nil
	})
	defer restore()

	body := fmt.Sprintf(`{
		"schema_version":2,
		"activity_id":%q,
		"provider":"claude",
		"turn":1,
		"sequence":1,
		"status":"running",
		"started_at":%d,
		"items":[{"type":"tool","id":"tool-1","kind":"bash","input":"go test ./pkg/models","status":"running"}]
	}`, activityID.String(), startedAt)
	path := "/api/v1/runner/planning-sessions/activities/" + activityID.String()
	denied := runnerRequest(t, server, http.MethodPut, token, path, body)
	assert.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())
	activities, err := models.ListPlanningSessionActivities(db, session.ID)
	require.NoError(t, err)
	assert.Empty(t, activities)
	assert.Empty(t, published)

	bindPlanningPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, token))
	rec := runnerRequest(t, server, http.MethodPut, token, path, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.Len(t, published, 1)
	assert.Equal(t, session.FactoryID.String(), published[0].factoryID)
	assert.Equal(t, session.DraftWorkOrderID.String(), published[0].orderID)
	assert.Equal(t, factoryevents.EventTypeOrderUpdated, published[0].reason)

	rec = runnerRequest(t, server, http.MethodPut, token, path, body)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Len(t, published, 1)

	newer := strings.NewReplacer(`"sequence":1`, `"sequence":2`, "./pkg/models", "./pkg/public").Replace(body)
	rec = runnerRequest(t, server, http.MethodPut, token, path, newer)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, published, 2)
	assert.Equal(t, session.DraftWorkOrderID.String(), published[1].orderID)
	activities, err = models.ListPlanningSessionActivities(db, session.ID)
	require.NoError(t, err)
	require.Len(t, activities, 1)
	assert.Equal(t, activityID, activities[0].ID)
	assert.Equal(t, int64(2), activities[0].LastSequence)
	assert.Equal(t, "go test ./pkg/public", activities[0].Snapshot.Data().Items[0].Input)
}

func TestRunnerPlanningSessionIgnoresStaleActivitySnapshot(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, _, token := mustPlanningRunnerSession(t, r)
	bindPlanningPublicationTask(t, r, mustPlanningGlobalRunnerToken(t, r, session, token))
	db := database.DB(t.Context())
	activityID := uuid.New()
	startedAt := time.Now().UnixMilli()

	put := func(sequence int, provider string) {
		body := fmt.Sprintf(`{"schema_version":2,"activity_id":%q,"provider":%q,"turn":1,"sequence":%d,"status":"running","started_at":%d,"items":[]}`,
			activityID.String(), provider, sequence, startedAt)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/runner/planning-sessions/activities/"+activityID.String(), bytes.NewReader([]byte(body)))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	}

	put(5, "claude")
	put(4, "stale")
	activities, err := models.ListPlanningSessionActivities(db, session.ID)
	require.NoError(t, err)
	require.Len(t, activities, 1)
	assert.Equal(t, int64(5), activities[0].LastSequence)
	assert.Equal(t, "claude", activities[0].Provider)
}

func TestRunnerPlanningSessionRejectsOtherToken(t *testing.T) {
	r := support.Setup(t)
	server, signer := mustRunnerLiveLogServer(t, r)
	token, err := signer.GenerateWithClaims(time.Hour, map[string]string{
		"purpose":       "other",
		"org_id":        r.Organization.ID.String(),
		"factory_id":    uuid.New().String(),
		"session_id":    uuid.New().String(),
		"canvas_run_id": uuid.New().String(),
	})
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestRunnerPlanningSessionRejectsTaskCreationKind(t *testing.T) {
	r := support.Setup(t)
	server, signer := mustRunnerLiveLogServer(t, r)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "planning", "start")
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	now := time.Now()
	session := &models.FactoryPlanningSession{
		ID:              uuid.New(),
		OrganizationID:  r.Organization.ID,
		FactoryID:       factoryModel.ID,
		CreatedByUserID: &r.User,
		Repository:      "acme/payments",
		Kind:            models.PlanningSessionKindTaskCreation,
		State:           models.PlanningSessionStateRunning,
		CanvasID:        &canvas.ID,
		CanvasRunID:     &run.ID,
		HeartbeatAt:     now,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	require.NoError(t, db.Create(session).Error)
	token := mustPlanningRunnerToken(t, signer, session)

	requests := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "wait", method: http.MethodGet, path: "/api/v1/runner/planning-sessions/wait?hold_seconds=1"},
		{name: "spec", method: http.MethodPost, path: "/api/v1/runner/planning-sessions/specs", body: `{"body":"# Plan"}`},
		{name: "update", method: http.MethodPost, path: "/api/v1/runner/planning-sessions/updates", body: `{"spec":"# Plan"}`},
		{name: "clarity", method: http.MethodPost, path: "/api/v1/runner/planning-sessions/clarity", body: `{"score":4,"summary":"Clear"}`},
		{name: "confidence", method: http.MethodPost, path: "/api/v1/runner/planning-sessions/confidence", body: `{"score":4,"summary":"Clear"}`},
		{name: "survey", method: http.MethodPost, path: "/api/v1/runner/planning-sessions/surveys", body: `{"questions":[{"prompt":"Priority?","options":["High","Low"]}]}`},
		{name: "agent message", method: http.MethodPost, path: "/api/v1/runner/planning-sessions/agent-messages", body: `{"text":"Ready."}`},
		{name: "suggest owners", method: http.MethodPost, path: "/api/v1/runner/planning-sessions/suggest-owners", body: `{"paths":["pkg"]}`},
		{name: "owner", method: http.MethodPost, path: "/api/v1/runner/planning-sessions/owner", body: `{"user":"octocat","reason":"Owns the code."}`},
		{name: "activity", method: http.MethodPut, path: "/api/v1/runner/planning-sessions/activities/" + uuid.New().String(), body: `{}`},
	}
	for _, request := range requests {
		t.Run(request.name, func(t *testing.T) {
			req := httptest.NewRequest(request.method, request.path, bytes.NewBufferString(request.body))
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			server.Router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
		})
	}
}

func TestRunnerPlanningSessionRejectsRunMismatch(t *testing.T) {
	r := support.Setup(t)
	server, signer := mustRunnerLiveLogServer(t, r)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "planning", "start")
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &r.User, nil, nil)
	require.NoError(t, err)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	token, err := runneraction.MintPlanningSessionToken(signer, runneraction.PlanningSessionScope{
		OrganizationID: session.OrganizationID,
		FactoryID:      session.FactoryID,
		SessionID:      session.ID,
		CanvasRunID:    uuid.New(),
	}, time.Hour)
	require.NoError(t, err)

	requests := []struct {
		path string
		body string
	}{
		{path: "/api/v1/runner/planning-sessions/specs", body: `{"body":"# Retry refunds"}`},
		{path: "/api/v1/runner/planning-sessions/agent-messages", body: `{"text":"Ready."}`},
		{path: "/api/v1/runner/planning-sessions/suggest-owners", body: `{"paths":["pkg"]}`},
		{path: "/api/v1/runner/planning-sessions/owner", body: `{"user":"octocat","reason":"Owns the code."}`},
	}
	for _, request := range requests {
		req := httptest.NewRequest(http.MethodPost, request.path, bytes.NewBufferString(request.body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		server.Router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	}
}

func TestRunnerPlanningWaitRestoresResultAfterConsumeCommitDrop(t *testing.T) {
	r := support.Setup(t)
	server, session, _, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	requireResolvedMessageWait(t, db, session)

	result, consumed, err := consumeResolvedWait(session, db)
	require.NoError(t, err)
	require.True(t, consumed)
	assert.Equal(t, models.PlanningWaitKindMessage, result.Kind)

	idle, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	require.Equal(t, models.PlanningWaitIdle, idle.WaitState)

	restorePlanningWait(idle, result)
	held, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	require.Equal(t, models.PlanningWaitResolved, held.WaitState)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var delivered map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &delivered))
	assert.Equal(t, models.PlanningWaitKindMessage, delivered["status"])
	assert.Equal(t, "Add refund retries.", delivered["text"])
}

func TestOpenPlanningWaitSurvivesAccessTokenExpiry(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	server, session, _, planningToken := mustPlanningRunnerSession(t, r)
	issued := mustPlanningGlobalRunnerToken(t, r, session, planningToken)
	signer := jwt.NewSigner("test")
	scope, err := runneraction.ParseRunnerToken(signer, issued)
	require.NoError(t, err)
	token, err := runneraction.MintRunnerToken(signer, *scope, 2*time.Second)
	require.NoError(t, err)
	claims, err := signer.ValidateAndGetClaims(token)
	require.NoError(t, err)
	expires := time.Unix(int64(claims["exp"].(float64)), 0)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=10", nil).WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { server.Router.ServeHTTP(rec, req); close(done) }()
	db := database.DB(t.Context())
	requirePlanningWaitPending(t, db, session)
	timer := time.NewTimer(time.Until(expires.Add(1100 * time.Millisecond)))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		t.Fatal("planning wait did not start")
	}
	require.NoError(t, session.SendUserMessage(db, "Continue after token rotation", uuid.Nil))
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("planning wait did not deliver the next message")
	}
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var delivered map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &delivered))
	require.Equal(t, "Continue after token rotation", delivered["text"])
}

func TestConsumeResolvedWaitTreatsDoubleConsumeAsMiss(t *testing.T) {
	r := support.Setup(t)
	_, session, _, _ := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	requireResolvedMessageWait(t, db, session)

	winner, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	loser, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	require.Equal(t, models.PlanningWaitResolved, winner.WaitState)
	require.Equal(t, models.PlanningWaitResolved, loser.WaitState)

	result, consumed, err := consumeResolvedWait(winner, db)
	require.NoError(t, err)
	assert.True(t, consumed)
	assert.Equal(t, models.PlanningWaitKindMessage, result.Kind)

	_, consumed, err = consumeResolvedWait(loser, db)
	require.NoError(t, err)
	assert.False(t, consumed)
}

func TestRunnerPlanningWaitDoubleConsumeReturnsPending(t *testing.T) {
	r := support.Setup(t)
	server, session, _, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	requireResolvedMessageWait(t, db, session)

	const waiters = 2
	recs := make([]*httptest.ResponseRecorder, waiters)
	var wg sync.WaitGroup
	wg.Add(waiters)
	for i := range recs {
		go func(i int) {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=1", nil)
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			server.Router.ServeHTTP(rec, req)
			recs[i] = rec
		}(i)
	}
	wg.Wait()

	deliveredCount := 0
	for _, rec := range recs {
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		status, _ := body["status"].(string)
		require.Contains(t, []string{models.PlanningWaitKindMessage, "pending"}, status)
		if status == models.PlanningWaitKindMessage {
			deliveredCount++
		}
	}
	assert.Equal(t, 1, deliveredCount)
}

func TestRunnerPlanningWaitContextCancelReturnsPending(t *testing.T) {
	r := support.Setup(t)
	server, session, _, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=60", nil)
	req = req.WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		server.Router.ServeHTTP(rec, req)
	}()

	requirePlanningWaitPending(t, db, session)
	cancel()
	<-done

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "pending", body["status"])
}

func TestRunnerPlanningWaitLoadCanceledReturnsPending(t *testing.T) {
	r := support.Setup(t)
	server, session, _, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NoError(t, session.BeginWait(db))
	require.NoError(t, session.SendUserMessage(db, "hello", uuid.Nil))
	require.Equal(t, models.PlanningWaitResolved, session.WaitState)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	callback := "test:cancel-planning-authorization"
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(query *gorm.DB) {
		if query.Statement.Context.Done() == ctx.Done() {
			cancel()
		}
	}))
	t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })
	req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=1", nil)
	req = req.WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "pending", body["status"])

	held, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	require.Equal(t, models.PlanningWaitResolved, held.WaitState)

	live := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=1", nil)
	live.Header.Set("Authorization", "Bearer "+token)
	liveRec := httptest.NewRecorder()
	server.Router.ServeHTTP(liveRec, live)
	require.Equal(t, http.StatusOK, liveRec.Code, liveRec.Body.String())
	var delivered map[string]any
	require.NoError(t, json.Unmarshal(liveRec.Body.Bytes(), &delivered))
	assert.Equal(t, models.PlanningWaitKindMessage, delivered["status"])
	assert.Equal(t, "hello", delivered["text"])
}

func TestRunnerPlanningWaitCancelDoesNotConsumeUserMessage(t *testing.T) {
	r := support.Setup(t)
	server, session, _, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NoError(t, session.BeginWait(db))
	require.NoError(t, session.SendUserMessage(db, "hello", uuid.Nil))
	require.Equal(t, models.PlanningWaitResolved, session.WaitState)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=60", nil)
	req = req.WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "pending", body["status"])

	held, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	require.Equal(t, models.PlanningWaitResolved, held.WaitState)

	live := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=1", nil)
	live.Header.Set("Authorization", "Bearer "+token)
	liveRec := httptest.NewRecorder()
	server.Router.ServeHTTP(liveRec, live)
	require.Equal(t, http.StatusOK, liveRec.Code, liveRec.Body.String())
	var delivered map[string]any
	require.NoError(t, json.Unmarshal(liveRec.Body.Bytes(), &delivered))
	assert.Equal(t, models.PlanningWaitKindMessage, delivered["status"])
	assert.Equal(t, "hello", delivered["text"])
}

func TestRunnerPlanningWaitIncludesAnalysisContinuation(t *testing.T) {
	r := support.Setup(t)
	server, session, _, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NoError(t, session.BeginWait(db))
	require.NoError(t, session.SendUserMessage(db, "Narrow the retry plan.", uuid.Nil))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var delivered map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &delivered))
	assert.Equal(t, models.PlanningWaitKindMessage, delivered["status"])
	assert.Equal(t, "Narrow the retry plan.", delivered["text"])
	continuation, _ := delivered["continuation"].(string)
	assert.Contains(t, continuation, "Continue this SuperPlane analysis session")
	assert.Contains(t, continuation, "Narrow the retry plan.")
}

func TestRunnerPlanningWaitFailedWriteRestoresUserMessage(t *testing.T) {
	r := support.Setup(t)
	server, session, _, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NoError(t, session.BeginWait(db))
	require.NoError(t, session.SendUserMessage(db, "hello", uuid.Nil))
	require.Equal(t, models.PlanningWaitResolved, session.WaitState)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(failingResponseWriter{ResponseWriter: rec}, req)

	held, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	require.Equal(t, models.PlanningWaitResolved, held.WaitState)

	live := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=1", nil)
	live.Header.Set("Authorization", "Bearer "+token)
	liveRec := httptest.NewRecorder()
	server.Router.ServeHTTP(liveRec, live)
	require.Equal(t, http.StatusOK, liveRec.Code, liveRec.Body.String())
	var delivered map[string]any
	require.NoError(t, json.Unmarshal(liveRec.Body.Bytes(), &delivered))
	assert.Equal(t, models.PlanningWaitKindMessage, delivered["status"])
	assert.Equal(t, "hello", delivered["text"])
}

func TestMintPlanningWaitReturnsHostedVideoWithoutUploadedFiles(t *testing.T) {
	text := "See ![Demo](https://www.youtube.com/watch?v=dQw4w9WgXcQ)\n\n[notes](https://vimeo.com/123456789)"
	got, files, err := mintPlanningWait(t.Context(), &models.FactoryPlanningSession{}, models.PlanningWaitResult{
		Kind: models.PlanningWaitKindMessage,
		Text: text,
	})
	require.NoError(t, err)
	assert.Equal(t, text, got)
	require.Len(t, files, 1)
	assert.Equal(t, "hosted_video", files[0]["kind"])
	assert.Equal(t, "https://www.youtube.com/watch?v=dQw4w9WgXcQ", files[0]["url"])
	_, hasID := files[0]["id"]
	assert.False(t, hasID)
}

func TestRunnerPlanningWaitMintsFileRefsInDeliveredText(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("BLOB_STORAGE_SIGNING_KEY", "test-signing-key")
	t.Setenv("BASE_URL", "http://files.test")
	store, err := filesystem.New(t.TempDir())
	require.NoError(t, err)
	blob.SetCurrent(store)
	t.Cleanup(func() { blob.SetCurrent(nil) })

	server, session, _, token := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)

	file, err := models.CreatePendingFile(db, models.CreateFileParams{
		Scope:          blob.ScopeTask,
		OrganizationID: session.OrganizationID,
		FactoryID:      session.FactoryID,
		WorkOrderID:    *session.DraftWorkOrderID,
		Filename:       "shot.png",
		ContentType:    "image/png",
		CreatedByID:    r.User,
	})
	require.NoError(t, err)
	require.NoError(t, storedfiles.CompleteUpload(t.Context(), db, store, file, bytes.NewReader([]byte("png-bytes"))))

	message := "See ![shot.png](" + blob.FileRef(file.ID) + ")"
	require.NoError(t, session.BeginWait(db))
	require.NoError(t, session.SendUserMessage(db, message, uuid.Nil))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/runner/planning-sessions/wait?hold_seconds=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var delivered map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &delivered))
	assert.Equal(t, models.PlanningWaitKindMessage, delivered["status"])
	text, _ := delivered["text"].(string)
	assert.Contains(t, text, "sp_file=1")
	assert.Contains(t, text, "/api/v1/public/files/"+file.ID.String())
	assert.NotContains(t, text, blob.FileRef(file.ID))
	files, _ := delivered["files"].([]any)
	require.Len(t, files, 1)
	item, _ := files[0].(map[string]any)
	assert.Equal(t, file.ID.String(), item["id"])
	assert.Equal(t, "shot.png", item["filename"])
	assert.Equal(t, "image/png", item["content_type"])
	assert.Equal(t, float64(9), item["size_bytes"])
	assert.Contains(t, item["url"], file.ID.String())
	assert.NotEmpty(t, item["checksum"])

	messages, err := models.ListPlanningSessionMessages(db, session.ID)
	require.NoError(t, err)
	require.NotEmpty(t, messages)
	assert.Equal(t, message, messages[len(messages)-1].Text)
}

type failingResponseWriter struct {
	http.ResponseWriter
}

func (w failingResponseWriter) Write(p []byte) (int, error) {
	return 0, errors.New("client gone")
}

func mustPlanningRunnerSession(t *testing.T, r *support.ResourceRegistry) (*Server, *models.FactoryPlanningSession, *models.Factory, string) {
	t.Helper()
	server, signer := mustRunnerLiveLogServer(t, r)
	db := database.DB(t.Context())
	factoryModel, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas, _ := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "planning", "start")
	order, err := factoryModel.CreateWorkOrder(db, "Retry refunds", "Stop double charges.", &r.User, nil, nil)
	require.NoError(t, err)
	run, err := models.CreateCanvasRunInTransaction(db, canvas.ID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	session, err := factoryModel.AttachAnalysisSession(db, models.AttachAnalysisSessionParams{
		Repository:  "acme/payments",
		CanvasID:    canvas.ID,
		CanvasRunID: run.ID,
		WorkOrderID: order.ID,
	})
	require.NoError(t, err)
	return server, session, factoryModel, mustPlanningRunnerToken(t, signer, session)
}

func mustPlanningRunnerToken(t *testing.T, signer *jwt.Signer, session *models.FactoryPlanningSession) string {
	t.Helper()
	require.NotNil(t, session.CanvasRunID)
	token, err := runneraction.MintPlanningSessionToken(signer, runneraction.PlanningSessionScope{
		OrganizationID: session.OrganizationID,
		FactoryID:      session.FactoryID,
		SessionID:      session.ID,
		CanvasRunID:    *session.CanvasRunID,
	}, time.Hour)
	require.NoError(t, err)
	return token
}

func TestBeginPlanningWaitAndNotify_PublishesAfterWaitCommits(t *testing.T) {
	r := support.Setup(t)
	_, session, _, _ := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NoError(t, session.ProposeSurvey(db, models.PlanningSessionSurvey{
		Questions: []models.PlanningSessionSurveyQuestion{
			{Prompt: "Which service owns retries?", Options: []string{"Payments", "Billing"}},
		},
	}))

	published := []messages.FactoryWorkOrderNotificationMessage{}
	restore := messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		reloaded, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
		require.NoError(t, err)
		assert.Equal(t, models.PlanningWaitPending, reloaded.WaitState)
		published = append(published, message)
		return nil
	})
	defer restore()

	require.NoError(t, beginPlanningWaitAndNotify(db, session))
	require.Len(t, published, 1)
	assert.Equal(t, factoryevents.EventTypeOrderAgentQuestion, published[0].EventType)
	assert.Equal(t, session.DraftWorkOrderID.String(), published[0].OrderID)
	assert.Equal(t, "Which service owns retries?", published[0].QuestionPrompt)
	assert.Empty(t, published[0].ActorUserID)

	require.NoError(t, beginPlanningWaitAndNotify(db, session))
	require.Len(t, published, 1)
}

func TestBeginPlanningWaitAndNotify_SkipsSessionWithoutTask(t *testing.T) {
	r := support.Setup(t)
	_, session, _, _ := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NoError(t, session.ProposeSurvey(db, models.PlanningSessionSurvey{
		Questions: []models.PlanningSessionSurveyQuestion{
			{Prompt: "Which service owns retries?", Options: []string{"Payments", "Billing"}},
		},
	}))
	session.DraftWorkOrderID = nil
	session.WaitWorkOrderID = nil
	require.NoError(t, db.Model(session).Updates(map[string]any{
		"draft_work_order_id": nil,
		"wait_work_order_id":  nil,
	}).Error)

	published := []messages.FactoryWorkOrderNotificationMessage{}
	restore := messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		published = append(published, message)
		return nil
	})
	defer restore()

	require.NoError(t, beginPlanningWaitAndNotify(db, session))
	assert.Empty(t, published)
}

func TestBeginPlanningWaitAndNotify_SkipsFollowUpWaitWithoutQuestion(t *testing.T) {
	r := support.Setup(t)
	_, session, _, _ := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())

	published := []messages.FactoryWorkOrderNotificationMessage{}
	restore := messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		published = append(published, message)
		return nil
	})
	defer restore()

	require.NoError(t, beginPlanningWaitAndNotify(db, session))
	assert.Empty(t, published)
	assert.Equal(t, models.PlanningWaitPending, session.WaitState)
}

func TestBeginPlanningWaitAndNotify_AutoStartsReadyOrder(t *testing.T) {
	for _, tc := range []struct {
		name       string
		ownerCount int
	}{
		{name: "single backlog owner", ownerCount: 1},
		{name: "multiple backlog owners", ownerCount: 2},
		{name: "unassigned", ownerCount: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := support.Setup(t)
			_, session, factoryModel, _ := mustPlanningRunnerSession(t, r)
			db := database.DB(t.Context())
			line := mustAutoStartLine(t, r, factoryModel, true)
			mustEnableAutoStart(t, db, factoryModel, line.ID)
			order, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
			require.NoError(t, err)
			require.NotNil(t, order.CreatedByID)
			owners := make([]uuid.UUID, 0, tc.ownerCount)
			for range tc.ownerCount {
				owner := support.CreateUser(t, r, r.Organization.ID)
				owners = append(owners, owner.ID)
			}
			require.NoError(t, order.ReplaceAssignees(db, owners))
			require.NoError(t, session.ProposeUpdate(db, models.PlanningSessionUpdate{
				Scores: &models.PlanningReviewScores{
					Clarity:       models.PlanningScoreValue{Score: 3, Summary: "Outcome, scope, and done are defined."},
					Complexity:    models.PlanningScoreValue{Score: 3, Summary: "One agent can finish this in one run."},
					Verifiability: models.PlanningScoreValue{Score: 3, Summary: "Existing tests cover the change."},
				},
				Spec: "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestPlanBody,
			}))

			amqpURL, err := config.RabbitMQURL()
			require.NoError(t, err)
			connection, err := amqp.Dial(amqpURL)
			require.NoError(t, err)
			t.Cleanup(func() { _ = connection.Close() })
			channel, err := connection.Channel()
			require.NoError(t, err)
			require.NoError(t, channel.ExchangeDeclare(messages.CanvasExchange, "direct", true, false, false, false, nil))
			queue, err := channel.QueueDeclare("", false, true, true, false, nil)
			require.NoError(t, err)
			require.NoError(t, channel.QueueBind(queue.Name, messages.FactoryWorkOrderNotificationRoutingKey, messages.CanvasExchange, false, nil))
			require.NoError(t, beginPlanningWaitAndNotify(db, session))

			reloaded, err := factoryModel.FindWorkOrder(db, order.ID)
			require.NoError(t, err)
			assert.Equal(t, models.FactoryWorkOrderStateOpen, reloaded.State)
			assert.Nil(t, reloaded.AutoStartLineID)
			assert.ElementsMatch(t, owners, reloaded.AssigneeIDs())
			assert.Equal(t, order.CreatedByID, reloaded.CreatedByID)
			events, err := reloaded.ListEvents(db, 0, nil)
			require.NoError(t, err)
			var statusUpdates []factoryevents.WorkOrderStatusUpdated
			for _, event := range events {
				assert.NotEqual(t, factoryevents.EventTypeOrderAssigneesUpdated, event.Type)
				if event.Type != factoryevents.EventTypeOrderStatusUpdated {
					continue
				}
				var update factoryevents.WorkOrderStatusUpdated
				require.NoError(t, json.Unmarshal(event.Data, &update))
				if update.FromState == models.FactoryWorkOrderStateDraft && update.ToState == models.FactoryWorkOrderStateOpen {
					statusUpdates = append(statusUpdates, update)
				}
			}
			require.Len(t, statusUpdates, 1)
			assert.Nil(t, statusUpdates[0].User)
			delivery, ok, err := channel.Get(queue.Name, true)
			require.NoError(t, err)
			require.True(t, ok, "auto-start publishes a status notification")
			var notification messages.FactoryWorkOrderNotificationMessage
			require.NoError(t, json.Unmarshal(delivery.Body, &notification))
			assert.Equal(t, order.ID.String(), notification.OrderID)
			assert.Equal(t, factoryevents.EventTypeOrderStatusUpdated, notification.EventType)
			assert.Equal(t, models.FactoryWorkOrderStateDraft, notification.FromState)
			assert.Equal(t, models.FactoryWorkOrderStateOpen, notification.ToState)
			assert.Empty(t, notification.ActorUserID)

			active, err := reloaded.FindActiveLineDispatch(db)
			require.NoError(t, err)
			assert.Equal(t, line.ID, active.LineID)
			assert.Empty(t, active.Model)
			assert.Empty(t, active.ThinkingLevel)
			updatedSession, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
			require.NoError(t, err)
			assert.Equal(t, models.PlanningSessionStateEnded, updatedSession.State)

			err = beginPlanningWaitAndNotify(db, session)
			require.Error(t, err)
			activeAgain, err := reloaded.FindActiveLineDispatch(db)
			require.NoError(t, err)
			assert.Equal(t, active.ID, activeAgain.ID)
		})
	}
}

func TestBeginPlanningWaitAndNotify_SkipsAutoStartWithoutLine(t *testing.T) {
	r := support.Setup(t)
	_, session, factoryModel, _ := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	require.NoError(t, session.ProposeUpdate(db, models.PlanningSessionUpdate{
		Scores: &models.PlanningReviewScores{
			Clarity:       models.PlanningScoreValue{Score: 3, Summary: "Outcome, scope, and done are defined."},
			Complexity:    models.PlanningScoreValue{Score: 3, Summary: "One agent can finish this in one run."},
			Verifiability: models.PlanningScoreValue{Score: 3, Summary: "Existing tests cover the change."},
		},
		Spec: "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestPlanBody,
	}))

	require.NoError(t, beginPlanningWaitAndNotify(db, session))

	order, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateDraft, order.State)
	_, err = order.FindActiveLineDispatch(db)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	updatedSession, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
	require.NoError(t, err)
	assert.Equal(t, models.PlanningSessionStateRunning, updatedSession.State)
}

func TestBeginPlanningWaitAndNotify_FailedAutoStartDoesNotRetry(t *testing.T) {
	r := support.Setup(t)
	_, session, factoryModel, _ := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	line := mustAutoStartLine(t, r, factoryModel, false)
	mustEnableAutoStart(t, db, factoryModel, line.ID)
	require.NotNil(t, session.DraftWorkOrderID)
	order, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)
	require.NoError(t, session.ProposeUpdate(db, models.PlanningSessionUpdate{
		Scores: &models.PlanningReviewScores{
			Clarity:       models.PlanningScoreValue{Score: 3, Summary: "Outcome, scope, and done are defined."},
			Complexity:    models.PlanningScoreValue{Score: 3, Summary: "One agent can finish this in one run."},
			Verifiability: models.PlanningScoreValue{Score: 3, Summary: "Existing tests cover the change."},
		},
		Spec: "# Retry refunds\n\nStop double charges.\n", RedactSpec: safeTestPlanBody,
	}))

	require.NoError(t, beginPlanningWaitAndNotify(db, session))

	reloaded, err := models.FindUnscopedWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateDraft, reloaded.State)
	require.NotNil(t, reloaded.AutoStartLineID)
	assert.Equal(t, line.ID, *reloaded.AutoStartLineID)
	_, err = reloaded.FindActiveLineDispatch(db)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

	require.NoError(t, session.SendUserMessage(db, "Continue.", uuid.Nil))
	_, err = session.ConsumeWait(db)
	require.NoError(t, err)
	require.NoError(t, beginPlanningWaitAndNotify(db, session))

	reloaded, err = models.FindUnscopedWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateDraft, reloaded.State)
	_, err = reloaded.FindActiveLineDispatch(db)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func mustAutoStartLine(t *testing.T, r *support.ResourceRegistry, factoryModel *models.Factory, withSteps bool) *models.FactoryLine {
	t.Helper()
	db := database.DB(t.Context())
	var steps []models.FactoryLineStep
	if withSteps {
		app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factoryModel.ID, "step-one", "start-one")
		steps = []models.FactoryLineStep{{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint}}
	}
	line, err := factoryModel.CreateLine(db, "ship", steps)
	require.NoError(t, err)
	return line
}

func mustEnableAutoStart(t *testing.T, db *gorm.DB, factoryModel *models.Factory, lineID uuid.UUID) {
	t.Helper()
	planning := factoryModel.Planning()
	planning.AutoStartLineID = &lineID
	require.NoError(t, factoryModel.UpdatePlanning(db, planning))
}

func TestProposePlanningSpecAndNotify_PublishesOnceWhenPlanBecomesReady(t *testing.T) {
	r := support.Setup(t)
	_, session, factoryModel, _ := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	orderID := *session.DraftWorkOrderID

	published := []messages.FactoryWorkOrderNotificationMessage{}
	restore := messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		published = append(published, message)
		return nil
	})
	defer restore()

	require.NoError(t, proposePlanningSpecAndNotify(db, session, "# Retry refunds\n\nStop double charges.\n", safeTestPlanBody))
	require.Len(t, published, 1)
	assert.Equal(t, factoryevents.EventTypeOrderPlanReady, published[0].EventType)
	assert.Equal(t, orderID.String(), published[0].OrderID)
	assert.Equal(t, factoryModel.ID.String(), published[0].FactoryID)
	assert.Empty(t, published[0].ActorUserID)

	require.NoError(t, proposePlanningSpecAndNotify(db, session, "# Retry refunds\n\nStop double charges again.\n", safeTestPlanBody))
	require.Len(t, published, 1)

	require.NoError(t, session.End(db))
	require.Len(t, published, 1)
}

func TestProposePlanningSpecAndNotify_PublishesAgainAfterResume(t *testing.T) {
	r := support.Setup(t)
	_, session, _, _ := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	require.NotNil(t, session.CanvasID)

	published := []messages.FactoryWorkOrderNotificationMessage{}
	restore := messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		published = append(published, message)
		return nil
	})
	defer restore()

	require.NoError(t, proposePlanningSpecAndNotify(db, session, "# Retry refunds\n\nStop double charges.\n", safeTestPlanBody))
	require.Len(t, published, 1)

	require.NoError(t, session.End(db))
	require.NoError(t, session.Reopen(db))
	run, err := models.CreateCanvasRunInTransaction(db, *session.CanvasID, "start", models.CanvasRunStateStarted, "")
	require.NoError(t, err)
	require.NoError(t, session.AttachAgentRun(db, run.ID, ""))

	require.NoError(t, proposePlanningSpecAndNotify(db, session, "# Retry refunds\n\nStop double charges again.\n", safeTestPlanBody))
	require.Len(t, published, 2)
	assert.Equal(t, factoryevents.EventTypeOrderPlanReady, published[1].EventType)
	assert.Equal(t, session.DraftWorkOrderID.String(), published[1].OrderID)

	require.NoError(t, proposePlanningSpecAndNotify(db, session, "# Retry refunds\n\nStop double charges a third time.\n", safeTestPlanBody))
	require.Len(t, published, 2)
}

func TestProposePlanningSpecAndNotify_PublishesWhenLegacySpecLacksRun(t *testing.T) {
	r := support.Setup(t)
	_, session, factoryModel, _ := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	require.NotNil(t, session.DraftWorkOrderID)
	order, err := factoryModel.FindWorkOrder(db, *session.DraftWorkOrderID)
	require.NoError(t, err)
	_, err = order.CreateArtifact(db, models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeMarkdown,
		Key:  models.PlanningSpecArtifactKey + ":" + order.ID.String(),
		Data: map[string]any{
			"name":  models.PlanningSpecArtifactTitle,
			"title": models.PlanningSpecArtifactTitle,
			"body":  "# Retry refunds\n\nStop double charges.\n",
		},
	})
	require.NoError(t, err)

	published := []messages.FactoryWorkOrderNotificationMessage{}
	restore := messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		published = append(published, message)
		return nil
	})
	defer restore()

	require.NoError(t, proposePlanningSpecAndNotify(db, session, "# Retry refunds\n\nStop double charges again.\n", safeTestPlanBody))
	require.Len(t, published, 1)
	assert.Equal(t, factoryevents.EventTypeOrderPlanReady, published[0].EventType)
}

func TestProposePlanningSpecAndNotify_SilentWithoutTask(t *testing.T) {
	r := support.Setup(t)
	_, session, _, _ := mustPlanningRunnerSession(t, r)
	db := database.DB(t.Context())
	session.DraftWorkOrderID = nil
	session.WaitWorkOrderID = nil
	require.NoError(t, db.Model(session).Updates(map[string]any{
		"draft_work_order_id": nil,
		"wait_work_order_id":  nil,
	}).Error)

	published := []messages.FactoryWorkOrderNotificationMessage{}
	restore := messages.SetWorkOrderNotificationPublisherForTest(func(message messages.FactoryWorkOrderNotificationMessage) error {
		published = append(published, message)
		return nil
	})
	defer restore()

	err := proposePlanningSpecAndNotify(db, session, "# Retry refunds\n\nStop double charges.\n", safeTestPlanBody)
	require.Error(t, err)
	assert.Empty(t, published)
}

func requireResolvedMessageWait(t *testing.T, db *gorm.DB, session *models.FactoryPlanningSession) {
	t.Helper()
	require.NoError(t, session.BeginWait(db))
	require.NoError(t, session.SendUserMessage(db, "Add refund retries.", uuid.Nil))
	require.Equal(t, models.PlanningWaitResolved, session.WaitState)
}

func requireCapturedException(t *testing.T, events []*sentry.Event) *sentry.Event {
	t.Helper()
	for _, event := range events {
		if event != nil && len(event.Exception) > 0 {
			return event
		}
	}
	require.Fail(t, "expected a captured exception", "events=%d", len(events))
	return nil
}

func requirePlanningWaitPending(t *testing.T, db *gorm.DB, session *models.FactoryPlanningSession) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		reloaded, err := models.FindPlanningSession(db, session.OrganizationID, session.FactoryID, session.ID)
		require.NoError(t, err)
		if reloaded.WaitState == models.PlanningWaitPending {
			return
		}
		require.True(t, time.Now().Before(deadline), "planning wait did not become pending")
		time.Sleep(20 * time.Millisecond)
	}
}

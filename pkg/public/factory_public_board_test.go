package public

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workers/eventdistributer"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestPublicFactoryBoardHidesPrivateWorkspace(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	factory, line := openPublicLine(t, r, false)
	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   publicBoardPath(r, factory, line),
	})
	assert.Equal(t, http.StatusNotFound, response.Code)
}

func TestPublicFactoryBoardReturnsDisplayFieldsOnly(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	factory, line := openPublicLine(t, r, true)
	order, err := factory.CreateWorkOrder(database.Conn(), "Ship the board", "secret-description-do-not-leak", nil, nil, nil)
	require.NoError(t, err)
	hidden, err := models.CreateFactory(database.Conn(), r.Organization.ID, "Hidden Workspace", "other", "HID")
	require.NoError(t, err)

	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   publicBoardPath(r, factory, line),
	})
	require.Equal(t, http.StatusOK, response.Code)

	body := response.Body.String()
	assert.Contains(t, body, "Ship the board")
	assert.Contains(t, body, factory.Name)
	assert.NotContains(t, body, "secret-description-do-not-leak")
	assert.NotContains(t, body, "description")
	assert.NotContains(t, body, order.ID.String())
	assert.NotContains(t, body, "runId")
	assert.NotContains(t, body, "cost")
	assert.NotContains(t, body, "ctaUrl")
	assert.NotContains(t, body, hidden.Name)
	assert.NotContains(t, body, hidden.ID.String())

	var board struct {
		WorkspaceKey string `json:"workspaceKey"`
		URLId        string `json:"urlId"`
		Columns      []struct {
			Cards []struct {
				Title string `json:"title"`
			} `json:"cards"`
		} `json:"columns"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &board))
	require.NotEmpty(t, board.Columns)
	assert.Equal(t, "Ship the board", board.Columns[0].Cards[0].Title)
	assert.Equal(t, factory.Key, board.WorkspaceKey)
	assert.Equal(t, factory.URLID, board.URLId)
}

func TestPublicFactoryBoardReturnsNotFoundForInvalidWorkspaceReferences(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	_, line := openPublicLine(t, r, true)
	for _, reference := range []string{"default", "playground", "A", "AB1", "aaaa"} {
		t.Run(reference, func(t *testing.T) {
			response := execRequest(server, requestParams{
				method: http.MethodGet,
				path:   "/api/v1/public/organizations/" + r.Organization.Slug + "/workspaces/" + reference + "/lines/" + line.ID.String() + "/board",
			})
			assert.Equal(t, http.StatusNotFound, response.Code)
			assert.Equal(t, "Not found\n", response.Body.String())
		})
	}

	t.Run("websocket", func(t *testing.T) {
		response := execRequest(server, requestParams{
			method: http.MethodGet,
			path:   "/ws/public/organizations/" + r.Organization.Slug + "/workspaces/default/lines/" + line.ID.String(),
		})
		assert.Equal(t, http.StatusNotFound, response.Code)
		assert.Equal(t, "Not found\n", response.Body.String())
	})
}

func TestPublicFactoryBoardAcceptsWorkspaceReferences(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	factory, line := openPublicLine(t, r, true)
	for _, reference := range []string{factory.Key, strings.ToLower(factory.Key), factory.ID.String()} {
		t.Run(reference, func(t *testing.T) {
			response := execRequest(server, requestParams{
				method: http.MethodGet,
				path:   "/api/v1/public/organizations/" + r.Organization.Slug + "/workspaces/" + reference + "/lines/" + line.ID.String() + "/board",
			})
			require.Equal(t, http.StatusOK, response.Code)
		})
	}
}

func TestPublicFactoryBoardAcceptsStaleKeyPrefix(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	factory, line := openPublicLine(t, r, true)
	stale := "xx-" + factory.URLID
	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   "/api/v1/public/organizations/" + r.Organization.Slug + "/workspaces/" + stale + "/lines/" + line.ID.String() + "/board",
	})
	require.Equal(t, http.StatusOK, response.Code)
}

func TestPublicFactoryBoardRejectsInvalidWorkspaceReferences(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	_, line := openPublicLine(t, r, true)

	for _, test := range []struct {
		name      string
		workspace string
		line      string
	}{
		{"reported path", "aaaaaa", "aaaaaaa"},
		{"too long with valid line", "aaaaaa", line.ID.String()},
		{"too short", "a", line.ID.String()},
		{"non-letter", "ab1", line.ID.String()},
		{"malformed route segment", "ab-invalid", line.ID.String()},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := execRequest(server, requestParams{
				method: http.MethodGet,
				path:   "/api/v1/public/organizations/" + r.Organization.Slug + "/workspaces/" + test.workspace + "/lines/" + test.line + "/board",
			})
			assert.Equal(t, http.StatusNotFound, response.Code)
		})
	}
}

func TestPublicFactoryBoardReturnsServerErrorForWorkspaceLookupFailure(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	factory, line := openPublicLine(t, r, true)

	const forcedError = "factory lookup connection refused"
	const callback = "test:public-board-factory-lookup-failure"
	db := database.Conn()
	lookupFailed := false
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "factories" {
			lookupFailed = true
			tx.AddError(errors.New(forcedError))
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Query().Remove(callback)) })

	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   "/api/v1/public/organizations/" + r.Organization.Slug + "/workspaces/" + factory.Key + "/lines/" + line.ID.String() + "/board",
	})
	require.True(t, lookupFailed)
	require.Equal(t, http.StatusInternalServerError, response.Code)
	assert.Equal(t, "Failed to load board\n", response.Body.String())
	assert.NotContains(t, response.Body.String(), forcedError)
}

func TestAnonymousFactoryOrderRoutesStayUnauthorized(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, err := NewServer(
		r.Encryptor,
		r.Registry,
		jwt.NewSigner("test"),
		support.NewOIDCProvider(),
		"",
		"http://localhost",
		"http://localhost",
		"test",
		"/app/templates",
		r.AuthService,
		false,
		nil,
	)
	require.NoError(t, err)
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "desc", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(database.Conn(), "Private task", "secret", nil, nil, nil)
	require.NoError(t, err)

	paths := []string{
		"/api/v1/factories/" + factory.ID.String() + "/orders",
		"/api/v1/factories/" + factory.ID.String() + "/orders/" + order.ID.String(),
		"/api/v1/factories/" + factory.ID.String() + "/orders/" + order.ID.String() + "/events",
	}
	for _, path := range paths {
		response := execRequest(server, requestParams{
			method: http.MethodGet,
			path:   path,
			headers: map[string]string{
				"X-Organization-Id": r.Organization.ID.String(),
			},
		})
		assert.Equal(t, http.StatusUnauthorized, response.Code, path)
		assert.NotContains(t, response.Body.String(), "Private task", path)
		assert.NotContains(t, response.Body.String(), "secret", path)
	}
}

func TestPublicFactoryBoardSocketRejectsPrivateWorkspace(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	factory, line := openPublicLine(t, r, false)
	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   publicBoardSocketPath(r, factory, line),
	})
	assert.Equal(t, http.StatusNotFound, response.Code)
}

func TestPublicFactoryBoardSocketRejectsInvalidWorkspaceReference(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	_, line := openPublicLine(t, r, true)

	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   "/ws/public/organizations/" + r.Organization.Slug + "/workspaces/aaaaaa/lines/" + line.ID.String(),
		headers: map[string]string{
			"Connection":            "Upgrade",
			"Upgrade":               "websocket",
			"Sec-WebSocket-Version": "13",
			"Sec-WebSocket-Key":     "dGhlIHNhbXBsZSBub25jZQ==",
		},
	})
	assert.Equal(t, http.StatusNotFound, response.Code)
}

func TestPublicFactoryBoardSocketSendsBoardChangedOnly(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	server.WebsocketHub().Run()

	factory, line := openPublicLine(t, r, true)
	httpServer := httptest.NewServer(server.Router)
	defer httpServer.Close()

	parsed, err := url.Parse(httpServer.URL)
	require.NoError(t, err)
	header := http.Header{}
	header.Set("Origin", "http://localhost:8000")
	conn, resp, err := websocket.DefaultDialer.Dial("ws://"+parsed.Host+publicBoardSocketPath(r, factory, line), header)
	require.NoError(t, err)
	require.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
	defer conn.Close()

	topic := eventdistributer.PublicLineTopic(line.ID.String())
	require.Eventually(t, func() bool {
		return server.WebsocketHub().WorkflowSubscriberCount(topic) == 1
	}, 2*time.Second, 5*time.Millisecond)

	orderID := "11111111-1111-1111-1111-111111111111"
	err = eventdistributer.BroadcastFactoryWorkOrderUpdated(server.WebsocketHub(), &pb.FactoryWorkOrderUpdatedMessage{
		FactoryId: factory.ID.String(),
		OrderId:   orderID,
		Reason:    "moved",
	})
	require.NoError(t, err)

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, payload, err := conn.ReadMessage()
	require.NoError(t, err)
	assert.JSONEq(t, `{"event":"board_changed"}`, string(payload))
	assert.NotContains(t, string(payload), orderID)
	assert.NotContains(t, string(payload), "moved")
	assert.NotContains(t, string(payload), factory.ID.String())
}

func TestMemberFactorySocketStaysUnauthorizedWithoutSession(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)

	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "desc", "")
	require.NoError(t, err)
	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   "/ws/factories/" + factory.ID.String(),
	})
	assert.Equal(t, http.StatusUnauthorized, response.Code)
}

func TestAssemblePublicBoardListsColumnAutomations(t *testing.T) {
	appID := uuid.New()
	verifyKey := models.CanvasColumnKeyVerify
	factory := &models.Factory{Name: "Instabot", Key: "NEWWO", PlanningEnabled: true}
	line := &models.FactoryLine{
		Name:  "implement",
		Steps: []models.FactoryLineStep{{AppID: appID}},
	}
	canvases := []models.Canvas{
		{Name: "Backlog"},
		{ID: appID, Name: "Implement"},
		{Name: "PR Closure"},
		{Name: "Risk score", ColumnKey: &verifyKey},
		{ID: uuid.New(), Name: "Visual Evidence", ColumnKey: &verifyKey},
		{ID: uuid.New(), Name: "Visual Evidence payments", ColumnKey: &verifyKey},
	}
	board := assemblePublicBoard(
		factory,
		line,
		nil,
		nil,
		nil,
		nil,
		nil,
		canvases,
		[]models.FactoryIntake{{Source: models.FactoryIntakeSourceGitHubIssues}},
		[]models.FactoryPRFeedbackHandler{{Source: models.FactoryPRFeedbackHandlerSourcePullRequestDiscussion}},
	)

	assert.Equal(t, []publicAutomation{
		{ID: "intake-0", Kind: "intake", Name: "GitHub issues", CatalogID: "github-issues", Icon: "github", Health: "healthy"},
		{ID: "analysis", Kind: "analysis", Name: "Task analysis", CatalogID: "analysis", Health: "healthy"},
	}, automationsNamed(board, "backlog"))
	assert.Equal(t, []publicAutomation{
		{ID: "step-0", Kind: "agent-step", Name: "Implement", CatalogID: "agent-step", Health: "healthy"},
	}, automationsNamed(board, "phase-0"))
	assert.Equal(t, []publicAutomation{
		{ID: "feedback-0", Kind: "pr-discussion", Name: "Pull request comments", CatalogID: "pr-discussion", Icon: "github", Health: "healthy"},
		{ID: "risk-score-1", Kind: "risk-score", Name: "Risk score", CatalogID: "risk-score", Health: "healthy"},
		{ID: "visual-evidence-2", Kind: "visual-evidence", Name: "Visual Evidence", CatalogID: "visual-evidence", Health: "healthy"},
		{ID: "verify-0", Kind: "custom", Name: "Visual Evidence payments", CatalogID: "custom", Health: "healthy"},
	}, automationsNamed(board, "verify"))
	assert.Equal(t, []publicAutomation{
		{ID: "closure", Kind: "pr-closure", Name: "PR Closure", CatalogID: "pr-closure", Icon: "github", Health: "healthy"},
	}, automationsNamed(board, "done"))

	body, err := json.Marshal(board)
	require.NoError(t, err)
	assert.NotContains(t, string(body), appID.String())
}

func TestAssemblePublicBoardUsesSavedStageOrder(t *testing.T) {
	factory := &models.Factory{Name: "Instabot", Key: "NEWWO"}
	line := &models.FactoryLine{
		Name: "implement",
		Stages: datatypes.JSONSlice[models.FactoryLineStage]{
			{ID: uuid.New(), Key: "backlog", Name: "Incoming", Kind: models.FactoryLineStageBacklog},
			{ID: uuid.New(), Key: "custom-qa", Name: "QA", Kind: models.FactoryLineStagePhase},
			{ID: uuid.New(), Key: "verify", Name: "Check", Kind: models.FactoryLineStagePhase},
			{ID: uuid.New(), Key: "done", Name: "Shipped", Kind: models.FactoryLineStageDone},
		},
		ColumnColors: datatypes.NewJSONType(map[string]string{"custom-qa": "purple"}),
	}

	board := assemblePublicBoard(factory, line, nil, nil, nil, nil, nil, nil, nil, nil)

	require.Len(t, board.Columns, 4)
	assert.Equal(t, []string{"backlog", "custom-qa", "verify", "done"}, []string{
		board.Columns[0].Key,
		board.Columns[1].Key,
		board.Columns[2].Key,
		board.Columns[3].Key,
	})
	assert.Equal(t, "QA", board.Columns[1].Title)
	assert.Equal(t, "purple", board.Columns[1].Color)
	assert.Empty(t, board.Columns[1].Cards)
}

func TestPublicBoardKeepsRetainedPhaseCardsAfterStepCompaction(t *testing.T) {
	appID, lineID, orderID := uuid.New(), uuid.New(), uuid.New()
	index := 0
	line := &models.FactoryLine{ID: lineID, Steps: []models.FactoryLineStep{{AppID: appID}},
		Stages: []models.FactoryLineStage{
			{Key: "backlog", Kind: models.FactoryLineStageBacklog},
			{Key: "phase-1", Name: "Implement", Kind: models.FactoryLineStagePhase, StepIndex: &index},
			{Key: "done", Kind: models.FactoryLineStageDone},
		}}
	for _, queued := range []bool{false, true} {
		dispatch := models.FactoryWorkOrderLineDispatchRecord{
			FactoryWorkOrderLineDispatch: models.FactoryWorkOrderLineDispatch{LineID: lineID, CurrentStageKey: "phase-1"},
			Executions:                   []models.FactoryWorkOrderExecutionRecord{{FactoryWorkOrderExecution: models.FactoryWorkOrderExecution{StepIndex: 1, Status: models.FactoryWorkOrderExecutionStatusRunning}}},
		}
		if queued {
			dispatch.Executions = nil
			dispatch.QueueItem = &models.FactoryWorkOrderQueueItemRecord{FactoryWorkOrderQueueItem: models.FactoryWorkOrderQueueItem{StepIndex: 1, StageKey: "phase-1"}}
		}
		board := assemblePublicBoard(&models.Factory{}, line,
			[]models.FactoryWorkOrder{{ID: orderID, Title: "Retained task", State: models.FactoryWorkOrderStateOpen}},
			map[uuid.UUID][]models.FactoryWorkOrderLineDispatchRecord{orderID: {dispatch}}, nil, nil, nil,
			[]models.Canvas{{ID: appID, Name: "Implement"}}, nil, nil)
		require.Len(t, board.Columns, 3)
		assert.Equal(t, "phase-1", board.Columns[1].Key)
		require.Len(t, board.Columns[1].Cards, 1)
		assert.Equal(t, "Retained task", board.Columns[1].Cards[0].Title)
	}
}

func TestPublicBoardDependabotIntakeUsesDependabotIcon(t *testing.T) {
	factory := &models.Factory{Name: "Instabot", Key: "NEWWO"}
	line := &models.FactoryLine{Name: "implement"}
	board := assemblePublicBoard(
		factory,
		line,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		[]models.FactoryIntake{{Source: models.FactoryIntakeSourceDependabotAlerts}},
		nil,
	)

	assert.Equal(t, []publicAutomation{
		{
			ID:        "intake-0",
			Kind:      "intake",
			Name:      "Dependabot alerts",
			CatalogID: "dependabot-alerts",
			Icon:      "dependabot",
			Health:    "healthy",
		},
	}, automationsNamed(board, "backlog"))
}

func TestPublicCardShowsPlanScoresFromSuperPlaneChecksOnly(t *testing.T) {
	order := &models.FactoryWorkOrder{Title: "Fix login", State: models.FactoryWorkOrderStateDraft}
	checks := []models.FactoryWorkOrderCheck{
		{Key: "agent-confidence", Name: models.PlanningConfidenceCheckName, Score: 1, Source: models.FactoryWorkOrderCheckSourceAgent},
		{Key: "agent-clarity", Name: models.PlanningClarityCheckName, Score: 1, Source: models.FactoryWorkOrderCheckSourceAgent},
		{Key: models.PlanningConfidenceCheckKey, Name: models.PlanningConfidenceCheckName, Score: 4},
		{Key: models.PlanningClarityCheckKey, Name: models.PlanningClarityCheckName, Score: 3},
	}

	card := publicCardFromOrder(order, models.FactoryPlanning{Clarity: true, Confidence: true}, checks, nil, nil, nil, nil)

	require.NotNil(t, card.Confidence)
	require.NotNil(t, card.Clarity)
	assert.Equal(t, 4, *card.Confidence)
	assert.Equal(t, 3, *card.Clarity)
}

func automationsNamed(board *publicBoard, key string) []publicAutomation {
	for _, column := range board.Columns {
		if column.Key == key {
			return column.Automations
		}
	}
	return nil
}

func openPublicLine(t *testing.T, r *support.ResourceRegistry, public bool) (*models.Factory, *models.FactoryLine) {
	t.Helper()
	factory, err := models.CreateFactory(database.Conn(), r.Organization.ID, support.RandomName("factory"), "desc", "")
	require.NoError(t, err)
	now := time.Now()
	require.NoError(t, database.Conn().Model(factory).Updates(map[string]any{
		"onboarding_completed_at": now,
		"public":                  public,
	}).Error)
	factory.OnboardingCompletedAt = &now
	factory.Public = public
	line, err := factory.CreateLine(database.Conn(), "Main", nil)
	require.NoError(t, err)
	return factory, line
}

func publicBoardPath(r *support.ResourceRegistry, factory *models.Factory, line *models.FactoryLine) string {
	return "/api/v1/public/organizations/" + r.Organization.Slug + "/workspaces/" + factory.RouteSegment() + "/lines/" + line.ID.String() + "/board"
}

func publicBoardSocketPath(r *support.ResourceRegistry, factory *models.Factory, line *models.FactoryLine) string {
	return "/ws/public/organizations/" + r.Organization.Slug + "/workspaces/" + factory.RouteSegment() + "/lines/" + line.ID.String()
}

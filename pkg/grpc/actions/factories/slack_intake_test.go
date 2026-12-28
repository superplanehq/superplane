package factories

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/integrations/slack"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	workercontexts "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

func TestSlackIntakeCreatesOneTaskPerThread(t *testing.T) {
	r, factory := resetTestFactory(t)
	db := database.DB(t.Context())
	ctx, orgID := onboardingContext(r), r.Organization.ID.String()
	host := slackIntakeTestHTTP{}
	r.Registry.Integrations["slack"] = &slackIntakeTestIntegration{http: host}
	deps := onboardingDeps(r)
	first := createSlackIntakeTestIntegration(t, r)
	second := createSlackIntakeTestIntegration(t, r)
	create := &pb.CreateFactoryIntakeRequest{
		FactoryId: factory.ID.String(), Source: pb.FactoryIntake_SOURCE_SLACK_MENTIONS,
		IntegrationId: first.ID.String(), ResourceId: "CUNJOINED", Paused: true,
		Settings: &pb.FactoryIntake_Settings{DefaultOwnerId: proto.String(r.User.String())},
	}
	_, err := CreateFactoryIntake(ctx, deps, orgID, create)
	requireStatusCode(t, err, codes.InvalidArgument)
	create.ResourceId = "C42"
	created, err := CreateFactoryIntake(ctx, deps, orgID, create)
	require.NoError(t, err)
	intake := created.GetIntake()
	require.True(t, intake.GetHealthy())
	assert.True(t, intake.GetPaused())
	assert.Equal(t, pb.FactoryIntake_INITIAL_IMPORT_STATUS_SKIPPED, intake.GetInitialImportStatus())
	canvasID := uuid.MustParse(intake.GetCanvasId())
	canvas, err := models.FindCanvasInTransaction(db, r.Organization.ID, canvasID)
	require.NoError(t, err)
	events := func() []models.CanvasEvent {
		found, err := models.ListRecentCanvasRootEvents(db, canvasID, "slack.app.mention", *canvas.CreatedAt, 10)
		require.NoError(t, err)
		return found
	}

	mention := func(installation *models.Integration, channel, ts string) {
		deliverSlackIntakeMention(t, r, installation, channel, ts)
	}
	mention(first, "C42", "1700000000.000002")
	require.Empty(t, events(), "a paused intake drops incoming mentions")

	updated, err := UpdateFactoryIntake(ctx, deps, orgID, &pb.UpdateFactoryIntakeRequest{
		FactoryId: factory.ID.String(), IntakeId: intake.GetId(),
		IntegrationId: proto.String(second.ID.String()), ResourceId: proto.String("C44, C43,C44"),
	})
	require.NoError(t, err)
	require.True(t, updated.GetIntake().GetHealthy())
	require.Equal(t, "C43,C44", updated.GetIntake().GetResourceId())
	_, err = UpdateFactoryIntake(ctx, deps, orgID, &pb.UpdateFactoryIntakeRequest{
		FactoryId: factory.ID.String(), IntakeId: intake.GetId(),
		IntegrationId: proto.String(second.ID.String()), ResourceId: proto.String("C43,CUNJOINED"),
	})
	requireStatusCode(t, err, codes.InvalidArgument)

	_, err = UpdateFactoryIntake(ctx, deps, orgID, &pb.UpdateFactoryIntakeRequest{
		FactoryId: factory.ID.String(), IntakeId: intake.GetId(), Paused: proto.Bool(false),
	})
	require.NoError(t, err)
	mention(first, "C43", "1700000000.000002")
	mention(second, "C42", "1700000000.000002")
	require.Empty(t, events(), "only the current connection and channel can create tasks")

	mention(second, "C43", "1700000000.000002")
	mention(second, "C43", "1700000000.000003")
	messages := events()
	require.Len(t, messages, 2)

	// Prepare both deliveries before either attempts to create the task.
	creates := make([]func() error, 0, len(messages))
	for _, event := range messages {
		creates = append(creates, slackIntakeTaskExecution(t, r, canvas, second, host, &event))
	}
	results := make(chan error, len(creates))
	for _, createTask := range creates {
		go func() { results <- createTask() }()
	}
	for range creates {
		require.NoError(t, <-results)
	}

	orders, err := factory.ListWorkOrders(db, models.ListFactoryWorkOrdersFilters{Limit: 10})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, "Build time is wrong", orders[0].Title)
	assert.Contains(t, orders[0].Description, "Please investigate")
	require.NotNil(t, orders[0].Origin())
	assert.Equal(t, "https://example.slack.com/archives/C43/p1700000000000001", orders[0].Origin().URL)

	_, err = orders[0].UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{
		ToState: models.FactoryWorkOrderStateClosed, Result: models.FactoryWorkOrderResultArchived, Actor: &r.User,
	})
	require.NoError(t, err)
	mention(second, "C43", "1700000000.000004")
	messages = events()
	require.Len(t, messages, 3)
	require.NoError(t, slackIntakeTaskExecution(t, r, canvas, second, host, &messages[0])())
	count, err := factory.CountWorkOrders(db, models.ListFactoryWorkOrdersFilters{})
	require.NoError(t, err)
	assert.EqualValues(t, 1, count, "closing the task does not allow duplicate tasks for the thread")

	mention(second, "C44", "1700000000.000005")
	messages = events()
	require.Len(t, messages, 4)
	require.NoError(t, slackIntakeTaskExecution(t, r, canvas, second, host, &messages[0])())

	updated, err = UpdateFactoryIntake(ctx, deps, orgID, &pb.UpdateFactoryIntakeRequest{
		FactoryId: factory.ID.String(), IntakeId: intake.GetId(),
		IntegrationId: proto.String(second.ID.String()), ResourceId: proto.String("*"),
	})
	require.NoError(t, err)
	require.True(t, updated.GetIntake().GetHealthy())
	require.Equal(t, "*", updated.GetIntake().GetResourceId())
	mention(first, "C42", "1700000000.000006")
	mention(second, "D42", "1700000000.000006")
	mention(second, "CNEW", "1700000000.000006")
	mention(second, "C42", "1700000000.000007")
	messages = events()
	require.Len(t, messages, 6)
	for _, event := range messages[:2] {
		require.NoError(t, slackIntakeTaskExecution(t, r, canvas, second, host, &event)())
	}
	orders, err = factory.ListWorkOrders(db, models.ListFactoryWorkOrdersFilters{Limit: 10})
	require.NoError(t, err)
	require.Len(t, orders, 4)
	var origins []string
	for _, order := range orders {
		require.NotNil(t, order.Origin())
		origins = append(origins, order.Origin().URL)
	}
	assert.ElementsMatch(t, []string{
		"https://example.slack.com/archives/C42/p1700000000000001",
		"https://example.slack.com/archives/CNEW/p1700000000000001",
		"https://example.slack.com/archives/C43/p1700000000000001",
		"https://example.slack.com/archives/C44/p1700000000000001",
	}, origins)
}

func deliverSlackIntakeMention(t *testing.T, r *support.ResourceRegistry, installation *models.Integration, channel, ts string) {
	t.Helper()
	body := fmt.Sprintf(`{"type":"event_callback","event":{"type":"app_mention","channel":%q,"user":"UHUMAN","ts":%q,"thread_ts":"1700000000.000001","text":"<@UBOT> Please investigate"}}`, channel, ts)
	timestamp := time.Now().Unix()
	mac := hmac.New(sha256.New, []byte("test-signing-secret"))
	_, err := fmt.Fprintf(mac, "v0:%d:%s", timestamp, body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/events", strings.NewReader(body))
	req.Header.Set("X-Slack-Request-Timestamp", fmt.Sprint(timestamp))
	req.Header.Set("X-Slack-Signature", fmt.Sprintf("v0=%x", mac.Sum(nil)))
	response := httptest.NewRecorder()
	require.NoError(t, database.DB(t.Context()).Transaction(func(tx *gorm.DB) error {
		(&slack.Slack{}).HandleRequest(core.HTTPRequestContext{
			Request: req, Response: response, Logger: log.NewEntry(log.StandardLogger()),
			Integration: workercontexts.NewIntegrationContext(tx, nil, installation, r.Encryptor, r.Registry, nil),
		})
		return nil
	}))
	require.Equal(t, http.StatusOK, response.Code)
}

func createSlackIntakeTestIntegration(t *testing.T, r *support.ResourceRegistry) *models.Integration {
	t.Helper()
	encode := func(value string) string { return base64.StdEncoding.EncodeToString([]byte(value)) }
	instance, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "slack", support.RandomName("slack"),
		map[string]any{"botToken": encode("test-bot"), "signingSecret": encode("test-signing-secret")})
	require.NoError(t, err)
	require.NoError(t, database.DB(t.Context()).Model(instance).Updates(map[string]any{
		"state": models.IntegrationStateReady, "metadata": datatypes.NewJSONType(map[string]any{"user_id": "UBOT"}),
	}).Error)
	return instance
}

func slackIntakeTaskExecution(t *testing.T, r *support.ResourceRegistry, canvas *models.Canvas, integration *models.Integration, host core.HTTPContext, root *models.CanvasEvent) func() error {
	t.Helper()
	db := database.DB(t.Context())
	specs, err := models.FindLiveCanvasSpecsByCanvasIDs(db, []uuid.UUID{canvas.ID})
	require.NoError(t, err)
	spec := specs[canvas.ID]
	graph := resolveIntakeGraph(models.FactoryIntakeSourceSlackMentions, spec)
	build := func(nodeID string, incoming *models.CanvasEvent) (core.Action, *models.CanvasNodeExecution, map[string]any) {
		t.Helper()
		node := findIntakeNode(spec.Nodes, nodeID)
		require.NotNil(t, node)
		action, err := r.Registry.GetAction(node.ComponentName())
		require.NoError(t, err)
		execution := support.CreateNextNodeExecution(t, canvas.ID, nodeID, root.ID, incoming.ID, incoming.ExecutionID)
		builder := workercontexts.NewNodeConfigurationBuilder(db, canvas.ID).WithRunID(root.RunID).WithNodeID(nodeID).
			WithRootEvent(&root.ID).WithPreviousExecution(incoming.ExecutionID).WithIncomingEventID(&incoming.ID).
			WithInput(map[string]any{incoming.NodeID: incoming.Data.Data()}).WithConfigurationFields(action.Configuration())
		resolved, err := builder.Build(node.Configuration)
		require.NoError(t, err)
		return action, execution, resolved
	}
	prepare, prepExecution, prepConfig := build(graph.PrepareSlackMentionNodeID, root)
	require.NoError(t, prepare.Execute(core.ExecutionContext{
		Configuration: prepConfig, HTTP: host,
		Integration:    workercontexts.NewIntegrationContext(db, nil, integration, r.Encryptor, r.Registry, nil),
		ExecutionState: workercontexts.NewExecutionStateContext(db, prepExecution, nil),
	}))
	output, err := models.ListCanvasEventsForExecutionsInTransaction(db, []uuid.UUID{prepExecution.ID})
	require.NoError(t, err)
	require.Len(t, output, 1)
	create, execution, configuration := build(graph.CreateNodeID, &output[0])
	return func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			return create.Execute(core.ExecutionContext{
				Configuration: configuration, ExecutionState: workercontexts.NewExecutionStateContext(tx, execution, nil),
				Factory: workercontexts.NewFactoryContext(tx, canvas, execution),
			})
		})
	}
}

// Keep the real Slack components and replace only the provider transport.
type slackIntakeTestIntegration struct {
	slack.Slack
	http core.HTTPContext
}

func (s slackIntakeTestIntegration) Triggers() []core.Trigger {
	return []core.Trigger{&slackIntakeTestTrigger{http: s.http}}
}
func (s slackIntakeTestIntegration) Actions() []core.Action {
	return []core.Action{&slackIntakeTestAction{http: s.http}}
}

type slackIntakeTestTrigger struct {
	slack.OnAppMention
	http core.HTTPContext
}

func (s slackIntakeTestTrigger) Setup(ctx core.TriggerContext) error {
	ctx.HTTP = s.http
	return s.OnAppMention.Setup(ctx)
}

type slackIntakeTestAction struct {
	slack.PrepareMention
	http core.HTTPContext
}

func (s slackIntakeTestAction) Setup(ctx core.SetupContext) error {
	ctx.HTTP = s.http
	return s.PrepareMention.Setup(ctx)
}

type slackIntakeTestHTTP struct{ channelLookupFails bool }

func (test slackIntakeTestHTTP) Do(req *http.Request) (*http.Response, error) {
	channel := req.URL.Query().Get("channel")
	var body string
	switch req.URL.Path {
	case "/api/conversations.info":
		body = fmt.Sprintf(`{"ok":true,"channel":{"id":%q,"name":"support"}}`, channel)
	case "/api/conversations.list":
		if test.channelLookupFails {
			return nil, fmt.Errorf("Slack channel lookup is unavailable")
		}
		body = `{"ok":true,"channels":[{"id":"C42","is_member":true},{"id":"C43","is_member":true},{"id":"C44","is_member":true},{"id":"CUNJOINED","is_member":false}]}`
	case "/api/reactions.add":
		body = `{"ok":true}`
	case "/api/chat.getPermalink":
		body = fmt.Sprintf(`{"ok":true,"channel":%q,"permalink":"https://example.slack.com/archives/%s/p1700000000000001"}`, channel, channel)
	case "/api/conversations.history":
		body = `{"ok":true,"messages":[{"ts":"1700000000.000001","text":"Build time is wrong"}]}`
	default:
		return nil, fmt.Errorf("unexpected Slack request %s", req.URL.Path)
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

package workers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingorganizations "github.com/superplanehq/superplane/ee/billing/organizations"
	runner "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/grpc"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// This test owns the finalizer boundary: normal completion must remove the
// retained token's authority without closing the task or its replacement run.
func TestFinishedRunnerCannotCloseTask(t *testing.T) {
	r := support.Setup(t)
	t.Setenv("JWT_SECRET", "test")
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Implement", "", nil, nil, nil)
	require.NoError(t, err)
	_, err = order.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen})
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID: "agent", Type: models.NodeTypeComponent,
		Metadata: datatypes.NewJSONType(map[string]any{models.FactoryAppTemplateMetadataKey: map[string]any{
			"id": models.FactoryAppTemplateCustomAutomationID, "startMode": "manual",
		}}),
	}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	event := support.EmitCanvasEventForNodeWithData(t, canvas.ID, "agent", "default", nil,
		map[string]any{"workOrder": map[string]any{"id": order.ID.String()}})
	run, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, event)
	require.NoError(t, err)
	require.NoError(t, event.Routed())
	now := time.Now()
	execution := models.CanvasNodeExecution{ID: uuid.New(), WorkflowID: canvas.ID, NodeID: "agent", RunID: run.ID,
		EventID: event.ID, RootEventID: event.ID, State: models.CanvasNodeExecutionStatePending,
		CreatedAt: &now, UpdatedAt: &now, Configuration: datatypes.NewJSONType(map[string]any{})}
	require.NoError(t, db.Create(&execution).Error)
	require.NoError(t, execution.StartInTransaction(db))
	env := runner.AttachScopedRunnerEnv(db, core.ExecutionContext{ID: execution.ID, RunID: run.ID,
		WorkflowID: canvas.ID.String(), OrganizationID: r.Organization.ID.String(), NodeID: "agent", BaseURL: "http://app.test"}, nil, 60, nil)
	var scope runner.RunnerScope
	for _, variable := range env {
		if variable.Name == runner.EnvSuperplaneRunnerAuthorization {
			require.NoError(t, json.Unmarshal([]byte(variable.Value), &scope))
			break
		}
	}
	require.True(t, scope.HasScope(runner.ScopeTasksClose))
	signer := jwt.NewSigner("test")
	token, err := runner.MintRunnerToken(signer, scope, time.Minute)
	require.NoError(t, err)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { _, err := execution.PassInTransaction(tx, nil); return err }))
	finalizer := NewRunFinalizer("", r.Registry)
	require.NoError(t, finalizer.finalizeRun(canvas.ID, run.ID, runFinalizerTriggerExecutionFinished))
	finished, err := models.FindUnscopedCanvasRun(db, run.ID)
	require.NoError(t, err)
	require.Equal(t, models.CanvasRunStateFinished, finished.State)
	require.Equal(t, models.CanvasRunResultPassed, finished.Result)
	_, err = runner.ParseRunnerToken(signer, token)
	require.NoError(t, err)
	replacementEvent := support.EmitCanvasEventForNodeWithData(t, canvas.ID, "agent", "default", nil,
		map[string]any{"workOrder": map[string]any{"id": order.ID.String()}})
	replacement, err := models.FindOrCreateCanvasRunForRootEventInTransaction(db, replacementEvent)
	require.NoError(t, err)
	server, err := public.NewServer(r.Encryptor, r.Registry, signer, support.NewOIDCProvider(),
		"", "http://localhost", "http://localhost", "test", "/app/templates", r.AuthService, false, nil)
	require.NoError(t, err)
	features := enterprise.NewRegistry()
	features.Register(enterprise.Billing, billingorganizations.New())
	services, err := grpc.NewServices(grpc.ServicesConfig{
		Enterprise: features, BaseURL: "http://localhost", WebhooksBaseURL: "http://localhost",
		RunnerAPIBaseURL: "http://localhost", Encryptor: r.Encryptor, AuthService: r.AuthService,
		Registry: r.Registry, OIDCProvider: support.NewOIDCProvider(), JWTSigner: signer,
	})
	require.NoError(t, err)
	require.NoError(t, server.RegisterGRPCGateway(services))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/runner/task/close", strings.NewReader(`{}`))
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	server.Router.ServeHTTP(response, request)
	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	persisted, err := factory.FindWorkOrder(db, order.ID)
	require.NoError(t, err)
	assert.Equal(t, models.FactoryWorkOrderStateOpen, persisted.State)
	assert.Empty(t, persisted.Result)
	replacement, err = models.FindUnscopedCanvasRun(db, replacement.ID)
	require.NoError(t, err)
	assert.Equal(t, models.CanvasRunStateStarted, replacement.State)
	assert.Nil(t, replacement.CancelledAt)
}

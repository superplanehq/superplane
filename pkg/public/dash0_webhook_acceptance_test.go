package public

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func TestDash0WebhookAuthenticatesBeforeCreatingCanvasEvent(t *testing.T) {
	resources := support.Setup(t)
	server, err := NewServer(resources.Encryptor, resources.Registry, jwt.NewSigner("dummy"), support.NewOIDCProvider(), "/api/v1", "", "", "test", "/app/templates", resources.AuthService, false, nil)
	require.NoError(t, err)
	integration, err := models.CreateIntegration(uuid.New(), resources.Organization.ID, "dash0", support.RandomName("dash0"), map[string]any{})
	require.NoError(t, err)
	_, nodes := support.CreateCanvas(t, resources.Organization.ID, resources.User, []models.CanvasNode{{
		NodeID: "listener", Name: "listener", Type: models.NodeTypeTrigger,
		Ref:           datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: "dash0.onAlertNotification"}}),
		Configuration: datatypes.NewJSONType(map[string]any{"statuses": []string{"critical"}}),
	}}, nil)
	_, err = models.CreateIntegrationSubscription(&nodes[0], integration, map[string]any{})
	require.NoError(t, err)
	integrationCtx := contexts.NewIntegrationContext(database.Conn(), nil, integration, resources.Encryptor, resources.Registry, nil)
	require.NoError(t, integrationCtx.SetSecret("webhookSecret", []byte("dummy-callback-secret")))
	other, err := models.CreateIntegration(uuid.New(), resources.Organization.ID, "dash0", support.RandomName("dash0"), map[string]any{})
	require.NoError(t, err)
	otherCtx := contexts.NewIntegrationContext(database.Conn(), nil, other, resources.Encryptor, resources.Registry, nil)
	require.NoError(t, otherCtx.SetSecret("webhookSecret", []byte("other-dummy-secret")))
	for _, credential := range []string{"", "invalid", integration.ID.String(), "other-dummy-secret"} {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/"+integration.ID.String()+"/webhook", strings.NewReader(`{"type":"alert.ongoing","data":{"issue":{"id":"audit-dummy","status":"critical","summary":"Audit fixture"}}}`))
		request.Header.Set("X-SuperPlane-Webhook-Secret", credential)
		response := httptest.NewRecorder()
		server.Router.ServeHTTP(response, request)
		require.Equal(t, http.StatusUnauthorized, response.Code)
		var count int64
		require.NoError(t, database.Conn().Model(&models.CanvasEvent{}).Where("workflow_id = ?", nodes[0].WorkflowID).Count(&count).Error)
		require.Zero(t, count)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/integrations/"+integration.ID.String()+"/webhook", strings.NewReader(`{"type":"alert.ongoing","data":{"issue":{"id":"audit-dummy","status":"critical","summary":"Audit fixture"}}}`))
	request.Header.Set("X-SuperPlane-Webhook-Secret", "dummy-callback-secret")
	response := httptest.NewRecorder()
	server.Router.ServeHTTP(response, request)
	require.Equal(t, http.StatusOK, response.Code)
	var events []models.CanvasEvent
	require.NoError(t, database.Conn().Where("workflow_id = ?", nodes[0].WorkflowID).Find(&events).Error)
	require.Len(t, events, 1)
	require.Equal(t, models.CanvasEventStatePending, events[0].State)
	require.Equal(t, "dash0.alertNotification", events[0].Data.Data().(map[string]any)["type"])
}

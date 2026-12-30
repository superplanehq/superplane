package public

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc"
	"github.com/superplanehq/superplane/pkg/integrations/dockerhub"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	sentrytest "github.com/superplanehq/superplane/test/support/sentry"
	"gorm.io/datatypes"
)

func TestDockerHubWebhookUpgrade(t *testing.T) {
	r := support.Setup(t)
	t.Cleanup(r.Close)
	server := newWebhookTestServer(t, r)
	server.BasePath = "/api/v1"
	server.InitRouter()
	trigger := &dockerhub.OnImagePush{}
	r.Registry.Triggers[trigger.Name()] = trigger
	services := testGRPCServices(t, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	services.Canvases = grpc.NewCanvasService(r.AuthService, r.Registry, r.Encryptor, "https://localhost")
	require.NoError(t, server.RegisterGRPCGateway(services))

	const nodeID = "image-push"
	const credential = "dummy-dockerhub-delivery-credential"
	webhookID := uuid.New()
	callbackPath := "/api/v1/webhooks/" + webhookID.String()
	db := database.DB(t.Context())
	secret, err := r.Encryptor.Encrypt(t.Context(), []byte(credential), []byte(webhookID.String()))
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.Webhook{ID: webhookID, State: models.WebhookStateReady, Secret: secret}).Error)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
		NodeID:        nodeID,
		Name:          "On Image Push",
		Type:          models.NodeTypeTrigger,
		Ref:           datatypes.NewJSONType(models.NodeRef{Trigger: &models.TriggerRef{Name: trigger.Name()}}),
		Configuration: datatypes.NewJSONType(map[string]any{"repository": "example/demo"}),
		Metadata: datatypes.NewJSONType(map[string]any{
			"webhookUrl": "https://localhost" + callbackPath,
			"repository": map[string]any{"namespace": "example", "name": "demo"},
		}),
	}}, nil)
	require.NoError(t, db.Model(&models.CanvasNode{}).Where("workflow_id = ? AND node_id = ?", canvas.ID, nodeID).Update("webhook_id", webhookID).Error)

	operator := support.CreateUser(t, r, r.Organization.ID)
	maintainer := support.CreateUser(t, r, r.Organization.ID)
	orgID := r.Organization.ID.String()
	require.NoError(t, r.AuthService.AssignRole(maintainer.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))
	canvasToken := func(user uuid.UUID) string {
		token, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: user.String(), OrgID: orgID, Purpose: "dockerhub-webhook-test",
			Scopes: []string{"canvases:read:" + canvas.ID.String(), "canvases:update:" + canvas.ID.String()},
		}, time.Hour)
		require.NoError(t, err)
		return token
	}
	operatorToken := canvasToken(operator.ID)
	canvasPath := "/api/v1/canvases/" + canvas.ID.String()
	readAsOperator := func() {
		read := execRequest(server, requestParams{method: http.MethodGet, path: canvasPath, authToken: operatorToken})
		require.Equal(t, http.StatusOK, read.Code, read.Body.String())
		require.Contains(t, read.Body.String(), callbackPath)
		require.NotContains(t, read.Body.String(), credential)
	}
	readAsOperator()

	copyRequest := requestParams{
		method: http.MethodPost, path: canvasPath + "/triggers/" + nodeID + "/hooks/copyWebhookUrl",
		authToken: operatorToken, contentType: "application/json", body: []byte(`{"parameters":{}}`),
	}
	denied := execRequest(server, copyRequest)
	require.Equal(t, http.StatusNotFound, denied.Code, denied.Body.String())
	require.NotContains(t, denied.Body.String(), credential)
	copyRequest.authToken = canvasToken(maintainer.ID)
	copied := execRequest(server, copyRequest)
	require.Equal(t, http.StatusOK, copied.Code, copied.Body.String())
	require.Equal(t, "no-store", copied.Header().Get("Cache-Control"))
	var result struct {
		Result struct {
			WebhookURL string `json:"webhookUrl"`
		}
	}
	require.NoError(t, json.Unmarshal(copied.Body.Bytes(), &result))
	destination, err := url.Parse(result.Result.WebhookURL)
	require.NoError(t, err)
	require.Equal(t, "https", destination.Scheme)
	require.Equal(t, callbackPath, destination.Path)
	require.Equal(t, credential, destination.Query().Get("token"))
	readAsOperator()

	previousHooks := log.StandardLogger().ReplaceHooks(make(log.LevelHooks))
	logCapture := logtest.NewGlobal()
	t.Cleanup(func() { log.StandardLogger().ReplaceHooks(previousHooks) })
	const invalidCredential = "invalid-dummy-delivery-credential"
	const push = `{"repository":{"name":"demo","namespace":"example"},"push_data":{"tag":"latest"}}`
	for _, suffix := range []string{"", "?token=" + invalidCredential, "?" + destination.RawQuery + "&token=%zz"} {
		response := execRequest(server, requestParams{method: http.MethodPost, path: callbackPath + suffix, body: []byte(push)})
		require.Equal(t, http.StatusUnauthorized, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), invalidCredential)
		require.NotContains(t, response.Body.String(), credential)
	}
	events, err := models.ListCanvasEvents(db, canvas.ID, nodeID, 10, nil)
	require.NoError(t, err)
	require.Empty(t, events)

	// A provider payload must not copy the destination into the stored event.
	pushWithCallback := push[:len(push)-1] + `,"callback_url":"` + destination.String() + `"}`
	delivered := execRequest(server, requestParams{method: http.MethodPost, path: destination.RequestURI(), body: []byte(pushWithCallback)})
	require.Equal(t, http.StatusOK, delivered.Code, delivered.Body.String())
	events, err = models.ListCanvasEvents(db, canvas.ID, nodeID, 10, nil)
	require.NoError(t, err)
	require.Len(t, events, 1)
	data, err := json.Marshal(events[0].Data)
	require.NoError(t, err)
	require.Contains(t, string(data), "dockerhub.image.push")
	require.NotContains(t, string(data), credential)

	// Missing storage fails closed and reports the error without the URL query.
	capture := sentrytest.BindHub(t)
	require.NoError(t, db.Model(&models.Webhook{ID: webhookID}).Update("secret", []byte{}).Error)
	failed := execRequest(server, requestParams{method: http.MethodPost, path: destination.RequestURI(), body: []byte(push)})
	require.Equal(t, http.StatusInternalServerError, failed.Code)
	require.NotContains(t, failed.Body.String(), credential)
	reports := capture.Events()
	require.Len(t, reports, 1)
	report, err := json.Marshal(reports[0])
	require.NoError(t, err)
	require.NotContains(t, string(report), credential)
	require.NotEmpty(t, logCapture.AllEntries())
	for _, entry := range logCapture.AllEntries() {
		line, err := entry.String()
		require.NoError(t, err)
		require.NotContains(t, line, credential)
		require.NotContains(t, line, invalidCredential)
	}
}

package public

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workers/eventdistributer"
	"github.com/superplanehq/superplane/test/support"
)

func TestUserNotificationsWebSocketRequiresAuth(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, _ := setupTestServer(r, t)

	response := execRequest(server, requestParams{
		method: http.MethodGet,
		path:   "/ws/users/notifications?organization_id=" + r.Organization.ID.String(),
	})

	assert.Equal(t, http.StatusUnauthorized, response.Code)
}

func TestUserNotificationsWebSocketSubscribesToCallerWhileFactoriesEnabled(t *testing.T) {
	t.Setenv("ALLOWED_WS_ORIGINS", "http://localhost")
	r := support.Setup(t)
	defer r.Close()
	server, _, token := setupTestServer(r, t)
	hub := server.WebsocketHub()
	hub.Run()
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	httpServer := httptest.NewServer(server.Router)
	defer httpServer.Close()

	path := "/ws/users/notifications?organization_id=" + r.Organization.ID.String()
	reads := readProtectedWebSocket(t, "ws"+strings.TrimPrefix(httpServer.URL, "http")+path, token)

	ownTopic := eventdistributer.UserNotificationWebsocketTopic(r.User.String())
	otherTopic := eventdistributer.UserNotificationWebsocketTopic("11111111-1111-1111-1111-111111111111")

	require.Eventually(t, func() bool {
		return hub.WorkflowSubscriberCount(ownTopic) == 1
	}, 2*time.Second, 5*time.Millisecond, "caller never subscribed to own user topic")
	assert.Equal(t, 0, hub.WorkflowSubscriberCount(otherTopic))
	hub.BroadcastToWorkflow(ownTopic, []byte("initial update"))
	requireWebSocketUpdate(t, reads, "initial update")

	require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	response := execRequest(server, requestParams{method: http.MethodGet, path: path, authCookie: token})
	require.Equal(t, http.StatusForbidden, response.Code)
	select {
	case read := <-reads:
		requireWebSocketDisconnect(t, read)
	case <-time.After(12 * time.Second):
		t.Fatal("subscription did not close at the next access check")
	}
}

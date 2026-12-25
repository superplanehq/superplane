package public

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/public/ws"
	"github.com/superplanehq/superplane/pkg/workers/eventdistributer"
	"github.com/superplanehq/superplane/test/support"
)

func TestProtectedWebSocketsRecheckAccess(t *testing.T) {
	t.Setenv("ALLOWED_WS_ORIGINS", "http://localhost")
	r := support.Setup(t)
	t.Cleanup(r.Close)
	server, _, _ := setupTestServer(r, t)
	hub := server.WebsocketHub()
	hub.Run()
	httpServer := httptest.NewServer(server.Router)
	t.Cleanup(httpServer.Close)

	orgID := r.Organization.ID.String()
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	canvasA, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	canvasB, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	factoryA, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, "factory-a", "", "")
	require.NoError(t, err)
	factoryB, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, "factory-b", "", "")
	require.NoError(t, err)
	for _, resource := range []string{"factories", "work_orders"} {
		require.NoError(t, r.AuthService.CreateCustomRole(orgID, &authorization.RoleDefinition{
			Name: resource + "-only", DomainType: models.DomainTypeOrganization,
			Permissions: []*authorization.Permission{{Resource: resource, Action: "read"}},
		}))
	}

	for _, tc := range []struct {
		name               string
		path               string
		sharedTopic        string
		removeMember       bool
		replacementRole    string
		keepAlternateGrant bool
	}{
		{
			name:         "canvas membership removed",
			path:         "/ws/" + canvasA.ID.String(),
			sharedTopic:  canvasA.ID.String(),
			removeMember: true,
		},
		{
			name:        "canvas read removed",
			path:        "/ws/" + canvasB.ID.String(),
			sharedTopic: canvasB.ID.String(),
		},
		{
			name:            "factory read removed",
			path:            "/ws/factories/" + factoryA.ID.String(),
			sharedTopic:     eventdistributer.FactoryWebsocketTopic(factoryA.ID.String()),
			replacementRole: "work_orders-only",
		},
		{
			name:            "work order read removed",
			path:            "/ws/factories/" + factoryB.ID.String(),
			sharedTopic:     eventdistributer.FactoryWebsocketTopic(factoryB.ID.String()),
			replacementRole: "factories-only",
		},
		{
			name:               "webhook setup retains alternate grant until it is removed",
			path:               "/ws/integrations/webhook-setup",
			sharedTopic:        ws.WebhookSetupTopic(r.Organization.ID),
			replacementRole:    "factories-only",
			keepAlternateGrant: true,
		},
		{
			name:         "notifications membership removed",
			path:         "/ws/users/notifications",
			removeMember: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			affected := support.CreateUser(t, r, r.Organization.ID)
			authorized := support.CreateUser(t, r, r.Organization.ID)
			if tc.keepAlternateGrant {
				require.NoError(t, r.AuthService.AssignRole(affected.ID.String(), models.RoleOrgMaintainer, orgID, models.DomainTypeOrganization))
			}
			// Each case has its own users and topics but uses the real recheck interval.
			t.Parallel()
			url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + tc.path + "?organization_id=" + orgID
			affectedCookie, err := authentication.GenerateAccountToken(server.jwt, affected.AccountID.String(), time.Now(), time.Hour)
			require.NoError(t, err)
			authorizedCookie, err := authentication.GenerateAccountToken(server.jwt, authorized.AccountID.String(), time.Now(), time.Hour)
			require.NoError(t, err)
			affectedReads := readProtectedWebSocket(t, url, affectedCookie)
			authorizedReads := readProtectedWebSocket(t, url, authorizedCookie)

			affectedTopic, authorizedTopic := tc.sharedTopic, tc.sharedTopic
			if tc.sharedTopic == "" {
				affectedTopic = eventdistributer.UserNotificationWebsocketTopic(affected.ID.String())
				authorizedTopic = eventdistributer.UserNotificationWebsocketTopic(authorized.ID.String())
			}
			require.Eventually(t, func() bool {
				if affectedTopic == authorizedTopic {
					return hub.WorkflowSubscriberCount(affectedTopic) == 2
				}
				return hub.WorkflowSubscriberCount(affectedTopic) == 1 && hub.WorkflowSubscriberCount(authorizedTopic) == 1
			}, 2*time.Second, 5*time.Millisecond)
			hub.BroadcastToWorkflow(affectedTopic, []byte("initial update"))
			if affectedTopic != authorizedTopic {
				hub.BroadcastToWorkflow(authorizedTopic, []byte("initial update"))
			}
			requireWebSocketUpdate(t, affectedReads, "initial update")
			requireWebSocketUpdate(t, authorizedReads, "initial update")

			switch {
			case tc.removeMember:
				_, err := organizations.RemoveUser(t.Context(), r.AuthService, orgID, affected.ID.String())
				require.NoError(t, err)
			case tc.replacementRole != "":
				require.NoError(t, r.AuthService.AssignRole(affected.ID.String(), tc.replacementRole, orgID, models.DomainTypeOrganization))
				if tc.keepAlternateGrant {
					select {
					case read := <-affectedReads:
						t.Fatalf("subscription ended despite the alternate grant: %v", read.err)
					case <-time.After(11 * time.Second):
					}
					hub.BroadcastToWorkflow(affectedTopic, []byte("alternate grant update"))
					requireWebSocketUpdate(t, affectedReads, "alternate grant update")
					requireWebSocketUpdate(t, authorizedReads, "alternate grant update")
					require.NoError(t, r.AuthService.RemoveRole(affected.ID.String(), tc.replacementRole, orgID, models.DomainTypeOrganization))
				}
			default:
				require.NoError(t, r.AuthService.RemoveRole(affected.ID.String(), models.RoleOrgOperator, orgID, models.DomainTypeOrganization))
			}
			// Allow the authorized socket to reach its own recheck before the next update.
			authorizedRecheck := time.After(11 * time.Second)

			if !tc.removeMember {
				_, err := models.FindActiveHumanUserByAccountAndOrganization(database.DB(t.Context()), r.Organization.ID, *affected.AccountID)
				require.NoError(t, err, "changing permissions must leave membership intact")
			}
			for _, cookie := range []string{affectedCookie, authorizedCookie} {
				request := httptest.NewRequest(http.MethodGet, "/account", nil)
				request.AddCookie(&http.Cookie{Name: "account_token", Value: cookie})
				_, ok := middleware.AccountFromRequest(request, server.jwt)
				require.True(t, ok, "the browser account session must stay valid")
			}

			select {
			case read := <-affectedReads:
				// The access check and a heartbeat can close the TCP connection
				// while the client is sending a pong.
				var closed *websocket.CloseError
				require.True(t, errors.As(read.err, &closed) || errors.Is(read.err, syscall.ECONNRESET) || errors.Is(read.err, syscall.EPIPE),
					"expected a disconnect, received %q (%v)", read.message, read.err)
			case <-time.After(12 * time.Second):
				t.Fatal("subscription did not close at the next access check")
			}
			<-authorizedRecheck
			require.Eventually(t, func() bool {
				return hub.WorkflowSubscriberCount(authorizedTopic) == 1 &&
					(affectedTopic == authorizedTopic || hub.WorkflowSubscriberCount(affectedTopic) == 0)
			}, 2*time.Second, 5*time.Millisecond, "the hub must remove only the revoked subscriber")
			if affectedTopic != authorizedTopic {
				hub.BroadcastToWorkflow(affectedTopic, []byte("later update"))
			}
			hub.BroadcastToWorkflow(authorizedTopic, []byte("later update"))
			requireWebSocketUpdate(t, authorizedReads, "later update")
		})
	}
}

type webSocketRead struct {
	message string
	err     error
}

func readProtectedWebSocket(t *testing.T, url, token string) <-chan webSocketRead {
	t.Helper()
	header := http.Header{}
	header.Set("Origin", "http://localhost")
	header.Set("Cookie", (&http.Cookie{Name: "account_token", Value: token}).String())
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, response, err := dialer.Dial(url, header)
	if response != nil {
		t.Cleanup(func() { _ = response.Body.Close() })
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	// Keep reading so the WebSocket client responds to heartbeat pings.
	reads := make(chan webSocketRead, 4)
	go func() {
		for {
			_, message, err := conn.ReadMessage()
			reads <- webSocketRead{message: string(message), err: err}
			if err != nil {
				return
			}
		}
	}()
	return reads
}

func requireWebSocketUpdate(t *testing.T, reads <-chan webSocketRead, expected string) {
	t.Helper()
	select {
	case read := <-reads:
		require.NoError(t, read.err)
		require.Equal(t, expected, read.message)
	case <-time.After(2 * time.Second):
		t.Fatalf("did not receive %q", expected)
	}
}

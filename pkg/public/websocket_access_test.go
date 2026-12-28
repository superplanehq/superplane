package public

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/enterprise"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/public/middleware"
	"github.com/superplanehq/superplane/pkg/public/ws"
	"github.com/superplanehq/superplane/pkg/workers/eventdistributer"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/proto"
)

func TestProtectedWebSocketsRecheckAccess(t *testing.T) {
	t.Setenv("ALLOWED_WS_ORIGINS", "http://localhost")
	r := support.Setup(t)
	t.Cleanup(r.Close)
	policy := &webSocketSSOPolicy{}
	server, err := NewServer(r.Encryptor, r.Registry, jwt.NewSigner("test-client-secret"), support.NewOIDCProvider(), "", "", "", "test", "/app/templates", r.AuthService, false, policy)
	require.NoError(t, err)
	server.RegisterWebSocketRoutes()
	hub := server.WebsocketHub()
	hub.Run()
	httpServer := httptest.NewServer(server.Router)
	t.Cleanup(httpServer.Close)

	orgID := r.Organization.ID.String()
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	canvasA, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	canvasB, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	canvasSSO, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	factoryA, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, "factory-a", "", "")
	require.NoError(t, err)
	factoryB, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, "factory-b", "", "")
	require.NoError(t, err)
	for _, resource := range []string{"factories", "integrations", "work_orders"} {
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
		revokeSSO          bool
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
			name:        "canvas SSO proof revoked",
			path:        "/ws/" + canvasSSO.ID.String(),
			sharedTopic: canvasSSO.ID.String(),
			revokeSSO:   true,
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
		{
			name:            "notifications work order read removed",
			path:            "/ws/users/notifications",
			replacementRole: "factories-only",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			affected := createWebSocketMember(t, r, r.Organization.ID)
			authorized := createWebSocketMember(t, r, r.Organization.ID)
			if tc.keepAlternateGrant {
				require.NoError(t, r.AuthService.AssignRole(affected.ID.String(), "integrations-only", orgID, models.DomainTypeOrganization))
			}
			// Each case has its own users and topics but uses the real recheck interval.
			t.Parallel()
			url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + tc.path + "?organization_id=" + orgID
			now := time.Now()
			var claims map[string]string
			if tc.revokeSSO {
				proof := authentication.MergeSSOSession("", authentication.SSOSession{ConnectionID: uuid.New(), AuthUnix: now.Unix()})
				policy.requireProof(*affected.AccountID, proof)
				claims = map[string]string{authentication.SSOSessionClaim: proof}
			}
			affectedCookie, err := authentication.GenerateAccountToken(server.jwt, affected.AccountID.String(), now, time.Hour, claims)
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
			case tc.revokeSSO:
				// First verify the cookie's SSO proof still grants access across a recheck.
				select {
				case read := <-affectedReads:
					t.Fatalf("subscription ended with a valid SSO proof: %v", read.err)
				case <-time.After(11 * time.Second):
				}
				policy.revoked.Store(true)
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
			if tc.path == "/ws/users/notifications" && tc.replacementRole != "" {
				response := execRequest(server, requestParams{
					method: http.MethodGet, path: tc.path + "?organization_id=" + orgID, authCookie: affectedCookie,
				})
				require.Equal(t, http.StatusForbidden, response.Code)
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
				requireWebSocketDisconnect(t, read)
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

func createWebSocketMember(t *testing.T, r *support.ResourceRegistry, orgID uuid.UUID) *models.User {
	t.Helper()
	name := support.RandomName("ws-member")
	account, err := models.CreateAccount(name, name+"@test.com")
	require.NoError(t, err)
	user, err := models.CreateUser(orgID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	require.NoError(t, r.AuthService.AssignRole(user.ID.String(), models.RoleOrgOperator, orgID.String(), models.DomainTypeOrganization))
	return user
}

type webSocketSSOProof struct {
	accountID uuid.UUID
	claim     string
}

type webSocketSSOPolicy struct {
	requiredOrganizationSSO
	proof   atomic.Pointer[webSocketSSOProof]
	revoked atomic.Bool
}

func (p *webSocketSSOPolicy) requireProof(accountID uuid.UUID, claim string) {
	p.proof.Store(&webSocketSSOProof{accountID: accountID, claim: claim})
}

func (p *webSocketSSOPolicy) CheckOrganizationAccess(_ context.Context, user *models.User, session enterprise.SSOAccessSession) (*enterprise.SSORequired, error) {
	proof := p.proof.Load()
	if proof != nil && user.AccountID != nil && *user.AccountID == proof.accountID &&
		(session.AccountID != proof.accountID || session.SSO != proof.claim || p.revoked.Load()) {
		return &enterprise.SSORequired{}, nil
	}
	return nil, nil
}

func TestProtectedWebSocketsRecheckResourceAccess(t *testing.T) {
	t.Setenv("ALLOWED_WS_ORIGINS", "http://localhost")
	r := support.Setup(t)
	t.Cleanup(r.Close)
	server, _, cookie := setupTestServer(r, t)
	hub := server.WebsocketHub()
	hub.Run()
	httpServer := httptest.NewServer(server.Router)
	t.Cleanup(httpServer.Close)
	orgID := r.Organization.ID
	canvas, _ := support.CreateCanvas(t, orgID, r.User, nil, nil)
	canvasWithEvent, _ := support.CreateCanvas(t, orgID, r.User, nil, nil)
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureFactories))
	factory, err := models.CreateFactory(database.DB(t.Context()), orgID, "ws-resource-test", "", "")
	require.NoError(t, err)
	// Use a separate organization so disabling Factories cannot end this case's socket.
	deletedFactoryOrg := support.CreateOrganization(t, r, r.User)
	deletedOrg := support.CreateOrganization(t, r, r.User)
	require.NoError(t, models.EnableExperimentalFeature(deletedFactoryOrg.ID, features.FeatureFactories))
	deletedFactory, err := models.CreateFactory(database.DB(t.Context()), deletedFactoryOrg.ID, "ws-deleted-factory", "", "")
	require.NoError(t, err)
	deletedOrgCanvas, _ := support.CreateCanvas(t, deletedOrg.ID, r.User, nil, nil)

	for _, tc := range []struct {
		name          string
		path          string
		topic         string
		otherOrgID    uuid.UUID
		revoke        func(*testing.T) error
		canvasDeleted bool
	}{
		{
			name: "Factories disabled", path: "/ws/factories/" + factory.ID.String(),
			topic: eventdistributer.FactoryWebsocketTopic(factory.ID.String()),
			revoke: func(*testing.T) error {
				return models.DisableExperimentalFeature(orgID, features.FeatureFactories)
			},
		},
		{
			name: "factory deleted", path: "/ws/factories/" + deletedFactory.ID.String(),
			topic: eventdistributer.FactoryWebsocketTopic(deletedFactory.ID.String()), otherOrgID: deletedFactoryOrg.ID,
			revoke: func(t *testing.T) error {
				return deletedFactory.SoftDelete(database.DB(t.Context()))
			},
		},
		{
			name: "organization deleted", path: "/ws/" + deletedOrgCanvas.ID.String(),
			topic: deletedOrgCanvas.ID.String(), otherOrgID: deletedOrg.ID,
			revoke: func(t *testing.T) error {
				return models.SoftDeleteOrganizationInTransaction(database.DB(t.Context()), deletedOrg.ID.String())
			},
		},
		{
			name: "canvas deleted", path: "/ws/" + canvas.ID.String(), topic: canvas.ID.String(),
			revoke: func(t *testing.T) error {
				// The periodic check must work even if the deletion event has not arrived.
				return canvas.SoftDeleteInTransaction(database.DB(t.Context()))
			},
			canvasDeleted: true,
		},
		{
			name: "canvas deletion event closes topic", path: "/ws/" + canvasWithEvent.ID.String(), topic: canvasWithEvent.ID.String(),
			revoke: func(t *testing.T) error {
				require.NoError(t, canvasWithEvent.SoftDeleteInTransaction(database.DB(t.Context())))
				message, err := proto.Marshal(&pb.CanvasMessage{CanvasId: canvasWithEvent.ID.String(), OrganizationId: orgID.String()})
				require.NoError(t, err)
				return eventdistributer.HandleCanvasDeleted(message, hub)
			},
			canvasDeleted: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subscriptionOrgID, subscriptionCookie := orgID, cookie
			if tc.otherOrgID != uuid.Nil {
				member := createWebSocketMember(t, r, tc.otherOrgID)
				var err error
				subscriptionCookie, err = authentication.GenerateAccountToken(server.jwt, member.AccountID.String(), time.Now(), time.Hour)
				require.NoError(t, err)
				subscriptionOrgID = tc.otherOrgID
			}
			t.Parallel()
			url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + tc.path + "?organization_id=" + subscriptionOrgID.String()
			reads := readProtectedWebSocket(t, url, subscriptionCookie)
			require.Eventually(t, func() bool { return hub.WorkflowSubscriberCount(tc.topic) == 1 }, 2*time.Second, 5*time.Millisecond)
			hub.BroadcastToWorkflow(tc.topic, []byte("initial update"))
			requireWebSocketUpdate(t, reads, "initial update")
			require.NoError(t, tc.revoke(t))

			timeout := time.After(12 * time.Second)
			if tc.canvasDeleted {
				select {
				case read := <-reads:
					require.NoError(t, read.err)
					require.JSONEq(t, `{"event":"canvas_deleted","payload":{"id":"`+tc.topic+`","canvasId":"`+tc.topic+`"}}`, read.message)
					hub.BroadcastToWorkflow(tc.topic, []byte("later update"))
				case <-timeout:
					t.Fatal("did not receive canvas deletion notification")
				}
			}
			select {
			case read := <-reads:
				requireWebSocketDisconnect(t, read)
			case <-timeout:
				t.Fatal("subscription did not close at the next access check")
			}
		})
	}
}

func requireWebSocketDisconnect(t *testing.T, read webSocketRead) {
	t.Helper()
	// The access check and a heartbeat can close the TCP connection while the client sends a pong.
	var closed *websocket.CloseError
	require.True(t, errors.As(read.err, &closed) || errors.Is(read.err, syscall.ECONNRESET) || errors.Is(read.err, syscall.EPIPE),
		"expected a disconnect, received %q (%v)", read.message, read.err)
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
	if response == nil {
		require.NoError(t, err)
	} else {
		require.NoError(t, err, "upgrade returned HTTP %d", response.StatusCode)
	}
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

package public

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authorization"
	runneraction "github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestCanvasReadsFailClosedOnAuthorizationError(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, signer := mustRunnerLiveLogServer(t, r)
	server.RegisterWebSocketRoutes()
	task := createSessionRunnerTask(t, r)
	canvas, execution := createCanvasWithComponentExecution(t, r, runneraction.ComponentName, "auth-error", map[string]any{
		runneraction.ExecutionMetadataBrokerTaskID: task.ID.String(),
	})
	credentials := canvasReadCredentials(t, r, signer, canvas)
	server.authService = failedCanvasReadAuthorization{Authorization: r.AuthService}
	executionPath := fmt.Sprintf("/api/v1/canvases/%s/node-executions/%s", canvas, execution)
	queries := observeCanvasReadQueries(t)
	for _, route := range []struct {
		path string
		want int
	}{
		{fmt.Sprintf("/api/v1/canvases/%s/file?path=canvas.yaml", canvas), http.StatusForbidden},
		{executionPath + "/runner-logs", http.StatusInternalServerError},
		{executionPath + "/runner-live-logs/session", http.StatusInternalServerError},
		{"/ws/" + canvas.String(), http.StatusInternalServerError},
	} {
		response := canvasReadGET(server, credentials[0].token, route.path)
		require.Equal(t, route.want, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), "private authorization failure")
		require.Empty(t, *queries)
	}
}

type failedCanvasReadAuthorization struct{ authorization.Authorization }

func (failedCanvasReadAuthorization) CheckOrganizationPermission(context.Context, string, string, string, string) (bool, error) {
	return true, errors.New("private authorization failure")
}

func TestCanvasDataRoutesRequireReadPermissionAndScope(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, signer := mustRunnerLiveLogServer(t, r)
	server.RegisterWebSocketRoutes()
	server.WebsocketHub().Run()
	httpServer := httptest.NewServer(server.Router)
	defer httpServer.Close()

	task := createSessionRunnerTask(t, r)
	canvasID, executionID := createCanvasWithComponentExecution(
		t, r, runneraction.ComponentName, "runner",
		map[string]any{runneraction.ExecutionMetadataBrokerTaskID: task.ID.String()},
	)
	otherCanvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	readKey := func(name, allowedCanvas string, grantRole bool) (*models.User, string) {
		key, err := models.CreateAPIKey(database.DB(t.Context()), r.Organization.ID, name, nil, r.User, nil, []string{allowedCanvas})
		require.NoError(t, err)
		token, err := crypto.Base64String(32)
		require.NoError(t, err)
		require.NoError(t, key.UpdateTokenHash(database.DB(t.Context()), crypto.HashToken(token)))
		if grantRole {
			require.NoError(t, r.AuthService.AssignRole(key.ID.String(), models.RoleOrgAdmin, r.Organization.ID.String(), models.DomainTypeOrganization))
		}
		return key, token
	}
	scopedToken := func(subject, action, allowedCanvas string) string {
		token, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: subject,
			OrgID:   r.Organization.ID.String(),
			Purpose: "canvas-read-test",
			Scopes: jwt.ScopesFromPermissions([]jwt.Permission{
				{ResourceType: "canvases", Action: action, Resources: []string{allowedCanvas}},
			}),
		}, time.Hour)
		require.NoError(t, err)
		return token
	}
	_, matchingKey := readKey("matching key", strings.ToUpper(canvasID.String()), true)
	otherKey, nonmatchingKey := readKey("other canvas key", otherCanvas.ID.String(), true)
	_, noRoleKey := readKey("key without canvas read", canvasID.String(), false)

	executionPath := fmt.Sprintf("/api/v1/canvases/%s/node-executions/%s", canvasID, executionID)
	for _, test := range []struct {
		name    string
		token   string
		allowed bool
	}{
		{name: "API key for this canvas", token: matchingKey, allowed: true},
		{name: "API key for another canvas", token: nonmatchingKey},
		{name: "API key without RBAC permission", token: noRoleKey},
		{name: "token with canvas read scope", token: scopedToken(r.User.String(), "read", canvasID.String()), allowed: true},
		{name: "token without read scope", token: scopedToken(r.User.String(), "update", canvasID.String())},
		{name: "token for another canvas", token: scopedToken(r.User.String(), "read", otherCanvas.ID.String())},
		{name: "token whose API key excludes this canvas", token: scopedToken(otherKey.ID.String(), "read", canvasID.String())},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Run("canvas WebSocket", func(t *testing.T) {
				url := "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws/" + canvasID.String()
				conn, response, err := websocket.DefaultDialer.Dial(url, http.Header{"Authorization": {"Bearer " + test.token}})
				if conn != nil {
					defer conn.Close()
				}
				if response != nil {
					defer response.Body.Close()
				}
				if test.allowed {
					require.NoError(t, err)
					require.Equal(t, http.StatusSwitchingProtocols, response.StatusCode)
					return
				}
				require.ErrorIs(t, err, websocket.ErrBadHandshake)
				require.NotNil(t, response)
				require.Equal(t, http.StatusForbidden, response.StatusCode)
			})
			for _, route := range []struct {
				name, path string
				success    int
			}{
				{"file", "/api/v1/canvases/" + canvasID.String() + "/file?path=canvas.yaml", http.StatusOK},
				{"runner log session", executionPath + "/runner-live-logs/session", http.StatusOK},
				{"runner logs", executionPath + "/runner-logs", http.StatusNoContent},
			} {
				t.Run(route.name, func(t *testing.T) {
					req := httptest.NewRequest(http.MethodGet, route.path, nil)
					req.Header.Set("Authorization", "Bearer "+test.token)
					rec := httptest.NewRecorder()
					server.Router.ServeHTTP(rec, req)
					want := http.StatusForbidden
					if test.allowed {
						want = route.success
					}
					require.Equal(t, want, rec.Code, rec.Body.String())
				})
			}
		})
	}
}

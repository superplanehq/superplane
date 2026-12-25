package public

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/encoding/protojson"
	"gorm.io/datatypes"
)

func TestDescribeWorkspaceRunByID(t *testing.T) {
	r := support.Setup(t)
	server, account, ownerCookie := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	db := database.DB(t.Context())
	orgID := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureFactories))
	workspace, err := models.CreateFactory(db, orgID, "Run owner", "", "OWNER")
	require.NoError(t, err)
	current, err := models.CreateFactory(db, orgID, "Current workspace", "", "OTHER")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, orgID, r.User, []models.CanvasNode{{NodeID: "start", Type: models.NodeTypeTrigger}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", current.ID).Error)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "start", "default", nil)
	order, err := workspace.CreateWorkOrder(db, "Historical task", "", &r.User, nil, &event.RunID)
	require.NoError(t, err)

	get := func(id, organizationID uuid.UUID, cookie, token string) *httptest.ResponseRecorder {
		return execRequest(server, requestParams{
			method: http.MethodGet, path: "/api/v1/runs/" + id.String(), authCookie: cookie, authToken: token,
			headers: map[string]string{"x-organization-id": organizationID.String()},
		})
	}
	scopedToken := func(scope string) string {
		token, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: r.User.String(), OrgID: orgID.String(), Purpose: "run-lookup-test", Scopes: []string{scope},
		}, time.Hour)
		require.NoError(t, err)
		return token
	}

	read := func(response *httptest.ResponseRecorder) *pb.DescribeFactoryStageRunResponse {
		t.Helper()
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var detail pb.DescribeFactoryStageRunResponse
		require.NoError(t, protojson.Unmarshal(response.Body.Bytes(), &detail))
		require.Equal(t, event.RunID.String(), detail.GetRun().GetRun().GetId())
		return &detail
	}
	legacy := read(get(event.RunID, orgID, ownerCookie, ""))
	require.Equal(t, current.ID.String(), legacy.GetTrace().GetWorkspaceId())

	snapshot := datatypes.NewJSONType(models.FactoryRunContext{FactoryID: workspace.ID.String()})
	require.NoError(t, db.Model(&models.CanvasRun{}).Where("id = ?", event.RunID).Update("factory_context", snapshot).Error)
	historical := read(get(event.RunID, orgID, ownerCookie, ""))
	require.Equal(t, workspace.ID.String(), historical.GetTrace().GetWorkspaceId())
	require.Equal(t, []string{order.ID.String()}, historical.GetTrace().GetTaskIds())

	narrow := read(get(event.RunID, orgID, "", scopedToken("canvases:read")))
	require.Empty(t, narrow.GetTrace().GetTaskIds())
	for _, scope := range []string{"work_orders:read", "canvases:read:" + canvas.ID.String()} {
		response := get(event.RunID, orgID, "", scopedToken(scope))
		require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
		require.NotContains(t, response.Body.String(), workspace.ID.String())
	}

	other := support.CreateOrganization(t, r, r.User)
	require.NoError(t, models.EnableExperimentalFeature(other.ID, features.FeatureFactories))
	member, err := models.CreateUser(other.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), models.RoleOrgAdmin, other.ID.String(), models.DomainTypeOrganization))
	response := get(event.RunID, other.ID, ownerCookie, "")
	missing := get(uuid.New(), other.ID, ownerCookie, "")
	require.Equal(t, http.StatusNotFound, response.Code, response.Body.String())
	require.JSONEq(t, missing.Body.String(), response.Body.String())
	require.Contains(t, response.Body.String(), "resource not found")
}

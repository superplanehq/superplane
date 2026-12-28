package public

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	canvaspb "github.com/superplanehq/superplane/pkg/protos/canvases"
	factorypb "github.com/superplanehq/superplane/pkg/protos/factories"
	userspb "github.com/superplanehq/superplane/pkg/protos/users"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

func TestLineModelCatalogRequiresTaskReadForOrderReference(t *testing.T) {
	r := support.Setup(t)
	server, _, _ := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	db := database.DB(t.Context())
	orgID := r.Organization.ID.String()
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	workspace, err := models.CreateFactory(db, r.Organization.ID, "Model catalog", "", "MODEL")
	require.NoError(t, err)
	_, err = workspace.CreateLine(db, "Build", nil)
	require.NoError(t, err)
	path := fmt.Sprintf("/api/v1/factories/%s/line-runner-models", workspace.ID)
	orderQuery := "?orderId=" + uuid.NewString()
	for _, tc := range []struct {
		name, query string
		scopes      []string
		want        int
	}{
		{"workspace catalog", "", []string{"factories:read"}, http.StatusOK},
		{"order lookup denied", orderQuery, []string{"factories:read"}, http.StatusForbidden},
		{"order lookup permitted", orderQuery, []string{"factories:read", "work_orders:read"}, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
				Subject: r.User.String(), OrgID: orgID, Purpose: "line-catalog-test", Scopes: tc.scopes,
			}, time.Hour)
			require.NoError(t, err)
			response := execRequest(server, requestParams{
				method: http.MethodGet, path: path + tc.query, authToken: token, headers: map[string]string{"x-organization-id": orgID},
			})
			require.Equal(t, tc.want, response.Code, response.Body.String())
		})
	}
}

func TestPlanningDraftVisibilityAndDispatchPermissions(t *testing.T) {
	r := support.Setup(t)
	server, _, _ := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	db := database.DB(t.Context())
	orgID := r.Organization.ID.String()
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	workspace, err := models.CreateFactory(db, r.Organization.ID, "Planning drafts", "", "PLAN")
	require.NoError(t, err)
	draft, err := workspace.CreateWorkOrder(db, "Review plan", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	app, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, workspace.ID, "Build", "start")
	line, err := workspace.CreateLine(db, "Delivery", []models.FactoryLineStep{
		{Type: models.FactoryLineStepTypeRunApp, AppID: app.ID, Entrypoint: entrypoint},
	})
	require.NoError(t, err)

	tokenFor := func(scope string) string {
		t.Helper()
		token, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: r.User.String(), OrgID: orgID, Purpose: "planning-draft-test", Scopes: []string{scope},
		}, time.Hour)
		require.NoError(t, err)
		return token
	}
	readToken := tokenFor("work_orders:read")
	updateToken := tokenFor("work_orders:update")
	orders := fmt.Sprintf("/api/v1/factories/%s/orders", workspace.ID)
	task := orders + "/" + workspace.WorkOrderKey(draft.Number)
	listDrafts := orders + "?states=STATE_DRAFT&assigneeId=" + r.User.String()
	request := func(method, path, token string, want int) []byte {
		t.Helper()
		params := requestParams{
			method: method, path: path, authToken: token, headers: map[string]string{"x-organization-id": orgID},
		}
		if method == http.MethodPatch {
			params.body = []byte("{}")
			params.contentType = "application/json"
		}
		response := execRequest(server, params)
		require.Equal(t, want, response.Code, response.Body.String())
		return response.Body.Bytes()
	}

	request(http.MethodPatch, task+"/dispatch", readToken, http.StatusNotFound)
	request(http.MethodGet, task+"/conversation", updateToken, http.StatusNotFound)
	request(http.MethodGet, task+"/conversation", readToken, http.StatusOK)
	var drafts factorypb.ListWorkOrdersResponse
	require.NoError(t, protojson.Unmarshal(request(http.MethodGet, listDrafts, readToken, http.StatusOK), &drafts))
	require.Len(t, drafts.GetOrders(), 1)
	require.Equal(t, draft.ID.String(), drafts.GetOrders()[0].GetId())
	require.Equal(t, factorypb.WorkOrder_STATE_DRAFT, drafts.GetOrders()[0].GetState())

	var started factorypb.DispatchWorkOrderResponse
	require.NoError(t, protojson.Unmarshal(request(http.MethodPatch, task+"/dispatch", updateToken, http.StatusOK), &started))
	require.Equal(t, factorypb.WorkOrder_STATE_OPEN, started.GetOrder().GetState())
	require.Len(t, started.GetOrder().GetLineDispatches(), 1)
	require.Equal(t, line.ID.String(), started.GetOrder().GetLineDispatches()[0].GetLine().GetId())

	require.NoError(t, protojson.Unmarshal(request(http.MethodGet, listDrafts, readToken, http.StatusOK), &drafts))
	require.Empty(t, drafts.GetOrders())
}

func TestWorkOrderArtifactReadRequiresAgentContentPermission(t *testing.T) {
	r := support.Setup(t)
	server, _, ownerCookie := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	db := database.DB(t.Context())
	orgID := r.Organization.ID.String()
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
	factory, err := models.CreateFactory(db, r.Organization.ID, "Read plans", "", "PLANS")
	require.NoError(t, err)
	order, err := factory.CreateWorkOrder(db, "Plan target", "", &r.User, nil, nil)
	require.NoError(t, err)
	// Model a verified agent plan at the read boundary. Keep a human artifact
	// visible to show that artifact listing itself does not require the grant.
	key := models.PlanningSpecArtifactKey + ":" + order.ID.String()
	require.NoError(t, order.StorePlanningSpec(db, "# Agent plan", r.User))
	plan, err := order.FindArtifactByKey(db, key)
	require.NoError(t, err)
	require.NoError(t, db.Model(plan).Updates(map[string]any{"created_by_id": nil, "plan_publication_verified": true}).Error)
	_, err = order.CreateArtifact(db, models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeMarkdown, CreatedBy: &r.User,
		Data: map[string]any{"title": "Notes", "body": "Human notes"},
	})
	require.NoError(t, err)
	_, err = order.CreateArtifact(db, models.FactoryWorkOrderArtifactParams{
		Type: models.FactoryWorkOrderArtifactTypeLink, Key: "agent-link",
		Data: map[string]any{"title": "Agent preview", "url": "https://preview.example.net?token=fixture-query-value"},
	})
	require.NoError(t, err)
	linkArtifact, err := order.FindArtifactByKey(db, "agent-link")
	require.NoError(t, err)
	require.NotContains(t, string(linkArtifact.Data), "fixture-query-value")
	narrowToken, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
		Subject: r.User.String(), OrgID: orgID, Purpose: "artifact-read-test", Scopes: []string{"work_orders:read"},
	}, time.Hour)
	require.NoError(t, err)
	path := fmt.Sprintf("/api/v1/factories/%s/orders/%s/artifacts", factory.ID, order.ID)
	for _, tc := range []struct{ cookie, token, wantPlan, wantLink string }{
		{cookie: ownerCookie, wantPlan: "# Agent plan", wantLink: "https://preview.example.net?token=[REDACTED]"}, {token: narrowToken},
	} {
		resp := execRequest(server, requestParams{method: http.MethodGet, path: path, authCookie: tc.cookie, authToken: tc.token, headers: map[string]string{"x-organization-id": orgID}})
		require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
		var listed factorypb.ListWorkOrderArtifactsResponse
		require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), &listed))
		bodies := map[string]string{}
		var link string
		for _, artifact := range listed.GetArtifacts() {
			fields := artifact.GetData().GetFields()
			if artifact.GetType() == factorypb.WorkOrderArtifact_TYPE_LINK {
				link = fields["url"].GetStringValue()
				continue
			}
			bodies[fields["title"].GetStringValue()] = fields["body"].GetStringValue()
		}
		require.Equal(t, map[string]string{"plan.md": tc.wantPlan, "Notes": "Human notes"}, bodies)
		require.Equal(t, tc.wantLink, link)
		events := execRequest(server, requestParams{method: http.MethodGet, path: fmt.Sprintf("/api/v1/factories/%s/orders/%s/events", factory.ID, order.ID), authCookie: tc.cookie, authToken: tc.token, headers: map[string]string{"x-organization-id": orgID}})
		require.Equal(t, http.StatusOK, events.Code, events.Body.String())
		require.NotContains(t, events.Body.String(), "fixture-query-value")
		if tc.wantLink == "" {
			require.NotContains(t, events.Body.String(), "https://preview.example.net")
		} else {
			require.Contains(t, events.Body.String(), tc.wantLink)
		}
	}
}

func TestGatewayAuthorizesOptionalReadFields(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, _, ownerCookie := setupTestServer(r, t)
	server.InitRouter()
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())
	db := database.DB(t.Context())
	orgID := r.Organization.ID.String()
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureFactories))

	factory, err := models.CreateFactory(db, r.Organization.ID, "Read fields", "", "READ")
	require.NoError(t, err)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{NodeID: "start", Type: models.NodeTypeTrigger}}, nil)
	require.NoError(t, db.Model(canvas).Update("factory_id", factory.ID).Error)
	event := support.EmitCanvasEventForNode(t, canvas.ID, "start", "default", nil)
	var run *models.CanvasRun
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		var err error
		run, err = models.FindOrCreateCanvasRunForRootEventInTransaction(tx, event)
		return err
	}))
	order, err := factory.CreateWorkOrder(db, "Task linked to run", "", &r.User, nil, &run.ID)
	require.NoError(t, err)

	require.NoError(t, r.AuthService.CreateCustomRole(orgID, &authorization.RoleDefinition{
		Name: "read-base-records", DomainType: models.DomainTypeOrganization,
		Permissions: []*authorization.Permission{
			{Resource: "canvases", Action: "read"},
			{Resource: "members", Action: "read"},
		},
	}))
	account, err := models.CreateAccount("Restricted reader", "restricted-reader@example.com")
	require.NoError(t, err)
	member, err := models.CreateUser(r.Organization.ID, account.ID, account.Email, account.Name)
	require.NoError(t, err)
	require.NoError(t, r.AuthService.AssignRole(member.ID.String(), "read-base-records", orgID, models.DomainTypeOrganization))
	memberCookie, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), time.Now(), time.Hour)
	require.NoError(t, err)

	key, err := models.CreateAPIKey(db, r.Organization.ID, "Canvas reader", nil, r.User, nil, []string{canvas.ID.String()})
	require.NoError(t, err)
	keyToken, err := crypto.Base64String(32)
	require.NoError(t, err)
	require.NoError(t, key.UpdateTokenHash(db, crypto.HashToken(keyToken)))
	require.NoError(t, r.AuthService.AssignRole(key.ID.String(), models.RoleOrgOperator, orgID, models.DomainTypeOrganization))

	canvasScope := "canvases:read:" + canvas.ID.String()
	scopedToken := func(subject string, scopes ...string) string {
		token, err := server.jwt.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: subject, OrgID: orgID, Purpose: "optional-read-fields-test", Scopes: scopes,
		}, time.Hour)
		require.NoError(t, err)
		return token
	}

	baseRunPath := "/api/v1/canvases/" + canvas.ID.String() + "/runs"
	for _, test := range []struct {
		name, cookie, token string
		wantTask, wantRoles bool
		canvasOnly          bool
		factoriesDisabled   bool
	}{
		{name: "authorized owner", cookie: ownerCookie, wantTask: true, wantRoles: true},
		{name: "role grants only base reads", cookie: memberCookie},
		{name: "token grants only base reads", token: scopedToken(r.User.String(), canvasScope, "members:read")},
		{name: "token grants optional reads", token: scopedToken(r.User.String(), canvasScope, "members:read", "work_orders:read", "roles:read"), wantTask: true, wantRoles: true},
		{name: "canvas-restricted API key", token: keyToken, canvasOnly: true},
		{name: "scoped token cannot expand an underlying key's scope", token: scopedToken(key.ID.String(), canvasScope, "work_orders:read"), canvasOnly: true},
		{name: "factories feature disabled", cookie: ownerCookie, wantRoles: true, factoriesDisabled: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.factoriesDisabled {
				require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureFactories))
			}
			get := func(path string, message proto.Message) {
				t.Helper()
				resp := execRequest(server, requestParams{
					method: http.MethodGet, path: path, authCookie: test.cookie, authToken: test.token,
					headers: map[string]string{"x-organization-id": orgID},
				})
				require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
				require.NoError(t, protojson.Unmarshal(resp.Body.Bytes(), message))
			}
			checkRun := func(result *canvaspb.CanvasRun) {
				t.Helper()
				require.Equal(t, run.ID.String(), result.GetId())
				if test.wantTask {
					require.Equal(t, order.ID.String(), result.GetTask().GetId())
					return
				}
				require.Nil(t, result.GetTask())
			}

			list := canvaspb.ListRunsResponse{}
			get(baseRunPath+"?includeTask=true", &list)
			require.Len(t, list.GetRuns(), 1)
			checkRun(list.GetRuns()[0])

			detail := canvaspb.DescribeRunResponse{}
			get(baseRunPath+"/"+run.ID.String()+"?include_task=true", &detail)
			checkRun(detail.GetRun())

			if test.canvasOnly {
				return
			}
			users := userspb.ListUsersResponse{}
			get("/api/v1/users?include_roles=true", &users)
			require.NotEmpty(t, users.GetUsers())
			for _, user := range users.GetUsers() {
				if !test.wantRoles {
					require.Empty(t, user.GetStatus().GetRoles())
				}
				if user.GetMetadata().GetId() == r.User.String() {
					require.Equal(t, test.wantRoles, len(user.GetStatus().GetRoles()) > 0)
					return
				}
			}
			t.Fatal("user list omitted the organization owner")
		})
	}
}

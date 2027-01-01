package public

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	_ "github.com/superplanehq/superplane/pkg/integrations/grafana"
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	canvaspb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/yaml"
	"github.com/superplanehq/superplane/test/support"
	"gorm.io/datatypes"
)

func downloadFile(
	t *testing.T,
	server *Server,
	signer *jwt.Signer,
	organizationID uuid.UUID,
	account *models.Account,
	canvasID string,
	path string,
) *httptest.ResponseRecorder {
	t.Helper()

	url := fmt.Sprintf("/api/v1/canvases/%s/file", canvasID)
	if path != "" {
		url += "?path=" + path
	}

	req := httptest.NewRequest(http.MethodGet, url, nil)
	if account != nil {
		req.Header.Set("x-organization-id", organizationID.String())
		token, err := authentication.GenerateAccountToken(signer, account, time.Now(), time.Hour)
		require.NoError(t, err)
		req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
	}

	rec := httptest.NewRecorder()
	server.Router.ServeHTTP(rec, req)
	return rec
}

func Test__RepositoryFileDownload(t *testing.T) {
	r := support.Setup(t)
	signer := jwt.NewSigner("test")
	server, err := NewServer(
		r.Encryptor,
		r.Registry,
		signer,
		support.NewOIDCProvider(),
		"",
		"http://localhost",
		"http://localhost",
		"test",
		"/app/templates",
		r.AuthService, false,
		nil,
	)

	require.NoError(t, err)
	registerTestGRPCGateway(t, server, r.AuthService, r.Registry, r.Encryptor, support.NewOIDCProvider())

	authenticated := r.Account

	t.Run("missing path -> bad request", func(t *testing.T) {
		canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{}, []models.Edge{})
		response := downloadFile(t, server, signer, r.Organization.ID, authenticated, canvas.ID.String(), "")
		assert.Equal(t, http.StatusBadRequest, response.Code)
		assert.Contains(t, response.Body.String(), "path is required")
	})

	t.Run("invalid canvas id -> bad request", func(t *testing.T) {
		response := downloadFile(t, server, signer, r.Organization.ID, authenticated, "invalid-id", "canvas.yaml")
		assert.Equal(t, http.StatusBadRequest, response.Code)
		assert.Contains(t, response.Body.String(), "Invalid canvas_id")
	})

	t.Run("unauthenticated -> unauthorized", func(t *testing.T) {
		canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{}, []models.Edge{})
		response := downloadFile(t, server, signer, r.Organization.ID, nil, canvas.ID.String(), "canvas.yaml")
		assert.Equal(t, http.StatusUnauthorized, response.Code)
	})

	t.Run("user without canvas access -> forbidden", func(t *testing.T) {
		canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{}, []models.Edge{})

		restrictedAccount, err := models.CreateAccount("restricted@example.com", "Restricted User")
		require.NoError(t, err)
		_, err = models.CreateUser(r.Organization.ID, restrictedAccount.ID, restrictedAccount.Email, restrictedAccount.Name)
		require.NoError(t, err)

		response := downloadFile(t, server, signer, r.Organization.ID, restrictedAccount, canvas.ID.String(), "canvas.yaml")
		assert.Equal(t, http.StatusForbidden, response.Code)
		assert.Contains(t, response.Body.String(), "Unauthorized")
	})

	t.Run("canvas not found -> not found", func(t *testing.T) {
		invalidID := uuid.NewString()
		response := downloadFile(t, server, signer, r.Organization.ID, authenticated, invalidID, "canvas.yaml")
		assert.Equal(t, http.StatusNotFound, response.Code)
		assert.Contains(t, response.Body.String(), "Canvas not found")
	})

	t.Run("non-spec path -> not found", func(t *testing.T) {
		canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{}, []models.Edge{})

		response := downloadFile(t, server, signer, r.Organization.ID, authenticated, canvas.ID.String(), "README.md")
		assert.Equal(t, http.StatusNotFound, response.Code)
		assert.Contains(t, response.Body.String(), "File not found")
	})

	t.Run("canvas.yaml -> generated spec", func(t *testing.T) {
		canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{}, []models.Edge{})

		response := downloadFile(t, server, signer, r.Organization.ID, authenticated, canvas.ID.String(), "canvas.yaml")
		assert.Equal(t, http.StatusOK, response.Code)
		assert.Contains(t, response.Body.String(), "kind: Canvas")
	})

	t.Run("Operator can read a canvas without its saved password", func(t *testing.T) {
		const password = "dummy-grafana-password"
		canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
			NodeID: "grafana", Name: "Synthetic check", Type: models.NodeTypeComponent,
			Ref: datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "grafana.createHttpSyntheticCheck"}}),
			Configuration: datatypes.NewJSONType(map[string]any{"request": map[string]any{
				"basicAuth": map[string]any{"username": "visible-user", "password": password},
			}}),
		}}, nil)
		credential := canvasReadCredentials(t, r, signer, canvas.ID)[0]
		base := "/api/v1/canvases/" + canvas.ID.String()
		event := support.EmitCanvasEventForNode(t, canvas.ID, "grafana", "default", nil)
		execution := support.CreateCanvasNodeExecution(t, canvas.ID, "grafana", event.ID, event.ID)
		db := database.DB(t.Context())
		version, err := models.FindLiveCanvasVersionInTransaction(db, canvas.ID)
		require.NoError(t, err)
		require.NoError(t, db.Model(execution).Updates(map[string]any{
			"configuration": datatypes.NewJSONType(version.Nodes[0].Configuration), "result_message": "invalid password: " + password,
		}).Error)
		for _, suffix := range []string{"", "/versions/" + canvas.LiveVersionID.String(), "/file?path=canvas.yaml", "/file?path=canvas.yaml&stage=true", "/nodes/grafana/executions"} {
			response := canvasReadGET(server, credential.token, base+suffix)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.NotContains(t, response.Body.String(), password)
			assert.Contains(t, response.Body.String(), "visible-user")
		}
		history := canvasReadGET(server, credential.token, base+"/versions")
		require.Equal(t, http.StatusOK, history.Code, history.Body.String())
		assert.NotContains(t, history.Body.String(), password)

		raw, err := yaml.VersionToCanvasYAML(canvas.Name, canvas.Description, version)
		require.NoError(t, err)
		_, err = models.UpsertStagedFile(db, canvas.ID, r.User, version.ID, canvas.OrganizationID, "canvas.yaml", raw)
		require.NoError(t, err)
		staged := downloadFile(t, server, signer, r.Organization.ID, authenticated, canvas.ID.String(), "canvas.yaml&stage=true")
		require.Equal(t, http.StatusOK, staged.Code, staged.Body.String())
		assert.NotEmpty(t, staged.Header().Get("X-Canvas-Draft-Revision"))
		assert.NotContains(t, staged.Body.String(), password)
		assert.Contains(t, staged.Body.String(), "visible-user")
		_, err = yaml.CanvasFromYAML(staged.Body.Bytes())
		require.NoError(t, err)
	})

	t.Run("flat Grafana credentials stay protected in an incomplete draft and history", func(t *testing.T) {
		const token = "dummy-flat-token"
		const password = "dummy-flat-password"
		config := map[string]any{"syntheticCheck": "test-check", "bearerToken": token,
			"basicAuth": map[string]any{"username": "dummy-user", "password": password}}
		canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, []models.CanvasNode{{
			NodeID: "grafana", Name: "Synthetic check", Type: models.NodeTypeComponent,
			Ref:           datatypes.NewJSONType(models.NodeRef{Component: &models.ComponentRef{Name: "grafana.updateHttpSyntheticCheck"}}),
			Configuration: datatypes.NewJSONType(config),
		}}, nil)
		readToken, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
			Subject: r.User.String(), OrgID: r.Organization.ID.String(), Purpose: "canvas-read-test",
			Scopes: []string{"canvases:read:" + canvas.ID.String()},
		}, time.Hour)
		require.NoError(t, err)
		event := support.EmitCanvasEventForNode(t, canvas.ID, "grafana", "default", nil)
		execution := support.CreateCanvasNodeExecution(t, canvas.ID, "grafana", event.ID, event.ID)
		db := database.DB(t.Context())
		require.NoError(t, db.Model(execution).Update("configuration", datatypes.NewJSONType(config)).Error)
		base := "/api/v1/canvases/" + canvas.ID.String()
		for _, suffix := range []string{"", "/file?path=canvas.yaml", "/nodes/grafana/executions"} {
			response := canvasReadGET(server, readToken, base+suffix)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.NotContains(t, response.Body.String(), token)
			assert.NotContains(t, response.Body.String(), password)
			assert.Contains(t, response.Body.String(), "test-check")
		}
		draft := yaml.Canvas{APIVersion: yaml.APIVersion, Kind: yaml.KindCanvas, Spec: &yaml.CanvasSpec{Nodes: []yaml.Node{{
			ID: "grafana", Name: "Synthetic check", Type: yaml.NodeTypeAction, Component: "grafana.updateHttpSyntheticCheck", Configuration: config,
		}}}}
		raw, err := draft.ToYAML()
		require.NoError(t, err)
		ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
		_, err = canvases.StageCanvasFiles(ctx, db, canvas, []*canvaspb.CanvasRepositoryFileOperation{{Path: "canvas.yaml", Content: []byte(raw)}}, canvases.StagingOptions{Registry: r.Registry})
		require.NoError(t, err)
		staged := downloadFile(t, server, signer, r.Organization.ID, authenticated, canvas.ID.String(), "canvas.yaml&stage=true")
		require.Equal(t, http.StatusOK, staged.Code, staged.Body.String())
		assert.NotContains(t, staged.Body.String(), token)
		assert.NotContains(t, staged.Body.String(), password)
		protected, err := yaml.CanvasDraftFromYAML(staged.Body.Bytes())
		require.NoError(t, err)
		protected.Spec.Nodes[0].Name = "Renamed"
		edit, err := protected.ToYAML()
		require.NoError(t, err)
		_, err = canvases.StageCanvasFiles(ctx, db, canvas, []*canvaspb.CanvasRepositoryFileOperation{{Path: "canvas.yaml", Content: []byte(edit)}}, canvases.StagingOptions{Registry: r.Registry})
		require.NoError(t, err)
		stored, err := models.FindStagedFileForUser(db, canvas.ID, r.User, "canvas.yaml")
		require.NoError(t, err)
		assert.Contains(t, stored.Content, token)
		assert.Contains(t, stored.Content, password)
		assert.Contains(t, stored.Content, "Renamed")

		_, err = models.UpsertStagedFile(db, canvas.ID, r.User, stored.BaseVersionID, canvas.OrganizationID, "canvas.yaml", "spec: ["+token)
		require.NoError(t, err)
		invalid := downloadFile(t, server, signer, r.Organization.ID, authenticated, canvas.ID.String(), "canvas.yaml&stage=true")
		assert.Equal(t, http.StatusInternalServerError, invalid.Code)
		assert.NotContains(t, invalid.Body.String(), token)
	})
}

func TestRepositoryFileDownloadCanvasScopes(t *testing.T) {
	r := support.Setup(t)
	defer r.Close()
	server, signer := mustRunnerLiveLogServer(t, r)
	canvasA, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	canvasB, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	credentials := canvasReadCredentials(t, r, signer, canvasA.ID)
	// The gateway already enforces the persisted API-key restriction.
	for _, item := range []struct {
		id     uuid.UUID
		status int
	}{{canvasA.ID, http.StatusOK}, {canvasB.ID, http.StatusNotFound}} {
		response := canvasReadGET(server, credentials[0].token, "/api/v1/canvases/"+item.id.String())
		require.Equal(t, item.status, response.Code, response.Body.String())
	}
	for _, credential := range credentials {
		t.Run(credential.name, func(t *testing.T) {
			queries := observeCanvasReadQueries(t)
			for _, item := range []struct {
				canvas  *models.Canvas
				allowed bool
			}{{canvasA, credential.allowedA}, {canvasB, credential.allowedB}} {
				for _, suffix := range []string{"", "&stage=true", "&version_id=" + item.canvas.LiveVersionID.String()} {
					*queries = nil
					response := canvasReadGET(server, credential.token, "/api/v1/canvases/"+item.canvas.ID.String()+"/file?path=canvas.yaml"+suffix)
					if !item.allowed {
						require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
						require.Empty(t, *queries, "denial must precede content reads")
						continue
					}
					require.Equal(t, http.StatusOK, response.Code, response.Body.String())
					require.Contains(t, response.Body.String(), "kind: Canvas")
					require.NotEmpty(t, *queries)
				}
			}
		})
	}
	foreignOrg := support.CreateOrganization(t, r, r.User)
	foreignCanvas, _ := support.CreateCanvas(t, foreignOrg.ID, r.User, nil, nil)
	response := canvasReadGET(server, credentials[len(credentials)-1].token, "/api/v1/canvases/"+foreignCanvas.ID.String()+"/file?path=canvas.yaml")
	require.Equal(t, http.StatusNotFound, response.Code)
}

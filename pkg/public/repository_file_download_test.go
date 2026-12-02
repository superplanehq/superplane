package public

import (
	"bytes"
	"encoding/json"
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
	"github.com/superplanehq/superplane/pkg/jwt"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func downloadFile(
	t *testing.T,
	server *Server,
	signer *jwt.Signer,
	organizationID uuid.UUID,
	accountID *uuid.UUID,
	canvasID string,
	path string,
) *httptest.ResponseRecorder {
	t.Helper()

	url := fmt.Sprintf("/api/v1/canvases/%s/file", canvasID)
	if path != "" {
		url += "?path=" + path
	}

	req := httptest.NewRequest(http.MethodGet, url, nil)
	if accountID != nil {
		req.Header.Set("x-organization-id", organizationID.String())
		token, err := authentication.GenerateAccountToken(signer, accountID.String(), time.Now(), time.Hour)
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

	authenticated := &r.Account.ID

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

		response := downloadFile(t, server, signer, r.Organization.ID, &restrictedAccount.ID, canvas.ID.String(), "canvas.yaml")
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

	t.Run("authenticated credential restrictions", func(t *testing.T) {
		canvasA, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
		canvasB, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
		require.NotEqual(t, canvasA.Name, canvasB.Name)
		for _, canvas := range []*models.Canvas{canvasA, canvasB} {
			db := database.DB(t.Context())
			version, err := models.FindCanvasVersionInTransaction(db, canvas.ID, *canvas.LiveVersionID)
			require.NoError(t, err)
			_, err = models.UpdateCanvasVersionConsoleInTransaction(db, version,
				[]models.ConsolePanel{{ID: "marker", Type: "text", Content: map[string]any{"text": canvas.Name}}}, nil)
			require.NoError(t, err)
		}
		adminToken, err := authentication.GenerateAccountToken(signer, r.Account.ID.String(), time.Now(), time.Hour)
		require.NoError(t, err)

		issueKey := func(canvasIDs []string) (string, string) {
			body, err := json.Marshal(map[string]any{
				"name": support.RandomName("download-key"), "role": models.RoleOrgOperator, "canvasIds": canvasIDs,
			})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/api-keys", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("x-organization-id", r.Organization.ID.String())
			req.AddCookie(&http.Cookie{Name: "account_token", Value: adminToken})
			rec := httptest.NewRecorder()
			server.Router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			var response struct {
				APIKey struct {
					ID string `json:"id"`
				} `json:"apiKey"`
				Token string `json:"token"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
			require.NotEmpty(t, response.APIKey.ID)
			require.NotEmpty(t, response.Token)
			return response.APIKey.ID, response.Token
		}
		request := func(url, token string, forgeScopes bool) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, url, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			if forgeScopes {
				req.Header.Set("x-Token-Scopes", `["canvases:read"]`)
			}
			rec := httptest.NewRecorder()
			server.Router.ServeHTTP(rec, req)
			return rec
		}
		keyID, restrictedToken := issueKey([]string{canvasA.ID.String()})
		_, unrestrictedToken := issueKey(nil)
		for _, scenario := range []struct {
			canvas *models.Canvas
			status int
		}{
			{canvasA, http.StatusOK}, {canvasB, http.StatusNotFound},
		} {
			rec := request("/api/v1/canvases/"+scenario.canvas.ID.String(), restrictedToken, false)
			require.Equal(t, scenario.status, rec.Code, rec.Body.String())
		}

		assertDownload := func(t *testing.T, canvas *models.Canvas, query, token string, status int, forgeScopes bool) {
			t.Helper()
			rec := request("/api/v1/canvases/"+canvas.ID.String()+"/file?"+query, token, forgeScopes)
			assert.Equal(t, status, rec.Code, rec.Body.String())
			if status == http.StatusOK {
				assert.Contains(t, rec.Body.String(), canvas.Name)
				return
			}
			assert.NotContains(t, rec.Body.String(), canvas.Name)
		}
		for _, path := range []string{"canvas.yaml", "console.yaml"} {
			for _, explicitVersion := range []bool{false, true} {
				t.Run(fmt.Sprintf("restricted_key/%s/version=%t", path, explicitVersion), func(t *testing.T) {
					queryA, queryB := "path="+path, "path="+path
					if explicitVersion {
						queryA += "&version_id=" + canvasA.LiveVersionID.String()
						queryB += "&version_id=" + canvasB.LiveVersionID.String()
					}
					assertDownload(t, canvasA, queryA, restrictedToken, http.StatusOK, false)
					assertDownload(t, canvasB, queryB, restrictedToken, http.StatusForbidden, true)
					assertDownload(t, canvasB, queryB, unrestrictedToken, http.StatusOK, false)
				})
			}
		}
		t.Run("restricted_key/staging", func(t *testing.T) {
			assertDownload(t, canvasB, "path=canvas.yaml&stage=true", restrictedToken, http.StatusForbidden, false)
		})
		t.Run("version belongs to requested canvas", func(t *testing.T) {
			assertDownload(t, canvasA, "path=canvas.yaml&version_id="+canvasB.LiveVersionID.String(), unrestrictedToken, http.StatusNotFound, false)
		})
		t.Run("canvas belongs to authenticated organization", func(t *testing.T) {
			otherOrg, err := models.CreateOrganization(support.RandomName("other-org"), "Dummy organization")
			require.NoError(t, err)
			otherCanvas, _ := support.CreateCanvas(t, otherOrg.ID, r.User, nil, nil)
			assertDownload(t, otherCanvas, "path=canvas.yaml", unrestrictedToken, http.StatusNotFound, false)
		})
		for _, scenario := range []struct {
			name, subject string
			scopes        []string
			canvas        *models.Canvas
			status        int
		}{
			{"allowed", r.User.String(), []string{"canvases:read:" + canvasA.ID.String()}, canvasA, http.StatusOK},
			{"disallowed", r.User.String(), []string{"canvases:read:" + canvasA.ID.String()}, canvasB, http.StatusForbidden},
			{"no_read", r.User.String(), []string{"canvases:update"}, canvasA, http.StatusForbidden},
			{"claims_cannot_override_key", keyID, []string{"canvases:read"}, canvasB, http.StatusForbidden},
			{"key_cannot_override_claims", keyID, []string{"canvases:read:" + canvasB.ID.String()}, canvasA, http.StatusForbidden},
			{"both_allow", keyID, []string{"canvases:read:" + canvasA.ID.String()}, canvasA, http.StatusOK},
		} {
			t.Run("signed_scopes/"+scenario.name, func(t *testing.T) {
				token, err := signer.GenerateScopedToken(jwt.ScopedTokenClaims{
					Subject: scenario.subject, OrgID: r.Organization.ID.String(), Purpose: "download", Scopes: scenario.scopes,
				}, time.Hour)
				require.NoError(t, err)
				assertDownload(t, scenario.canvas, "path=canvas.yaml", token, scenario.status, false)
			})
		}
	})
}

package public

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

func TestAccountRoutesRejectOversizedJSON(t *testing.T) {
	t.Setenv("ENABLE_PASSWORD_LOGIN", "yes")
	server, _, _ := setupTestServer(support.Setup(t), t)
	passwordHash, err := crypto.HashPassword(testCurrentPassword)
	require.NoError(t, err)

	for _, route := range []struct {
		method string
		path   string
		body   func(*models.Account) any
	}{
		{http.MethodPatch, "/account", func(_ *models.Account) any {
			return map[string]string{"name": "New name"}
		}},
		{http.MethodDelete, "/account", func(account *models.Account) any {
			return deleteAccountRequest{Email: account.Email}
		}},
		{http.MethodPost, "/account/password", func(_ *models.Account) any {
			return changePasswordRequest{CurrentPassword: testCurrentPassword, NewPassword: testNewPassword}
		}},
		{http.MethodPost, "/organizations", func(_ *models.Account) any {
			return OrganizationCreationRequest{Name: support.RandomName("new-org")}
		}},
		{http.MethodPost, "/account/onboarding", func(_ *models.Account) any {
			return initialWorkspaceRequest{AttemptID: uuid.NewString()}
		}},
	} {
		for _, framing := range []string{"declared length", "unknown length"} {
			t.Run(route.method+" "+route.path+"/"+framing, func(t *testing.T) {
				account, err := models.CreateAccount(support.RandomName("account"), uuid.NewString()+"@example.com")
				require.NoError(t, err)
				require.False(t, account.IsInstallationAdmin())
				_, err = models.CreateAccountPasswordAuth(account.ID, passwordHash)
				require.NoError(t, err)
				token, err := authentication.GenerateAccountToken(server.jwt, account.ID.String(), time.Now(), time.Hour)
				require.NoError(t, err)

				db := database.DB(t.Context())
				var workspaceCount int64
				require.NoError(t, db.Model(&models.Factory{}).Count(&workspaceCount).Error)

				// Trailing whitespace keeps the first JSON value valid, including for onboarding.
				jsonBody := string(mustMarshal(t, route.body(account)))
				body := jsonBody + strings.Repeat(" ", 16*1024+1-len(jsonBody))
				req := httptest.NewRequest(route.method, route.path, strings.NewReader(body))
				if framing == "unknown length" {
					req.ContentLength = -1
					req.TransferEncoding = []string{"chunked"}
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Sec-Fetch-Site", "same-origin")
				req.AddCookie(&http.Cookie{Name: "account_token", Value: token})
				response := httptest.NewRecorder()
				server.Router.ServeHTTP(response, req)

				assert.Equal(t, http.StatusRequestEntityTooLarge, response.Code)
				stored, err := models.FindAccountByID(account.ID.String())
				require.NoError(t, err)
				assert.Equal(t, account.Name, stored.Name)
				assert.Equal(t, account.Email, stored.Email)
				assert.Equal(t, account.PasswordChangedAt, stored.PasswordChangedAt)
				passwordAuth, err := models.FindAccountPasswordAuthByAccountIDInTransaction(db, account.ID)
				require.NoError(t, err)
				assert.Equal(t, passwordHash, passwordAuth.PasswordHash)

				organizations, err := models.ListOrganizationsCreatedByAccount(db, account.ID)
				require.NoError(t, err)
				assert.Empty(t, organizations)
				var storedWorkspaceCount int64
				require.NoError(t, db.Model(&models.Factory{}).Count(&storedWorkspaceCount).Error)
				assert.Equal(t, workspaceCount, storedWorkspaceCount)
			})
		}
	}
}

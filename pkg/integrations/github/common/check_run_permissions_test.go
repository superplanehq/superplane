package common

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
	"gorm.io/gorm"
)

func TestVerifyCheckRunPermissions(t *testing.T) {
	key := testPrivateKeyPEM(t)
	for _, legacy := range []bool{true, false} {
		for _, tc := range []struct {
			name, permissions string
			status            int
			allowed           bool
		}{
			{"accepted", `{"checks":"write","pull_requests":"read"}`, 201, true},
			{"pull request write includes read", `{"checks":"write","pull_requests":"write"}`, 201, true},
			{"permission update not accepted", `{"checks":"read","pull_requests":"write"}`, 201, false},
			{"checks absent", `{"pull_requests":"write"}`, 201, false},
			{"pull requests absent", `{"checks":"write"}`, 201, false},
			{"GitHub unavailable", `{}`, 503, false},
		} {
			t.Run(fmt.Sprintf("legacy=%t/%s", legacy, tc.name), func(t *testing.T) {
				integration := mocks.IntegrationContextForLegacySetupFlow(key)
				if !legacy {
					integration = &contexts.IntegrationContext{
						NewSetupFlow:      true,
						CurrentProperties: map[string]any{PropertyAuthMethod: AuthMethodApp, PropertyOwner: "acme", PropertyOwnerType: OwnerTypeOrganization, PropertyAppID: "12345", PropertyAppInstallationID: "67890"},
						CurrentSecrets:    map[string]core.IntegrationSecret{SecretAppPEM: {Name: SecretAppPEM, Value: key}},
					}
				}
				httpCtx := &contexts.HTTPContext{Responses: []*http.Response{mocks.GitHubResponse(tc.status, fmt.Sprintf(`{"token":"test-token","expires_at":%q,"permissions":%s}`, time.Now().Add(time.Hour).Format(time.RFC3339), tc.permissions))}}
				err := VerifyCheckRunPermissions(t.Context(), integration, httpCtx)
				if tc.allowed {
					require.NoError(t, err)
				} else if tc.status == 201 {
					require.ErrorIs(t, err, ErrCheckRunPermissions)
				} else {
					require.Error(t, err)
					require.NotErrorIs(t, err, ErrCheckRunPermissions)
				}
				require.Len(t, httpCtx.Requests, 1, "verification must not publish a check")
				require.Equal(t, "/app/installations/67890/access_tokens", httpCtx.Requests[0].URL.Path)
			})
		}
	}
	t.Run("personal token cannot verify app permissions", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{}
		require.ErrorIs(t, VerifyCheckRunPermissions(t.Context(), mocks.IntegrationContextForNewSetupFlow(), httpCtx), ErrCheckRunAppRequired)
		require.Empty(t, httpCtx.Requests)
	})
}

type permissionHTTPContext struct {
	*contexts.HTTPContext
	tx *gorm.DB
}

func (h permissionHTTPContext) DB() *gorm.DB { return h.tx }

func TestVerifyCheckRunPermissionsDuringWorkspaceCreation(t *testing.T) {
	t.Setenv(EnvGitHubAppID, "123")
	t.Setenv(EnvGitHubAppSlug, "workspace-test")
	t.Setenv(EnvGitHubAppPrivateKey, string(testPrivateKeyPEM(t)))
	t.Setenv(EnvGitHubAppWebhookSecret, "test-secret")
	tx := database.DB(t.Context()).Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	name := "checks-" + uuid.NewString()
	org := models.Organization{ID: uuid.New(), Name: name, Slug: name}
	require.NoError(t, tx.Create(&org).Error)
	require.NoError(t, models.UpsertVCSProviderInstallation(tx, &models.VCSProviderInstallation{Provider: models.ProviderGitHub, InstallationID: 501, AccountLogin: "acme"}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(tx, models.ProviderGitHub, 501, []models.VCSProviderRepository{{RepositoryID: 601, FullName: "acme/api"}}))
	app, err := models.FindOrCreateVCSProviderBinding(tx, org.ID, models.ProviderGitHub, 501, "acme")
	require.NoError(t, err)
	require.NoError(t, models.GrantVCSProviderBindingRepository(tx, app.ID, models.ProviderGitHub, 601))

	integration := &contexts.IntegrationContext{IntegrationID: app.ID.String(), Metadata: Metadata{HostedApp: true}}
	response := fmt.Sprintf(`{"token":"test-token","expires_at":%q,"permissions":{"checks":"write","pull_requests":"read"}}`, time.Now().Add(time.Hour).Format(time.RFC3339))
	httpCtx := permissionHTTPContext{HTTPContext: &contexts.HTTPContext{Responses: []*http.Response{mocks.GitHubResponse(http.StatusCreated, response)}}, tx: tx}
	require.NoError(t, VerifyCheckRunPermissions(t.Context(), integration, httpCtx))
	require.Len(t, httpCtx.Requests, 1)
	require.Equal(t, "/app/installations/501/access_tokens", httpCtx.Requests[0].URL.Path)
}

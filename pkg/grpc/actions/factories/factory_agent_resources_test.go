package factories

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	bitbucketintegration "github.com/superplanehq/superplane/pkg/integrations/bitbucket"
	"github.com/superplanehq/superplane/pkg/mcp"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	contexts "github.com/superplanehq/superplane/test/support/contexts"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"

	_ "github.com/superplanehq/superplane/pkg/registryimports"
)

func enableWorkspaceSkills(t *testing.T, orgID uuid.UUID) {
	t.Helper()
	require.NoError(t, models.EnableExperimentalFeature(orgID, features.FeatureWorkspaceSkills))
}

func TestFactoryAgentResourceOAuthInvalidationDuringRefresh(t *testing.T) {
	t.Run("disconnect", func(t *testing.T) { testOAuthInvalidationDuringRefresh(t, false) })
	t.Run("URL edit", func(t *testing.T) { testOAuthInvalidationDuringRefresh(t, true) })
}

func testOAuthInvalidationDuringRefresh(t *testing.T, editURL bool) {
	t.Helper()
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "mcp", true, models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       "https://mcp.example.com/mcp",
		Auth:      models.FactoryAgentResourceAuthOAuth,
	})
	require.NoError(t, err)
	revokedTokens := make(chan string, 1)
	var revocationEndpoint string
	if editURL {
		revocationEndpoint = testOAuthRevocationEndpoint(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			assert.NoError(t, req.ParseForm())
			select {
			case revokedTokens <- req.Form.Get("token"):
			default:
				t.Error("unexpected second revocation request")
			}
			w.WriteHeader(http.StatusOK)
		}))
	}
	require.NoError(t, resource.SetOAuthStatus(db, models.FactoryAgentResourceOAuthConnected, "", nil))
	require.NoError(t, resource.SetOAuthMetadata(db, models.FactoryAgentResourceOAuthMetadata{
		ClientID:             "client-1",
		TokenEndpoint:        "https://mcp.example.com/token",
		Resource:             "https://mcp.example.com",
		RevocationEndpoint:   revocationEndpoint,
		AccessTokenExpiresAt: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339),
		GrantVerified:        true,
	}))
	refresh, err := mcp.EncryptResourceSecret(t.Context(), r.Encryptor, resource.ID, "old-refresh")
	require.NoError(t, err)
	require.NoError(t, resource.UpsertSecret(db, models.FactoryAgentResourceSecretRefreshToken, refresh))

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	refreshPID := make(chan int, 1)
	respond := make(chan struct{})
	refreshDone := make(chan error, 1)
	go func() {
		refreshDone <- db.WithContext(ctx).Connection(func(conn *gorm.DB) error {
			var pid int
			if err := conn.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
				return err
			}
			client := mcpTokenEndpoint(func(req *http.Request) (*http.Response, error) {
				refreshPID <- pid
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-respond:
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
						`{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600}`,
					))}, nil
				}
			})
			_, err := mcp.MintFactoryAgentResourceAccessToken(ctx, r.Encryptor, client, conn, resource)
			return err
		})
	}()
	var pid int
	select {
	case pid = <-refreshPID:
	case err := <-refreshDone:
		t.Fatalf("refresh returned before reaching the token endpoint: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	const changedURL = "https://mcp.example.com/new-mcp"
	editDone := make(chan struct{})
	var editErr error
	go func() {
		defer close(editDone)
		deps := IntakeDependencies{Encryptor: r.Encryptor}
		if editURL {
			next := changedURL
			_, editErr = UpdateFactoryAgentResource(ctx, deps, r.Organization.ID.String(), &pb.UpdateFactoryAgentResourceRequest{
				FactoryId: factory.ID.String(), ResourceId: resource.ID.String(), Url: &next,
			})
			return
		}
		_, editErr = DisconnectFactoryAgentResourceOAuth(ctx, deps, r.Organization.ID.String(), &pb.DisconnectFactoryAgentResourceOAuthRequest{
			FactoryId: factory.ID.String(), ResourceId: resource.ID.String(),
		})
	}()
	// Release the provider response once the edit waits for refresh or returns.
	assert.Eventually(t, func() bool {
		select {
		case <-editDone:
			return true
		default:
		}
		var waiting bool
		err := db.WithContext(ctx).Raw("SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid)))", pid).Scan(&waiting).Error
		return err == nil && waiting
	}, 5*time.Second, 10*time.Millisecond)
	close(respond)
	require.NoError(t, <-refreshDone)
	<-editDone
	require.NoError(t, editErr)

	saved, err := factory.FindAgentResource(db, resource.ID)
	require.NoError(t, err)
	if editURL {
		select {
		case revokedToken := <-revokedTokens:
			assert.Equal(t, "new-refresh", revokedToken)
		default:
			t.Error("the URL edit did not revoke the refreshed token")
		}
		assert.Equal(t, changedURL, saved.Config.Data().URL)
		assert.Empty(t, saved.OAuthMetadata.Data().Resource)
	}
	assert.Equal(t, models.FactoryAgentResourceOAuthNotConnected, saved.OAuthState())
	for _, name := range []string{models.FactoryAgentResourceSecretRefreshToken, models.FactoryAgentResourceSecretAccessToken} {
		_, err := saved.FindSecret(db, name)
		assert.ErrorIs(t, err, models.ErrFactoryAgentResourceSecretNotFound)
	}
}

type mcpTokenEndpoint func(*http.Request) (*http.Response, error)

func (f mcpTokenEndpoint) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

func (f mcpTokenEndpoint) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testOAuthRevocationEndpoint(t *testing.T, handler http.Handler) string {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	local, err := url.Parse(server.URL)
	require.NoError(t, err)
	previous := http.DefaultClient
	client := *server.Client()
	client.Transport = mcpTokenEndpoint(func(req *http.Request) (*http.Response, error) {
		assert.Equal(t, "auth.example", req.URL.Host)
		req = req.Clone(req.Context())
		req.URL.Host = local.Host
		return server.Client().Transport.RoundTrip(req)
	})
	http.DefaultClient = &client
	t.Cleanup(func() { http.DefaultClient = previous })
	return "https://auth.example/revoke"
}

func Test__DeleteFactoryAgentResourceRevokesOAuth(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	var revoked atomic.Bool
	revocationEndpoint := testOAuthRevocationEndpoint(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		assert.Contains(t, string(body), "refresh-token")
		revoked.Store(true)
		w.WriteHeader(http.StatusOK)
	}))

	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "mobbin", true, models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       "https://api.mobbin.com/mcp",
		Auth:      models.FactoryAgentResourceAuthOAuth,
	})
	require.NoError(t, err)
	require.NoError(t, resource.SetOAuthMetadata(db, models.FactoryAgentResourceOAuthMetadata{
		ClientID:             "client-1",
		TokenEndpoint:        "https://auth.example/token",
		RevocationEndpoint:   revocationEndpoint,
		AccessTokenExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		GrantVerified:        true,
	}))
	encrypted, err := mcp.EncryptResourceSecret(t.Context(), r.Encryptor, resource.ID, "refresh-token")
	require.NoError(t, err)
	require.NoError(t, resource.UpsertSecret(db, models.FactoryAgentResourceSecretRefreshToken, encrypted))

	_, err = DeleteFactoryAgentResource(t.Context(), IntakeDependencies{Encryptor: r.Encryptor}, r.Organization.ID.String(), &pb.DeleteFactoryAgentResourceRequest{
		FactoryId:  factory.ID.String(),
		ResourceId: resource.ID.String(),
	})
	require.NoError(t, err)
	assert.True(t, revoked.Load())
	_, err = factory.FindAgentResource(db, resource.ID)
	assert.ErrorIs(t, err, models.ErrFactoryAgentResourceNotFound)
}

func Test__UpdateFactoryAgentResourceRevokesOAuthOnURLChange(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	var revoked atomic.Bool
	revocationEndpoint := testOAuthRevocationEndpoint(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		revoked.Store(true)
		w.WriteHeader(http.StatusOK)
	}))

	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "mobbin", true, models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       "https://api.mobbin.com/mcp",
		Auth:      models.FactoryAgentResourceAuthOAuth,
	})
	require.NoError(t, err)
	require.NoError(t, resource.SetOAuthStatus(db, models.FactoryAgentResourceOAuthConnected, "", nil))
	require.NoError(t, resource.SetOAuthMetadata(db, models.FactoryAgentResourceOAuthMetadata{
		ClientID:             "client-1",
		TokenEndpoint:        "https://auth.example/token",
		RevocationEndpoint:   revocationEndpoint,
		AccessTokenExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		GrantVerified:        true,
	}))
	encrypted, err := mcp.EncryptResourceSecret(t.Context(), r.Encryptor, resource.ID, "refresh-token")
	require.NoError(t, err)
	require.NoError(t, resource.UpsertSecret(db, models.FactoryAgentResourceSecretRefreshToken, encrypted))

	paddedURL := " \t" + resource.Config.Data().URL + " \n"
	response, err := UpdateFactoryAgentResource(t.Context(), IntakeDependencies{Encryptor: r.Encryptor}, r.Organization.ID.String(), &pb.UpdateFactoryAgentResourceRequest{
		FactoryId: factory.ID.String(), ResourceId: resource.ID.String(), Url: &paddedURL,
	})
	require.NoError(t, err)
	assert.Equal(t, resource.Config.Data().URL, response.GetResource().GetUrl())
	assert.Equal(t, pb.FactoryAgentResource_OAUTH_STATUS_CONNECTED, response.GetResource().GetOauthStatus())
	assert.False(t, revoked.Load())

	nextURL := "https://other.example/mcp"
	response, err = UpdateFactoryAgentResource(t.Context(), IntakeDependencies{Encryptor: r.Encryptor}, r.Organization.ID.String(), &pb.UpdateFactoryAgentResourceRequest{
		FactoryId:  factory.ID.String(),
		ResourceId: resource.ID.String(),
		Url:        &nextURL,
	})
	require.NoError(t, err)
	assert.True(t, revoked.Load())
	assert.Equal(t, nextURL, response.GetResource().GetUrl())
	assert.Equal(t, pb.FactoryAgentResource_OAUTH_STATUS_NOT_CONNECTED, response.GetResource().GetOauthStatus())
	_, err = resource.FindSecret(db, models.FactoryAgentResourceSecretRefreshToken)
	assert.ErrorIs(t, err, models.ErrFactoryAgentResourceSecretNotFound)
}

func Test__UpdateFactoryAgentResourceKeepsOAuthWhenUpdateFails(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "taken", false, models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       "https://mcp.example.com/mcp",
		Auth:      models.FactoryAgentResourceAuthHeaders,
		Headers: []models.FactoryAgentResourceHeader{{
			Name:       "Authorization",
			SecretName: "vendor-mcp",
			SecretKey:  "token",
		}},
	})
	require.NoError(t, err)

	var revoked atomic.Bool
	revocationEndpoint := testOAuthRevocationEndpoint(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		revoked.Store(true)
		w.WriteHeader(http.StatusOK)
	}))

	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "mobbin", true, models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       "https://api.mobbin.com/mcp",
		Auth:      models.FactoryAgentResourceAuthOAuth,
	})
	require.NoError(t, err)
	require.NoError(t, resource.SetOAuthStatus(db, models.FactoryAgentResourceOAuthConnected, "", nil))
	require.NoError(t, resource.SetOAuthMetadata(db, models.FactoryAgentResourceOAuthMetadata{
		ClientID:             "client-1",
		TokenEndpoint:        "https://auth.example/token",
		RevocationEndpoint:   revocationEndpoint,
		AccessTokenExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		GrantVerified:        true,
	}))
	encrypted, err := mcp.EncryptResourceSecret(t.Context(), r.Encryptor, resource.ID, "refresh-token")
	require.NoError(t, err)
	require.NoError(t, resource.UpsertSecret(db, models.FactoryAgentResourceSecretRefreshToken, encrypted))

	taken := "taken"
	nextURL := "https://other.example/mcp"
	_, err = UpdateFactoryAgentResource(t.Context(), IntakeDependencies{Encryptor: r.Encryptor}, r.Organization.ID.String(), &pb.UpdateFactoryAgentResourceRequest{
		FactoryId:  factory.ID.String(),
		ResourceId: resource.ID.String(),
		Name:       &taken,
		Url:        &nextURL,
	})
	require.Error(t, err)
	assert.False(t, revoked.Load())

	reloaded, err := factory.FindAgentResource(db, resource.ID)
	require.NoError(t, err)
	assert.Equal(t, "mobbin", reloaded.Name)
	assert.Equal(t, "https://api.mobbin.com/mcp", reloaded.Config.Data().URL)
	assert.Equal(t, models.FactoryAgentResourceOAuthConnected, reloaded.OAuthState())
	secret, err := resource.FindSecret(db, models.FactoryAgentResourceSecretRefreshToken)
	require.NoError(t, err)
	assert.NotEmpty(t, secret.Value)
}

func Test__CreateFactoryAgentResourceCreatesInlineSkill(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	response, err := CreateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId: factory.ID.String(),
		Kind:      pb.FactoryAgentResource_KIND_SKILL,
		Name:      "review-copy",
		Enabled:   true,
		Markdown:  "# Review copy\n\nWrite STE UI copy.",
	})
	require.NoError(t, err)
	require.NotNil(t, response.GetResource())
	assert.Equal(t, pb.FactoryAgentResource_KIND_SKILL, response.GetResource().GetKind())
	assert.Equal(t, "review-copy", response.GetResource().GetName())
	assert.Equal(t, "# Review copy\n\nWrite STE UI copy.", response.GetResource().GetMarkdown())
}

func Test__CreateFactoryAgentResourceRejectsEmptySkillMarkdown(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	_, err = CreateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId: factory.ID.String(),
		Kind:      pb.FactoryAgentResource_KIND_SKILL,
		Name:      "ui-ux",
		Enabled:   true,
	})
	require.Error(t, err)
}

func Test__CreateFactoryAgentResourceRejectsConnectedURL(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	_, err = CreateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId: factory.ID.String(),
		Kind:      pb.FactoryAgentResource_KIND_MCP_SERVER,
		Name:      "docs",
		Enabled:   true,
		Url:       "https://mcp.example.com/mcp",
		Auth:      pb.FactoryAgentResource_AUTH_HEADERS,
		Headers: []*pb.FactoryAgentResource_Header{{
			Name:       "Authorization",
			SecretName: "vendor-mcp",
			SecretKey:  "token",
		}},
	})
	require.NoError(t, err)

	_, err = CreateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId: factory.ID.String(),
		Kind:      pb.FactoryAgentResource_KIND_MCP_SERVER,
		Name:      "docs-copy",
		Enabled:   true,
		Url:       "https://mcp.example.com/mcp/",
		Auth:      pb.FactoryAgentResource_AUTH_HEADERS,
		Headers: []*pb.FactoryAgentResource_Header{{
			Name:       "Authorization",
			SecretName: "vendor-mcp",
			SecretKey:  "token",
		}},
	})
	require.Error(t, err)
	assert.Equal(t, codes.AlreadyExists, grpcerrors.Code(err))
	assert.Equal(t, "This MCP server is already connected.", grpcerrors.StatusMessage(err))
}

func Test__UpdateFactoryAgentResourceStoresDisabledTools(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "docs", true, models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       "https://mcp.example.com/mcp",
		Auth:      models.FactoryAgentResourceAuthHeaders,
	})
	require.NoError(t, err)
	replaceDisabled := true
	response, err := UpdateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.UpdateFactoryAgentResourceRequest{
		FactoryId:            factory.ID.String(),
		ResourceId:           resource.ID.String(),
		DisabledTools:        []string{"create_issue", " search "},
		ReplaceDisabledTools: &replaceDisabled,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"create_issue", "search"}, response.GetResource().GetDisabledTools())

	saved, err := factory.FindAgentResource(db, resource.ID)
	require.NoError(t, err)
	assert.True(t, saved.Config.Data().ToolsDefaultApplied)
}

func Test__UpdateFactoryAgentResourceEmptyToolListSetsDefaultApplied(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "docs", true, models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       "https://mcp.example.com/mcp",
		Auth:      models.FactoryAgentResourceAuthHeaders,
	})
	require.NoError(t, err)
	replaceDisabled := true
	_, err = UpdateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.UpdateFactoryAgentResourceRequest{
		FactoryId:            factory.ID.String(),
		ResourceId:           resource.ID.String(),
		ReplaceDisabledTools: &replaceDisabled,
	})
	require.NoError(t, err)

	saved, err := factory.FindAgentResource(db, resource.ID)
	require.NoError(t, err)
	assert.True(t, saved.Config.Data().ToolsDefaultApplied)
	assert.Empty(t, saved.Config.Data().DisabledTools)
}

func Test__CreateFactoryAgentResourceDefaultsWriteToolsOff(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	server := httptest.NewServer(mcpToolsHandler(t, []map[string]any{
		{"name": "search", "annotations": map[string]any{"readOnlyHint": true}},
		{"name": "create_issue"},
	}))
	t.Cleanup(server.Close)

	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "docs", true, models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       server.URL,
		Auth:      models.FactoryAgentResourceAuthHeaders,
	})
	require.NoError(t, err)
	applyDefaultMCPWriteTools(t.Context(), IntakeDependencies{}, db, resource)

	saved, err := factory.FindAgentResource(db, resource.ID)
	require.NoError(t, err)
	assert.True(t, saved.Config.Data().ToolsDefaultApplied)
	assert.Equal(t, []string{"create_issue"}, saved.Config.Data().DisabledTools)
}

func Test__CreateFactoryAgentResourceKeepsGoingWhenToolListFails(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	response, err := CreateFactoryAgentResource(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId: factory.ID.String(),
		Kind:      pb.FactoryAgentResource_KIND_MCP_SERVER,
		Name:      "docs",
		Enabled:   true,
		Url:       "https://192.0.2.1/mcp",
		Auth:      pb.FactoryAgentResource_AUTH_HEADERS,
	})
	require.NoError(t, err)

	saved, err := factory.FindAgentResource(db, uuid.MustParse(response.GetResource().GetId()))
	require.NoError(t, err)
	assert.False(t, saved.Config.Data().ToolsDefaultApplied)
	assert.Empty(t, saved.Config.Data().DisabledTools)
}

func Test__finishFactoryAgentResourceOAuthLeavesDefaultUnsetWhenListFails(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	var requested atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requested.Store(true)
		assert.Equal(t, "Bearer access", req.Header.Get("Authorization"))
		_, _ = io.WriteString(w, "<html>not json</html>")
	}))
	t.Cleanup(server.Close)
	previous := http.DefaultClient
	http.DefaultClient = server.Client()
	t.Cleanup(func() { http.DefaultClient = previous })

	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "mobbin", true, models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       server.URL,
		Auth:      models.FactoryAgentResourceAuthOAuth,
	})
	require.NoError(t, err)
	require.NoError(t, resource.SetOAuthMetadata(db, models.FactoryAgentResourceOAuthMetadata{
		Resource:                  server.URL,
		TokenEndpoint:             server.URL + "/token",
		ClientID:                  "client-1",
		PendingRevocationEndpoint: new(string),
	}))
	require.NoError(t, resource.ClaimOAuthAttempt(db, "test-claim"))
	require.NoError(t, finishFactoryAgentResourceOAuth(t.Context(), IntakeDependencies{Encryptor: r.Encryptor}, db, resource,
		"test-claim", &mcp.TokenResponse{AccessToken: "access"}, r.User, models.FactoryAgentResourceOAuthNeedsReconnect, ""))

	saved, err := factory.FindAgentResource(db, resource.ID)
	require.NoError(t, err)
	assert.True(t, requested.Load())
	assert.Equal(t, models.FactoryAgentResourceOAuthConnected, saved.OAuthState())
	assert.False(t, saved.Config.Data().ToolsDefaultApplied)
	assert.Empty(t, saved.Config.Data().DisabledTools)
}

func Test__finishFactoryAgentResourceOAuthRejectsDuplicateURL(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	oauth := models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       "https://api.mobbin.com/mcp",
		Auth:      models.FactoryAgentResourceAuthOAuth,
	}
	first, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "mobbin", true, oauth)
	require.NoError(t, err)
	second, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "mobbin-retry", true, oauth)
	require.NoError(t, err)
	require.NoError(t, first.SetOAuthStatus(db, models.FactoryAgentResourceOAuthConnected, "", nil))
	require.NoError(t, second.ClaimOAuthAttempt(db, "test-claim"))
	require.NoError(t, finishFactoryAgentResourceOAuth(t.Context(), IntakeDependencies{Encryptor: r.Encryptor}, db, second,
		"test-claim", &mcp.TokenResponse{AccessToken: "access", RefreshToken: "refresh"}, r.User, models.FactoryAgentResourceOAuthNeedsReconnect, ""))

	assert.Equal(t, models.FactoryAgentResourceOAuthNeedsReconnect, second.OAuthState())
	assert.Equal(t, "This MCP server is already connected.", second.OAuthError)
	_, err = second.FindSecret(db, models.FactoryAgentResourceSecretRefreshToken)
	assert.ErrorIs(t, err, models.ErrFactoryAgentResourceSecretNotFound)
	_, err = second.FindSecret(db, models.FactoryAgentResourceSecretAccessToken)
	assert.ErrorIs(t, err, models.ErrFactoryAgentResourceSecretNotFound)
}

func Test__CreateFactoryAgentResourceCreatesSetupCommands(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	response, err := CreateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId: factory.ID.String(),
		Kind:      pb.FactoryAgentResource_KIND_SETUP_COMMAND,
		Enabled:   true,
		Commands:  []string{"npm ci", "go mod download"},
	})
	require.NoError(t, err)
	require.NotNil(t, response.GetResource())
	assert.Equal(t, pb.FactoryAgentResource_KIND_SETUP_COMMAND, response.GetResource().GetKind())
	assert.Equal(t, []string{"npm ci", "go mod download"}, response.GetResource().GetCommands())
}

func Test__CreateFactoryAgentResourceCreatesContextRepo(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	response, err := CreateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId:   factory.ID.String(),
		Kind:        pb.FactoryAgentResource_KIND_CONTEXT_REPO,
		Enabled:     true,
		Repository:  "superplanehq/suss",
		VcsProvider: "github",
	})
	require.NoError(t, err)
	require.NotNil(t, response.GetResource())
	assert.Equal(t, pb.FactoryAgentResource_KIND_CONTEXT_REPO, response.GetResource().GetKind())
	assert.Equal(t, "superplanehq/suss", response.GetResource().GetRepository())
}

func Test__ContextRepoWriteAccessByDefault(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	create := func(repository string) (*pb.CreateFactoryAgentResourceResponse, error) {
		return CreateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
			FactoryId: factory.ID.String(), Kind: pb.FactoryAgentResource_KIND_CONTEXT_REPO, Enabled: true,
			Repository: repository, VcsProvider: "github", Access: models.FactoryContextRepoAccessWrite,
		})
	}

	response, err := create("acme/web")
	require.NoError(t, err)
	assert.Equal(t, models.FactoryContextRepoAccessWrite, response.GetResource().GetAccess())

	readOnly, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{Repository: "acme/docs"})
	require.NoError(t, err)
	write := models.FactoryContextRepoAccessWrite
	updated, err := UpdateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.UpdateFactoryAgentResourceRequest{
		FactoryId: factory.ID.String(), ResourceId: readOnly.ID.String(), Access: &write,
	})
	require.NoError(t, err)
	assert.Equal(t, models.FactoryContextRepoAccessWrite, updated.GetResource().GetAccess())
}

func Test__BitbucketContextRepoWriteAccess(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory := bitbucketFactory(t, r)
	integrationID := uuid.NewString()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))

	stubBitbucket := func(t *testing.T, authType string, responses ...*http.Response) *contexts.HTTPContext {
		t.Helper()
		httpCtx := &contexts.HTTPContext{Responses: responses}
		restore := newFactoryBitbucketAPI
		t.Cleanup(func() { newFactoryBitbucketAPI = restore })
		newFactoryBitbucketAPI = func(*gorm.DB, IntakeDependencies, *models.Factory) (*bitbucketintegration.Client, error) {
			return &bitbucketintegration.Client{HTTP: httpCtx, Token: "token", AuthType: authType}, nil
		}
		return httpCtx
	}
	create := func(repository, access string) (*pb.CreateFactoryAgentResourceResponse, error) {
		return CreateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
			FactoryId: factory.ID.String(), Kind: pb.FactoryAgentResource_KIND_CONTEXT_REPO, Enabled: true,
			Repository: repository, VcsProvider: models.ProviderBitbucket, Access: access,
		})
	}
	requireCode := func(t *testing.T, err error, expected codes.Code) {
		t.Helper()
		code, _, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok, err)
		assert.Equal(t, expected, code)
	}

	t.Run("keeps read access without a repository check", func(t *testing.T) {
		httpCtx := stubBitbucket(t, bitbucketintegration.AuthTypeWorkspaceAccessToken)
		response, err := create("other/docs", models.FactoryContextRepoAccessRead)
		require.NoError(t, err)
		assert.Equal(t, models.FactoryContextRepoAccessRead, response.GetResource().GetAccess())
		assert.Empty(t, httpCtx.Requests)
	})

	t.Run("accepts write access to a repository the token reaches", func(t *testing.T) {
		httpCtx := stubBitbucket(t, bitbucketintegration.AuthTypeWorkspaceAccessToken, okBitbucketResponse(`{"full_name": "acme/web"}`))
		response, err := create("acme/web", models.FactoryContextRepoAccessWrite)
		require.NoError(t, err)
		assert.Equal(t, models.FactoryContextRepoAccessWrite, response.GetResource().GetAccess())
		require.Len(t, httpCtx.Requests, 1)
		assert.Equal(t, "/2.0/repositories/acme/web", httpCtx.Requests[0].URL.Path)
	})

	t.Run("rejects write access to a repository the token cannot reach", func(t *testing.T) {
		for _, status := range []int{http.StatusNotFound, http.StatusForbidden} {
			stubBitbucket(t, bitbucketintegration.AuthTypeWorkspaceAccessToken, &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{}`))})
			_, err := create("other/web", models.FactoryContextRepoAccessWrite)
			requireCode(t, err, codes.PermissionDenied)
		}
	})

	t.Run("rejects write access with a repository access token", func(t *testing.T) {
		httpCtx := stubBitbucket(t, bitbucketintegration.AuthTypeRepositoryAccessToken)
		_, err := create("acme/api", models.FactoryContextRepoAccessWrite)
		requireCode(t, err, codes.PermissionDenied)
		assert.Empty(t, httpCtx.Requests)
	})

	t.Run("checks the repository when access changes to write", func(t *testing.T) {
		readOnly, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
			Repository: "other/lib", VCSProvider: models.ProviderBitbucket,
		})
		require.NoError(t, err)
		stubBitbucket(t, bitbucketintegration.AuthTypeWorkspaceAccessToken, &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{}`))})
		write := models.FactoryContextRepoAccessWrite
		_, err = UpdateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.UpdateFactoryAgentResourceRequest{
			FactoryId: factory.ID.String(), ResourceId: readOnly.ID.String(), Access: &write,
		})
		requireCode(t, err, codes.PermissionDenied)
	})
}

func Test__CreateFactoryAgentResourceRejectsInaccessibleContextRepo(t *testing.T) {
	t.Setenv(config.EnvGitHubAppID, "123")
	t.Setenv(config.EnvGitHubAppSlug, "superplane-test")
	t.Setenv(config.EnvGitHubAppPrivateKey, "test-private-key")
	t.Setenv(config.EnvGitHubAppWebhookSecret, "test-webhook-secret")
	t.Setenv("GITHUB_CLIENT_ID", "Iv1.env")
	t.Setenv("GITHUB_CLIENT_SECRET", "env-secret")

	r := support.Setup(t)
	db := database.DB(t.Context())
	const githubUserID = int64(42)
	const installationID = int64(707)
	require.NoError(t, models.SaveAccountLinkedAccount(db, models.NewAccountLinkedAccount(
		r.Account.ID,
		models.ProviderGitHub,
		"42",
		"octocat",
		"The Octocat",
		"https://github.com/octocat.png",
	)))
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{
		Provider:       models.ProviderGitHub,
		InstallationID: installationID,
		AccountLogin:   "acme",
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositories(db, models.ProviderGitHub, installationID, []models.VCSProviderRepository{
		{RepositoryID: 801, FullName: "acme/api"},
		{RepositoryID: 802, FullName: "acme/secret"},
	}))
	require.NoError(t, models.ReplaceVCSProviderRepositoryCollaborators(db, models.ProviderGitHub, 801, []models.VCSProviderRepositoryCollaborator{{
		ProviderUserID: githubUserID,
		ProviderLogin:  "octocat",
	}}))
	integration, err := models.FindOrCreateVCSProviderBinding(db, r.Organization.ID, models.ProviderGitHub, installationID, "acme")
	require.NoError(t, err)
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	integrationID := integration.ID.String()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &integrationID}))

	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	_, err = CreateFactoryAgentResource(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId:  factory.ID.String(),
		Kind:       pb.FactoryAgentResource_KIND_CONTEXT_REPO,
		Enabled:    true,
		Repository: "acme/secret",
	})
	code, _, ok := grpcerrors.HandlerStatus(err)
	require.True(t, ok)
	assert.Equal(t, codes.PermissionDenied, code)

	response, err := CreateFactoryAgentResource(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId:  factory.ID.String(),
		Kind:       pb.FactoryAgentResource_KIND_CONTEXT_REPO,
		Enabled:    true,
		Repository: "acme/api",
	})
	require.NoError(t, err)
	assert.Equal(t, "acme/api", response.GetResource().GetRepository())

	personal, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	personalIntegrationID := uuid.NewString()
	require.NoError(t, personal.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &personalIntegrationID}))
	personalResponse, err := CreateFactoryAgentResource(ctx, IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId:  personal.ID.String(),
		Kind:       pb.FactoryAgentResource_KIND_CONTEXT_REPO,
		Enabled:    true,
		Repository: "acme/other",
	})
	require.NoError(t, err)
	assert.Equal(t, "acme/other", personalResponse.GetResource().GetRepository())
}

func Test__CreateFactoryAgentResourceRejectsDuplicateContextRepo(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)

	_, err = CreateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId:  factory.ID.String(),
		Kind:       pb.FactoryAgentResource_KIND_CONTEXT_REPO,
		Enabled:    true,
		Repository: "superplanehq/suss",
	})
	require.NoError(t, err)

	_, err = CreateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.CreateFactoryAgentResourceRequest{
		FactoryId:  factory.ID.String(),
		Kind:       pb.FactoryAgentResource_KIND_CONTEXT_REPO,
		Enabled:    true,
		Repository: "superplanehq/suss",
	})
	require.Error(t, err)
	assert.Equal(t, codes.AlreadyExists, grpcerrors.Code(err))
}

func Test__UpdateFactoryAgentResourceReplacesSetupCommands(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindSetup, "setup", true, models.FactoryAgentResourceConfig{
		Commands: []string{"npm ci"},
	})
	require.NoError(t, err)

	replace := true
	response, err := UpdateFactoryAgentResource(t.Context(), IntakeDependencies{}, r.Organization.ID.String(), &pb.UpdateFactoryAgentResourceRequest{
		FactoryId:       factory.ID.String(),
		ResourceId:      resource.ID.String(),
		Commands:        []string{"go test ./..."},
		ReplaceCommands: &replace,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"go test ./..."}, response.GetResource().GetCommands())
}

func Test__ListFactoryAgentResourcesFiltersByNewKinds(t *testing.T) {
	r := support.Setup(t)
	enableWorkspaceSkills(t, r.Organization.ID)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindSetup, "setup", true, models.FactoryAgentResourceConfig{
		Commands: []string{"npm ci"},
	})
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
		Repository: "superplanehq/suss",
	})
	require.NoError(t, err)

	setupList, err := ListFactoryAgentResources(t.Context(), r.Organization.ID.String(), &pb.ListFactoryAgentResourcesRequest{
		FactoryId: factory.ID.String(),
		Kind:      pb.FactoryAgentResource_KIND_SETUP_COMMAND,
	})
	require.NoError(t, err)
	require.Len(t, setupList.GetResources(), 1)

	repoList, err := ListFactoryAgentResources(t.Context(), r.Organization.ID.String(), &pb.ListFactoryAgentResourcesRequest{
		FactoryId: factory.ID.String(),
		Kind:      pb.FactoryAgentResource_KIND_CONTEXT_REPO,
	})
	require.NoError(t, err)
	require.Len(t, repoList.GetResources(), 1)
}

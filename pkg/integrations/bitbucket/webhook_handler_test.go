package bitbucket

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/bitbucketapp"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestBitbucketWebhookHandlerForgeUsesLocalSubscription(t *testing.T) {
	bitbucketapp.SetSystemTokenSource(func(string) (string, time.Time, error) { return "token", time.Now().Add(time.Hour), nil })
	t.Cleanup(func() { bitbucketapp.SetSystemTokenSource(nil) })
	integration := &contexts.IntegrationContext{Metadata: map[string]any{
		"authType": AuthTypeForgeApp, "forgeInstallationId": "installation-1", "workspace": map[string]any{"slug": "acme"},
	}}
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{{StatusCode: http.StatusOK,
		Body: io.NopCloser(strings.NewReader(`{"uuid":"{repo-1}","full_name":"acme/widgets"}`)),
	}}}
	webhook := &contexts.WebhookContext{Configuration: WebhookConfiguration{
		RepositorySlug: "widgets", EventTypes: []string{"pullrequest:fulfilled", "pullrequest:rejected"},
	}}
	ctx := core.WebhookHandlerContext{HTTP: httpContext, Integration: integration, Webhook: webhook}
	handler := &BitbucketWebhookHandler{}
	metadata, err := handler.Setup(ctx)
	require.NoError(t, err)
	require.Len(t, httpContext.Requests, 1)
	assert.Equal(t, http.MethodGet, httpContext.Requests[0].Method)
	assert.Equal(t, &BitbucketWebhook{RepositoryUUID: "{repo-1}", RepositoryFullName: "acme/widgets"}, metadata)
	require.NoError(t, handler.Cleanup(ctx))
	webhook.Configuration = WebhookConfiguration{RepositorySlug: "widgets", EventTypes: []string{"repo:push"}}
	_, err = handler.Setup(ctx)
	require.ErrorContains(t, err, "does not support event")
	assert.Len(t, httpContext.Requests, 1)

	// Build-status subscriptions share the Forge bridge with PR events
	httpContext.Responses = []*http.Response{{StatusCode: http.StatusOK,
		Body: io.NopCloser(strings.NewReader(`{"uuid":"{repo-1}","full_name":"acme/widgets"}`)),
	}}
	webhook.Configuration = WebhookConfiguration{
		RepositorySlug: "widgets",
		EventTypes:     []string{"pullrequest:created", "repo:commit_status_created", "repo:commit_status_updated", "pullrequest:comment_created"},
	}
	metadata, err = handler.Setup(ctx)
	require.NoError(t, err)
	assert.Equal(t, &BitbucketWebhook{RepositoryUUID: "{repo-1}", RepositoryFullName: "acme/widgets"}, metadata)
}

func Test__BitbucketWebhookHandler__SetupUpdatesExistingHook(t *testing.T) {
	handler := &BitbucketWebhookHandler{}
	integration := &contexts.IntegrationContext{
		Configuration: map[string]any{"token": "token"},
		Metadata: map[string]any{
			"authType":  AuthTypeWorkspaceAccessToken,
			"workspace": map[string]any{"slug": "acme"},
		},
	}
	config := WebhookConfiguration{
		EventTypes:     []string{"pullrequest:created", "pullrequest:comment_created"},
		RepositorySlug: "widgets",
	}

	t.Run("updates the stored hook instead of creating another", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{
			{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"uuid":"{hook-1}","active":true}`))},
		}}
		webhook := &contexts.WebhookContext{
			URL:           "https://example.com/hook",
			Secret:        []byte("secret"),
			Configuration: config,
			Metadata:      map[string]any{"uuid": "{hook-1}"},
		}

		metadata, err := handler.Setup(core.WebhookHandlerContext{
			HTTP:        httpContext,
			Integration: integration,
			Webhook:     webhook,
		})
		require.NoError(t, err)
		require.Len(t, httpContext.Requests, 1)
		assert.Equal(t, http.MethodPut, httpContext.Requests[0].Method)
		assert.Contains(t, httpContext.Requests[0].URL.Path, "{hook-1}")
		stored, ok := metadata.(*BitbucketWebhook)
		require.True(t, ok)
		assert.Equal(t, "{hook-1}", stored.UUID)
	})

	t.Run("creates a hook when the stored hook is gone", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{
			{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"not found"}}`))},
			{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(`{"uuid":"{hook-2}","active":true}`))},
		}}
		webhook := &contexts.WebhookContext{
			URL:           "https://example.com/hook",
			Secret:        []byte("secret"),
			Configuration: config,
			Metadata:      map[string]any{"uuid": "{hook-1}"},
		}

		metadata, err := handler.Setup(core.WebhookHandlerContext{
			HTTP:        httpContext,
			Integration: integration,
			Webhook:     webhook,
		})
		require.NoError(t, err)
		require.Len(t, httpContext.Requests, 2)
		assert.Equal(t, http.MethodPut, httpContext.Requests[0].Method)
		assert.Equal(t, http.MethodPost, httpContext.Requests[1].Method)
		stored, ok := metadata.(*BitbucketWebhook)
		require.True(t, ok)
		assert.Equal(t, "{hook-2}", stored.UUID)
	})
}

func Test__BitbucketWebhookHandler__WorkspaceRepositories(t *testing.T) {
	handler := &BitbucketWebhookHandler{}
	integration := &contexts.IntegrationContext{
		Configuration: map[string]any{"token": "token", "email": "dev@example.com"},
		Metadata:      map[string]any{"authType": AuthTypeAPIToken, "workspace": map[string]any{"slug": "acme"}},
	}
	config := WebhookConfiguration{
		EventTypes:     []string{"pullrequest:fulfilled"},
		RepositorySlug: "api",
		Repositories:   []string{"acme/api", "partner/web"},
	}
	response := func(status int, body string) *http.Response {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
	}

	t.Run("creates and deletes one hook per repository", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{
			response(http.StatusCreated, `{"uuid":"{hook-api}"}`),
			response(http.StatusCreated, `{"uuid":"{hook-web}"}`),
		}}
		webhook := &contexts.WebhookContext{URL: "https://example.com/hook", Secret: []byte("secret"), Configuration: config}
		ctx := core.WebhookHandlerContext{HTTP: httpContext, Integration: integration, Webhook: webhook}

		metadata, err := handler.Setup(ctx)
		require.NoError(t, err)
		require.Len(t, httpContext.Requests, 2)
		assert.Equal(t, "/2.0/repositories/acme/api/hooks", httpContext.Requests[0].URL.Path)
		assert.Equal(t, "/2.0/repositories/partner/web/hooks", httpContext.Requests[1].URL.Path)
		assert.Equal(t, &BitbucketWebhook{UUID: "{hook-api}", Hooks: []RepositoryWebhook{
			{Repository: "acme/api", UUID: "{hook-api}"},
			{Repository: "partner/web", UUID: "{hook-web}"},
		}}, metadata)

		webhook.Metadata = metadata
		httpContext.Responses = []*http.Response{response(http.StatusNoContent, ""), response(http.StatusNoContent, "")}
		require.NoError(t, handler.Cleanup(ctx))
		require.Len(t, httpContext.Requests, 4)
		assert.Equal(t, http.MethodDelete, httpContext.Requests[2].Method)
		assert.Contains(t, httpContext.Requests[2].URL.Path, "/acme/api/hooks/")
		assert.Contains(t, httpContext.Requests[3].URL.Path, "/partner/web/hooks/")
	})

	t.Run("cleanup deletes every hook when one hook is already gone", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{
			response(http.StatusNotFound, `{"error":{"message":"not found"}}`),
			response(http.StatusNoContent, ""),
		}}
		webhook := &contexts.WebhookContext{Configuration: config, Metadata: &BitbucketWebhook{UUID: "{hook-api}", Hooks: []RepositoryWebhook{
			{Repository: "acme/api", UUID: "{hook-api}"},
			{Repository: "partner/web", UUID: "{hook-web}"},
		}}}

		require.NoError(t, handler.Cleanup(core.WebhookHandlerContext{HTTP: httpContext, Integration: integration, Webhook: webhook}))
		require.Len(t, httpContext.Requests, 2)
		assert.Contains(t, httpContext.Requests[1].URL.Path, "/partner/web/hooks/")
	})

	t.Run("cleanup tries every hook and reports each failure", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{
			response(http.StatusInternalServerError, `{}`),
			response(http.StatusNoContent, ""),
		}}
		webhook := &contexts.WebhookContext{Configuration: config, Metadata: &BitbucketWebhook{UUID: "{hook-api}", Hooks: []RepositoryWebhook{
			{Repository: "acme/api", UUID: "{hook-api}"},
			{Repository: "partner/web", UUID: "{hook-web}"},
		}}}

		err := handler.Cleanup(core.WebhookHandlerContext{HTTP: httpContext, Integration: integration, Webhook: webhook})
		require.ErrorContains(t, err, "acme/api")
		require.Len(t, httpContext.Requests, 2)
	})

	t.Run("removes the hooks it created when a repository fails", func(t *testing.T) {
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{
			response(http.StatusCreated, `{"uuid":"{hook-api}"}`),
			response(http.StatusForbidden, `{"error":{"message":"forbidden"}}`),
			response(http.StatusNoContent, ""),
		}}
		webhook := &contexts.WebhookContext{URL: "https://example.com/hook", Secret: []byte("secret"), Configuration: config}

		_, err := handler.Setup(core.WebhookHandlerContext{HTTP: httpContext, Integration: integration, Webhook: webhook})
		require.ErrorContains(t, err, "partner/web")
		require.Len(t, httpContext.Requests, 3)
		assert.Equal(t, http.MethodDelete, httpContext.Requests[2].Method)
		assert.Contains(t, httpContext.Requests[2].URL.Path, "/acme/api/hooks/")
	})

	t.Run("a Forge webhook stores every repository identity", func(t *testing.T) {
		bitbucketapp.SetSystemTokenSource(func(string) (string, time.Time, error) { return "token", time.Now().Add(time.Hour), nil })
		t.Cleanup(func() { bitbucketapp.SetSystemTokenSource(nil) })
		forge := &contexts.IntegrationContext{Metadata: map[string]any{
			"authType": AuthTypeForgeApp, "forgeInstallationId": "installation-1", "workspace": map[string]any{"slug": "acme"},
		}}
		httpContext := &contexts.HTTPContext{Responses: []*http.Response{
			response(http.StatusOK, `{"uuid":"{repo-api}","full_name":"acme/api"}`),
			response(http.StatusOK, `{"uuid":"{repo-web}","full_name":"partner/web"}`),
		}}
		webhook := &contexts.WebhookContext{Configuration: config}

		metadata, err := handler.Setup(core.WebhookHandlerContext{HTTP: httpContext, Integration: forge, Webhook: webhook})
		require.NoError(t, err)
		stored, ok := metadata.(*BitbucketWebhook)
		require.True(t, ok)
		assert.Equal(t, "{repo-api}", stored.RepositoryUUID)
		assert.Equal(t, "partner/web", stored.RepositoryFullNameFor("repo-web"))
		assert.Equal(t, "acme/api", stored.RepositoryFullNameFor("{repo-api}"))
	})
}

func TestBitbucketConfigurationSubscriptionChecksInstallationAndRepository(t *testing.T) {
	bitbucketapp.SetSystemTokenSource(func(string) (string, time.Time, error) { return "source-token", time.Now().Add(time.Hour), nil })
	t.Cleanup(func() { bitbucketapp.SetSystemTokenSource(nil) })
	for _, tc := range []struct {
		name, installation, repository string
		available                      bool
	}{
		{"selected repository", "source-installation", "selected-repository", true},
		{"different repository", "source-installation", "another-repository", false},
		{"different installation", "other-installation", "selected-repository", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			integration := &contexts.IntegrationContext{Metadata: map[string]any{"authType": AuthTypeForgeApp, "forgeInstallationId": tc.installation, "workspace": map[string]any{"slug": "acme"}}}
			httpContext := &contexts.HTTPContext{Responses: []*http.Response{{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"uuid":"{` + tc.repository + `}","full_name":"acme/config"}`))}}}
			webhook := &contexts.WebhookContext{Configuration: models.FactoryConfigurationSyncWebhookConfiguration{Type: models.WebhookTypeFactoryConfigurationSync, Provider: models.ProviderBitbucket, InstallationExternalID: "source-installation", RepositoryExternalID: "selected-repository", Repository: "acme/config"}}
			handler := &BitbucketWebhookHandler{}
			ctx := core.WebhookHandlerContext{Integration: integration, HTTP: httpContext, Webhook: webhook}
			metadata, err := handler.Setup(ctx)
			if !tc.available {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			subscription := metadata.(*BitbucketWebhook)
			require.Equal(t, "{selected-repository}", subscription.RepositoryUUID)
			require.Len(t, httpContext.Requests, 1)
			require.Equal(t, http.MethodGet, httpContext.Requests[0].Method, "Forge must use a local subscription")
			require.NoError(t, handler.Cleanup(ctx))
			require.Len(t, httpContext.Requests, 1, "disabling a local subscription needs no remote mutation")
		})
	}
}

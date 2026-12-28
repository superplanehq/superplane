package gitlab

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func GitlabMockResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(bytes.NewBufferString(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}
}

func Test__GitLab__Sync(t *testing.T) {
	g := &GitLab{}

	t.Run("personal access token - success", func(t *testing.T) {
		ctx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"authType":    AuthTypePersonalAccessToken,
				"accessToken": "pat-123",
				"groupId":     "123",
				"baseUrl":     "https://gitlab.com",
			},
		}

		mockHTTP := &contexts.HTTPContext{
			Responses: []*http.Response{
				GitlabMockResponse(http.StatusOK, `{"id": 1}`),
				GitlabMockResponse(http.StatusOK, `[{"id": 1, "path_with_namespace": "group/project1", "web_url": "https://gitlab.com/group/project1"}]`),
			},
		}

		err := g.Sync(core.SyncContext{
			Configuration: ctx.Configuration,
			Integration:   ctx,
			HTTP:          mockHTTP,
			Logger:        logrus.NewEntry(logrus.New()),
		})

		require.NoError(t, err)
		assert.Equal(t, "ready", ctx.State)

		require.Len(t, mockHTTP.Requests, 2)
		assert.Equal(t, "https://gitlab.com/api/v4/user", mockHTTP.Requests[0].URL.String())
		assert.Equal(t, "https://gitlab.com/api/v4/groups/123/projects?include_subgroups=true&per_page=100&page=1", mockHTTP.Requests[1].URL.String())
	})

	t.Run("personal access token - missing token - error state", func(t *testing.T) {
		ctx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"authType":    AuthTypePersonalAccessToken,
				"groupId":     "123",
				"accessToken": "",
			},
		}

		err := g.Sync(core.SyncContext{
			Configuration: ctx.Configuration,
			Integration:   ctx,
		})

		require.Error(t, err)
		assert.Contains(t, err.Error(), "access token is required")
		assert.Empty(t, ctx.State)
		assert.Nil(t, ctx.BrowserAction)
	})

	t.Run("oauth sync does not start authorization", func(t *testing.T) {
		ctx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"authType":     AuthTypeAppOAuth,
				"clientId":     "id",
				"clientSecret": "secret",
			},
		}

		err := g.Sync(core.SyncContext{
			Configuration: ctx.Configuration,
			Integration:   ctx,
		})

		require.NoError(t, err)
		assert.Nil(t, ctx.BrowserAction)
		assert.Nil(t, ctx.Metadata)
	})

	t.Run("oauth - has tokens - success", func(t *testing.T) {
		ctx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"authType":     AuthTypeAppOAuth,
				"groupId":      "123",
				"clientId":     "id",
				"clientSecret": "secret",
			},
			CurrentSecrets: map[string]core.IntegrationSecret{
				OAuthAccessToken:  {Name: OAuthAccessToken, Value: []byte("access-token")},
				OAuthRefreshToken: {Name: OAuthRefreshToken, Value: []byte("refresh-token")},
			},
		}

		mockHTTP := &contexts.HTTPContext{
			Responses: []*http.Response{
				GitlabMockResponse(http.StatusOK, `{
					"access_token": "new-access-token",
					"refresh_token": "new-refresh-token",
					"expires_in": 7200,
					"token_type": "Bearer"
				}`),
				GitlabMockResponse(http.StatusOK, `{"id": 1, "name": "John Doe", "username": "johndoe"}`),
				GitlabMockResponse(http.StatusOK, `[{"id": 1, "path_with_namespace": "group/project1", "web_url": "https://gitlab.com/group/project1"}]`),
			},
		}

		err := g.Sync(core.SyncContext{
			Configuration: ctx.Configuration,
			Integration:   ctx,
			HTTP:          mockHTTP,
			Logger:        logrus.NewEntry(logrus.New()),
		})

		require.NoError(t, err)
		assert.Equal(t, "ready", ctx.State)

		require.Len(t, mockHTTP.Requests, 3)
		assert.Equal(t, "https://gitlab.com/oauth/token", mockHTTP.Requests[0].URL.String())
		assert.Equal(t, "https://gitlab.com/api/v4/user", mockHTTP.Requests[1].URL.String())
		assert.Equal(t, "https://gitlab.com/api/v4/groups/123/projects?include_subgroups=true&per_page=100&page=1", mockHTTP.Requests[2].URL.String())
	})

	t.Run("oauth - access token present but no refresh token - success", func(t *testing.T) {
		ctx := &contexts.IntegrationContext{
			Configuration: map[string]any{
				"authType":     AuthTypeAppOAuth,
				"groupId":      "123",
				"clientId":     "id",
				"clientSecret": "secret",
			},
			CurrentSecrets: map[string]core.IntegrationSecret{
				OAuthAccessToken: {Name: OAuthAccessToken, Value: []byte("existing-access-token")},
			},
		}

		mockHTTP := &contexts.HTTPContext{
			Responses: []*http.Response{
				// No token refresh request expected
				GitlabMockResponse(http.StatusOK, `{"id": 1}`),
				GitlabMockResponse(http.StatusOK, `[{"id": 1, "path_with_namespace": "group/project1", "web_url": "https://gitlab.com/group/project1"}]`),
			},
		}

		err := g.Sync(core.SyncContext{
			Configuration: ctx.Configuration,
			Integration:   ctx,
			HTTP:          mockHTTP,
			Logger:        logrus.NewEntry(logrus.New()),
		})

		require.NoError(t, err)
		assert.Equal(t, "ready", ctx.State)

		// Verification: Should skip token endpoint and go straight to API calls
		require.Len(t, mockHTTP.Requests, 2)
		assert.Equal(t, "https://gitlab.com/api/v4/user", mockHTTP.Requests[0].URL.String())
		assert.Equal(t, "https://gitlab.com/api/v4/groups/123/projects?include_subgroups=true&per_page=100&page=1", mockHTTP.Requests[1].URL.String())
	})

	t.Run("error cases", func(t *testing.T) {
		t.Run("missing authType", func(t *testing.T) {
			ctx := &contexts.IntegrationContext{
				Configuration: map[string]any{},
			}
			err := g.Sync(core.SyncContext{
				Configuration: ctx.Configuration,
				Integration:   ctx,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "authType is required")
		})

		t.Run("unknown authType", func(t *testing.T) {
			ctx := &contexts.IntegrationContext{
				Configuration: map[string]any{"authType": "unknown"},
			}
			err := g.Sync(core.SyncContext{
				Configuration: ctx.Configuration,
				Integration:   ctx,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "unknown authType")
		})
	})
}

func Test__GitLab__BaseURLNormalization(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"gitlab.com", "https://gitlab.com"},
		{"http://gitlab.com", "http://gitlab.com"},
		{"https://gitlab.com", "https://gitlab.com"},
		{"https://gitlab.com/", "https://gitlab.com"},
		{"", "https://gitlab.com"},
	}

	for _, tc := range tests {
		t.Run(tc.input, func(t *testing.T) {
			assert.Equal(t, tc.expected, normalizeBaseURL(tc.input))
		})
	}
}

func gitlabHeaders(event, token string) http.Header {
	headers := http.Header{}
	if event != "" {
		headers.Set("X-Gitlab-Event", event)
	}

	if token != "" {
		headers.Set("X-Gitlab-Token", token)
	}

	return headers
}

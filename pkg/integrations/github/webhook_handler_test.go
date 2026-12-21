package github

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
)

func TestGitHubConfigurationSyncWebhookRecovery(t *testing.T) {
	configureSyncWebhookApp(t)
	callback := "https://app.example/api/v1/webhooks/sync-id"
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
			listed := `[{"id":12,"config":{"url":"` + callback + `-other"}}]`
			method := http.MethodPost
			path := "/repos/acme/config/hooks"
			if existing {
				listed = `[{"id":12,"config":{"url":"` + callback + `-other"}},{"id":456,"events":["issues"],"config":{"url":"` + callback + `"}}]`
				method = http.MethodPatch
				path += "/456"
			}
			httpCtx := &contexts.HTTPContext{Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusCreated, `{"token":"restricted-token","expires_at":"2099-01-01T00:00:00Z"}`),
				mocks.GitHubResponse(http.StatusOK, `{"id":99,"full_name":"acme/config"}`),
				mocks.GitHubResponse(http.StatusOK, listed),
				mocks.GitHubResponse(http.StatusOK, `{"id":456,"name":"web"}`),
			}}
			metadata, err := (&GitHubWebhookHandler{}).Setup(core.WebhookHandlerContext{
				HTTP: httpCtx, Integration: &contexts.IntegrationContext{},
				Webhook: &contexts.WebhookContext{URL: callback, Secret: []byte("sync-secret"), Configuration: syncWebhookConfiguration()},
			})
			require.NoError(t, err)
			assert.Equal(t, &Webhook{ID: 456, WebhookName: "web"}, metadata)
			require.Len(t, httpCtx.Requests, 4)
			assert.Equal(t, "/app/installations/42/access_tokens", httpCtx.Requests[0].URL.Path)
			var token map[string]any
			require.NoError(t, json.NewDecoder(httpCtx.Requests[0].Body).Decode(&token))
			assert.Equal(t, []any{float64(99)}, token["repository_ids"])
			assert.Equal(t, map[string]any{"metadata": "read", "repository_hooks": "write"}, token["permissions"])
			assert.Equal(t, method, httpCtx.Requests[3].Method)
			assert.Equal(t, path, httpCtx.Requests[3].URL.Path)
			var hook map[string]any
			require.NoError(t, json.NewDecoder(httpCtx.Requests[3].Body).Decode(&hook))
			assert.Equal(t, []any{"push"}, hook["events"])
			assert.Equal(t, true, hook["active"])
			assert.Equal(t, "sync-secret", hook["config"].(map[string]any)["secret"])
		})
	}
}

func TestGitHubConfigurationSyncWebhookCleanupWithoutGrant(t *testing.T) {
	configureSyncWebhookApp(t)
	for _, status := range []int{http.StatusNoContent, http.StatusNotFound, http.StatusForbidden} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			httpCtx := &contexts.HTTPContext{Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusCreated, `{"token":"restricted-token","expires_at":"2099-01-01T00:00:00Z"}`),
				mocks.GitHubResponse(http.StatusOK, `{"id":99,"full_name":"acme/renamed"}`),
				mocks.GitHubResponse(status, `{"message":"response"}`),
			}}
			err := (&GitHubWebhookHandler{}).Cleanup(core.WebhookHandlerContext{
				HTTP: httpCtx, Integration: &contexts.IntegrationContext{},
				Webhook: &contexts.WebhookContext{URL: "https://app.example/api/v1/webhooks/sync-id", Configuration: syncWebhookConfiguration(), Metadata: Webhook{ID: 456}},
			})
			if status == http.StatusForbidden {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Len(t, httpCtx.Requests, 3)
			assert.Equal(t, "/repos/acme/renamed/hooks/456", httpCtx.Requests[2].URL.Path)
		})
	}
}

func TestGitHubConfigurationSyncWebhookCleanupMissingResources(t *testing.T) {
	configureSyncWebhookApp(t)
	for _, stage := range []string{"installation token", "repository"} {
		for _, status := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusInternalServerError} {
			t.Run(fmt.Sprintf("%s/%d", stage, status), func(t *testing.T) {
				responses := []*http.Response{}
				if stage == "repository" {
					responses = append(responses, mocks.GitHubResponse(http.StatusCreated, `{"token":"restricted-token","expires_at":"2099-01-01T00:00:00Z"}`))
				}
				responses = append(responses, mocks.GitHubResponse(status, `{"message":"response"}`))
				httpCtx := &contexts.HTTPContext{Responses: responses}
				err := (&GitHubWebhookHandler{}).Cleanup(core.WebhookHandlerContext{
					HTTP: httpCtx, Integration: &contexts.IntegrationContext{},
					Webhook: &contexts.WebhookContext{Configuration: syncWebhookConfiguration(), Metadata: Webhook{ID: 456}},
				})
				if status == http.StatusNotFound {
					require.NoError(t, err)
				} else {
					require.Error(t, err)
				}
				expectedRequests := 1
				if stage == "repository" {
					expectedRequests = 2
				}
				require.Len(t, httpCtx.Requests, expectedRequests)
				assert.Equal(t, "/app/installations/42/access_tokens", httpCtx.Requests[0].URL.Path)
				if stage == "repository" {
					assert.Equal(t, "/repositories/99", httpCtx.Requests[1].URL.Path)
				}
			})
		}
	}
}

func syncWebhookConfiguration() map[string]any {
	return map[string]any{"type": models.WebhookTypeFactoryConfigurationSync, "installationID": int64(42), "repositoryID": int64(99), "repository": "acme/config"}
}

func configureSyncWebhookApp(t *testing.T) {
	t.Helper()
	t.Setenv(config.EnvGitHubAppID, "12345")
	t.Setenv(config.EnvGitHubAppSlug, "superplane")
	t.Setenv(config.EnvGitHubAppPrivateKey, string(githubPrivateKeyPEM(t)))
	t.Setenv(config.EnvGitHubAppWebhookSecret, "app-secret")
}

func Test__GitHubWebhookHandler__Setup(t *testing.T) {
	t.Run("registers a repository hook", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusCreated, `{"id":456,"name":"web"}`),
			},
		}

		metadata, err := (&GitHubWebhookHandler{}).Setup(core.WebhookHandlerContext{
			HTTP:        httpCtx,
			Integration: mocks.IntegrationContextForNewSetupFlow(),
			Webhook: &contexts.WebhookContext{
				URL:           "https://app.example/api/v1/webhooks/webhook-id",
				Secret:        []byte("local-webhook-secret"),
				Configuration: common.WebhookConfiguration{EventType: "pull_request", Repository: "hello"},
			},
		})

		require.NoError(t, err)
		assert.Equal(t, &Webhook{ID: 456, WebhookName: "web"}, metadata)
		require.Len(t, httpCtx.Requests, 1)
		assert.Equal(t, http.MethodPost, httpCtx.Requests[0].Method)
		assert.Equal(t, "/repos/testhq/hello/hooks", httpCtx.Requests[0].URL.Path)
	})

	t.Run("registers one hook per workspace repository", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusCreated, `{"id":456,"name":"web"}`),
				mocks.GitHubResponse(http.StatusCreated, `{"id":457,"name":"web"}`),
			},
		}

		metadata, err := (&GitHubWebhookHandler{}).Setup(core.WebhookHandlerContext{
			HTTP:        httpCtx,
			Integration: mocks.IntegrationContextForNewSetupFlow(),
			Webhook: &contexts.WebhookContext{
				URL:    "https://app.example/api/v1/webhooks/webhook-id",
				Secret: []byte("local-webhook-secret"),
				Configuration: common.WebhookConfiguration{
					EventType:    "pull_request",
					Repository:   "testhq/hello",
					Repositories: []string{"testhq/hello", "testhq/world"},
				},
			},
		})

		require.NoError(t, err)
		assert.Equal(t, &Webhook{
			ID:          456,
			WebhookName: "web",
			Hooks: []RepositoryWebhook{
				{Repository: "testhq/hello", ID: 456, Name: "web"},
				{Repository: "testhq/world", ID: 457, Name: "web"},
			},
		}, metadata)
		require.Len(t, httpCtx.Requests, 2)
		assert.Equal(t, "/repos/testhq/hello/hooks", httpCtx.Requests[0].URL.Path)
		assert.Equal(t, "/repos/testhq/world/hooks", httpCtx.Requests[1].URL.Path)
	})

	t.Run("removes created hooks when a later repository fails", func(t *testing.T) {
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusCreated, `{"id":456,"name":"web"}`),
				mocks.GitHubResponse(http.StatusForbidden, `{"message":"Forbidden"}`),
				mocks.GitHubResponse(http.StatusNoContent, ""),
			},
		}

		_, err := (&GitHubWebhookHandler{}).Setup(core.WebhookHandlerContext{
			HTTP:        httpCtx,
			Integration: mocks.IntegrationContextForNewSetupFlow(),
			Webhook: &contexts.WebhookContext{
				URL:    "https://app.example/api/v1/webhooks/webhook-id",
				Secret: []byte("local-webhook-secret"),
				Configuration: common.WebhookConfiguration{
					EventType:    "pull_request",
					Repositories: []string{"testhq/hello", "testhq/world"},
				},
			},
		})

		require.Error(t, err)
		require.Len(t, httpCtx.Requests, 3)
		assert.Equal(t, http.MethodDelete, httpCtx.Requests[2].Method)
		assert.Equal(t, "/repos/testhq/hello/hooks/456", httpCtx.Requests[2].URL.Path)
	})

	// Hosted GitHub App metadata must not skip hook registration. The App
	// webhook endpoint no longer delivers repository events to nodes.
	t.Run("does not skip hook registration for hosted app metadata", func(t *testing.T) {
		t.Setenv(config.EnvGitHubAppID, "12345")
		t.Setenv(config.EnvGitHubAppSlug, "superplane")
		t.Setenv(config.EnvGitHubAppPrivateKey, "private-key")
		t.Setenv(config.EnvGitHubAppWebhookSecret, "app-webhook-secret")

		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusCreated, `{"id":789,"name":"web"}`),
			},
		}
		integrationCtx := mocks.IntegrationContextForNewSetupFlow()
		integrationCtx.Metadata = map[string]any{"hostedApp": true}

		metadata, err := (&GitHubWebhookHandler{}).Setup(core.WebhookHandlerContext{
			HTTP:        httpCtx,
			Integration: integrationCtx,
			Webhook: &contexts.WebhookContext{
				URL:           "https://app.example/api/v1/webhooks/webhook-id",
				Secret:        []byte("local-webhook-secret"),
				Configuration: common.WebhookConfiguration{EventType: "pull_request", Repository: "hello"},
			},
		})

		require.NoError(t, err)
		assert.Equal(t, &Webhook{ID: 789, WebhookName: "web"}, metadata)
		require.Len(t, httpCtx.Requests, 1)
		assert.Equal(t, "/repos/testhq/hello/hooks", httpCtx.Requests[0].URL.Path)
	})
}

func Test__GitHubWebhookHandler__CompareConfig(t *testing.T) {
	handler := &GitHubWebhookHandler{}

	testCases := []struct {
		name        string
		configA     any
		configB     any
		expectEqual bool
		expectError bool
	}{
		{
			name:        "sync hook cannot be adopted by automation",
			configA:     syncWebhookConfiguration(),
			configB:     common.WebhookConfiguration{EventType: "push", Repository: "acme/config"},
			expectEqual: false,
		},
		{
			name:        "sync identity ignores repository rename",
			configA:     syncWebhookConfiguration(),
			configB:     map[string]any{"type": models.WebhookTypeFactoryConfigurationSync, "installationID": int64(42), "repositoryID": int64(99), "repository": "acme/renamed"},
			expectEqual: true,
		},
		{
			name: "identical configurations",
			configA: common.WebhookConfiguration{
				EventType:  "push",
				Repository: "superplane",
			},
			configB: common.WebhookConfiguration{
				EventType:  "push",
				Repository: "superplane",
			},
			expectEqual: true,
			expectError: false,
		},
		{
			name: "different event types",
			configA: common.WebhookConfiguration{
				EventType:  "push",
				Repository: "superplane",
			},
			configB: common.WebhookConfiguration{
				EventType:  "pull_request",
				Repository: "superplane",
			},
			expectEqual: false,
			expectError: false,
		},
		{
			name: "different repositories",
			configA: common.WebhookConfiguration{
				EventType:  "push",
				Repository: "superplane",
			},
			configB: common.WebhookConfiguration{
				EventType:  "push",
				Repository: "other-repo",
			},
			expectEqual: false,
			expectError: false,
		},
		{
			name: "both fields different",
			configA: common.WebhookConfiguration{
				EventType:  "push",
				Repository: "superplane",
			},
			configB: common.WebhookConfiguration{
				EventType:  "issues",
				Repository: "other-repo",
			},
			expectEqual: false,
			expectError: false,
		},
		{
			name: "comparing map representations",
			configA: map[string]any{
				"eventType":  "push",
				"repository": "superplane",
			},
			configB: map[string]any{
				"eventType":  "push",
				"repository": "superplane",
			},
			expectEqual: true,
			expectError: false,
		},
		{
			name: "same repository set in a different order and case",
			configA: common.WebhookConfiguration{
				EventType:    "pull_request",
				Repositories: []string{"acme/api", "acme/web"},
			},
			configB: common.WebhookConfiguration{
				EventType:    "pull_request",
				Repositories: []string{"Acme/Web", "acme/api"},
			},
			expectEqual: true,
		},
		{
			name: "repository set gains a repository",
			configA: common.WebhookConfiguration{
				EventType:    "pull_request",
				Repositories: []string{"acme/api"},
			},
			configB: common.WebhookConfiguration{
				EventType:    "pull_request",
				Repositories: []string{"acme/api", "acme/web"},
			},
			expectEqual: false,
		},
		{
			name: "single repository differs from a repository set",
			configA: common.WebhookConfiguration{
				EventType:  "pull_request",
				Repository: "acme/api",
			},
			configB: common.WebhookConfiguration{
				EventType:    "pull_request",
				Repository:   "acme/api",
				Repositories: []string{"acme/api", "acme/web"},
			},
			expectEqual: false,
		},
		{
			name:    "invalid first configuration",
			configA: "invalid",
			configB: common.WebhookConfiguration{
				EventType:  "push",
				Repository: "superplane",
			},
			expectEqual: false,
			expectError: true,
		},
		{
			name: "invalid second configuration",
			configA: common.WebhookConfiguration{
				EventType:  "push",
				Repository: "superplane",
			},
			configB:     "invalid",
			expectEqual: false,
			expectError: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			equal, err := handler.CompareConfig(tc.configA, tc.configB)

			if tc.expectError {
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			assert.Equal(t, tc.expectEqual, equal)
		})
	}
}

func Test__GitHubWebhookHandler__Cleanup(t *testing.T) {
	t.Run("ignores missing hook", func(t *testing.T) {
		handler := &GitHubWebhookHandler{}
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusNotFound, `{"message":"Not Found"}`),
			},
		}

		err := handler.Cleanup(core.WebhookHandlerContext{
			HTTP:        httpCtx,
			Integration: mocks.IntegrationContextForNewSetupFlow(),
			Webhook: &contexts.WebhookContext{
				Metadata:      Webhook{ID: 123},
				Configuration: common.WebhookConfiguration{Repository: "hello"},
			},
		})

		require.NoError(t, err)
		require.Len(t, httpCtx.Requests, 1)
		assert.Equal(t, http.MethodDelete, httpCtx.Requests[0].Method)
		assert.Equal(t, "/repos/testhq/hello/hooks/123", httpCtx.Requests[0].URL.Path)
	})

	t.Run("removes the hook in every workspace repository", func(t *testing.T) {
		handler := &GitHubWebhookHandler{}
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusNoContent, ""),
				mocks.GitHubResponse(http.StatusNotFound, `{"message":"Not Found"}`),
			},
		}

		err := handler.Cleanup(core.WebhookHandlerContext{
			HTTP:        httpCtx,
			Integration: mocks.IntegrationContextForNewSetupFlow(),
			Webhook: &contexts.WebhookContext{
				Metadata: map[string]any{
					"id":   123,
					"name": "web",
					"hooks": []any{
						map[string]any{"repository": "testhq/hello", "id": 123, "name": "web"},
						map[string]any{"repository": "testhq/world", "id": 124, "name": "web"},
					},
				},
				Configuration: common.WebhookConfiguration{
					Repository:   "testhq/hello",
					Repositories: []string{"testhq/hello", "testhq/world"},
				},
			},
		})

		require.NoError(t, err)
		require.Len(t, httpCtx.Requests, 2)
		assert.Equal(t, "/repos/testhq/hello/hooks/123", httpCtx.Requests[0].URL.Path)
		assert.Equal(t, "/repos/testhq/world/hooks/124", httpCtx.Requests[1].URL.Path)
	})

	t.Run("does not skip hook removal for hosted app metadata", func(t *testing.T) {
		handler := &GitHubWebhookHandler{}
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusNoContent, ""),
			},
		}
		integrationCtx := mocks.IntegrationContextForNewSetupFlow()
		integrationCtx.Metadata = map[string]any{"hostedApp": true}

		err := handler.Cleanup(core.WebhookHandlerContext{
			HTTP:        httpCtx,
			Integration: integrationCtx,
			Webhook: &contexts.WebhookContext{
				Metadata:      Webhook{ID: 123},
				Configuration: common.WebhookConfiguration{Repository: "hello"},
			},
		})

		require.NoError(t, err)
		require.Len(t, httpCtx.Requests, 1)
		assert.Equal(t, http.MethodDelete, httpCtx.Requests[0].Method)
		assert.Equal(t, "/repos/testhq/hello/hooks/123", httpCtx.Requests[0].URL.Path)
	})

	t.Run("ignores missing app installation during token refresh", func(t *testing.T) {
		handler := &GitHubWebhookHandler{}
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusNotFound, `{"message":"Not Found"}`),
			},
		}

		err := handler.Cleanup(core.WebhookHandlerContext{
			HTTP:        httpCtx,
			Integration: mocks.IntegrationContextForLegacySetupFlow(githubPrivateKeyPEM(t)),
			Webhook: &contexts.WebhookContext{
				Metadata:      Webhook{ID: 123},
				Configuration: common.WebhookConfiguration{Repository: "hello"},
			},
		})

		require.NoError(t, err)
		require.Len(t, httpCtx.Requests, 1)
		assert.Equal(t, http.MethodPost, httpCtx.Requests[0].Method)
		assert.Equal(t, "/app/installations/67890/access_tokens", httpCtx.Requests[0].URL.Path)
	})
}

func githubPrivateKeyPEM(t *testing.T) []byte {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
}

package common

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/test/support/contexts"
	mocks "github.com/superplanehq/superplane/test/support/mocks/github"
)

func TestFindRepositoryInScopeUsesExactEnterpriseLookup(t *testing.T) {
	integration := mocks.IntegrationContextForNewSetupFlow()
	integration.CurrentProperties[PropertyHost] = "acme.ghe.com"
	integration.CurrentProperties[PropertyOwner] = "acme"
	integration.CurrentProperties[PropertyOwnerType] = OwnerTypeOrganization
	httpCtx := &contexts.HTTPContext{ResponsesByPath: map[string][]*http.Response{
		"/repos/ACME/api": {mocks.GitHubResponse(http.StatusOK, `{"id":42,"full_name":"acme/api","default_branch":"main"}`)},
	}}
	client, err := NewClient(integration, httpCtx)
	require.NoError(t, err)
	repository, err := client.FindRepositoryInScope(t.Context(), "ACME/api")
	require.NoError(t, err)
	require.EqualValues(t, 42, repository.GetID())

	repository, err = client.FindRepositoryInScope(t.Context(), "other/api")
	require.NoError(t, err)
	require.Nil(t, repository)
	require.Len(t, httpCtx.Requests, 1)
}

func TestFindRepositoryInScopeChecksGitHubAppGrants(t *testing.T) {
	key := testPrivateKeyPEM(t)
	host, err := ParseHost("acme.ghe.com")
	require.NoError(t, err)
	for _, tc := range []struct {
		name           string
		installationID int64
		grantedRepoIDs []int64
		allowed        bool
	}{
		{name: "installed repository", installationID: 67890, allowed: true},
		{name: "different installation", installationID: 12},
		{name: "outside the workspace grants", installationID: 67890, grantedRepoIDs: []int64{17}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			httpCtx := &contexts.HTTPContext{ResponsesByPath: map[string][]*http.Response{
				"/repos/acme/api/installation":           {mocks.GitHubResponse(http.StatusOK, fmt.Sprintf(`{"id":%d}`, tc.installationID))},
				"/app/installations/67890/access_tokens": {mocks.GitHubResponse(http.StatusCreated, fmt.Sprintf(`{"token":"test-installation-token","expires_at":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339)))},
				"/repos/acme/api":                        {mocks.GitHubResponse(http.StatusOK, `{"id":42,"full_name":"acme/api"}`)},
			}}
			client, err := newAppClient(httpCtx, host, "acme", OwnerTypeOrganization, 12345, 67890, key, tc.grantedRepoIDs)
			require.NoError(t, err)
			repository, err := client.FindRepositoryInScope(t.Context(), "acme/api")
			require.NoError(t, err)
			if tc.allowed {
				require.EqualValues(t, 42, repository.GetID())
			} else {
				require.Nil(t, repository)
			}
		})
	}
}

func Test__EnsureRepoInMetadata__NewSetupFlow(t *testing.T) {
	t.Run("repository is required", func(t *testing.T) {
		integrationCtx := mocks.IntegrationContextForNewSetupFlow()

		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusOK, `{
					"id": 123456,
					"name": "hello",
					"html_url": "https://github.com/testhq/hello"
				}`),
			},
		}

		err := EnsureRepoInMetadata(
			&contexts.MetadataContext{},
			integrationCtx,
			httpCtx,
			map[string]any{"repository": ""},
		)

		require.ErrorContains(t, err, "repository is required")
	})

	t.Run("repository is not accessible", func(t *testing.T) {
		integrationCtx := mocks.IntegrationContextForNewSetupFlow()
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusNotFound, `{"message":"Not Found"}`),
			},
		}

		err := EnsureRepoInMetadata(
			&contexts.MetadataContext{},
			integrationCtx,
			httpCtx,
			map[string]any{"repository": "world"},
		)

		require.ErrorContains(t, err, "failed to find repository")
		require.Len(t, httpCtx.Requests, 1)
		assert.Equal(t, http.MethodGet, httpCtx.Requests[0].Method)
		assert.Equal(t, "/repos/testhq/world", httpCtx.Requests[0].URL.Path)
		assert.Equal(t, "Bearer test-token", httpCtx.Requests[0].Header.Get("Authorization"))
	})

	t.Run("repository exists and is saved in metadata", func(t *testing.T) {
		integrationCtx := mocks.IntegrationContextForNewSetupFlow()
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(http.StatusOK, `{
					"id": 123456,
					"name": "hello",
					"html_url": "https://github.com/testhq/hello"
				}`),
			},
		}

		nodeMetadataCtx := &contexts.MetadataContext{}
		err := EnsureRepoInMetadata(
			nodeMetadataCtx,
			integrationCtx,
			httpCtx,
			map[string]any{"repository": "hello"},
		)

		require.NoError(t, err)

		helloRepo := Repository{ID: 123456, Name: "hello", URL: "https://github.com/testhq/hello"}
		require.Equal(t, nodeMetadataCtx.Get(), NodeMetadata{Repository: &helloRepo})
		assert.Equal(t, http.MethodGet, httpCtx.Requests[0].Method)
		assert.Equal(t, "/repos/testhq/hello", httpCtx.Requests[0].URL.Path)
		assert.Equal(t, "Bearer test-token", httpCtx.Requests[0].Header.Get("Authorization"))
	})
}

func Test__EnsureRepoInMetadata__LegacySetupFlow(t *testing.T) {
	t.Run("repository is required", func(t *testing.T) {
		integrationCtx := mocks.IntegrationContextForLegacySetupFlow(testPrivateKeyPEM(t))

		err := EnsureRepoInMetadata(
			&contexts.MetadataContext{},
			integrationCtx,
			&contexts.HTTPContext{},
			map[string]any{"repository": ""},
		)

		require.ErrorContains(t, err, "repository is required")
	})

	t.Run("repository is not accessible", func(t *testing.T) {
		integrationCtx := mocks.IntegrationContextForLegacySetupFlow(testPrivateKeyPEM(t))
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(
					http.StatusCreated,
					fmt.Sprintf(`{"token":"test-installation-token","expires_at":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339)),
				),
				mocks.GitHubResponse(http.StatusNotFound, `{"message":"Not Found"}`),
			},
		}

		err := EnsureRepoInMetadata(
			&contexts.MetadataContext{},
			integrationCtx,
			httpCtx,
			map[string]any{"repository": "world"},
		)

		require.ErrorContains(t, err, "failed to find repository")
		require.Len(t, httpCtx.Requests, 2)
		assert.Equal(t, http.MethodPost, httpCtx.Requests[0].Method)
		assert.Equal(t, "/app/installations/67890/access_tokens", httpCtx.Requests[0].URL.Path)
		assert.Equal(t, http.MethodGet, httpCtx.Requests[1].Method)
		assert.Equal(t, "/repos/testhq/world", httpCtx.Requests[1].URL.Path)
		assert.Equal(t, "token test-installation-token", httpCtx.Requests[1].Header.Get("Authorization"))
	})

	t.Run("repository exists and is saved in metadata", func(t *testing.T) {
		integrationCtx := mocks.IntegrationContextForLegacySetupFlow(testPrivateKeyPEM(t))
		httpCtx := &contexts.HTTPContext{
			Responses: []*http.Response{
				mocks.GitHubResponse(
					http.StatusCreated,
					fmt.Sprintf(`{"token":"test-installation-token","expires_at":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339)),
				),
				mocks.GitHubResponse(http.StatusOK, `{
					"id": 123456,
					"name": "hello",
					"html_url": "https://github.com/testhq/hello"
				}`),
			},
		}

		nodeMetadataCtx := &contexts.MetadataContext{}
		err := EnsureRepoInMetadata(
			nodeMetadataCtx,
			integrationCtx,
			httpCtx,
			map[string]any{"repository": "hello"},
		)

		require.NoError(t, err)

		helloRepo := Repository{ID: 123456, Name: "hello", URL: "https://github.com/testhq/hello"}
		require.Equal(t, nodeMetadataCtx.Get(), NodeMetadata{Repository: &helloRepo})
		require.Len(t, httpCtx.Requests, 2)
		assert.Equal(t, http.MethodPost, httpCtx.Requests[0].Method)
		assert.Equal(t, "/app/installations/67890/access_tokens", httpCtx.Requests[0].URL.Path)
		assert.Equal(t, http.MethodGet, httpCtx.Requests[1].Method)
		assert.Equal(t, "/repos/testhq/hello", httpCtx.Requests[1].URL.Path)
		assert.Equal(t, "token test-installation-token", httpCtx.Requests[1].Header.Get("Authorization"))
	})
}

func testPrivateKeyPEM(t *testing.T) []byte {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	return pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})
}

func Test__EnsureRepoInMetadata__acceptsOwnerRepo(t *testing.T) {
	integrationCtx := mocks.IntegrationContextForNewSetupFlow()
	httpCtx := &contexts.HTTPContext{
		Responses: []*http.Response{
			mocks.GitHubResponse(http.StatusOK, `{
				"id": 99,
				"name": "vhdl-ethernet",
				"full_name": "forestileao/vhdl-ethernet",
				"html_url": "https://github.com/forestileao/vhdl-ethernet"
			}`),
		},
	}

	nodeMetadataCtx := &contexts.MetadataContext{}
	err := EnsureRepoInMetadata(
		nodeMetadataCtx,
		integrationCtx,
		httpCtx,
		map[string]any{"repository": "forestileao/vhdl-ethernet"},
	)

	require.NoError(t, err)
	require.Len(t, httpCtx.Requests, 1)
	// Must not prepend the integration owner onto an owner/repo value.
	assert.Equal(t, "/repos/forestileao/vhdl-ethernet", httpCtx.Requests[0].URL.Path)
	require.Equal(t, nodeMetadataCtx.Get(), NodeMetadata{Repository: &Repository{
		ID:   99,
		Name: "forestileao/vhdl-ethernet",
		URL:  "https://github.com/forestileao/vhdl-ethernet",
	}})
}

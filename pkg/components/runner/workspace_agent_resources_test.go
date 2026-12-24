package runner_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/mcp"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/contexts"
	"gorm.io/gorm"
)

func TestAttachWorkspaceAgentResourcesRefreshesOAuthTokenThatWillNotLastTheRun(t *testing.T) {
	t.Run("long run refreshes a short token", func(t *testing.T) {
		servers, calls := attachOAuthWorkspaceMCP(t, "https://mcp.example.com", 3*time.Minute, 3600)
		require.Len(t, servers, 1)
		assert.Equal(t, "Bearer fresh-access", servers[0].Headers["Authorization"])
		assert.Equal(t, 1, calls)
	})

	t.Run("short run reuses a token that outlasts it", func(t *testing.T) {
		servers, calls := attachOAuthWorkspaceMCP(t, "https://mcp.example.com/mcp", 3*time.Minute, 60)
		require.Len(t, servers, 1)
		assert.Equal(t, "https://mcp.example.com/mcp", servers[0].URL)
		assert.Equal(t, "Bearer cached-access", servers[0].Headers["Authorization"])
		assert.Zero(t, calls)
	})

	t.Run("unrelated grant omits the server and credentials", func(t *testing.T) {
		servers, calls := attachOAuthWorkspaceMCP(t, "https://other.example/mcp", 3*time.Minute, 60)
		assert.Empty(t, servers)
		assert.Zero(t, calls)
	})
}

func setupWorkspaceAgentResources(t *testing.T) *support.ResourceRegistry {
	t.Helper()
	r := support.Setup(t)
	crypto.SetProcessEncryptor(r.Encryptor)
	t.Cleanup(func() { crypto.SetProcessEncryptor(nil) })
	return r
}

type workspaceOAuthMCPServer struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`
}

func attachOAuthWorkspaceMCP(t *testing.T, advertisedResource string, expiresIn time.Duration, timeoutSeconds int) ([]workspaceOAuthMCPServer, int) {
	t.Helper()
	r := setupWorkspaceAgentResources(t)
	t.Setenv("NO_ENCRYPTION", "yes")
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "sentry", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 " \thttps://mcp.example.com/mcp \n",
		Auth:                models.FactoryAgentResourceAuthOAuth,
		ToolsDefaultApplied: true,
	})
	require.NoError(t, err)
	require.NoError(t, resource.SetOAuthMetadata(db, models.FactoryAgentResourceOAuthMetadata{
		TokenEndpoint:        "https://example.com/oauth/token",
		ClientID:             "client-1",
		Resource:             advertisedResource,
		AccessTokenExpiresAt: time.Now().Add(expiresIn).UTC().Format(time.RFC3339),
		GrantVerified:        true,
	}))
	require.NoError(t, resource.SetOAuthStatus(db, models.FactoryAgentResourceOAuthConnected, "", nil))
	encryptor := r.Encryptor
	require.NoError(t, storeWorkspaceOAuthSecret(t, encryptor, db, resource, models.FactoryAgentResourceSecretAccessToken, "cached-access"))
	require.NoError(t, storeWorkspaceOAuthSecret(t, encryptor, db, resource, models.FactoryAgentResourceSecretRefreshToken, "refresh-1"))

	httpClient := &countingTokenHTTP{}
	_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
		HTTP:           httpClient,
		Configuration:  map[string]any{"executionTimeoutSeconds": timeoutSeconds},
	}, nil, nil)
	for _, file := range files {
		if file.Path == runner.WorkspaceMCPConfigPath {
			var payload struct {
				Servers []workspaceOAuthMCPServer `json:"servers"`
			}
			require.NoError(t, json.Unmarshal([]byte(file.Content), &payload))
			return payload.Servers, httpClient.calls
		}
	}
	return nil, httpClient.calls
}

func storeWorkspaceOAuthSecret(t *testing.T, encryptor crypto.Encryptor, db *gorm.DB, resource *models.FactoryAgentResource, name, value string) error {
	t.Helper()
	encrypted, err := mcp.EncryptResourceSecret(t.Context(), encryptor, resource.ID, value)
	if err != nil {
		return err
	}
	return resource.UpsertSecret(db, name, encrypted)
}

type countingTokenHTTP struct {
	calls int
}

func (c *countingTokenHTTP) Do(req *http.Request) (*http.Response, error) {
	c.calls++
	body := `{"access_token":"fresh-access","refresh_token":"refresh-2","expires_in":3600,"token_type":"Bearer"}`
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func TestAttachWorkspaceAgentResourcesSkipsNonFactoryCanvas(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, nil)
	assert.Empty(t, environment)
	assert.Empty(t, files)
}

func TestAttachWorkspaceAgentResourcesWritesHeaderServers(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "docs", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.example.com/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
		Headers: []models.FactoryAgentResourceHeader{{
			Name:       "Authorization",
			SecretName: "vendor-mcp",
			SecretKey:  "token",
		}},
	})
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "off", false, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.example.com/other",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
		Headers: []models.FactoryAgentResourceHeader{{
			Name:       "Authorization",
			SecretName: "vendor-mcp",
			SecretKey:  "token",
		}},
	})
	require.NoError(t, err)

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
		Secrets: &contexts.SecretsContext{
			Values: map[string][]byte{
				"vendor-mcp/token": []byte("secret-token"),
			},
		},
	}, nil, nil)
	require.Len(t, files, 2)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
	assert.Equal(t, runner.WorkspaceMCPConfigPath, files[1].Path)
	require.Len(t, environment, 1)
	assert.Equal(t, runner.EnvSuperplaneWorkspaceMCPConfig, environment[0].Name)
	assert.Equal(t, "$SUPERPLANE_TASK_DIR/"+runner.WorkspaceMCPConfigPath, environment[0].Value)

	var payload struct {
		Servers []struct {
			Name    string            `json:"name"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"servers"`
	}
	require.NoError(t, json.Unmarshal([]byte(files[1].Content), &payload))
	require.Len(t, payload.Servers, 1)
	assert.Equal(t, "docs", payload.Servers[0].Name)
	assert.Equal(t, "https://mcp.example.com/mcp", payload.Servers[0].URL)
	assert.Equal(t, "secret-token", payload.Servers[0].Headers["Authorization"])
}

func TestAttachWorkspaceAgentResourcesWritesPublicServersWithoutHeaders(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "deepwiki", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.deepwiki.com/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
	})
	require.NoError(t, err)

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, nil)
	require.Len(t, files, 2)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
	require.Len(t, environment, 1)
	var payload struct {
		Servers []struct {
			Name    string            `json:"name"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"servers"`
	}
	require.NoError(t, json.Unmarshal([]byte(files[1].Content), &payload))
	require.Len(t, payload.Servers, 1)
	assert.Equal(t, "deepwiki", payload.Servers[0].Name)
	assert.Equal(t, "https://mcp.deepwiki.com/mcp", payload.Servers[0].URL)
	assert.Empty(t, payload.Servers[0].Headers)
}

func TestAttachWorkspaceAgentResourcesSkipsServerUntilDefaultsAreSaved(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "docs", true, models.FactoryAgentResourceConfig{
		Transport: "http",
		URL:       "https://mcp.example.com/mcp",
		Auth:      models.FactoryAgentResourceAuthHeaders,
	})
	require.NoError(t, err)

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, nil)
	assert.Empty(t, environment)
	require.Len(t, files, 1)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
}

func TestAttachWorkspaceAgentResourcesSkipsServerWhenHeaderSecretMissing(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "docs", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.example.com/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
		Headers: []models.FactoryAgentResourceHeader{{
			Name:       "Authorization",
			SecretName: "missing-secret",
			SecretKey:  "token",
		}},
	})
	require.NoError(t, err)

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
		Secrets:        &contexts.SecretsContext{Values: map[string][]byte{}},
	}, nil, nil)
	assert.Empty(t, environment)
	require.Len(t, files, 1)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
}

func TestAttachWorkspaceAgentResourcesAttachesMCPWithoutFlag(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "docs", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.example.com/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
		Headers: []models.FactoryAgentResourceHeader{{
			Name:       "Authorization",
			SecretName: "vendor-mcp",
			SecretKey:  "token",
		}},
	})
	require.NoError(t, err)

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
		Secrets: &contexts.SecretsContext{
			Values: map[string][]byte{
				"vendor-mcp/token": []byte("secret-token"),
			},
		},
	}, nil, nil)
	require.Len(t, environment, 1)
	require.Len(t, files, 2)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
	assert.Equal(t, runner.WorkspaceMCPConfigPath, files[1].Path)
}

func TestAttachWorkspaceAgentResourcesWritesInlineSkills(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureWorkspaceSkills))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindSkill, "review-copy", true, models.FactoryAgentResourceConfig{
		Source:   models.FactoryAgentResourceSourceInline,
		Markdown: "# Review copy\n\nWrite STE UI copy.",
	})
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindSkill, "off", false, models.FactoryAgentResourceConfig{
		Source:   models.FactoryAgentResourceSourceInline,
		Markdown: "# Disabled",
	})
	require.NoError(t, err)

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, []runner.TaskFile{
		{Path: "prompts/refine.txt", Content: "Refine the request.\n", Mode: "0644"},
		{Path: "prompts/implement.txt", Content: "Implement the plan.\n\n", Mode: "0644"},
	})
	assert.Empty(t, environment)
	require.Len(t, files, 5)
	assert.Equal(t, "Refine the request.\n", files[0].Content)
	assert.Equal(t, "Implement the plan.\n\n", files[1].Content)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[2].Path)
	assert.Equal(t, ".claude/skills/review-copy/SKILL.md", files[3].Path)
	assert.Equal(t, ".agents/skills/review-copy/SKILL.md", files[4].Path)
	assert.Equal(t, "# Review copy\n\nWrite STE UI copy.\n", files[3].Content)
	assert.Equal(t, files[3].Content, files[4].Content)
}

func TestAttachWorkspaceAgentResourcesWritesMCPAndSkills(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureWorkspaceSkills))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "deepwiki", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.deepwiki.com/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
	})
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindSkill, "review-copy", true, models.FactoryAgentResourceConfig{
		Source:   models.FactoryAgentResourceSourceInline,
		Markdown: "# Review copy",
	})
	require.NoError(t, err)

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, nil)
	require.Len(t, environment, 1)
	require.Len(t, files, 4)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
	assert.Equal(t, runner.WorkspaceMCPConfigPath, files[1].Path)
	assert.Equal(t, ".claude/skills/review-copy/SKILL.md", files[2].Path)
	assert.Equal(t, ".agents/skills/review-copy/SKILL.md", files[3].Path)
}

func TestAttachWorkspaceAgentResourcesSkipsDisabledIDsAndHintsPrompts(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureWorkspaceSkills))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	kept, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "deepwiki", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.deepwiki.com/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
	})
	require.NoError(t, err)
	disabled, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "linear", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.linear.app/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
	})
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindSkill, "review-copy", true, models.FactoryAgentResourceConfig{
		Source:   models.FactoryAgentResourceSourceInline,
		Markdown: "# Review copy",
	})
	require.NoError(t, err)

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
		Configuration: map[string]any{
			"disabledAgentResourceIds": []any{disabled.ID.String()},
		},
	}, nil, []runner.TaskFile{
		{Path: "prompts/implement.txt", Content: "Implement the plan.\n", Mode: "0644"},
	})
	require.Len(t, environment, 1)
	require.Len(t, files, 5)
	assert.Equal(t, "prompts/implement.txt", files[0].Path)
	assert.Contains(t, files[0].Content, "You can use these resources.")
	assert.Contains(t, files[0].Content, "MCP servers: "+kept.Name)
	assert.NotContains(t, files[0].Content, "Skills:")
	assert.NotContains(t, files[0].Content, "review-copy")
	assert.NotContains(t, files[0].Content, "linear")
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[1].Path)
	assert.Equal(t, runner.WorkspaceMCPConfigPath, files[2].Path)
	var payload struct {
		Servers []struct {
			Name string `json:"name"`
		} `json:"servers"`
	}
	require.NoError(t, json.Unmarshal([]byte(files[2].Content), &payload))
	require.Len(t, payload.Servers, 1)
	assert.Equal(t, "deepwiki", payload.Servers[0].Name)
}

func TestAttachWorkspaceAgentResourcesMergesDisabledTools(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "docs", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.example.com/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
		DisabledTools:       []string{"search"},
	})
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindSkill, "review-copy", true, models.FactoryAgentResourceConfig{
		Source:   models.FactoryAgentResourceSourceInline,
		Markdown: "# Review copy",
	})
	require.NoError(t, err)

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
		Configuration: map[string]any{
			"disabledAgentResourceTools": map[string]any{
				resource.ID.String(): []any{"create_issue"},
			},
		},
	}, nil, nil)
	require.Len(t, environment, 1)
	require.Len(t, files, 2)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
	assert.Equal(t, runner.WorkspaceMCPConfigPath, files[1].Path)
	var payload struct {
		Servers []struct {
			Name          string   `json:"name"`
			DisabledTools []string `json:"disabledTools"`
		} `json:"servers"`
	}
	require.NoError(t, json.Unmarshal([]byte(files[1].Content), &payload))
	require.Len(t, payload.Servers, 1)
	assert.Equal(t, "docs", payload.Servers[0].Name)
	assert.Equal(t, []string{"search", "create_issue"}, payload.Servers[0].DisabledTools)
}

func TestAttachWorkspaceAgentResourcesOmitsEnabledOverride(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "docs", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.example.com/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
		DisabledTools:       []string{"create_issue", "search"},
	})
	require.NoError(t, err)

	_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
		Configuration: map[string]any{
			"enabledAgentResourceTools": map[string]any{
				resource.ID.String(): []any{"create_issue"},
			},
			"disabledAgentResourceTools": map[string]any{
				resource.ID.String(): []any{"update_issue"},
			},
		},
	}, nil, nil)
	require.Len(t, files, 2)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
	var payload struct {
		Servers []struct {
			DisabledTools []string `json:"disabledTools"`
		} `json:"servers"`
	}
	require.NoError(t, json.Unmarshal([]byte(files[1].Content), &payload))
	require.Len(t, payload.Servers, 1)
	assert.Equal(t, []string{"search", "update_issue"}, payload.Servers[0].DisabledTools)
}

func TestAttachWorkspaceAgentResourcesKeepsToolOffWhenBothListsNameIt(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	resource, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "docs", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.example.com/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
		DisabledTools:       []string{"create_issue"},
	})
	require.NoError(t, err)

	_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
		Configuration: map[string]any{
			"enabledAgentResourceTools": map[string]any{
				resource.ID.String(): []any{"create_issue"},
			},
			"disabledAgentResourceTools": map[string]any{
				resource.ID.String(): []any{"create_issue"},
			},
		},
	}, nil, nil)
	require.Len(t, files, 2)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
	var payload struct {
		Servers []struct {
			DisabledTools []string `json:"disabledTools"`
		} `json:"servers"`
	}
	require.NoError(t, json.Unmarshal([]byte(files[1].Content), &payload))
	require.Len(t, payload.Servers, 1)
	assert.Equal(t, []string{"create_issue"}, payload.Servers[0].DisabledTools)
}

func TestAttachWorkspaceAgentResourcesAttachesMCPOnlyWhenSkillsFlagIsOff(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "docs", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.example.com/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
	})
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindSkill, "review-copy", true, models.FactoryAgentResourceConfig{
		Source:   models.FactoryAgentResourceSourceInline,
		Markdown: "# Review copy",
	})
	require.NoError(t, err)

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, nil)
	require.Len(t, environment, 1)
	require.Len(t, files, 2)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
	assert.Equal(t, runner.WorkspaceMCPConfigPath, files[1].Path)
}

func TestAttachWorkspaceAgentResourcesOmitsHintWhenAllDisabled(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	disabled, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindMCPServer, "deepwiki", true, models.FactoryAgentResourceConfig{
		Transport:           "http",
		URL:                 "https://mcp.deepwiki.com/mcp",
		Auth:                models.FactoryAgentResourceAuthHeaders,
		ToolsDefaultApplied: true,
	})
	require.NoError(t, err)

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
		Configuration: map[string]any{
			"disabledAgentResourceIds": []string{disabled.ID.String()},
		},
	}, nil, []runner.TaskFile{
		{Path: "prompts/implement.txt", Content: "Implement the plan.\n", Mode: "0644"},
	})
	assert.Empty(t, environment)
	require.Len(t, files, 2)
	assert.Equal(t, "Implement the plan.\n", files[0].Content)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[1].Path)
}

func TestAttachWorkspaceAgentResourcesWritesSetupAndContext(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindSetup, "setup", true, models.FactoryAgentResourceConfig{
		Commands: []string{"npm ci", "go mod download"},
	})
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
		Repository: "superplanehq/suss",
	})
	require.NoError(t, err)

	_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, []runner.TaskFile{
		{Path: "prompts/implement.txt", Content: "Implement the plan.\n", Mode: "0644"},
	})

	paths := map[string]string{}
	for _, file := range files {
		paths[file.Path] = file.Content
	}
	require.Contains(t, paths, runner.WorkspaceSetupConfigPath)
	require.Contains(t, paths, runner.WorkspaceContextConfigPath)

	var setup struct {
		Commands []string `json:"commands"`
	}
	require.NoError(t, json.Unmarshal([]byte(paths[runner.WorkspaceSetupConfigPath]), &setup))
	assert.Equal(t, []string{"npm ci", "go mod download"}, setup.Commands)

	var contextFile struct {
		Repositories []struct {
			Repository string `json:"repository"`
			URL        string `json:"url"`
			Directory  string `json:"directory"`
		} `json:"repositories"`
	}
	require.NoError(t, json.Unmarshal([]byte(paths[runner.WorkspaceContextConfigPath]), &contextFile))
	require.Len(t, contextFile.Repositories, 1)
	assert.Equal(t, "superplanehq/suss", contextFile.Repositories[0].Repository)
	assert.Equal(t, "https://github.com/superplanehq/suss.git", contextFile.Repositories[0].URL)
	assert.Equal(t, "context/superplanehq/suss", contextFile.Repositories[0].Directory)
	assert.Contains(t, paths["prompts/implement.txt"], "Setup commands")
	assert.Contains(t, paths["prompts/implement.txt"], "superplanehq/suss (../context/superplanehq/suss)")
}

func TestAttachWorkspaceAgentResourcesUsesEnterpriseContextHost(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	integration, err := models.CreateIntegration(uuid.New(), r.Organization.ID, "github", support.RandomName("github"), map[string]any{"host": "acme.ghe.com"})
	require.NoError(t, err)
	require.NoError(t, db.Model(integration).Update("state", models.IntegrationStateReady).Error)
	vcsID := integration.ID.String()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &vcsID}))
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
		Repository: "acme/extra",
	})
	require.NoError(t, err)

	_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, nil)

	paths := map[string]string{}
	for _, file := range files {
		paths[file.Path] = file.Content
	}
	require.Contains(t, paths, runner.WorkspaceContextConfigPath)
	var contextFile struct {
		Repositories []struct {
			URL string `json:"url"`
		} `json:"repositories"`
	}
	require.NoError(t, json.Unmarshal([]byte(paths[runner.WorkspaceContextConfigPath]), &contextFile))
	require.Len(t, contextFile.Repositories, 1)
	assert.Equal(t, "https://acme.ghe.com/acme/extra.git", contextFile.Repositories[0].URL)
}

func TestAttachWorkspaceAgentResourcesListsPrimaryRepositoryWithContext(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	repository := "acme/app"
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AppRepository: &repository}))
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
		Repository: "acme/web",
	})
	require.NoError(t, err)

	_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, nil)

	paths := map[string]string{}
	for _, file := range files {
		paths[file.Path] = file.Content
	}
	var contextFile struct {
		Repositories []struct {
			Repository string `json:"repository"`
			Directory  string `json:"directory"`
		} `json:"repositories"`
	}
	require.NoError(t, json.Unmarshal([]byte(paths[runner.WorkspaceContextConfigPath]), &contextFile))
	require.Len(t, contextFile.Repositories, 2)
	assert.Equal(t, "acme/app", contextFile.Repositories[0].Repository)
	assert.Equal(t, "context/acme/app", contextFile.Repositories[0].Directory)
	assert.Equal(t, "acme/web", contextFile.Repositories[1].Repository)
}

func TestAttachWorkspaceAgentResourcesBlocksPushToReadOnlyBitbucketRepositories(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	repository := "acme/app"
	provider := models.ProviderBitbucket
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AppRepository: &repository, VCSProvider: &provider}))
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	for repository, access := range map[string]string{"acme/web": models.FactoryContextRepoAccessWrite, "acme/docs": models.FactoryContextRepoAccessRead} {
		_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
			Repository: repository, VCSProvider: models.ProviderBitbucket, Access: access,
		})
		require.NoError(t, err)
	}
	type contextEntry struct {
		Repository  string `json:"repository"`
		ReadOnly    bool   `json:"readOnly"`
		PushBlocked bool   `json:"pushBlocked"`
	}
	contextEntries := func(t *testing.T) map[string]contextEntry {
		t.Helper()
		_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
			OrganizationID: r.Organization.ID.String(),
			WorkflowID:     canvas.ID.String(),
		}, nil, nil)
		var contextFile struct {
			Repositories []contextEntry `json:"repositories"`
		}
		for _, file := range files {
			if file.Path == runner.WorkspaceContextConfigPath {
				require.NoError(t, json.Unmarshal([]byte(file.Content), &contextFile))
			}
		}
		entries := map[string]contextEntry{}
		for _, entry := range contextFile.Repositories {
			entries[entry.Repository] = entry
		}
		return entries
	}

	t.Run("blocks push only for read-only repositories", func(t *testing.T) {
		entries := contextEntries(t)
		assert.False(t, entries["acme/web"].ReadOnly)
		assert.False(t, entries["acme/web"].PushBlocked)
		assert.True(t, entries["acme/docs"].ReadOnly)
		assert.True(t, entries["acme/docs"].PushBlocked)
		assert.False(t, entries["acme/app"].PushBlocked, "the primary repository keeps push")
	})
}

func TestAttachWorkspaceAgentResourcesSkipsSetupCommandsWhenConfigured(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindSetup, "setup", true, models.FactoryAgentResourceConfig{
		Commands: []string{"npm ci"},
	})
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
		Repository: "superplanehq/suss",
	})
	require.NoError(t, err)

	_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
		Configuration:  map[string]any{runner.SkipSetupCommandsField: true},
	}, nil, []runner.TaskFile{
		{Path: "prompts/implement.txt", Content: "Implement the plan.\n", Mode: "0644"},
	})

	paths := map[string]string{}
	for _, file := range files {
		paths[file.Path] = file.Content
	}
	assert.Contains(t, paths, runner.WorkspaceCheckoutScriptPath)
	assert.Contains(t, paths, runner.WorkspaceContextConfigPath)
	assert.NotContains(t, paths, runner.WorkspaceSetupConfigPath)
	assert.NotContains(t, paths["prompts/implement.txt"], "npm ci")
	assert.Contains(t, paths["prompts/implement.txt"], "superplanehq/suss")

	work := []runner.TaskCommand{
		{Name: "Prepare agent", Kind: runner.LiveLogKindSetup, Command: "prepare-agent"},
		{Name: "Explicit Bash", Kind: runner.LiveLogKindBash, Command: "make docs"},
		{Name: "Implement", Kind: runner.LiveLogKindPrompt, Command: "run-agent"},
	}
	bash := "make docs"
	commands := runner.ApplyFactoryCheckout(files, work, []runner.AgentStep{
		{Name: "Explicit Bash", Type: runner.AgentStepBash, Command: &bash},
	}, false)
	require.Len(t, commands, 4)
	assert.Equal(t, work[0], commands[0])
	assert.Equal(t, "Checkout", commands[1].Name)
	assert.Equal(t, work[1:], commands[2:])
	for _, command := range commands {
		assert.NotContains(t, command.Command, "npm ci")
	}
	for _, file := range files {
		if file.Path == "prompts/implement.txt" {
			assert.NotContains(t, file.Content, "npm ci")
		}
	}
}

func TestAttachWorkspaceAgentResourcesSkipsSetupCommandsForOtherRepository(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	primary := "acme/app"
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{AppRepository: &primary}))
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindSetup, "setup", true, models.FactoryAgentResourceConfig{
		Commands: []string{"npm ci"},
	})
	require.NoError(t, err)

	attach := func(t *testing.T, environment []runner.TaskEnvironmentVariable) map[string]string {
		t.Helper()
		_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
			OrganizationID: r.Organization.ID.String(),
			WorkflowID:     canvas.ID.String(),
		}, environment, []runner.TaskFile{
			{Path: "prompts/review.txt", Content: "Review the pull request.\n", Mode: "0644"},
		})
		paths := map[string]string{}
		for _, file := range files {
			paths[file.Path] = file.Content
		}
		return paths
	}

	t.Run("skips setup for a pull request in another repository", func(t *testing.T) {
		paths := attach(t, []runner.TaskEnvironmentVariable{{Name: "REPO", Value: "acme/docs"}})
		assert.NotContains(t, paths, runner.WorkspaceSetupConfigPath)
		assert.NotContains(t, paths["prompts/review.txt"], "npm ci")
	})

	t.Run("skips setup when only the clone URL names another repository", func(t *testing.T) {
		paths := attach(t, []runner.TaskEnvironmentVariable{{Name: "REPO_URL", Value: "https://github.com/acme/docs.git"}})
		assert.NotContains(t, paths, runner.WorkspaceSetupConfigPath)
	})

	t.Run("keeps setup for the primary repository in any case", func(t *testing.T) {
		paths := attach(t, []runner.TaskEnvironmentVariable{{Name: "REPO", Value: "ACME/App"}})
		assert.Contains(t, paths, runner.WorkspaceSetupConfigPath)
	})
}

func TestAttachWorkspaceAgentResourcesAttachesSetupAndContextWithoutAgentFlag(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindSetup, "setup", true, models.FactoryAgentResourceConfig{
		Commands: []string{"npm ci"},
	})
	require.NoError(t, err)
	_, err = factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
		Repository: "superplanehq/suss",
	})
	require.NoError(t, err)

	_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, nil)

	paths := map[string]string{}
	for _, file := range files {
		paths[file.Path] = file.Content
	}
	assert.Contains(t, paths, runner.WorkspaceSetupConfigPath)
	assert.Contains(t, paths, runner.WorkspaceContextConfigPath)
	assert.Contains(t, paths[runner.WorkspaceSetupConfigPath], "npm ci")
	assert.Contains(t, paths[runner.WorkspaceContextConfigPath], "superplanehq/suss")
}

func TestAttachWorkspaceAgentResourcesSkipsDisabledSetupAndContext(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	setup, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindSetup, "setup", true, models.FactoryAgentResourceConfig{
		Commands: []string{"npm ci"},
	})
	require.NoError(t, err)
	repo, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true, models.FactoryAgentResourceConfig{
		Repository: "superplanehq/suss",
	})
	require.NoError(t, err)

	_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
		Configuration: map[string]any{
			"disabledAgentResourceIds": []string{setup.ID.String(), repo.ID.String()},
		},
	}, nil, []runner.TaskFile{
		{Path: "prompts/implement.txt", Content: "Implement the plan.\n", Mode: "0644"},
	})
	// The prompt stays untouched, but the checkout helper still ships: it
	// checks out the main repo even when every context repo is disabled.
	require.Len(t, files, 2)
	assert.Equal(t, "Implement the plan.\n", files[0].Content)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[1].Path)
}

func TestAttachWorkspaceAgentResourcesShipsCheckoutHelper(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")

	_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, nil)
	require.Len(t, files, 1)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
	assert.Equal(t, "0755", files[0].Mode)
	script := files[0].Content
	assert.Contains(t, script, "REPO_URL")
	assert.Contains(t, script, "workspace_context.json")
	assert.Contains(t, script, "git clone --depth 1")
	assert.Contains(t, script, runner.WorkspaceCheckoutCommitSetupEnv)
	assert.Contains(t, script, runner.FactoryRepoCommitSetup())
	assert.NotContains(t, script, "x-access-token")
	assert.NotContains(t, script, "insteadOf")
}

func TestAttachWorkspaceAgentResourcesShipsCheckoutHelperWithoutFlags(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")

	environment, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(),
		WorkflowID:     canvas.ID.String(),
	}, nil, nil)
	assert.Empty(t, environment)
	require.Len(t, files, 1)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
}

func TestAttachWorkspaceAgentResourcesKeepsSystemSkillsEnabled(t *testing.T) {
	r := setupWorkspaceAgentResources(t)
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureWorkspaceSkills))
	db := database.DB(t.Context())
	factory, err := models.CreateFactory(db, r.Organization.ID, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	canvas := support.CreateFactoryCanvas(t, r, factory.ID, "Line app")
	system, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindSkill, "refine-task", true, models.FactoryAgentResourceConfig{
		Markdown: "# Refine task", SystemSkill: &models.FactorySystemSkill{TemplateID: "refine-task", Version: 1},
	})
	require.NoError(t, err)
	custom, err := factory.CreateAgentResource(db, models.FactoryAgentResourceKindSkill, "custom", true, models.FactoryAgentResourceConfig{Markdown: "# Custom"})
	require.NoError(t, err)
	_, files := runner.AttachWorkspaceAgentResources(core.ExecutionContext{
		OrganizationID: r.Organization.ID.String(), WorkflowID: canvas.ID.String(),
		Configuration: map[string]any{"disabledAgentResourceIds": []string{system.ID.String(), custom.ID.String()}},
	}, nil, nil)
	require.Len(t, files, 3)
	assert.Equal(t, runner.WorkspaceCheckoutScriptPath, files[0].Path)
	assert.Equal(t, ".claude/skills/refine-task/SKILL.md", files[1].Path)
	assert.Equal(t, ".agents/skills/refine-task/SKILL.md", files[2].Path)
	assert.Equal(t, "# Refine task\n", files[1].Content)
	assert.Equal(t, files[1].Content, files[2].Content)
}

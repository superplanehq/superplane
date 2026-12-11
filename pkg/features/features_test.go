package features

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestConfigureForInstallation(t *testing.T) {
	tests := []struct {
		name             string
		selfHosted       string
		installationType string
		wantReleased     bool
	}{
		{name: "hosted Kubernetes", installationType: "kubernetes"},
		{name: "self-hosted Helm", selfHosted: "yes", installationType: "kubernetes", wantReleased: true},
		{name: "single-host package", installationType: "single-host", wantReleased: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SUPERPLANE_SELF_HOSTED", tt.selfHosted)
			t.Setenv("SUPERPLANE_INSTALLATION_TYPE", tt.installationType)
			t.Cleanup(WithRegistryForTest(All()))

			ConfigureForInstallation()

			assert.Equal(t, tt.wantReleased, IsReleased(FeatureClaudeCodeBYOS))
		})
	}
}

func Test__Get(t *testing.T) {
	t.Run("stage runs are released under the existing ID", func(t *testing.T) {
		assert.True(t, IsReleased("factory_stage_runs"))
	})

	t.Run("factory as code is released", func(t *testing.T) {
		f, ok := Get("factory-as-code")
		assert.True(t, ok)
		assert.False(t, Exists("automations-as-code"))
		assert.False(t, Exists("factory_as_code"))
		assert.False(t, f.Hidden)
		assert.True(t, IsReleased(f.ID))
	})

	t.Run("model status is visible and unreleased", func(t *testing.T) {
		f, ok := Get("model_status")
		assert.True(t, ok)
		assert.Equal(t, FeatureModelStatus, f.ID)
		assert.Equal(t, "Model status", f.Label)
		assert.Nil(t, f.Released)
		assert.False(t, f.Hidden)
	})

	t.Run("known id returns feature and true", func(t *testing.T) {
		f, ok := Get(FeatureFactories)
		assert.True(t, ok)
		assert.Equal(t, FeatureFactories, f.ID)
	})

	t.Run("retired Productive intake flag is absent", func(t *testing.T) {
		_, ok := Get("factory_productive_intake")
		assert.False(t, ok)
	})

	t.Run("retired webhook intake flag is absent", func(t *testing.T) {
		_, ok := Get("factory_webhook_intake")
		assert.False(t, ok)
	})

	t.Run("known id returns factory datadog intake feature", func(t *testing.T) {
		f, ok := Get(FeatureFactoryDatadogIntake)
		assert.True(t, ok)
		assert.Equal(t, FeatureFactoryDatadogIntake, f.ID)
		assert.Equal(t, "Factory Datadog Intake", f.Label)
		assert.Equal(t, "Add Datadog intake from the Backlog column menu", f.Description)
	})

	t.Run("known id returns organization byok feature", func(t *testing.T) {
		f, ok := Get(FeatureOrganizationBYOK)
		assert.True(t, ok)
		assert.Equal(t, FeatureOrganizationBYOK, f.ID)
		assert.Equal(t, "Organization BYOK", f.Label)
		assert.Equal(t, "Show the organization Models settings page", f.Description)
	})

	t.Run("known id returns organization byok custom provider feature", func(t *testing.T) {
		f, ok := Get(FeatureOrganizationBYOKCustomProvider)
		assert.True(t, ok)
		assert.Equal(t, FeatureOrganizationBYOKCustomProvider, f.ID)
		assert.Equal(t, "Organization BYOK Custom Provider", f.Label)
		assert.Equal(t, "Add a custom model provider with a URL, token, and API type", f.Description)
		assert.Nil(t, f.Released)
	})

	t.Run("retired workspace agent flag is absent", func(t *testing.T) {
		feature, ok := Get("workspace_agent")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})

	t.Run("known id returns workspace skills feature", func(t *testing.T) {
		f, ok := Get(FeatureWorkspaceSkills)
		assert.True(t, ok)
		assert.Equal(t, FeatureWorkspaceSkills, f.ID)
		assert.Equal(t, "Workspace Skills", f.Label)
		assert.Equal(t, "Add skills for workspace agents", f.Description)
	})

	t.Run("retired merge confidence flag is absent", func(t *testing.T) {
		feature, ok := Get("factory_risk_score")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})

	t.Run("known id returns pull request status feature", func(t *testing.T) {
		f, ok := Get(FeatureFactoryPullRequestMerge)
		assert.True(t, ok)
		assert.Equal(t, FeatureFactoryPullRequestMerge, f.ID)
		assert.Equal(t, "Pull Request Status", f.Label)
		assert.Equal(t, "Show pull request status and the Mergeable badge on task cards", f.Description)
		assert.Nil(t, f.Released)
	})

	t.Run("known id returns SuperPlane MCP server feature", func(t *testing.T) {
		f, ok := Get(FeatureSuperPlaneMCPServer)
		assert.True(t, ok)
		assert.Equal(t, FeatureSuperPlaneMCPServer, f.ID)
		assert.Equal(t, "MCP Server", f.Label)
		assert.Equal(t, "Allow Cursor and other MCP clients to connect to workspaces in this organization", f.Description)
		assert.True(t, IsReleased(FeatureSuperPlaneMCPServer))
	})

	t.Run("retired mobile board flag is absent", func(t *testing.T) {
		feature, ok := Get("mobile_factory_board")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})

	t.Run("unknown id returns zero value and false", func(t *testing.T) {
		f, ok := Get("does-not-exist")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, f)
	})

	t.Run("empty id returns false", func(t *testing.T) {
		_, ok := Get("")
		assert.False(t, ok)
	})

	t.Run("retired sentry intake flag is absent", func(t *testing.T) {
		feature, ok := Get("factory_sentry_intake")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})

	t.Run("retired workspace MCP flag is absent", func(t *testing.T) {
		feature, ok := Get("workspace_mcp")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})

	t.Run("retired dependabot intake flag is absent", func(t *testing.T) {
		feature, ok := Get("factory_dependabot_intake")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})

	t.Run("retired jira intake flag is absent", func(t *testing.T) {
		feature, ok := Get("factory_jira_intake")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})

	t.Run("retired linear intake flag is absent", func(t *testing.T) {
		feature, ok := Get("factory_linear_intake")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})

	t.Run("retired task console flag is absent", func(t *testing.T) {
		feature, ok := Get("factory_task_console")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})

	t.Run("retired bitbucket workspaces flag is absent", func(t *testing.T) {
		feature, ok := Get("factory_bitbucket")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})

	t.Run("retired GitHub Enterprise Cloud flag is absent", func(t *testing.T) {
		feature, ok := Get("github_enterprise")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})

	t.Run("retired ChatGPT subscription flag is absent", func(t *testing.T) {
		feature, ok := Get("codex_subscriptions")
		assert.False(t, ok)
		assert.Equal(t, Feature{}, feature)
	})
}

func Test__Exists(t *testing.T) {
	assert.True(t, Exists(FeatureFactories))
	assert.True(t, Exists(FeatureFactories))
	assert.False(t, Exists("factory_productive_intake"))
	assert.True(t, Exists(FeatureFactoryDatadogIntake))
	assert.True(t, Exists(FeatureOrganizationBYOK))
	assert.True(t, Exists(FeatureOrganizationBYOKCustomProvider))
	assert.False(t, Exists("factory_custom_stages"))
	assert.False(t, Exists("factory_custom_automations"))
	assert.False(t, Exists("workspace_agent"))
	assert.True(t, Exists(FeatureWorkspaceSkills))
	assert.True(t, Exists(FeatureFactoryPullRequestMerge))
	assert.True(t, Exists(FeatureSuperPlaneMCPServer))
	assert.True(t, Exists(FeatureFactoryStepActions))
	assert.False(t, IsReleased(FeatureFactoryStepActions))
	assert.False(t, Exists("mobile_factory_board"))
	assert.False(t, Exists("factory_risk_score"))
	assert.False(t, Exists("factory_visual_evidence"))
	assert.False(t, Exists("factory_task_console"))
	assert.False(t, Exists("factory_sentry_intake"))
	assert.False(t, Exists("workspace_mcp"))
	assert.False(t, Exists("factory_dependabot_intake"))
	assert.False(t, Exists("factory_jira_intake"))
	assert.False(t, Exists("factory_linear_intake"))
	assert.False(t, Exists("factory_bitbucket"))
	assert.False(t, Exists("github_enterprise"))
	assert.False(t, Exists("codex_subscriptions"))
	assert.False(t, Exists("does-not-exist"))
	assert.False(t, Exists(""))
}

func Test__All_isCopy(t *testing.T) {
	a := All()
	require := len(a)
	a[0] = Feature{ID: "mutated"}

	b := All()
	assert.Equal(t, require, len(b))
	assert.NotEqual(t, "mutated", b[0].ID)
}

func Test__IsReleased(t *testing.T) {
	t.Run("unknown id is not released", func(t *testing.T) {
		assert.False(t, IsReleased("does-not-exist"))
	})

	t.Run("registered id with nil Released is not released", func(t *testing.T) {
		t.Cleanup(WithRegistryForTest([]Feature{{ID: "preview", Label: "Preview", Description: "Preview feature"}}))
		assert.False(t, IsReleased("preview"))
	})

	t.Run("registered id with Released=&true is released", func(t *testing.T) {
		v := true
		t.Cleanup(WithRegistryForTest([]Feature{{ID: "graduated", Label: "Graduated", Released: &v}}))
		assert.True(t, IsReleased("graduated"))
	})

	t.Run("registered id with Released=&false is not released", func(t *testing.T) {
		v := false
		t.Cleanup(WithRegistryForTest([]Feature{{ID: "explicit-false", Label: "X", Released: &v}}))
		assert.False(t, IsReleased("explicit-false"))
	})
}

func TestConfigureForInstallationKeepsClaudeSubscriptionsOptInOnHosted(t *testing.T) {
	t.Setenv("SUPERPLANE_SELF_HOSTED", "")
	t.Setenv("SUPERPLANE_INSTALLATION_TYPE", "kubernetes")
	t.Cleanup(WithRegistryForTest(All()))

	ConfigureForInstallation()

	assert.False(t, IsReleased(FeatureClaudeCodeBYOS))
}

func Test__IsHidden(t *testing.T) {
	assert.True(t, IsHidden(FeatureGitHubEnterpriseServer))
	assert.False(t, IsHidden(FeatureFactories))
	assert.False(t, IsHidden("github_enterprise"))
}

func TestConfigureForInstallation_ClaudeSubscriptionRelease(t *testing.T) {
	for _, tt := range []struct {
		name             string
		selfHosted       string
		installationType string
		released         bool
	}{
		{name: "hosted Kubernetes", installationType: "kubernetes"},
		{name: "self-hosted Kubernetes", selfHosted: "yes", installationType: "kubernetes", released: true},
		{name: "single-host package", installationType: "single-host", released: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("SUPERPLANE_SELF_HOSTED", tt.selfHosted)
			t.Setenv("SUPERPLANE_INSTALLATION_TYPE", tt.installationType)
			t.Cleanup(WithRegistryForTest(All()))

			ConfigureForInstallation()

			assert.Equal(t, tt.released, IsReleased(FeatureClaudeCodeBYOS))
		})
	}
}

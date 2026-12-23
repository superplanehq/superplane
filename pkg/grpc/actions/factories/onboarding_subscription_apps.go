package factories

import (
	"context"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

// A retry can save a new credential choice after the setup apps already exist.
// Repair subscription transitions from the actual live nodes, not the saved
// choice, which the UI updates before it requests completion.
func synchronizeOnboardingSubscriptionApps(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, factory *models.Factory, config models.FactoryOnboardingConfig) error {
	canvases, err := factory.ListCanvases(tx)
	if err != nil {
		return err
	}
	var rewrite *workspaceAgentRewrite
	for i := range canvases {
		canvas := &canvases[i]
		if canvas.LiveVersionID == nil {
			continue
		}
		live, err := models.FindLiveCanvasVersionInTransaction(tx, canvas.ID)
		if err != nil {
			return err
		}
		needsRewrite := false
		for _, node := range live.Nodes {
			if !isWorkspaceAgentComponent(node.ComponentName()) {
				continue
			}
			if nodeSubscriptionProvider(node) != config.SubscriptionProvider() {
				needsRewrite = true
				break
			}
		}
		if !needsRewrite {
			continue
		}
		if rewrite == nil {
			resolved, err := onboardingAgentRewrite(ctx, tx, deps, factory, config)
			if err != nil {
				return err
			}
			if config.SubscriptionProvider() != "" {
				resolved.ModelOwnerID = versionOwnerID(ctx)
				if config.SubscriptionProvider() == models.SubscriptionProviderCursor {
					resolved.ModelOwnerID, err = uuid.Parse(config.CodexDefaultOwnerID)
					if err != nil {
						return models.ErrSubscriptionOwnerRequired
					}
				}
			}
			rewrite = &resolved
		}
		if _, err := rewriteCanvasAgents(tx, canvas, versionOwnerID(ctx), *rewrite); err != nil {
			return err
		}
	}
	return nil
}

func onboardingAgentRewrite(ctx context.Context, tx *gorm.DB, deps IntakeDependencies, factory *models.Factory, config models.FactoryOnboardingConfig) (workspaceAgentRewrite, error) {
	switch config.SubscriptionProvider() {
	case models.SubscriptionProviderCursor:
		return workspaceAgentRewriteFor(modelSourceCursorSubscription, "", nil)
	case models.SubscriptionProviderClaude:
		return claudeSubscriptionAgentRewrite(), nil
	case models.SubscriptionProviderCodex:
		return workspaceAgentRewrite{Component: "runnerCodex", CredentialsSource: "subscription"}, nil
	}
	if config.AgentIntegrationID == "" {
		return workspaceAgentRewriteFor(modelSourceHosted, "", nil)
	}
	integration, err := findReadyOnboardingIntegration(tx, factory.OrganizationID, config.AgentIntegrationID)
	if err != nil {
		return workspaceAgentRewrite{}, err
	}
	provider := map[string]string{
		"claude": modelSourceAnthropic, "openai": modelSourceOpenAI,
		"openrouter": modelSourceOpenRouter, models.CustomLLMAppName: modelSourceCustom,
		models.UsageProviderBedrock: models.UsageProviderBedrock,
	}[integration.AppName]
	var modelIDs []string
	if provider == models.UsageProviderBedrock {
		if err := models.RequireOrganizationBYOKAccess(tx, factory.OrganizationID, provider); err != nil {
			return workspaceAgentRewrite{}, err
		}
		modelIDs, err = models.ResolveSelectableLLMModels(tx, factory.OrganizationID, &factory.ID, provider, models.UsageFundingSourceBYOK)
		if err != nil {
			return workspaceAgentRewrite{}, err
		}
	}
	if provider == modelSourceCustom {
		modelIDs, err = organizations.ListConnectedBYOKModelIDs(ctx, tx, deps.Registry, integration)
		if err != nil {
			return workspaceAgentRewrite{}, err
		}
	}
	return workspaceAgentRewriteFor(provider, integration.InstallationName, modelIDs)
}

// nodeSubscriptionProvider names the member subscription that an agent node
// uses, or is empty when the node uses an API key or hosted models.
func nodeSubscriptionProvider(node models.Node) models.SubscriptionProvider {
	credentials, _ := node.Configuration["credentials"].(map[string]any)
	if credentials["source"] != "subscription" {
		return ""
	}
	return models.SubscriptionProviderForRunner(node.ComponentName())
}

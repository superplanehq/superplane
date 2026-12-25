package factories

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/automations"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/customllm"
	"github.com/superplanehq/superplane/pkg/llm"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const planningAgentNodeID = "planner-agent-no-issue"

const (
	modelSourceCursorSubscription = "cursor-subscription"
	modelSourceHosted             = "hosted"
	modelSourceSubscription       = "subscription"
	// modelSourceClaudeSubscription runs Claude Code on Claude subscriptions.
	modelSourceClaudeSubscription = "claude-subscription"
	modelSourceAnthropic          = "anthropic"
	modelSourceOpenAI             = "openai"
	modelSourceOpenRouter         = "openrouter"
	modelSourceCustom             = "custom"
)

type workspaceAgentRewrite struct {
	ModelOwnerID      uuid.UUID
	Component         string
	Model             string
	PlanningModel     string
	IntegrationName   string
	Harness           string
	Provider          string
	CredentialsSource string
}

func workspaceAgentRewriteFor(source, integrationName string, modelIDs []string) (workspaceAgentRewrite, error) {
	switch strings.TrimSpace(source) {
	case modelSourceCursorSubscription:
		return workspaceAgentRewrite{Component: models.CursorRunnerComponent, CredentialsSource: runner.CredentialsSourceSubscription, Harness: models.FactoryOnboardingAgentHarnessCursor}, nil
	case modelSourceSubscription:
		return workspaceAgentRewrite{Component: "runnerCodex", CredentialsSource: "subscription", Harness: models.FactoryOnboardingAgentHarnessCodex}, nil
	case modelSourceClaudeSubscription:
		return claudeSubscriptionAgentRewrite(), nil
	case modelSourceHosted:
		return workspaceAgentRewrite{
			Component: models.SuperPlaneRunnerComponent,
			Harness:   models.FactoryOnboardingAgentHarnessSuperPlane,
		}, nil
	case modelSourceAnthropic:
		model, planning := agentModelsForSource(modelSourceAnthropic, modelIDs)
		return workspaceAgentRewrite{
			Component:       "runnerClaudeCode",
			Model:           model,
			PlanningModel:   planning,
			IntegrationName: integrationName,
			Harness:         models.FactoryOnboardingAgentHarnessClaudeCode,
			Provider:        models.UsageProviderAnthropic,
		}, nil
	case modelSourceOpenAI:
		model, planning := agentModelsForSource(modelSourceOpenAI, modelIDs)
		return workspaceAgentRewrite{
			Component:       "runnerCodex",
			Model:           model,
			PlanningModel:   planning,
			IntegrationName: integrationName,
			Harness:         models.FactoryOnboardingAgentHarnessCodex,
			Provider:        models.UsageProviderOpenAI,
		}, nil
	case modelSourceOpenRouter:
		model, planning := agentModelsForSource(modelSourceOpenRouter, modelIDs)
		return workspaceAgentRewrite{
			Component:       "runnerOpenRouter",
			Model:           model,
			PlanningModel:   planning,
			IntegrationName: integrationName,
			Harness:         models.FactoryOnboardingAgentHarnessClaudeCode,
			Provider:        models.UsageProviderOpenRouter,
		}, nil
	case modelSourceCustom:
		model, planning := agentModelsForSource(modelSourceCustom, modelIDs)
		if model == "" {
			return workspaceAgentRewrite{}, grpcerrors.FailedPrecondition(nil, "The provider did not return any models. Check the URL, token, and API type.")
		}
		// runnerOpenRouter starts the OpenCode CLI. The custom provider block
		// replaces the OpenRouter provider in that OpenCode config.
		return workspaceAgentRewrite{
			Component:       "runnerOpenRouter",
			Model:           model,
			PlanningModel:   planning,
			IntegrationName: integrationName,
			Harness:         models.FactoryOnboardingAgentHarnessClaudeCode,
			Provider:        models.UsageProviderCustom,
		}, nil
	default:
		return workspaceAgentRewrite{}, grpcerrors.InvalidArgument(nil, "unsupported model source")
	}
}

// claudeSubscriptionAgentRewrite runs workspace agents with Claude Code on
// the task owner's Claude subscription.
func claudeSubscriptionAgentRewrite() workspaceAgentRewrite {
	return workspaceAgentRewrite{
		Component:         "runnerClaudeCode",
		CredentialsSource: "subscription",
		Harness:           models.FactoryOnboardingAgentHarnessClaudeCode,
	}
}

// modelSourceSubscriptionProvider names the member subscription of a model
// source, or is empty for sources that use an API key or hosted models.
func modelSourceSubscriptionProvider(source string) models.SubscriptionProvider {
	switch strings.TrimSpace(source) {
	case modelSourceCursorSubscription:
		return models.SubscriptionProviderCursor
	case modelSourceSubscription:
		return models.SubscriptionProviderCodex
	case modelSourceClaudeSubscription:
		return models.SubscriptionProviderClaude
	default:
		return ""
	}
}

func isWorkspaceAgentComponent(name string) bool {
	return models.IsAgentRunnerComponent(name)
}

func keepWorkspaceThinkingLevel(previousComponent, previousSource string, rewrite workspaceAgentRewrite, level string) bool {
	if rewrite.Component == models.CursorRunnerComponent {
		return false
	}
	if previousComponent == "runnerClaudeCode" && previousSource == runner.CredentialsSourceSubscription {
		switch strings.ToLower(strings.TrimSpace(level)) {
		case runner.ThinkingLevelXHigh, runner.ThinkingLevelMax:
			_, err := normalizeFactoryAgentThinking(rewrite.Component, rewrite.CredentialsSource, level)
			return err == nil
		}
	}
	switch rewrite.Component {
	case "runnerClaudeCode":
		// A Codex effort does not carry over to a Claude subscription model.
		_, err := runner.NormalizeThinkingLevel(level)
		return err == nil
	case "runnerCodex":
		_, err := runner.NormalizeCodexThinkingLevel(level)
		return err == nil
	default:
		return true
	}
}

func rewriteWorkspaceAgentNode(node *models.Node, rewrite workspaceAgentRewrite) bool {
	if node == nil || !isWorkspaceAgentComponent(node.ComponentName()) {
		return false
	}
	credentials, _ := node.Configuration["credentials"].(map[string]any)
	if !keepWorkspaceThinkingLevel(node.ComponentName(), configString(credentials, "source"), rewrite, configString(node.Configuration, runner.ThinkingLevelKey)) {
		delete(node.Configuration, runner.ThinkingLevelKey)
	}
	if node.Ref.Component == nil {
		node.Ref.Component = &models.ComponentRef{}
	}
	node.Ref.Component.Name = rewrite.Component
	if node.Configuration == nil {
		node.Configuration = map[string]any{}
	}
	if rewrite.Component != models.CursorRunnerComponent {
		delete(node.Configuration, "cursorVariant")
	}
	if rewrite.Component == models.SuperPlaneRunnerComponent {
		delete(node.Configuration, "credentials")
		delete(node.Configuration, "model")
		delete(node.Configuration, "maxTurns")
		delete(node.Configuration, "llmProvider")
		return true
	}

	if rewrite.Provider == models.UsageProviderCustom {
		node.Configuration["llmProvider"] = models.UsageProviderCustom
	} else {
		delete(node.Configuration, "llmProvider")
	}
	if rewrite.CredentialsSource == "subscription" {
		if rewrite.Component == models.CursorRunnerComponent {
			delete(node.Configuration, "hostedProvider")
			delete(node.Configuration, "maxTurns")
		}
		node.Configuration["credentials"] = map[string]any{"source": "subscription"}
		node.Configuration["model"] = rewrite.Model
		if node.ID == planningAgentNodeID && rewrite.PlanningModel != "" {
			node.Configuration["model"] = rewrite.PlanningModel
		}
		return true
	}
	node.Configuration["credentials"] = map[string]any{
		"source": "integration",
		"integration": map[string]any{
			"name": rewrite.IntegrationName,
		},
	}
	node.Configuration["model"] = rewrite.Model
	if node.ID == planningAgentNodeID && rewrite.PlanningModel != "" {
		node.Configuration["model"] = rewrite.PlanningModel
	}
	return true
}

func cursorAffectedAutomations(tx *gorm.DB, factory *models.Factory) ([]string, error) {
	canvases, err := factory.ListCanvases(tx)
	if err != nil {
		return nil, err
	}
	versions, err := models.FindLiveCanvasVersions(tx, canvases)
	if err != nil {
		return nil, err
	}
	sources, err := subscriptionIntakeSources(tx, factory)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, canvas := range canvases {
		if canvas.LiveVersionID == nil {
			continue
		}
		version := versions[canvas.ID]
		if version == nil {
			return nil, gorm.ErrRecordNotFound
		}
		// The switch also replaces intake owners on automations without an agent.
		_, intake := sources[canvas.ID]
		scheduled := models.FactoryAppTemplateID(version.Nodes) == scheduledIntakeTemplateID
		if intake || scheduled || slices.ContainsFunc(version.Nodes, func(n models.Node) bool {
			return isWorkspaceAgentComponent(n.ComponentName()) && !models.IsScriptOnlyRunner(n.ComponentName(), n.Configuration)
		}) {
			names = append(names, canvas.Name)
		}
	}
	slices.Sort(names)
	return names, nil
}

func rewriteFactoryCanvases(
	tx *gorm.DB,
	factory *models.Factory,
	ownerID uuid.UUID,
	rewrite workspaceAgentRewrite,
) ([]uuid.UUID, error) {
	canvases, err := factory.ListCanvases(tx)
	if err != nil {
		return nil, err
	}

	changed := make([]uuid.UUID, 0)
	for i := range canvases {
		canvas := &canvases[i]
		if canvas.LiveVersionID == nil {
			continue
		}
		updated, err := rewriteCanvasAgents(tx, canvas, ownerID, rewrite)
		if err != nil {
			return nil, err
		}
		if updated {
			changed = append(changed, canvas.ID)
		}
	}
	return changed, nil
}

func rewriteCanvasAgents(
	tx *gorm.DB,
	canvas *models.Canvas,
	ownerID uuid.UUID,
	rewrite workspaceAgentRewrite,
) (bool, error) {
	live, err := models.FindLiveCanvasVersionInTransaction(tx, canvas.ID)
	if err != nil {
		return false, err
	}
	nodes := slices.Clone(live.Nodes)
	rewritten := make([]models.Node, 0)
	for i := range nodes {
		node := &nodes[i]
		if !isWorkspaceAgentComponent(node.ComponentName()) || models.IsScriptOnlyRunner(node.ComponentName(), node.Configuration) {
			continue
		}
		if !preserveWorkspaceModel(*node, live.Nodes, rewrite) {
			node.Configuration = maps.Clone(node.Configuration)
			if node.Ref.Component != nil {
				component := *node.Ref.Component
				node.Ref.Component = &component
			}
			if rewriteWorkspaceAgentNode(node, rewrite) {
				rewritten = append(rewritten, *node)
			}
			continue
		}
		requested, err := requestedWorkspaceAutomationModel(tx, canvas, live, *node)
		if err != nil {
			return false, err
		}
		node.Configuration = maps.Clone(node.Configuration)
		if node.Ref.Component != nil {
			component := *node.Ref.Component
			node.Ref.Component = &component
		}
		if !rewriteWorkspaceAgentNode(node, rewrite) {
			continue
		}
		node.Configuration[models.AutomationRequestedModelKey] = requested
		if requested != "" {
			route, err := models.ResolveAutomationModel(tx, canvas.OrganizationID, canvas.FactoryID, rewrite.ModelOwnerID, node.ComponentName(), node.Configuration, requested)
			if err != nil {
				return false, err
			}
			node.Configuration["model"] = automationRouteModel(route)
		}
		rewritten = append(rewritten, *node)
	}
	if len(rewritten) == 0 {
		return false, nil
	}

	owner := ownerID
	if owner == uuid.Nil && live.OwnerID != nil {
		owner = *live.OwnerID
	}
	version, err := models.CreateCommitVersionWithSpecInTransaction(
		tx,
		canvas.ID,
		owner,
		"Switch model source",
		nodes,
		nil,
	)
	if err != nil {
		return false, err
	}
	if err := models.PromoteToLiveInTransaction(tx, version, nodes, live.Edges); err != nil {
		return false, err
	}

	if models.FactoryAppTemplateID(nodes) == models.FactoryAppTemplateCustomAutomationID {
		if err := refreshSwitchedAutomationSource(tx, canvas, live, version, rewrite); err != nil {
			return false, err
		}
	}

	now := time.Now()
	for _, node := range rewritten {
		if err := freezeActiveExecutionComponent(tx, canvas.ID, node.ID); err != nil {
			return false, err
		}
		err = tx.Model(&models.CanvasNode{}).
			Where("workflow_id = ? AND node_id = ?", canvas.ID, node.ID).
			Updates(map[string]any{
				"ref":           datatypes.NewJSONType(node.Ref),
				"configuration": datatypes.NewJSONType(node.Configuration),
				"state":         models.CanvasNodeStateReady,
				"state_reason":  nil,
				"updated_at":    now,
			}).Error
		if err != nil {
			return false, err
		}
	}
	return true, nil
}

func refreshSwitchedAutomationSource(tx *gorm.DB, canvas *models.Canvas, previous, version *models.CanvasVersion, rewrite workspaceAgentRewrite) error {
	source, err := findLegacyAutomationSource(tx, canvas)
	if err != nil || source == nil {
		return err
	}
	if source.ArtifactRevision != previous.ID.String() {
		// Preserve the revision check for edits made directly on the canvas.
		return nil
	}
	agent, err := exportAutomationAgent(tx, source.OrganizationID, source.FactoryID, intakeAgentFromCanvasNodes(version.Nodes))
	if err != nil {
		return err
	}
	var previousComponent, previousSource string
	if previousAgent := selectCustomAutomationAgent(previous.Nodes); previousAgent != nil {
		previousComponent = previousAgent.ComponentName()
		credentials, _ := previousAgent.Configuration["credentials"].(map[string]any)
		previousSource = configString(credentials, "source")
	}
	updated, err := automationspec.ReplaceExplicitAgent(source.Source, agent, func(level string) bool {
		return keepWorkspaceThinkingLevel(previousComponent, previousSource, rewrite, level)
	})
	if err != nil {
		return err
	}
	if updated != source.Source {
		source.Source = updated
		source.Revision++
	}
	source.ArtifactRevision = version.ID.String()
	return source.Save(tx)
}

func freezeActiveExecutionComponent(tx *gorm.DB, canvasID uuid.UUID, nodeID string) error {
	var runtime models.CanvasNode
	err := tx.Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).
		Where("workflow_id = ? AND node_id = ?", canvasID, nodeID).
		First(&runtime).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	component := runtime.Ref.Data().Component
	if component == nil || strings.TrimSpace(component.Name) == "" {
		return nil
	}

	var executions []models.CanvasNodeExecution
	err = tx.Where("workflow_id = ? AND node_id = ? AND state IN ?", canvasID, nodeID, models.CanvasNodeExecutionActiveStates).
		Find(&executions).Error
	if err != nil {
		return err
	}
	for i := range executions {
		if executions[i].FrozenComponentName() != "" {
			continue
		}
		metadata := executions[i].Metadata.Data()
		if metadata == nil {
			metadata = map[string]any{}
		}
		metadata[models.CanvasNodeExecutionFrozenComponentKey] = component.Name
		if err := tx.Model(&executions[i]).Update("metadata", datatypes.NewJSONType(metadata)).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureWorkspaceProviderIntegration(
	ctx context.Context,
	tx *gorm.DB,
	encryptor crypto.Encryptor,
	orgID uuid.UUID,
	provider string,
	apiKey string,
	baseURL string,
	apiType string,
) (*models.Integration, error) {
	existing, err := models.FindReadyBYOKIntegration(tx, orgID, provider)
	if err != nil {
		return nil, err
	}
	if provider == modelSourceCustom {
		return ensureCustomProviderIntegration(ctx, tx, encryptor, orgID, existing, apiKey, baseURL, apiType)
	}
	if existing != nil {
		return existing, nil
	}

	key := strings.TrimSpace(apiKey)
	if key == "" {
		return nil, grpcerrors.InvalidArgument(nil, "api key is required")
	}

	appName, err := models.BYOKIntegrationAppName(provider)
	if err != nil {
		return nil, err
	}
	installationName, err := nextInstallationName(tx, orgID, appName)
	if err != nil {
		return nil, err
	}

	integrationID := uuid.New()
	encrypted, err := encryptAPIKey(ctx, encryption.ForDB(tx, encryptor), integrationID, key)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	integration := &models.Integration{
		ID:               integrationID,
		OrganizationID:   orgID,
		AppName:          appName,
		InstallationName: installationName,
		State:            models.IntegrationStateReady,
		Configuration:    datatypes.NewJSONType(map[string]any{"apiKey": encrypted}),
		CreatedAt:        &now,
		UpdatedAt:        &now,
	}
	if err := tx.Create(integration).Error; err != nil {
		return nil, err
	}
	return integration, nil
}

func ensureCustomProviderIntegration(
	ctx context.Context,
	tx *gorm.DB,
	encryptor crypto.Encryptor,
	orgID uuid.UUID,
	existing *models.Integration,
	apiKey string,
	baseURL string,
	apiType string,
) (*models.Integration, error) {
	enabled, err := models.OrganizationHasExperimentalFeatures(
		tx,
		orgID,
		features.FeatureOrganizationBYOK,
		features.FeatureOrganizationBYOKCustomProvider,
	)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, grpcerrors.PermissionDenied(nil, "Custom provider is not enabled for this organization.")
	}

	key := strings.TrimSpace(apiKey)
	url := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	parsedType := strings.TrimSpace(apiType)
	if existing != nil && key == "" && url == "" && parsedType == "" {
		return existing, nil
	}
	if url == "" {
		return nil, grpcerrors.InvalidArgument(nil, "Enter a public http or https URL.")
	}
	if err := llm.ValidateBaseURL(url); err != nil {
		var denial core.NetworkDenial
		if errors.As(err, &denial) {
			core.NoteNetworkDenial(ctx)
		}
		return nil, grpcerrors.InvalidArgument(err, "Enter a public http or https URL.")
	}
	normalizedType, err := customllm.NormalizeAPIType(parsedType)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(err, err.Error())
	}
	if existing == nil && key == "" {
		return nil, grpcerrors.InvalidArgument(nil, "API token is required.")
	}

	if existing != nil {
		return updateCustomProviderIntegration(ctx, tx, encryptor, existing, key, url, normalizedType)
	}

	appName, err := models.BYOKIntegrationAppName(modelSourceCustom)
	if err != nil {
		return nil, err
	}
	installationName, err := nextInstallationName(tx, orgID, appName)
	if err != nil {
		return nil, err
	}
	integrationID := uuid.New()
	encrypted, err := encryptAPIKey(ctx, encryption.ForDB(tx, encryptor), integrationID, key)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	integration := &models.Integration{
		ID:               integrationID,
		OrganizationID:   orgID,
		AppName:          appName,
		InstallationName: installationName,
		State:            models.IntegrationStateReady,
		Configuration: datatypes.NewJSONType(map[string]any{
			"apiKey":  encrypted,
			"baseURL": url,
			"apiType": normalizedType,
		}),
		CreatedAt: &now,
		UpdatedAt: &now,
	}
	if err := tx.Create(integration).Error; err != nil {
		return nil, err
	}
	return integration, nil
}

func updateCustomProviderIntegration(
	ctx context.Context,
	tx *gorm.DB,
	encryptor crypto.Encryptor,
	existing *models.Integration,
	apiKey string,
	baseURL string,
	apiType string,
) (*models.Integration, error) {
	data := existing.Configuration.Data()
	if data == nil {
		data = map[string]any{}
	}
	// A saved token is bound to the previous host. Sending it to a new URL
	// would disclose the credential. Require a replacement token first.
	if customProviderURLChanged(data, baseURL) && strings.TrimSpace(apiKey) == "" {
		return nil, grpcerrors.InvalidArgument(nil, "Enter a new API token when you change the provider URL.")
	}
	if apiKey != "" {
		encrypted, err := encryptAPIKey(ctx, encryption.ForDB(tx, encryptor), existing.ID, apiKey)
		if err != nil {
			return nil, err
		}
		data["apiKey"] = encrypted
	}
	data["baseURL"] = baseURL
	data["apiType"] = apiType
	now := time.Now()
	existing.Configuration = datatypes.NewJSONType(data)
	existing.UpdatedAt = &now
	if err := tx.Save(existing).Error; err != nil {
		return nil, err
	}
	return existing, nil
}

func customProviderURLChanged(data map[string]any, baseURL string) bool {
	previous, _ := data["baseURL"].(string)
	return normalizeCustomProviderURL(previous) != normalizeCustomProviderURL(baseURL)
}

func normalizeCustomProviderURL(value string) string {
	return strings.TrimRight(strings.TrimSpace(value), "/")
}

func encryptAPIKey(ctx context.Context, encryptor crypto.Encryptor, integrationID uuid.UUID, apiKey string) (string, error) {
	if encryptor == nil {
		return "", fmt.Errorf("encryptor is required")
	}
	encrypted, err := encryptor.Encrypt(ctx, []byte(apiKey), []byte(integrationID.String()))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(encrypted), nil
}

func nextInstallationName(tx *gorm.DB, orgID uuid.UUID, appName string) (string, error) {
	name := appName
	for i := 2; i < 100; i++ {
		_, err := models.FindIntegrationByName(tx, orgID, name)
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return name, nil
			}
			return "", err
		}
		name = fmt.Sprintf("%s-%d", appName, i)
	}
	return "", fmt.Errorf("could not choose an installation name for %s", appName)
}

func switchFactoryModelSource(
	ctx context.Context,
	tx *gorm.DB,
	reg *registry.Registry,
	factory *models.Factory,
	source string,
	apiKey string,
	baseURL string,
	apiType string,
	defaultOwnerID string,
) ([]uuid.UUID, string, error) {
	source = strings.TrimSpace(source)
	provider := modelSourceSubscriptionProvider(source)
	subscription := provider != ""
	if subscription {
		if _, err := models.ActiveCodexMember(tx, factory.OrganizationID, versionOwnerID(ctx)); err != nil {
			return nil, "", err
		}
		ownerID, err := uuid.Parse(strings.TrimSpace(defaultOwnerID))
		if err != nil || ownerID == uuid.Nil {
			return nil, "", factoryErrorToStatus(invalidArgument(subscriptionDefaultOwnerRequired(provider)), "failed to switch model source")
		}
		defaultOwnerID = ownerID.String()
		eligible, err := models.SubscriptionOwnerEligibleFor(tx.Clauses(clause.Locking{Strength: "SHARE"}).Session(&gorm.Session{}), provider, factory.OrganizationID, factory.ID, ownerID)
		if err != nil {
			return nil, "", err
		}
		if !eligible {
			return nil, "", factoryErrorToStatus(invalidArgument("The default task owner is unavailable. "+subscriptionDefaultOwnerRequired(provider)+"."), "failed to switch model source")
		}
	}
	if provider == models.SubscriptionProviderCursor && provider == factory.SubscriptionProvider() && factory.OnboardingConfigValue().CodexDefaultOwnerID == defaultOwnerID {
		return nil, "", nil
	}
	var integration *models.Integration
	if source != modelSourceHosted && !subscription {
		if err := models.RequireOrganizationBYOKAccess(tx, factory.OrganizationID, source); err != nil {
			return nil, "", factoryErrorToStatus(err, "failed to switch model source")
		}
		saved, err := ensureWorkspaceProviderIntegration(ctx, tx, reg.Encryptor, factory.OrganizationID, source, apiKey, baseURL, apiType)
		if err != nil {
			return nil, "", err
		}
		integration = saved
	}

	integrationName := ""
	integrationID := ""
	var modelIDs []string
	if integration != nil {
		integrationName = integration.InstallationName
		integrationID = integration.ID.String()
		ids, err := organizations.ListConnectedBYOKModelIDs(ctx, tx, reg, integration)
		if err == nil {
			if err := models.CreateOrganizationBYOKModelAllowlistIfAbsent(tx, factory.OrganizationID, source, datatypes.JSONSlice[string](ids)); err != nil {
				return nil, "", err
			}
		}
		if strings.TrimSpace(source) == modelSourceCustom {
			if err != nil {
				return nil, "", err
			}
			modelIDs = ids
		} else if err != nil && !providerModelListUsesDefaults(err) {
			return nil, "", err
		} else if err != nil {
			log.WithError(err).Warn("model list unavailable; switch uses default agent models")
		} else {
			modelIDs = ids
		}
	}
	rewrite, err := workspaceAgentRewriteFor(source, integrationName, modelIDs)
	if err != nil {
		return nil, "", err
	}
	if integration != nil {
		rewrite, err = applyWorkspaceModelPolicyToRewrite(tx, factory, rewrite, modelIDs)
		if err != nil {
			return nil, "", err
		}
	}

	modelOwnerID := versionOwnerID(ctx)
	if subscription {
		modelOwnerID = uuid.MustParse(defaultOwnerID)
	}
	rewrite.ModelOwnerID = modelOwnerID
	if provider == models.SubscriptionProviderCursor && provider != factory.SubscriptionProvider() {
		if err := validateWorkspaceCursorFleets(tx, factory); err != nil {
			return nil, "", err
		}
	}
	if err := validateWorkspaceAutomationRewrite(tx, factory, modelOwnerID, rewrite); err != nil {
		return nil, "", err
	}

	memberProvider := string(provider)
	if provider == models.SubscriptionProviderCodex {
		memberProvider = ""
	}
	patch := models.FactoryOnboardingPatch{AgentHarness: &rewrite.Harness, CodexSubscription: &subscription, MemberSubscriptionProvider: &memberProvider}
	if current := factory.SubscriptionProvider(); current != "" && provider != current {
		// The saved member pool was validated for the previous provider.
		mode, members := "", []string{}
		patch.CodexAssignmentMode, patch.CodexAssignmentMemberIDs = &mode, &members
	}
	if subscription {
		patch.CodexDefaultOwnerID = &defaultOwnerID
	}
	if integration != nil {
		id := integration.ID.String()
		patch.AgentIntegrationID = &id
	}
	if rewrite.Component == models.SuperPlaneRunnerComponent || subscription {
		cleared := ""
		patch.AgentIntegrationID = &cleared
	}
	if err := factory.UpdateOnboarding(tx, patch); err != nil {
		return nil, "", err
	}

	ownerID := versionOwnerID(ctx)
	changed, err := rewriteFactoryCanvases(tx, factory, ownerID, rewrite)
	if err != nil {
		return nil, "", err
	}
	if subscription {
		repaired, err := replaceSubscriptionIntakeOwners(tx, factory, uuid.MustParse(defaultOwnerID), ownerID)
		if err != nil {
			return nil, "", err
		}
		for _, canvasID := range repaired {
			if !slices.Contains(changed, canvasID) {
				changed = append(changed, canvasID)
			}
		}
	}
	return changed, integrationID, nil
}

func preserveWorkspaceModel(node models.Node, nodes []models.Node, rewrite workspaceAgentRewrite) bool {
	// A legacy Cursor canvas can store an explicit model without requestedModel.
	// Changing the funding member must revalidate that choice on the new account.
	if node.ComponentName() == models.CursorRunnerComponent && rewrite.Component == models.CursorRunnerComponent {
		return true
	}
	_, marked := node.Configuration[models.AutomationRequestedModelKey]
	return marked || models.FactoryAppTemplateID(nodes) != ""
}

func validateWorkspaceAutomationRewrite(tx *gorm.DB, factory *models.Factory, ownerID uuid.UUID, rewrite workspaceAgentRewrite) error {
	canvases, err := factory.ListCanvases(tx)
	if err != nil {
		return err
	}
	var cursorModels models.CursorModelSelection
	if rewrite.Component == models.CursorRunnerComponent {
		cursorModels, err = models.SelectableCursorModels(tx, factory.OrganizationID, factory, ownerID, "")
		if err != nil {
			return err
		}
	}
	var incompatible []string
	for _, canvas := range canvases {
		if canvas.LiveVersionID == nil {
			continue
		}
		version, err := models.FindLiveCanvasVersionInTransaction(tx, canvas.ID)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, node := range version.Nodes {
			if !isWorkspaceAgentComponent(node.ComponentName()) || models.IsScriptOnlyRunner(node.ComponentName(), node.Configuration) {
				continue
			}
			if !preserveWorkspaceModel(node, version.Nodes, rewrite) {
				continue
			}
			requested, err := requestedWorkspaceAutomationModel(tx, &canvas, version, node)
			if err != nil {
				return err
			}
			if rewrite.Component == models.CursorRunnerComponent {
				variant := configString(node.Configuration, "cursorVariant")
				if requested == "" && variant == "" {
					continue
				}
				if _, err := cursorModels.Choice(requested, variant); err != nil {
					incompatible = append(incompatible, fmt.Sprintf("%s (%s): %s", canvas.Name, requested, err))
				}
				continue
			}
			if requested == "" || seen[requested] {
				continue
			}
			seen[requested] = true
			node.Configuration = maps.Clone(node.Configuration)
			if node.Ref.Component != nil {
				component := *node.Ref.Component
				node.Ref.Component = &component
			}
			rewriteWorkspaceAgentNode(&node, rewrite)
			if _, err := models.ResolveAutomationModel(tx, factory.OrganizationID, &factory.ID, ownerID, node.ComponentName(), node.Configuration, requested); err != nil {
				if !isAutomationModelValidationError(err) {
					return err
				}
				incompatible = append(incompatible, fmt.Sprintf("%s (%s): %s", canvas.Name, requested, err))
			}
		}
	}
	if len(incompatible) > 0 {
		return invalidArgument("The model source does not support these automation models: " + strings.Join(incompatible, "; "))
	}
	return nil
}

func validateWorkspaceCursorFleets(tx *gorm.DB, factory *models.Factory) error {
	canvases, err := factory.ListCanvases(tx)
	if err != nil {
		return err
	}
	versions, err := models.FindLiveCanvasVersions(tx, canvases)
	if err != nil {
		return err
	}
	var incompatible []string
	fleetSupport := map[string]bool{}
	for _, canvas := range canvases {
		if canvas.LiveVersionID == nil {
			continue
		}
		version := versions[canvas.ID]
		if version == nil {
			return gorm.ErrRecordNotFound
		}
		for _, node := range version.Nodes {
			if !isWorkspaceAgentComponent(node.ComponentName()) || models.IsScriptOnlyRunner(node.ComponentName(), node.Configuration) {
				continue
			}
			slug := strings.TrimSpace(configString(node.Configuration, "machineType"))
			// Runner admission validates the resolved value of a fleet expression.
			if configuration.ExpressionPlaceholderRegex.MatchString(slug) {
				continue
			}
			supported, checked := fleetSupport[slug]
			if !checked {
				supported, err = workspaceFleetSupportsCursor(tx, factory.OrganizationID, slug)
				if err != nil {
					return err
				}
				fleetSupport[slug] = supported
			}
			if !supported {
				incompatible = append(incompatible, canvas.Name)
				break
			}
		}
	}
	if len(incompatible) > 0 {
		slices.Sort(incompatible)
		return invalidArgument("To use Grok Build, select an enabled installation fleet for these automations: " + strings.Join(incompatible, "; "))
	}
	return nil
}

func workspaceFleetSupportsCursor(tx *gorm.DB, organizationID uuid.UUID, slug string) (bool, error) {
	if slug == "" {
		return false, nil
	}
	fleet, err := models.FindEnabledRunnerFleetForOrganization(tx, organizationID, slug)
	if errors.Is(err, models.ErrRunnerFleetNotFound) || errors.Is(err, models.ErrOrganizationRunnersDisabled) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return fleet.RequireCursorSupport() == nil, nil
}

func requestedWorkspaceAutomationModel(tx *gorm.DB, canvas *models.Canvas, version *models.CanvasVersion, node models.Node) (string, error) {
	return automations.RequestedWorkflowModel(tx, canvas, version.ID, node.ComponentName(), node.Configuration)
}

func applyWorkspaceModelPolicyToRewrite(tx *gorm.DB, factory *models.Factory, rewrite workspaceAgentRewrite, catalog []string) (workspaceAgentRewrite, error) {
	policy, err := models.FindFactoryLLMModelAllowlist(tx, factory.ID, rewrite.Provider, models.UsageFundingSourceBYOK)
	if err != nil {
		return workspaceAgentRewrite{}, err
	}
	parentSaved, err := models.OrganizationBYOKModelAllowlistExists(tx, factory.OrganizationID, rewrite.Provider)
	if err != nil {
		return workspaceAgentRewrite{}, err
	}
	if policy.InheritsParent() && !parentSaved {
		return rewrite, nil
	}
	permitted, err := models.ResolveSelectableLLMModels(tx, factory.OrganizationID, &factory.ID, rewrite.Provider, models.UsageFundingSourceBYOK)
	if err != nil {
		return workspaceAgentRewrite{}, err
	}
	// A nil catalog means the provider list was temporarily unavailable. Saved
	// policy still applies; a successful empty response permits no models.
	if catalog != nil {
		permitted = models.IntersectModelIDs(permitted, catalog)
	}
	slices.Sort(permitted)
	if len(permitted) == 0 {
		rewrite.Model = ""
		rewrite.PlanningModel = ""
		return rewrite, nil
	}
	if !slices.Contains(permitted, rewrite.Model) {
		rewrite.Model = permitted[0]
	}
	if !slices.Contains(permitted, rewrite.PlanningModel) {
		rewrite.PlanningModel = rewrite.Model
	}
	return rewrite, nil
}

// providerModelListUsesDefaults reports a temporary catalog failure.
// An invalid key still stops the switch. A rate limit, outage, or transport
// error uses the provider default models, the same path as an empty list.
func providerModelListUsesDefaults(err error) bool {
	var providerErr *core.ProviderAPIError
	if !errors.As(err, &providerErr) {
		return false
	}
	return providerErr.IsRateLimited() || providerErr.IsUnavailable() || providerErr.IsTransport()
}

func versionOwnerID(ctx context.Context) uuid.UUID {
	userID, ok := authentication.GetUserIdFromMetadata(ctx)
	if !ok {
		return uuid.Nil
	}
	parsed, err := uuid.Parse(userID)
	if err != nil {
		return uuid.Nil
	}
	return parsed
}

func SwitchFactoryModelSourceInTransaction(
	ctx context.Context,
	reg *registry.Registry,
	organizationID string,
	factoryID string,
	source string,
	apiKey string,
	baseURL string,
	apiType string,
	defaultOwnerIDs ...string,
) ([]uuid.UUID, string, error) {
	if reg == nil {
		return nil, "", fmt.Errorf("integration registry is required")
	}

	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, "", err
	}

	defaultOwnerID := ""
	if len(defaultOwnerIDs) > 0 {
		defaultOwnerID = defaultOwnerIDs[0]
	}
	var changed []uuid.UUID
	var integrationID string
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		factory, err := lockFactory(tx, orgID, factoryID)
		if err != nil {
			return err
		}
		var savedID string
		changed, savedID, err = switchFactoryModelSource(ctx, tx, reg, factory, source, apiKey, baseURL, apiType, defaultOwnerID)
		integrationID = savedID
		return err
	})
	return changed, integrationID, err
}

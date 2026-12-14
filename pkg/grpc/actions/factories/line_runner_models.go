package factories

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

const (
	runnerClaudeCode = "runnerClaudeCode"
	runnerCodex      = "runnerCodex"
	runnerOpenRouter = "runnerOpenRouter"
)

func ListFactoryLineRunnerModels(
	ctx context.Context,
	organizationID string,
	req *pb.ListFactoryLineRunnerModelsRequest,
) (*pb.ListFactoryLineRunnerModelsResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list line runner models")
	}
	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list line runner models")
	}

	ownerID, err := resolveModelCatalogOwner(ctx, db, factory, req.GetOrderId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to resolve model owner")
	}
	catalog, err := loadLineRunnerModelCatalog(db, factory, req.GetLineName(), ownerID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list line runner models")
	}

	response := &pb.ListFactoryLineRunnerModelsResponse{
		Models:            serializeLineRunnerModels(catalog.ids(), catalog.names),
		UsesHostedFunding: catalog.usesHostedFunding,
	}
	if ownerID != uuid.Nil && factory.SubscriptionProvider() == models.SubscriptionProviderCodex {
		if err := addCodexFastModeCapabilities(db, factory, ownerID, response); err != nil {
			return nil, err
		}
		return response, nil
	}
	if factory.SubscriptionProvider() != models.SubscriptionProviderClaude || ownerID == uuid.Nil {
		return response, nil
	}
	steps, err := catalog.line.ExecutionPlan(db)
	var stageErr *models.FactoryLineStageAutomationError
	if errors.Is(err, models.ErrFactoryLineHasNoSteps) || errors.As(err, &stageErr) {
		return response, nil
	}
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load line thinking options")
	}
	runners, err := loadLineThinkingRunners(db, steps)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load line thinking options")
	}
	if !runners.onlyClaudeSubscriptions() {
		return response, nil
	}
	claudeCatalog, err := models.LoadClaudeSubscriptionModelCatalog(db, orgID, factory.ID, ownerID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load line thinking options")
	}
	response.ThinkingByModel = make(map[string]*pb.FactoryLineRunnerThinking)
	for _, model := range response.Models {
		if levels := claudeModelEffortLevels(claudeCatalog.Models[model.Id]); levels != nil {
			response.ThinkingByModel[model.Id] = &pb.FactoryLineRunnerThinking{SupportedEffortLevels: levels}
		}
	}
	levels, err := runners.inheritedClaudeEffortLevels(db, claudeCatalog, ownerID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to load line thinking options")
	}
	if levels != nil {
		response.DefaultThinking = &pb.FactoryLineRunnerThinking{SupportedEffortLevels: levels}
	}
	return response, nil
}

func addCodexFastModeCapabilities(db *gorm.DB, factory *models.Factory, ownerID uuid.UUID, response *pb.ListFactoryLineRunnerModelsResponse) error {
	if len(response.Models) == 0 {
		return nil
	}
	connection, err := models.FindCodexConnection(db, factory.OrganizationID, ownerID)
	if errors.Is(err, models.ErrCodexConnectionNotFound) {
		return nil
	}
	if err != nil {
		return factoryErrorToStatus(err, "failed to list model capabilities")
	}
	defaultModel, err := models.ResolveFactoryCodexSubscriptionModel(db, factory.OrganizationID, factory.ID, ownerID, "")
	if err != nil && !errors.Is(err, models.ErrSubscriptionModelUnavailable) {
		return factoryErrorToStatus(err, "failed to resolve the default model")
	}
	response.DefaultSupportsFastMode = err == nil && connection.SupportsFastMode(defaultModel)
	for _, model := range response.Models {
		model.SupportsFastMode = connection.SupportsFastMode(model.Id)
	}
	return nil
}

func listLineRunnerModels(tx *gorm.DB, orgID, factoryID uuid.UUID, lineName string, ownerIDs ...uuid.UUID) ([]string, bool, error) {
	factory, err := models.FindFactory(tx, orgID, factoryID)
	if err != nil {
		return nil, false, err
	}
	catalog, err := loadLineRunnerModelCatalog(tx, factory, lineName, ownerIDs...)
	return catalog.ids(), catalog.usesHostedFunding, err
}

type lineRunnerModelCatalog struct {
	line              *models.FactoryLine
	names             map[string]string
	usesHostedFunding bool
}

func (c lineRunnerModelCatalog) ids() []string {
	return slices.Sorted(maps.Keys(c.names))
}

func loadLineRunnerModelCatalog(tx *gorm.DB, factory *models.Factory, lineName string, ownerIDs ...uuid.UUID) (lineRunnerModelCatalog, error) {
	lineName = strings.TrimSpace(lineName)
	if lineName == "" {
		return lineRunnerModelCatalog{}, invalidArgument("line_name is required")
	}

	line, err := factory.FindLineByName(tx, lineName)
	if err != nil {
		return lineRunnerModelCatalog{}, err
	}

	catalog := lineRunnerModelCatalog{line: line, names: map[string]string{}}
	for _, step := range line.Steps {
		if step.AppID == uuid.Nil {
			continue
		}
		version, err := models.FindLiveCanvasVersionInTransaction(tx, step.AppID)
		if err != nil {
			return lineRunnerModelCatalog{}, err
		}
		for _, node := range []models.Node(version.Nodes) {
			if lineRunnerNodeUsesHostedFunding(node) {
				catalog.usesHostedFunding = true
			}
			ids, names, err := lineRunnerModelsForNode(tx, factory.OrganizationID, factory.ID, node, ownerIDs...)
			if err != nil {
				return lineRunnerModelCatalog{}, err
			}
			for _, id := range ids {
				if catalog.names[id] == "" {
					catalog.names[id] = names[id]
				}
			}
		}
	}
	return catalog, nil
}

// lineRunnerNodeUsesHostedFunding reports whether a runner node spends
// SuperPlane-hosted funds. The SuperPlane runner is always hosted; the other
// runners follow their credentials source.
func lineRunnerNodeUsesHostedFunding(node models.Node) bool {
	if node.ComponentName() == models.SuperPlaneRunnerComponent {
		return true
	}
	if _, ok := runnerNodeProvider(node); !ok {
		return false
	}
	return runnerFundingSource(node.Configuration) == models.UsageFundingSourceHosted
}

func lineRunnerModelsForNode(tx *gorm.DB, orgID, factoryID uuid.UUID, node models.Node, ownerIDs ...uuid.UUID) ([]string, map[string]string, error) {
	credentials, _ := node.Configuration["credentials"].(map[string]any)
	if provider := models.SubscriptionProviderForRunner(node.ComponentName()); provider != "" && credentials["source"] == "subscription" {
		if len(ownerIDs) != 1 {
			return nil, nil, nil
		}
		return models.FactorySubscriptionModelCatalog(tx, provider, orgID, factoryID, ownerIDs[0])
	}
	if node.ComponentName() == models.SuperPlaneRunnerComponent {
		ids, err := hostedSelectableLineRunnerModels(tx, orgID, factoryID)
		return ids, nil, err
	}

	provider, ok := runnerNodeProvider(node)
	if !ok {
		return nil, nil, nil
	}
	ids, err := models.ResolveSelectableLLMModels(
		tx,
		orgID,
		&factoryID,
		provider,
		runnerFundingSource(node.Configuration),
	)
	if err != nil {
		return nil, nil, err
	}
	stored := storedRunnerModel(node.Configuration)
	if stored != "" {
		include, err := storedRunnerModelIsAvailable(tx, orgID, factoryID, node)
		if err != nil {
			return nil, nil, err
		}
		if include {
			ids = append(ids, stored)
		}
	}
	return concreteLineRunnerModels(ids), nil, nil
}

// storedRunnerModelIsAvailable applies the execution gate to stored BYOK
// models and Hosted models.
func storedRunnerModelIsAvailable(tx *gorm.DB, orgID, factoryID uuid.UUID, node models.Node) (bool, error) {
	return models.RunnerAcceptsModel(tx, orgID, &factoryID, node.ComponentName(), node.Configuration, storedRunnerModel(node.Configuration))
}

func hostedSelectableLineRunnerModels(tx *gorm.DB, orgID, factoryID uuid.UUID) ([]string, error) {
	selectable, err := models.ListSelectableLLMModels(tx, orgID, &factoryID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(selectable))
	for _, model := range selectable {
		if model.Source.ID != models.UsageFundingSourceHosted {
			continue
		}
		ids = append(ids, model.Key)
	}
	return concreteLineRunnerModels(ids), nil
}

func concreteLineRunnerModels(ids []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		resolved := models.ConcreteClaudeModelID(id, ids)
		if _, dup := seen[resolved]; dup {
			continue
		}
		seen[resolved] = struct{}{}
		out = append(out, resolved)
	}
	return out
}

func runnerNodeProvider(node models.Node) (string, bool) {
	if provider, _ := node.Configuration["llmProvider"].(string); strings.TrimSpace(provider) == models.UsageProviderCustom {
		return models.UsageProviderCustom, true
	}
	return runnerComponentProvider(node.ComponentName())
}

func runnerComponentProvider(component string) (string, bool) {
	switch component {
	case runnerClaudeCode:
		return models.UsageProviderAnthropic, true
	case runnerCodex:
		return models.UsageProviderOpenAI, true
	case runnerOpenRouter:
		return models.UsageProviderOpenRouter, true
	default:
		return "", false
	}
}

func storedRunnerModel(configuration map[string]any) string {
	model, _ := configuration["model"].(string)
	return strings.TrimSpace(model)
}

func runnerFundingSource(configuration map[string]any) string {
	credentials, _ := configuration["credentials"].(map[string]any)
	source, _ := credentials["source"].(string)
	switch strings.TrimSpace(source) {
	case "secret", "integration", "subscription":
		return models.UsageFundingSourceBYOK
	default:
		return models.UsageFundingSourceHosted
	}
}

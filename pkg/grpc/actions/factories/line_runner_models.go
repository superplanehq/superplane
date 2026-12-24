package factories

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/organizations"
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
	owners := lineRunnerModelOwners{subscription: ownerID}
	if factory.SubscriptionProvider() == models.SubscriptionProviderCursor {
		owners.cursor = ownerID
	}
	// When no eligible owner was resolved, a saved Grok Build owner may
	// still have a catalog refresh status to show.
	if req.GetOrderId() != "" && owners.cursor == uuid.Nil {
		if order, err := factory.FindWorkOrderByRef(db, req.GetOrderId()); err == nil {
			owners.cursor = subscriptionOrderOwnerID(db, order)
		}
	}
	catalog, err := loadLineRunnerModelCatalog(db, factory, req.GetLineName(), owners)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list line runner models")
	}

	response := &pb.ListFactoryLineRunnerModelsResponse{
		Models:            serializeLineRunnerModels(catalog.ids(), catalog.names),
		UsesHostedFunding: catalog.usesHostedFunding,
	}
	if factory.SubscriptionProvider() == models.SubscriptionProviderCursor {
		for _, m := range response.Models {
			m.CursorVariants = organizations.SerializeCursorVariants(catalog.variants[m.Id])
		}
		response.CatalogStatus = catalog.cursorStatus
		response.EffectiveDefaultModelId = catalog.cursorDefault
		return response, nil
	}
	if factory.SubscriptionProvider() != models.SubscriptionProviderClaude || ownerID == uuid.Nil {
		return response, nil
	}
	if len(catalog.steps) == 0 {
		return response, nil
	}
	runners, err := loadLineThinkingRunners(db, catalog.steps)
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

type lineRunnerModelCatalog struct {
	steps             []models.FactoryLineStep
	runners           []lineModelRunner
	names             map[string]string
	usesHostedFunding bool
	cursorDefault     string
	cursorStatus      string
	variants          map[string][]cursor.Variant
}

type lineModelRunner struct {
	node     models.Node
	ids      []string
	portable bool
}

func (c lineRunnerModelCatalog) ids() []string {
	return slices.Sorted(maps.Keys(c.names))
}

type lineRunnerModelOwners struct {
	subscription uuid.UUID
	cursor       uuid.UUID
}

func loadLineRunnerModelCatalog(tx *gorm.DB, factory *models.Factory, lineName string, owners lineRunnerModelOwners) (lineRunnerModelCatalog, error) {
	lineName = strings.TrimSpace(lineName)
	if lineName == "" {
		return lineRunnerModelCatalog{}, invalidArgument("line_name is required")
	}

	line, err := factory.FindLineByName(tx, lineName)
	if err != nil {
		return lineRunnerModelCatalog{}, err
	}

	steps, err := line.ExecutionPlan(tx)
	var stageErr *models.FactoryLineStageAutomationError
	if errors.Is(err, models.ErrFactoryLineHasNoSteps) || errors.As(err, &stageErr) {
		return lineRunnerModelCatalog{}, nil
	}
	if err != nil {
		return lineRunnerModelCatalog{}, err
	}
	return loadDispatchableRunnerModelCatalog(tx, factory, steps, 0, owners)
}

func loadDispatchableRunnerModelCatalog(tx *gorm.DB, factory *models.Factory, steps []models.FactoryLineStep, firstStep int, owners lineRunnerModelOwners) (lineRunnerModelCatalog, error) {
	catalog, err := loadCombinedRunnerModelCatalog(tx, factory, steps, firstStep, owners)
	if err != nil {
		return lineRunnerModelCatalog{}, err
	}
	if catalog.cursorStatus == "" {
		if err := catalog.keepDispatchableModels(tx, factory, owners.subscription); err != nil {
			return lineRunnerModelCatalog{}, err
		}
	}
	return catalog, nil
}

// Verify handoffs use the combined catalog because they do not run any steps.
func loadCombinedRunnerModelCatalog(tx *gorm.DB, factory *models.Factory, steps []models.FactoryLineStep, firstStep int, owners lineRunnerModelOwners) (lineRunnerModelCatalog, error) {
	catalog := lineRunnerModelCatalog{steps: steps, names: map[string]string{}}
	appIDs := make([]uuid.UUID, 0, len(steps))
	for _, step := range steps {
		if step.AppID != uuid.Nil {
			appIDs = append(appIDs, step.AppID)
		}
	}
	specs, err := models.FindLiveCanvasSpecsByCanvasIDs(tx.Where("workflows.deleted_at IS NULL"), appIDs)
	if err != nil {
		return lineRunnerModelCatalog{}, err
	}
	var selection *models.CursorModelSelection
	var cursorDefaults []string
	for i, step := range steps {
		if step.AppID == uuid.Nil {
			continue
		}
		spec, ok := specs[step.AppID]
		if !ok {
			if i < firstStep {
				continue
			}
			return lineRunnerModelCatalog{}, gorm.ErrRecordNotFound
		}
		managed := models.FactoryAppTemplateID(spec.Nodes) != ""
		for _, node := range spec.NodesFromEntrypoint(step.Entrypoint) {
			component := node.ComponentName()
			if !models.IsAgentRunnerComponent(component) || models.IsScriptOnlyRunner(component, node.Configuration) {
				continue
			}
			credentials, _ := node.Configuration["credentials"].(map[string]any)
			if component == runnerClaudeCode && credentials["source"] == models.UsageFundingSourceSubscription && models.ClaudeRunsOnlyScriptSteps(node.Configuration) {
				continue
			}
			if component == models.CursorRunnerComponent {
				if selection == nil {
					// A Grok Build line offers models for its Grok Build runners.
					clear(catalog.names)
					catalog.cursorStatus = models.CursorCatalogUnavailable
					if owners.cursor == uuid.Nil {
						continue
					}
					selected, err := models.SelectableCursorModels(tx, factory.OrganizationID, factory, owners.cursor, "")
					if errors.Is(err, models.ErrCursorMemberIneligible) {
						continue
					}
					if err != nil {
						return lineRunnerModelCatalog{}, err
					}
					selection = &selected
					catalog.cursorStatus = selected.Status
					catalog.variants = map[string][]cursor.Variant{}
					for _, model := range selected.Models {
						catalog.names[model.Model.ID] = model.Label
						catalog.variants[model.Model.ID] = model.CursorVariants
					}
				}
				requested, err := models.RequestedAutomationModel(node.ComponentName(), node.Configuration)
				if err != nil {
					return lineRunnerModelCatalog{}, err
				}
				choice, err := selection.Choice(requested, configString(node.Configuration, "cursorVariant"))
				if err != nil {
					choice = models.CursorChoice{}
				}
				cursorDefaults = append(cursorDefaults, choice.Model)
				continue
			}
			// Cursor owns the choice even when its step is skipped.
			if i < firstStep {
				continue
			}
			if lineRunnerNodeUsesHostedFunding(node) {
				catalog.usesHostedFunding = true
			}
			if catalog.cursorStatus != "" {
				continue
			}
			ids, names, err := lineRunnerModelsForNode(tx, factory, node, owners)
			if err != nil {
				return lineRunnerModelCatalog{}, err
			}
			_, portable := node.Configuration[models.AutomationRequestedModelKey]
			catalog.runners = append(catalog.runners, lineModelRunner{node: node, ids: ids, portable: managed || portable})
			for _, id := range ids {
				if catalog.names[id] == "" {
					catalog.names[id] = names[id]
				}
			}
		}
	}
	if len(cursorDefaults) > 0 && len(slices.Compact(cursorDefaults)) == 1 {
		catalog.cursorDefault = cursorDefaults[0]
	}
	return catalog, nil
}

// Dispatch applies the same override to every non-Cursor model runner.
func (c *lineRunnerModelCatalog) keepDispatchableModels(tx *gorm.DB, factory *models.Factory, ownerID uuid.UUID) error {
	for _, runner := range c.runners {
		for id := range c.names {
			allowed, err := runner.acceptsModel(tx, factory, ownerID, id)
			if err != nil {
				return err
			}
			if !allowed {
				delete(c.names, id)
			}
		}
	}
	return nil
}

func (r lineModelRunner) acceptsModel(tx *gorm.DB, factory *models.Factory, ownerID uuid.UUID, model string) (bool, error) {
	component := r.node.ComponentName()
	if !r.portable {
		listed := slices.Contains(r.ids, model)
		if listed || component != models.SuperPlaneRunnerComponent {
			return listed, nil
		}
		// The hosted catalog lists qualified keys, but a configured provider can also accept native IDs.
		return models.RunnerAcceptsModel(tx, factory.OrganizationID, &factory.ID, component, r.node.Configuration, model)
	}
	_, err := models.ResolveAutomationModel(tx, factory.OrganizationID, &factory.ID, ownerID, component, r.node.Configuration, model)
	if errors.Is(err, models.ErrAutomationModelUnavailable) || errors.Is(err, models.ErrAutomationModelAmbiguous) || errors.Is(err, models.ErrSelectableLLMModelIncomplete) {
		return false, nil
	}
	return err == nil, err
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

func lineRunnerModelsForNode(tx *gorm.DB, factory *models.Factory, node models.Node, owners lineRunnerModelOwners) ([]string, map[string]string, error) {
	orgID, factoryID := factory.OrganizationID, factory.ID
	credentials, _ := node.Configuration["credentials"].(map[string]any)
	if provider := models.SubscriptionProviderForRunner(node.ComponentName()); provider != "" && credentials["source"] == "subscription" {
		if owners.subscription == uuid.Nil {
			return nil, nil, nil
		}
		return models.FactorySubscriptionModelCatalog(tx, provider, orgID, factoryID, owners.subscription)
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
	case models.CursorRunnerComponent:
		return models.UsageProviderCursor, true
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

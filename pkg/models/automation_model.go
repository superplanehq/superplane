package models

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

const AutomationRequestedModelKey = "requestedModel"

var (
	ErrAutomationModelUnavailable = errors.New("model is unavailable for the configured source")
	ErrAutomationModelAmbiguous   = errors.New("multiple routes offer the requested model")
)

// AutomationModelRoute is the provider-native execution snapshot. The node
// keeps its portable request separately so later runs can use a changed route.
type AutomationModelRoute struct {
	Provider      string
	Model         string
	FundingSource string
}

// PortableAutomationModelID removes legacy routing information. Only known
// catalog namespaces and explicit spelling aliases identify the same model.
func PortableAutomationModelID(value, providerHint string) (string, error) {
	model := strings.TrimSpace(value)
	cursorNative := strings.EqualFold(strings.TrimSpace(providerHint), UsageProviderCursor)
	if prefix, rest, found := strings.Cut(model, hostedLLMModelKeySeparator); found {
		source, fundingErr := normalizeLLMFundingSource(prefix)
		fundingQualified := fundingErr == nil
		if fundingQualified {
			prefix, rest, _ = strings.Cut(rest, hostedLLMModelKeySeparator)
		}
		provider := strings.ToLower(strings.TrimSpace(prefix))
		if source == UsageFundingSourceSubscription && provider == UsageProviderCursor {
			parsed, err := ParseSelectableLLMModelKey(model)
			return parsed.Model.ID, err
		}
		if !cursorNative && (provider == UsageProviderCustom || slices.Contains(hostedLLMProviders, provider)) {
			// A native model ID can itself contain the routing separator.
			model = strings.TrimSpace(rest)
			if model == "" {
				return "", ErrSelectableLLMModelIncomplete
			}
		} else if !cursorNative && fundingQualified {
			return "", ErrSelectableLLMModelIncomplete
		}
	}
	if cursorNative {
		return model, nil
	}
	if native, found := strings.CutPrefix(model, "openai/"); found && isOpenAICatalogModel(native) {
		model = native
	}
	if native, found := strings.CutPrefix(model, "anthropic/"); found && strings.HasPrefix(native, "claude-") {
		model = native
	}
	return portableModelSpelling(model), nil
}

// RequestedAutomationModel adapts nodes saved before requestedModel existed.
// A present empty request must override an older baked-in default model.
func RequestedAutomationModel(component string, configuration map[string]any) (string, error) {
	provider := automationModelProvider(component, configuration)
	if requested, found := configuration[AutomationRequestedModelKey]; found {
		value, ok := requested.(string)
		if !ok {
			return "", errors.New("requested model must be a string")
		}
		return PortableAutomationModelID(value, provider)
	}
	return PortableAutomationModelID(configurationStringValue(configuration, "model"), provider)
}

// ResolveAutomationModel is shared by YAML validation, source switches, and
// new executions. It never changes a workflow node or an execution snapshot.
func ResolveAutomationModel(tx *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID, ownerID uuid.UUID, component string, configuration map[string]any, requested string) (AutomationModelRoute, error) {
	provider := automationModelProvider(component, configuration)
	portable, err := PortableAutomationModelID(requested, provider)
	if err != nil {
		return AutomationModelRoute{}, err
	}
	credentials, _ := configuration["credentials"].(map[string]any)
	source := configurationStringValue(credentials, "source")
	if component == SuperPlaneRunnerComponent || source == UsageFundingSourceHosted {
		return resolveHostedAutomationModel(tx, orgID, factoryID, portable)
	}
	if provider == "" {
		return AutomationModelRoute{}, fmt.Errorf("unsupported automation agent: %s", component)
	}
	if source == UsageFundingSourceSubscription {
		subscription := SubscriptionProviderForRunner(component)
		if subscription == "" || factoryID == nil || *factoryID == uuid.Nil || ownerID == uuid.Nil {
			return AutomationModelRoute{}, unavailableAutomationModel(portable)
		}
		if portable == "" || subscription == SubscriptionProviderCursor {
			model, err := ResolveFactorySubscriptionModel(tx, subscription, orgID, *factoryID, ownerID, portable)
			return AutomationModelRoute{Provider: provider, Model: model, FundingSource: UsageFundingSourceSubscription}, err
		}
		permitted, err := FactorySubscriptionModels(tx, subscription, orgID, *factoryID, ownerID)
		if err != nil {
			return AutomationModelRoute{}, err
		}
		return resolveAutomationCatalogModel(provider, UsageFundingSourceSubscription, portable, permitted)
	}
	if source != "integration" && source != "secret" {
		return AutomationModelRoute{}, fmt.Errorf("unsupported automation credentials source: %s", source)
	}
	if portable == "" {
		if cached := configurationStringValue(configuration, "model"); cached != "" {
			route, err := ResolveAutomationModel(tx, orgID, factoryID, ownerID, component, configuration, cached)
			if !errors.Is(err, ErrAutomationModelUnavailable) {
				return route, err
			}
		}
		config := make(map[string]any, len(configuration)+1)
		for key, value := range configuration {
			config[key] = value
		}
		config["model"] = ""
		model, err := ResolveBYOKRunnerModel(tx, orgID, factoryID, component, config)
		return AutomationModelRoute{Provider: provider, Model: model, FundingSource: UsageFundingSourceBYOK}, err
	}
	permitted, err := ResolveSelectableLLMModels(tx, orgID, factoryID, provider, UsageFundingSourceBYOK)
	if err != nil {
		return AutomationModelRoute{}, err
	}
	return resolveAutomationCatalogModel(provider, UsageFundingSourceBYOK, portable, permitted)
}

func resolveHostedAutomationModel(tx *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID, requested string) (AutomationModelRoute, error) {
	if requested == "" {
		model, err := ResolveRunnableHostedLLMModel(tx, orgID, factoryID)
		return AutomationModelRoute{Provider: model.Provider, Model: model.Model, FundingSource: UsageFundingSourceHosted}, err
	}
	defaultModel, err := GetInstallationDefaultHostedLLMModel(tx)
	if err != nil {
		return AutomationModelRoute{}, err
	}
	var routes []AutomationModelRoute
	for _, provider := range KnownHostedLLMProviders() {
		row, err := FindHostedLLMProvider(tx, provider)
		if errors.Is(err, ErrHostedLLMProviderNotFound) {
			continue
		}
		if err != nil {
			return AutomationModelRoute{}, err
		}
		if !row.Enabled || !row.CanRunHosted() {
			continue
		}
		permitted, err := ResolveSelectableLLMModels(tx, orgID, factoryID, provider, UsageFundingSourceHosted)
		if err != nil {
			return AutomationModelRoute{}, err
		}
		for _, native := range automationCatalogMatches(provider, requested, permitted) {
			routes = append(routes, AutomationModelRoute{Provider: provider, Model: native, FundingSource: UsageFundingSourceHosted})
		}
	}
	preferred := make([]AutomationModelRoute, 0, len(routes))
	for _, route := range routes {
		if route.Provider == defaultModel.Provider {
			preferred = append(preferred, route)
		}
	}
	if len(preferred) > 0 {
		routes = preferred
	}
	return singleAutomationModelRoute(requested, routes)
}

func resolveAutomationCatalogModel(provider, source, requested string, permitted []string) (AutomationModelRoute, error) {
	matches := automationCatalogMatches(provider, requested, permitted)
	routes := make([]AutomationModelRoute, 0, len(matches))
	for _, model := range matches {
		routes = append(routes, AutomationModelRoute{Provider: provider, Model: model, FundingSource: source})
	}
	return singleAutomationModelRoute(requested, routes)
}

func automationCatalogMatches(provider, requested string, permitted []string) []string {
	var matches []string
	var claudeCandidates []string
	for _, model := range CompactModelIDs(permitted) {
		portable, err := PortableAutomationModelID(model, provider)
		if err != nil {
			continue
		}
		if portable == requested {
			matches = append(matches, model)
		}
		if strings.HasPrefix(portable, "claude-") && !strings.Contains(portable, "/") {
			claudeCandidates = append(claudeCandidates, portable)
		}
	}
	alias := strings.TrimPrefix(requested, "anthropic/")
	if len(matches) > 0 || strings.Contains(alias, "/") || !IsClaudeFamilyAlias(alias) {
		return matches
	}
	// Legacy CLI family aliases resolve only within known Claude catalog identities.
	concrete := ConcreteClaudeModelID(alias, claudeCandidates)
	for _, model := range CompactModelIDs(permitted) {
		portable, err := PortableAutomationModelID(model, provider)
		if err == nil && portable == concrete {
			matches = append(matches, model)
		}
	}
	return matches
}

func singleAutomationModelRoute(requested string, routes []AutomationModelRoute) (AutomationModelRoute, error) {
	switch len(routes) {
	case 0:
		return AutomationModelRoute{}, unavailableAutomationModel(requested)
	case 1:
		return routes[0], nil
	default:
		names := make([]string, 0, len(routes))
		for _, route := range routes {
			names = append(names, route.Provider+"::"+route.Model)
		}
		slices.Sort(names)
		return AutomationModelRoute{}, fmt.Errorf("%w %q (%s)", ErrAutomationModelAmbiguous, requested, strings.Join(names, ", "))
	}
}

func unavailableAutomationModel(requested string) error {
	return fmt.Errorf("%w: %s: %w", ErrAutomationModelUnavailable, requested, ErrSelectableLLMModelNotAllowed)
}

func automationModelProvider(component string, configuration map[string]any) string {
	if provider := configurationStringValue(configuration, "hostedProvider"); component == SuperPlaneRunnerComponent && provider != "" {
		return provider
	}
	provider, _ := runnerLLMProvider(component, configuration)
	return provider
}

func isOpenAICatalogModel(model string) bool {
	for _, prefix := range []string{"gpt-", "chatgpt-", "o1", "o3", "o4"} {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
}

func portableModelSpelling(model string) string {
	// These are provider catalog spellings of the same published Claude IDs.
	switch model {
	case "claude-opus-5.5":
		return "claude-opus-5-5"
	case "claude-opus-4.6":
		return "claude-opus-4-6"
	case "claude-sonnet-4.6":
		return "claude-sonnet-4-6"
	case "claude-opus-4.5":
		return "claude-opus-4-5"
	case "claude-sonnet-4.5":
		return "claude-sonnet-4-5"
	case "claude-haiku-4.5":
		return "claude-haiku-4-5"
	case "claude-3.7-sonnet":
		return "claude-3-7-sonnet"
	case "claude-3.5-sonnet":
		return "claude-3-5-sonnet"
	case "claude-3.5-haiku":
		return "claude-3-5-haiku"
	default:
		return model
	}
}

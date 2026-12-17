package models

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/billing"
	"gorm.io/gorm"
)

const SuperPlaneRunnerComponent = "runnerSuperPlane"

const hostedLLMModelKeySeparator = "::"

const (
	SuperPlaneRunnerNoCreditMessage           = "This organization has no hosted credit."
	SuperPlaneRunnerSubscribeMessage          = "Subscribe to a plan to run agents."
	SuperPlaneRunnerPaymentPastDueMessage     = "The renewal payment failed. Update the payment method to run agents."
	SuperPlaneRunnerSubscriptionPausedMessage = "The subscription is paused. Resume the subscription in Billing to run agents."
	SuperPlaneRunnerNoFactoryBudgetMessage    = "This workspace has no remaining hosted credit."
	SuperPlaneRunnerNoModelMessage            = "The instance has no SuperPlane agent model."
	SuperPlaneRunnerModelNotAllowedMessage    = "This workspace does not allow the SuperPlane agent model."
)

// legacySuperPlaneRunnerSubscribeMessage is the text older versions stored on
// nodes. Readiness checks still clear it when the organization can run agents.
const legacySuperPlaneRunnerSubscribeMessage = "Contact an installation admin to keep SuperPlane-hosted runs."

var hostedProviderRunnerComponents = []string{
	"runnerClaudeCode",
	"runnerCodex",
	"runnerOpenRouter",
}

var (
	ErrSuperPlaneRunnerNoCredit         = errors.New("this organization has no hosted credit")
	ErrSuperPlaneRunnerNoFactoryBudget  = errors.New("this workspace has no remaining hosted credit")
	ErrSuperPlaneRunnerNoModel          = errors.New("the instance has no SuperPlane agent model")
	ErrSuperPlaneRunnerModelNotAllowed  = errors.New("this workspace does not allow the SuperPlane agent model")
	ErrDefaultHostedModelIncomplete     = errors.New("SuperPlane agent model requires a provider and a model")
	ErrDefaultHostedModelNotOnAllowlist = errors.New("SuperPlane agent model is not on a hosted allowlist")
	ErrDefaultHostedModelMustBeReplaced = errors.New("Pick a SuperPlane agent model before you remove the current default from the allowlist")
)

// DefaultHostedLLMModel is the instance model the SuperPlane agent runs.
type DefaultHostedLLMModel struct {
	Provider string
	Model    string
}

func (d DefaultHostedLLMModel) IsSet() bool {
	return strings.TrimSpace(d.Provider) != "" && strings.TrimSpace(d.Model) != ""
}

// RewriteHostedProviderRunnerToSuperPlane converts leftover hosted Claude,
// Codex, or OpenRouter nodes to runnerSuperPlane. BYOK nodes stay unchanged.
func RewriteHostedProviderRunnerToSuperPlane(node *Node) bool {
	if node == nil {
		return false
	}
	component := node.ComponentName()
	if !isHostedProviderRunnerComponent(component) {
		return false
	}
	if !nodeHasHostedCredentials(node.Configuration) {
		return false
	}

	provider := hostedProviderForRunnerComponent(component)
	model := configurationStringValue(node.Configuration, "model")

	if node.Ref.Component == nil {
		node.Ref.Component = &ComponentRef{}
	}
	node.Ref.Component.Name = SuperPlaneRunnerComponent
	if node.Configuration != nil {
		delete(node.Configuration, "credentials")
		delete(node.Configuration, "maxTurns")
		if provider != "" && model != "" {
			node.Configuration["model"] = FormatSelectableLLMModelKey(UsageFundingSourceHosted, provider, model)
		} else {
			delete(node.Configuration, "model")
		}
	}
	return true
}

func RewriteHostedProviderRunnerNodes(nodes []Node) {
	for i := range nodes {
		RewriteHostedProviderRunnerToSuperPlane(&nodes[i])
	}
}

func FormatHostedLLMModelKey(provider, model string) string {
	return strings.TrimSpace(provider) + hostedLLMModelKeySeparator + strings.TrimSpace(model)
}

func NormalizeDefaultHostedLLMModel(provider, model string) (DefaultHostedLLMModel, error) {
	normalizedProvider := strings.ToLower(strings.TrimSpace(provider))
	normalizedModel := strings.TrimSpace(model)
	if normalizedProvider == "" && normalizedModel == "" {
		return DefaultHostedLLMModel{}, nil
	}
	if normalizedProvider == "" || normalizedModel == "" {
		return DefaultHostedLLMModel{}, ErrDefaultHostedModelIncomplete
	}
	known, err := NormalizeHostedLLMProvider(normalizedProvider)
	if err != nil {
		return DefaultHostedLLMModel{}, err
	}
	return DefaultHostedLLMModel{Provider: known, Model: normalizedModel}, nil
}

func InstallationDefaultHostedLLMModel(settings *InstallationLLMSettings) DefaultHostedLLMModel {
	if settings == nil {
		return DefaultHostedLLMModel{}
	}
	return DefaultHostedLLMModel{
		Provider: strings.TrimSpace(stringValue(settings.DefaultHostedProvider)),
		Model:    strings.TrimSpace(stringValue(settings.DefaultHostedModel)),
	}
}

func GetInstallationDefaultHostedLLMModel(tx *gorm.DB) (DefaultHostedLLMModel, error) {
	settings, err := GetInstallationLLMSettings(tx)
	if err != nil {
		return DefaultHostedLLMModel{}, err
	}
	return InstallationDefaultHostedLLMModel(settings), nil
}

func AssertDefaultHostedLLMModelAllowed(tx *gorm.DB, defaultModel DefaultHostedLLMModel) error {
	if !defaultModel.IsSet() {
		return nil
	}
	row, err := FindHostedLLMProvider(tx, defaultModel.Provider)
	if err != nil {
		if errors.Is(err, ErrHostedLLMProviderNotFound) {
			return ErrDefaultHostedModelNotOnAllowlist
		}
		return err
	}
	if !row.OffersHostedModels() || !row.AllowsModel(defaultModel.Model) {
		return ErrDefaultHostedModelNotOnAllowlist
	}
	return nil
}

// SyncDefaultHostedLLMModelAfterProviderChange clears the default when no
// hosted models remain. It rejects the change when other models still exist.
func SyncDefaultHostedLLMModelAfterProviderChange(tx *gorm.DB) error {
	defaultModel, err := GetInstallationDefaultHostedLLMModel(tx)
	if err != nil {
		return err
	}
	if !defaultModel.IsSet() {
		return nil
	}
	if err := AssertDefaultHostedLLMModelAllowed(tx, defaultModel); err == nil {
		return nil
	}

	offered, err := HasOfferedHostedLLMProvider(tx)
	if err != nil {
		return err
	}
	if offered {
		return ErrDefaultHostedModelMustBeReplaced
	}
	return clearInstallationDefaultHostedLLMModel(tx)
}

func SuperPlaneRunnerReadinessError(tx *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID) error {
	return superPlaneRunnerReadinessError(tx, orgID, factoryID, "")
}

func superPlaneRunnerReadinessError(tx *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID, requested string) error {
	if orgID == uuid.Nil {
		return fmt.Errorf("organization is required for hosted LLM credit")
	}

	if err := billing.AssertHostedRunAllowed(tx, orgID, factoryID); err != nil {
		if errors.Is(err, billing.ErrHostedPaymentPastDue) {
			return billing.ErrHostedPaymentPastDue
		}
		if errors.Is(err, billing.ErrHostedSubscriptionPaused) {
			return billing.ErrHostedSubscriptionPaused
		}
		if errors.Is(err, billing.ErrHostedSubscriptionRequired) {
			return billing.ErrHostedSubscriptionRequired
		}
		if errors.Is(err, billing.ErrHostedCreditEmpty) {
			return ErrSuperPlaneRunnerNoCredit
		}
		if errors.Is(err, billing.ErrFactoryHostedBudgetEmpty) {
			return ErrSuperPlaneRunnerNoFactoryBudget
		}
		return err
	}

	if requested != "" {
		_, err := ResolveAutomationModel(tx, orgID, factoryID, uuid.Nil, SuperPlaneRunnerComponent, nil, requested)
		if errors.Is(err, ErrAutomationModelUnavailable) || errors.Is(err, ErrAutomationModelAmbiguous) {
			return ErrSuperPlaneRunnerModelNotAllowed
		}
		return err
	}
	_, err := ResolveRunnableHostedLLMModel(tx, orgID, factoryID)
	return err
}

// ResolveRunnableHostedLLMModel returns the installation default when the
// organization and workspace allow it. Otherwise it returns another allowed
// hosted model so excluding the default does not block hosted runs.
func ResolveRunnableHostedLLMModel(tx *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID) (DefaultHostedLLMModel, error) {
	defaultModel, err := GetInstallationDefaultHostedLLMModel(tx)
	if err != nil {
		return DefaultHostedLLMModel{}, err
	}
	if !defaultModel.IsSet() {
		return DefaultHostedLLMModel{}, ErrSuperPlaneRunnerNoModel
	}
	if err := AssertDefaultHostedLLMModelAllowed(tx, defaultModel); err != nil {
		if errors.Is(err, ErrDefaultHostedModelNotOnAllowlist) {
			return DefaultHostedLLMModel{}, ErrSuperPlaneRunnerNoModel
		}
		return DefaultHostedLLMModel{}, err
	}

	allowed, err := ModelIsSelectable(tx, orgID, factoryID, defaultModel.Provider, UsageFundingSourceHosted, defaultModel.Model)
	if err != nil {
		return DefaultHostedLLMModel{}, err
	}
	if allowed {
		return defaultModel, nil
	}

	fallback, found, err := firstSelectableHostedLLMModel(tx, orgID, factoryID, defaultModel.Provider)
	if err != nil {
		return DefaultHostedLLMModel{}, err
	}
	if !found {
		return DefaultHostedLLMModel{}, ErrSuperPlaneRunnerModelNotAllowed
	}
	return fallback, nil
}

func firstSelectableHostedLLMModel(tx *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID, preferredProvider string) (DefaultHostedLLMModel, bool, error) {
	for _, provider := range hostedModelProviderOrder(preferredProvider) {
		canRun, err := hostedProviderCanRun(tx, provider)
		if err != nil {
			return DefaultHostedLLMModel{}, false, err
		}
		if !canRun {
			continue
		}
		modelIDs, err := ResolveSelectableLLMModels(tx, orgID, factoryID, provider, UsageFundingSourceHosted)
		if err != nil {
			return DefaultHostedLLMModel{}, false, err
		}
		if len(modelIDs) == 0 {
			continue
		}
		return DefaultHostedLLMModel{Provider: provider, Model: modelIDs[0]}, true, nil
	}
	return DefaultHostedLLMModel{}, false, nil
}

func hostedProviderCanRun(tx *gorm.DB, provider string) (bool, error) {
	row, err := FindHostedLLMProvider(tx, provider)
	if err != nil {
		if errors.Is(err, ErrHostedLLMProviderNotFound) {
			return false, nil
		}
		return false, err
	}
	return row.CanRunHosted(), nil
}

func hostedModelProviderOrder(preferredProvider string) []string {
	providers := KnownHostedLLMProviders()
	if preferredProvider == "" {
		return providers
	}
	ordered := make([]string, 0, len(providers))
	ordered = append(ordered, preferredProvider)
	for _, provider := range providers {
		if provider == preferredProvider {
			continue
		}
		ordered = append(ordered, provider)
	}
	return ordered
}

// IsScriptOnlyRunner recognizes a nonempty, fully specified sequence of script steps.
// Unknown step types and missing steps still go through agent admission.
func IsScriptOnlyRunner(component string, configuration map[string]any) bool {
	if component != SuperPlaneRunnerComponent {
		return false
	}
	steps, _ := configuration["steps"].([]any)
	if len(steps) == 0 {
		return false
	}
	for _, raw := range steps {
		step, _ := raw.(map[string]any)
		stepType, _ := step["type"].(string)
		// Match the whitespace handling in runner.NormalizeAgentStepType.
		switch strings.TrimSpace(stepType) {
		case "bash", "javascript":
		default:
			return false
		}
	}
	return true
}

// HasHostedReadinessError reports whether an otherwise valid saved runner is waiting
// for hosted billing or model configuration. Dispatch rechecks these conditions.
func (n Node) HasHostedReadinessError() bool {
	return n.ComponentName() == SuperPlaneRunnerComponent && n.ErrorMessage != nil && isSuperPlaneReadinessMessage(*n.ErrorMessage)
}

func AnnotateSuperPlaneRunnerNodes(tx *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID, nodes []Node) error {
	var defaultReadiness error
	checked := false
	managed := factoryID != nil && FactoryAppTemplateID(nodes) != ""
	for i := range nodes {
		RewriteHostedProviderRunnerToSuperPlane(&nodes[i])
		if nodes[i].ComponentName() != SuperPlaneRunnerComponent {
			continue
		}
		if IsScriptOnlyRunner(nodes[i].ComponentName(), nodes[i].Configuration) {
			if nodes[i].HasHostedReadinessError() {
				nodes[i].ErrorMessage = nil
			}
			continue
		}
		requested, err := requestedSuperPlaneAutomationModel(nodes[i].Configuration, managed)
		if err != nil {
			return err
		}
		readiness := defaultReadiness
		if requested != "" {
			readiness = superPlaneRunnerReadinessError(tx, orgID, factoryID, requested)
		} else if !checked {
			defaultReadiness = SuperPlaneRunnerReadinessError(tx, orgID, factoryID)
			readiness, checked = defaultReadiness, true
		}
		if readiness != nil && !isSuperPlaneReadinessError(readiness) {
			return readiness
		}
		if readiness != nil {
			message := SuperPlaneRunnerReadinessMessage(readiness)
			nodes[i].ErrorMessage = &message
			continue
		}
		if nodes[i].ErrorMessage != nil && isSuperPlaneReadinessMessage(*nodes[i].ErrorMessage) {
			nodes[i].ErrorMessage = nil
		}
	}
	return nil
}

func SuperPlaneRunnerReadinessMessage(err error) string {
	switch {
	case errors.Is(err, billing.ErrHostedPaymentPastDue):
		return SuperPlaneRunnerPaymentPastDueMessage
	case errors.Is(err, billing.ErrHostedSubscriptionPaused):
		return SuperPlaneRunnerSubscriptionPausedMessage
	case errors.Is(err, billing.ErrHostedSubscriptionRequired):
		return SuperPlaneRunnerSubscribeMessage
	case errors.Is(err, ErrSuperPlaneRunnerNoCredit), errors.Is(err, billing.ErrHostedCreditEmpty):
		return SuperPlaneRunnerNoCreditMessage
	case errors.Is(err, ErrSuperPlaneRunnerNoFactoryBudget), errors.Is(err, billing.ErrFactoryHostedBudgetEmpty):
		return SuperPlaneRunnerNoFactoryBudgetMessage
	case errors.Is(err, ErrSuperPlaneRunnerNoModel):
		return SuperPlaneRunnerNoModelMessage
	case errors.Is(err, ErrSuperPlaneRunnerModelNotAllowed):
		return SuperPlaneRunnerModelNotAllowedMessage
	default:
		return err.Error()
	}
}

func isSuperPlaneReadinessError(err error) bool {
	return errors.Is(err, billing.ErrHostedSubscriptionRequired) ||
		errors.Is(err, ErrSuperPlaneRunnerNoCredit) ||
		errors.Is(err, ErrSuperPlaneRunnerNoFactoryBudget) ||
		errors.Is(err, billing.ErrFactoryHostedBudgetEmpty) ||
		errors.Is(err, ErrSuperPlaneRunnerNoModel) ||
		errors.Is(err, ErrSuperPlaneRunnerModelNotAllowed)
}

func isSuperPlaneReadinessMessage(message string) bool {
	switch strings.TrimSpace(message) {
	case SuperPlaneRunnerSubscribeMessage,
		SuperPlaneRunnerPaymentPastDueMessage,
		SuperPlaneRunnerSubscriptionPausedMessage,
		legacySuperPlaneRunnerSubscribeMessage,
		SuperPlaneRunnerNoCreditMessage,
		SuperPlaneRunnerNoFactoryBudgetMessage,
		SuperPlaneRunnerNoModelMessage,
		SuperPlaneRunnerModelNotAllowedMessage:
		return true
	default:
		return false
	}
}

// RefreshHostedBillingReadiness rechecks a hosted runner node's billing or
// model readiness error and clears it when an organization can run agents
// again. A billing error can change into a model error, so model errors are
// rechecked too. Other node errors need a publish to validate their
// configuration.
func (c *CanvasNode) RefreshHostedBillingReadiness(tx *gorm.DB, orgID uuid.UUID, factoryID *uuid.UUID) error {
	if c.State != CanvasNodeStateError || c.ComponentName() != SuperPlaneRunnerComponent || c.StateReason == nil || !isSuperPlaneReadinessMessage(*c.StateReason) {
		return nil
	}

	managed := false
	if factoryID != nil {
		if _, portable := c.Configuration.Data()[AutomationRequestedModelKey]; portable {
			managed = true
		} else {
			version, err := FindLiveCanvasVersionInTransaction(tx, c.WorkflowID)
			if err != nil {
				return err
			}
			managed = FactoryAppTemplateID(version.Nodes) != ""
		}
	}
	requested, err := requestedSuperPlaneAutomationModel(c.Configuration.Data(), managed)
	if err != nil {
		return err
	}
	var readiness error
	if !IsScriptOnlyRunner(c.ComponentName(), c.Configuration.Data()) {
		readiness = superPlaneRunnerReadinessError(tx, orgID, factoryID, requested)
	}
	if readiness != nil && !isSuperPlaneReadinessError(readiness) && !isHostedBillingReadinessError(readiness) {
		return readiness
	}

	nextState := CanvasNodeStateReady
	var nextReason *string
	if readiness != nil {
		nextState = CanvasNodeStateError
		message := SuperPlaneRunnerReadinessMessage(readiness)
		nextReason = &message
	}
	if nextReason != nil && *nextReason == *c.StateReason {
		return nil
	}

	result := tx.Model(&CanvasNode{}).
		Where("workflow_id = ? AND node_id = ? AND state = ? AND state_reason = ?", c.WorkflowID, c.NodeID, c.State, *c.StateReason).
		Updates(map[string]any{"state": nextState, "state_reason": nextReason})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		current, err := FindCanvasNode(tx, c.WorkflowID, c.NodeID)
		if err != nil {
			return err
		}
		*c = *current
		return nil
	}

	c.State = nextState
	c.StateReason = nextReason
	return nil
}

func isHostedBillingReadinessError(err error) bool {
	return errors.Is(err, billing.ErrHostedCreditEmpty) ||
		errors.Is(err, billing.ErrFactoryHostedBudgetEmpty) ||
		errors.Is(err, billing.ErrHostedSubscriptionRequired) ||
		errors.Is(err, billing.ErrHostedPaymentPastDue) ||
		errors.Is(err, billing.ErrHostedSubscriptionPaused)
}

func isHostedProviderRunnerComponent(name string) bool {
	return slices.Contains(hostedProviderRunnerComponents, name)
}

// IsAgentRunnerComponent reports whether the component runs an agent. These
// are the SuperPlane runner and the Claude Code, Codex, and OpenRouter runners.
func IsAgentRunnerComponent(name string) bool {
	return name == SuperPlaneRunnerComponent || name == CursorRunnerComponent || isHostedProviderRunnerComponent(name)
}

func hostedProviderForRunnerComponent(name string) string {
	switch name {
	case "runnerClaudeCode":
		return UsageProviderAnthropic
	case "runnerCodex":
		return UsageProviderOpenAI
	case "runnerOpenRouter":
		return UsageProviderOpenRouter
	default:
		return ""
	}
}

func configurationStringValue(configuration map[string]any, key string) string {
	if configuration == nil {
		return ""
	}
	value, _ := configuration[key].(string)
	return strings.TrimSpace(value)
}

func nodeHasHostedCredentials(configuration map[string]any) bool {
	credentials, ok := configuration["credentials"].(map[string]any)
	if !ok {
		return false
	}
	source, _ := credentials["source"].(string)
	return strings.TrimSpace(source) == "hosted"
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func stringPointer(value string) *string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func clearInstallationDefaultHostedLLMModel(tx *gorm.DB) error {
	return tx.Model(&InstallationLLMSettings{}).
		Where("id = ?", installationLLMSettingsID).
		Updates(map[string]any{
			"default_hosted_provider": nil,
			"default_hosted_model":    nil,
		}).Error
}

func requestedSuperPlaneAutomationModel(configuration map[string]any, managed bool) (string, error) {
	if _, portable := configuration[AutomationRequestedModelKey]; !portable && !managed {
		return "", nil
	}
	return RequestedAutomationModel(SuperPlaneRunnerComponent, configuration)
}

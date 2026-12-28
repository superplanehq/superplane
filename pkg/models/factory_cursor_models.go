package models

import (
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cursor"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	CursorCatalogUnavailable          = "unavailable"
	CursorCatalogRefreshRequired      = "refresh_required"
	CursorCatalogOwnerRefreshRequired = "owner_refresh_required"
	CursorCatalogRefreshing           = "refreshing"
	CursorCatalogRetryLater           = "retry_later"
	CursorCatalogReady                = "ready"
)

var ErrCursorCatalogRefreshRequired = newSubscriptionAdmissionError("Ask the task owner to refresh models in Settings → Subscriptions → Grok Build")
var ErrCursorModelChoiceRequired = newSubscriptionAdmissionError("Select a Grok Build model available to the task owner in this workspace")

type CursorModelSelection struct {
	Models         []SelectableLLMModel
	DefaultModelID string
	Status         string
	OwnerID        uuid.UUID
}

type cursorCatalogSnapshot struct {
	CatalogModels datatypes.JSONSlice[cursor.Model]
	Status        string
}

// SelectableCursorModels reads only persisted entitlement. Use one database
// snapshot for the owner, feature flag and policy when serving a preview.
func SelectableCursorModels(tx *gorm.DB, orgID uuid.UUID, factory *Factory, callerID uuid.UUID, taskRef string) (CursorModelSelection, error) {
	out := CursorModelSelection{Status: CursorCatalogUnavailable}
	if (factory != nil && factory.OrganizationID != orgID) || (factory == nil && taskRef != "") {
		return out, ErrSubscriptionTaskAssociation
	}
	if err := CheckCursorMemberForRead(tx, orgID, callerID); err != nil {
		return out, err
	}
	ownerID := callerID
	if factory != nil {
		var err error
		ownerID, err = factory.savedSubscriptionCatalogOwner(tx, callerID, taskRef)
		if err != nil || ownerID == uuid.Nil {
			return out, err
		}
	}
	enabled, err := CursorSubscriptionAvailable(tx, orgID)
	if err != nil || !enabled {
		return out, err
	}
	var snapshot cursorCatalogSnapshot
	err = readyCursorConnections(tx, orgID).
		Where("cursor_connections.owner_user_id = ?", ownerID).
		Select(`CASE WHEN `+cursorBoundCatalogSQL+` THEN catalog_models->'models' END AS catalog_models,
			CASE WHEN `+cursorBoundCatalogSQL+` THEN ?
				WHEN catalog_refresh_until > statement_timestamp() THEN ?
				WHEN catalog_retry_at > statement_timestamp() THEN ?
				ELSE ? END AS status`, CursorCatalogReady, CursorCatalogRefreshing, CursorCatalogRetryLater, CursorCatalogRefreshRequired).
		Take(&snapshot).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Status = snapshot.Status
	out.OwnerID = ownerID
	if out.Status != CursorCatalogReady {
		return out, nil
	}
	var allowed map[string]struct{}
	if factory != nil {
		ids := make([]string, 0, len(snapshot.CatalogModels))
		for _, model := range snapshot.CatalogModels {
			ids = append(ids, model.ID)
		}
		permitted, err := ApplyFactoryLLMModelPolicy(tx, factory.ID, UsageProviderCursor, UsageFundingSourceSubscription, ids)
		if err != nil {
			return out, err
		}
		allowed = make(map[string]struct{}, len(permitted))
		for _, id := range permitted {
			allowed[id] = struct{}{}
		}
	}
	for _, model := range snapshot.CatalogModels {
		if _, permitted := allowed[model.ID]; allowed != nil && !permitted {
			continue
		}
		selectable := newSelectableLLMModel(UsageFundingSourceSubscription, UsageProviderCursor, model.ID)
		selectable.Model.Name, selectable.Label = model.Name, model.Name
		for _, variant := range model.Variants {
			if variant.Key() != "" && strings.TrimSpace(variant.Name) != "" {
				selectable.CursorVariants = append(selectable.CursorVariants, variant)
			}
		}
		out.Models = append(out.Models, selectable)
		if model.Default && out.DefaultModelID == "" {
			out.DefaultModelID = model.ID
		}
	}
	// An activated workspace must be able to run unattended automations
	// when the provider omits its optional default marker.
	if out.DefaultModelID == "" && len(out.Models) > 0 && factory != nil && factory.SubscriptionProvider() == SubscriptionProviderCursor {
		out.DefaultModelID = out.Models[0].Model.ID
	}
	return out, nil
}

// ResolveFactoryCursorSubscriptionModel resolves a native model without a provider call.
// The factory must be loaded in the caller's organization and transaction.
func ResolveFactoryCursorSubscriptionModel(tx *gorm.DB, factory *Factory, callerID uuid.UUID, taskRef, requested string) (string, error) {
	if factory == nil || strings.TrimSpace(taskRef) == "" {
		return "", ErrSubscriptionTaskAssociation
	}
	selection, err := SelectableCursorModels(tx, factory.OrganizationID, factory, callerID, taskRef)
	if err != nil {
		return "", err
	}
	return selection.resolve(requested)
}

var ErrCursorVariantUnavailable = newSubscriptionAdmissionErrorKind("Select an available Grok Build variant for this model.", ErrSubscriptionModelUnavailable)

// CursorChoice records the exact request separately from the provider result.
type CursorChoice struct {
	Model       string `json:"model"`
	Variant     string `json:"variant,omitempty"`
	VariantName string `json:"variantName,omitempty"`
}

func (selection CursorModelSelection) Choice(requested, variant string) (CursorChoice, error) {
	id, err := selection.resolve(requested)
	if err != nil {
		return CursorChoice{}, err
	}
	choice := CursorChoice{Model: id, Variant: variant}
	for _, model := range selection.Models {
		if model.Model.ID != id {
			continue
		}
		for _, v := range model.CursorVariants {
			if (variant == "" && v.Default) || variant == v.Key() {
				choice.Variant, choice.VariantName = v.Key(), v.Name
				return choice, nil
			}
		}
	}
	if variant != "" {
		return CursorChoice{}, ErrCursorVariantUnavailable
	}
	return choice, nil
}

func (selection CursorModelSelection) resolve(requested string) (string, error) {
	switch selection.Status {
	case CursorCatalogUnavailable:
		return "", ErrCursorModelChoiceRequired
	case CursorCatalogRefreshRequired, CursorCatalogRefreshing, CursorCatalogRetryLater:
		return "", ErrCursorCatalogRefreshRequired
	}
	if requested = strings.TrimSpace(requested); requested != "" {
		for _, model := range selection.Models {
			if requested == model.Model.ID {
				return model.Model.ID, nil
			}
		}
		return "", SubscriptionModelUnavailableError(requested)
	}
	if selection.DefaultModelID == "" {
		return "", ErrCursorModelChoiceRequired
	}
	return selection.DefaultModelID, nil
}

// EligibleCursorOwners checks all connected members against one workspace policy.
func (f *Factory) EligibleCursorOwners(tx *gorm.DB) (map[uuid.UUID]bool, error) {
	if err := CheckCursorFeature(tx, f.OrganizationID); err != nil {
		return nil, err
	}
	policy, err := FindFactoryLLMModelAllowlist(tx, f.ID, UsageProviderCursor, UsageFundingSourceSubscription)
	if err != nil {
		return nil, err
	}
	query := readyCursorConnections(tx, f.OrganizationID).Where(cursorBoundCatalogSQL)
	if policy.InheritsParent() {
		query = query.Where("catalog_models->'models'->0 IS NOT NULL")
	} else {
		query = query.Where(`EXISTS (
			SELECT 1 FROM jsonb_array_elements(NULLIF(catalog_models->'models', 'null'::jsonb)) AS model
			WHERE model->>'id' IN ?
		)`, []string(policy.AllowedModels))
	}
	var ids []uuid.UUID
	if err := query.Pluck("cursor_connections.owner_user_id", &ids).Error; err != nil {
		return nil, err
	}
	eligible := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		eligible[id] = true
	}
	return eligible, nil
}

// ListEligibleCursorModels supplies the shared policy union, with no provider or credential access.
func ListEligibleCursorModels(tx *gorm.DB, orgID uuid.UUID) ([]string, map[string]string, error) {
	enabled, err := CursorSubscriptionAvailable(tx, orgID)
	if err != nil || !enabled {
		return nil, nil, err
	}
	var snapshots []cursorCatalogSnapshot
	err = readyCursorConnections(tx, orgID).Where(cursorBoundCatalogSQL).
		Select("catalog_models->'models' AS catalog_models").Order("cursor_connections.owner_user_id").Scan(&snapshots).Error
	if err != nil {
		return nil, nil, err
	}
	names := map[string]string{}
	var ids []string
	for _, snapshot := range snapshots {
		for _, model := range snapshot.CatalogModels {
			if _, exists := names[model.ID]; !exists {
				ids = append(ids, model.ID)
				names[model.ID] = model.Name
			}
		}
	}
	slices.Sort(ids)
	return ids, names, nil
}

const cursorBoundCatalogSQL = "catalog_observed_at IS NOT NULL AND catalog_models->>'credential' = encode(sha256(credential_ciphertext), 'hex')"

// ValidateCursorAutomationNodes permits unrelated edits after a rollback or disconnect.
// A task's own member and model policy are checked again at admission.
func ValidateCursorAutomationNodes(tx *gorm.DB, canvas *Canvas, previous, nodes []Node) error {
	var catalog *CursorModelSelection
	for _, node := range nodes {
		if node.ComponentName() != CursorRunnerComponent {
			continue
		}
		if slices.ContainsFunc(previous, func(old Node) bool {
			return old.ID == node.ID && old.ComponentName() == CursorRunnerComponent &&
				old.IntegrationID == nil && node.IntegrationID == nil && reflect.DeepEqual(old.Configuration, node.Configuration)
		}) {
			continue
		}
		credentials, _ := node.Configuration["credentials"].(map[string]any)
		if canvas.FactoryID == nil || credentials["source"] != "subscription" || len(credentials) != 1 || node.IntegrationID != nil {
			return ErrCursorRunIneligible
		}
		if err := validateCursorOptions(node.Configuration); err != nil {
			return err
		}
		if catalog == nil {
			factory, err := FindFactory(tx, canvas.OrganizationID, *canvas.FactoryID)
			if err != nil {
				return err
			}
			if factory.SubscriptionProvider() != SubscriptionProviderCursor {
				return ErrCursorRunIneligible
			}
			if err := RequireCursorAdmission(tx, canvas.OrganizationID); err != nil {
				return err
			}
			owner, err := uuid.Parse(factory.OnboardingConfigValue().CodexDefaultOwnerID)
			if err != nil {
				return ErrCursorSubscriptionOwner
			}
			selection, err := SelectableCursorModels(tx, canvas.OrganizationID, factory, owner, "")
			if err != nil {
				return err
			}
			catalog = &selection
		}
		requested, err := RequestedAutomationModel(node.ComponentName(), node.Configuration)
		if err != nil {
			return ErrCursorModelChoiceRequired
		}
		variant := configurationStringValue(node.Configuration, "cursorVariant")
		if requested == "" && variant == "" {
			continue
		}
		if requested == "" {
			return ErrCursorVariantUnavailable
		}
		if _, err := catalog.Choice(requested, variant); err != nil {
			return err
		}
	}
	return nil
}

func readyCursorConnections(tx *gorm.DB, orgID uuid.UUID) *gorm.DB {
	return tx.Model(&CursorConnection{}).
		Joins("JOIN users ON users.id = cursor_connections.owner_user_id AND users.organization_id = cursor_connections.organization_id").
		Joins("JOIN accounts ON accounts.id = users.account_id").
		Where("cursor_connections.organization_id = ? AND users.type = ?", orgID, UserTypeHuman).
		Where("users.deleted_at IS NULL AND accounts.deleted_at IS NULL AND accounts.blocked_at IS NULL AND (accounts.suspended_until IS NULL OR accounts.suspended_until <= NOW())").
		Where("octet_length(credential_ciphertext) > 0 AND credential_expires_at > statement_timestamp()").
		Where("(attempt_expires_at > statement_timestamp() AND cursor_connections.updated_at > statement_timestamp() - (? * interval '1 second')) IS NOT TRUE", cursorHeartbeatTimeout.Seconds())
}

// snapshotCursorChoices freezes native model IDs and parameters before queueing.
// A retry validates the original choices, even if the automation now has new defaults.
func (o *FactoryWorkOrder) snapshotCursorChoices(tx *gorm.DB, steps []FactoryLineStep, first int, options FactoryLineStartOptions, subscriptions *lineDispatchSubscriptions) error {
	ids := make([]uuid.UUID, 0, len(steps))
	for i, step := range steps {
		if i >= first || options.Model != "" {
			ids = append(ids, step.AppID)
		}
	}
	specs, err := FindLiveCanvasSpecsByCanvasIDs(tx, ids)
	if err != nil {
		return err
	}
	hasCursorChoices := false
	hasSkippedCursorRunner := false
	for i := range steps {
		step := &steps[i]
		nodes := specs[step.AppID].NodesFromEntrypoint(step.Entrypoint)
		if i < first {
			// The model picker uses the whole line, even when Start skips earlier steps.
			step.SkippedCursorRunner = slices.ContainsFunc(nodes, func(node Node) bool {
				return node.ComponentName() == CursorRunnerComponent
			})
			hasSkippedCursorRunner = hasSkippedCursorRunner || step.SkippedCursorRunner
			continue
		}
		choices, err := subscriptions.cursorChoices(tx, o, nodes, options, step.CursorChoices)
		if err != nil {
			return err
		}
		if step.CursorChoices == nil {
			step.CursorVariantOverride = options.CursorVariant
		}
		hasCursorChoices = hasCursorChoices || len(choices) > 0
		step.captureNewCursorChoices(choices)
	}
	if hasCursorChoices || options.CursorVariant == "" {
		return nil
	}
	if !hasSkippedCursorRunner || options.Model == "" || options.ThinkingLevel != "" {
		return ErrCursorVariantUnavailable
	}
	catalog, err := subscriptions.cursorCatalog(tx, o)
	if err != nil {
		return err
	}
	_, err = catalog.Choice(options.Model, options.CursorVariant)
	return err
}

// Keep choices for removed nodes in case a later retry restores them.
func (step *FactoryLineStep) captureNewCursorChoices(choices map[string]CursorChoice) bool {
	changed := false
	for id, choice := range choices {
		if _, saved := step.CursorChoices[id]; saved {
			continue
		}
		if step.CursorChoices == nil {
			step.CursorChoices = make(map[string]CursorChoice, len(choices))
		}
		step.CursorChoices[id] = choice
		changed = true
	}
	return changed
}

func (o *FactoryWorkOrder) cursorChoices(tx *gorm.DB, nodes []Node, options FactoryLineStartOptions, saved map[string]CursorChoice) (map[string]CursorChoice, error) {
	var subscriptions lineDispatchSubscriptions
	return subscriptions.cursorChoices(tx, o, nodes, options, saved)
}

// Share admission reads only within one dispatch transaction. A later stage,
// retry, or queue admission must check the current owner and entitlement.
type lineDispatchSubscriptions struct {
	provider    *SubscriptionProvider
	cursorOwner uuid.UUID
	catalog     *CursorModelSelection
}

func (s *lineDispatchSubscriptions) requireExecutionOwner(tx *gorm.DB, order *FactoryWorkOrder) error {
	provider, err := s.workspaceProvider(tx, order)
	if err != nil || provider == "" {
		return err
	}
	_, err = s.requireOwnerFor(tx, order, provider)
	return err
}

func (s *lineDispatchSubscriptions) workspaceProvider(tx *gorm.DB, order *FactoryWorkOrder) (SubscriptionProvider, error) {
	if s.provider != nil {
		return *s.provider, nil
	}
	provider, err := order.SubscriptionProvider(tx)
	if err == nil {
		s.provider = &provider
	}
	return provider, err
}

func (s *lineDispatchSubscriptions) requireOwnerFor(tx *gorm.DB, order *FactoryWorkOrder, provider SubscriptionProvider) (uuid.UUID, error) {
	if provider == SubscriptionProviderCursor && s.cursorOwner != uuid.Nil {
		return s.cursorOwner, nil
	}
	owner, err := order.RequireSubscriptionOwnerFor(tx, provider, true)
	if err == nil && provider == SubscriptionProviderCursor {
		s.cursorOwner = owner
	}
	return owner, err
}

func (s *lineDispatchSubscriptions) cursorCatalog(tx *gorm.DB, order *FactoryWorkOrder) (*CursorModelSelection, error) {
	if s.catalog != nil {
		return s.catalog, nil
	}
	owner, err := s.requireOwnerFor(tx, order, SubscriptionProviderCursor)
	if err != nil {
		return nil, err
	}
	selection, err := cursorOwnerModels(tx, order.OrganizationID, order.FactoryID, owner)
	if err != nil {
		return nil, err
	}
	s.catalog = &selection
	return s.catalog, nil
}

func (s *lineDispatchSubscriptions) cursorChoices(tx *gorm.DB, order *FactoryWorkOrder, nodes []Node, options FactoryLineStartOptions, saved map[string]CursorChoice) (map[string]CursorChoice, error) {
	var choices map[string]CursorChoice
	var catalog *CursorModelSelection
	for _, node := range nodes {
		if node.ComponentName() != CursorRunnerComponent {
			continue
		}
		if options.ThinkingLevel != "" || (options.CursorVariant != "" && options.Model == "") {
			return nil, ErrCursorVariantUnavailable
		}
		if choices == nil {
			var err error
			catalog, err = s.cursorCatalog(tx, order)
			if err != nil {
				return nil, err
			}
			choices = map[string]CursorChoice{}
		}
		model, variant := options.Model, options.CursorVariant
		// Automation edits after queueing (added or removed runners) must not
		// strand the dispatch: saved choices win, new nodes resolve fresh.
		if previous, ok := saved[node.ID]; ok {
			model, variant = previous.Model, previous.Variant
			if variant == "" {
				id, err := catalog.resolve(model)
				if err != nil {
					return nil, err
				}
				choices[node.ID] = CursorChoice{Model: id}
				continue
			}
		} else if model == "" {
			var err error
			model, err = RequestedAutomationModel(node.ComponentName(), node.Configuration)
			if err != nil {
				return nil, err
			}
			variant = configurationStringValue(node.Configuration, "cursorVariant")
		}
		choice, err := catalog.Choice(model, variant)
		if err != nil {
			return nil, err
		}
		choices[node.ID] = choice
	}
	return choices, nil
}

func validateCursorOptions(configuration map[string]any) error {
	if configurationStringValue(configuration, "thinkingLevel") != "" || configuration["maxTurns"] != nil || configuration["llmProvider"] != nil || configuration["hostedProvider"] != nil {
		return ErrCursorVariantUnavailable
	}
	if v, ok := configuration["cursorVariant"]; ok {
		if _, ok := v.(string); !ok {
			return ErrCursorVariantUnavailable
		}
	}
	return nil
}

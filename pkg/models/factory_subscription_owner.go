package models

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrSubscriptionModelUnavailable = newSubscriptionAdmissionError("the selected model is unavailable for this task owner; select another model or clear the override")
	ErrSubscriptionOwnerRequired    = newSubscriptionAdmissionError("Assign one eligible owner before you start this task")
	ErrSubscriptionOwnerInvalid     = newSubscriptionAdmissionError("Select an active member with a connected ChatGPT subscription in this workspace")
	ErrSubscriptionOwnerBusy        = errors.New("Stop this task and wait for its runners to stop before you change its owner")
	ErrSubscriptionTaskAssociation  = newSubscriptionAdmissionError("The run must belong to one task in this workspace")
)

// SubscriptionModelUnavailableError keeps model validation permanent while
// naming the selected model when one was supplied.
func SubscriptionModelUnavailableError(model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return ErrSubscriptionModelUnavailable
	}
	return subscriptionModelUnavailableError{model: model}
}

type subscriptionModelUnavailableError struct {
	model string
}

func (e subscriptionModelUnavailableError) Error() string {
	return fmt.Sprintf("Model %q is not available for the current task owner.", e.model)
}

func (e subscriptionModelUnavailableError) Unwrap() error {
	return ErrSubscriptionModelUnavailable
}

func (o *FactoryWorkOrder) UsesMemberSubscription(tx *gorm.DB) (bool, error) {
	provider, err := o.SubscriptionProvider(tx)
	return provider != "", err
}

// SubscriptionProvider names the member subscription of the task's workspace,
// or is empty when the workspace does not use member subscriptions.
func (o *FactoryWorkOrder) SubscriptionProvider(tx *gorm.DB) (SubscriptionProvider, error) {
	f, err := FindFactory(tx.Unscoped(), o.OrganizationID, o.FactoryID)
	if err != nil {
		return "", err
	}
	return f.SubscriptionProvider(), nil
}

// SubscriptionProvider names the member subscription that funds a run.
type SubscriptionProvider string

const (
	// SubscriptionProviderCodex is a ChatGPT subscription used by Run Codex.
	SubscriptionProviderCodex SubscriptionProvider = "codex"
	// SubscriptionProviderClaude is a Claude subscription used by Run Claude Code.
	SubscriptionProviderClaude SubscriptionProvider = "claude"
	SubscriptionProviderCursor SubscriptionProvider = "cursor"
)

// SubscriptionProviderForRunner returns the member subscription used by a runner.
func SubscriptionProviderForRunner(component string) SubscriptionProvider {
	switch component {
	case "runnerCodex":
		return SubscriptionProviderCodex
	case "runnerClaudeCode":
		return SubscriptionProviderClaude
	case CursorRunnerComponent:
		return SubscriptionProviderCursor
	default:
		return ""
	}
}

// SubscriptionOwnerInvalidFor names the connection that the owner must have.
// Each provider's error matches ErrSubscriptionOwnerInvalid.
func SubscriptionOwnerInvalidFor(provider SubscriptionProvider) error {
	if provider == SubscriptionProviderCursor {
		return ErrCursorSubscriptionOwner
	}
	if provider == SubscriptionProviderClaude {
		return ErrClaudeSubscriptionOwner
	}
	return ErrSubscriptionOwnerInvalid
}

// SubscriptionOwnerEligibleFor checks the owner's connection for one provider.
func SubscriptionOwnerEligibleFor(tx *gorm.DB, provider SubscriptionProvider, organizationID, factoryID, userID uuid.UUID) (bool, error) {
	if provider == SubscriptionProviderCursor {
		factory, err := FindFactory(tx, organizationID, factoryID)
		if err != nil {
			return false, err
		}
		return factory.cursorOwnerEligible(tx, userID)
	}
	if provider == SubscriptionProviderClaude {
		return ClaudeSubscriptionOwnerEligible(tx, organizationID, userID, time.Now())
	}
	return CodexSubscriptionOwnerEligible(tx, organizationID, factoryID, userID)
}

// SubscriptionOwnerEligible checks the owner's connection for the
// subscription provider of the workspace.
func SubscriptionOwnerEligible(tx *gorm.DB, organizationID, factoryID, userID uuid.UUID) (bool, error) {
	f, err := FindFactory(tx.Unscoped(), organizationID, factoryID)
	if err != nil {
		return false, err
	}
	return SubscriptionOwnerEligibleFor(tx, f.SubscriptionProvider(), organizationID, factoryID, userID)
}

// CodexSubscriptionOwnerEligible reports an active member with a usable
// ChatGPT connection.
func CodexSubscriptionOwnerEligible(tx *gorm.DB, organizationID, factoryID, userID uuid.UUID) (bool, error) {
	if _, err := ActiveCodexMember(tx, organizationID, userID); err != nil {
		if errors.Is(err, ErrCodexConnectionNotEligible) {
			return false, nil
		}
		return false, err
	}
	return HasReadyCodexConnection(tx, organizationID, userID)
}

// HasReadySubscriptionConnection checks the owner's connection and applicable
// workspace model policy without locking the member.
func (f *Factory) HasReadySubscriptionConnection(tx *gorm.DB, provider SubscriptionProvider, userID uuid.UUID) (bool, error) {
	if provider == SubscriptionProviderCursor {
		return f.cursorOwnerEligible(tx, userID)
	}
	if provider == SubscriptionProviderClaude {
		return HasReadyClaudeConnection(tx, f.OrganizationID, userID, time.Now())
	}
	return HasReadyCodexConnection(tx, f.OrganizationID, userID)
}

// HasReadyCodexConnection checks credentials without locking the member.
func HasReadyCodexConnection(tx *gorm.DB, organizationID, userID uuid.UUID) (bool, error) {
	c, err := FindCodexConnection(tx, organizationID, userID)
	if errors.Is(err, ErrCodexConnectionNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return c.Status == CodexConnectionStatusReady && c.RevocationPendingAt == nil && c.CredentialVersion > 0 && len(c.BundleCiphertext) > 0, nil
}

// RequireSubscriptionOwner serializes admission with assignment. Workers that
// already hold execution locks skip a busy task and retry after their commit.
// The workspace subscription provider selects the connection to check.
func (o *FactoryWorkOrder) RequireSubscriptionOwner(tx *gorm.DB, nonblocking bool) (uuid.UUID, error) {
	provider, err := o.SubscriptionProvider(tx)
	if err != nil {
		return uuid.Nil, err
	}
	return o.RequireSubscriptionOwnerFor(tx, provider, nonblocking)
}

// RequireSubscriptionOwnerFor requires one assignee with a usable connection
// for the provider.
func (o *FactoryWorkOrder) RequireSubscriptionOwnerFor(tx *gorm.DB, provider SubscriptionProvider, nonblocking bool) (uuid.UUID, error) {
	locking := clause.Locking{Strength: "UPDATE"}
	if nonblocking {
		locking.Options = "SKIP LOCKED"
	}
	var locked FactoryWorkOrder
	err := tx.Clauses(locking).Where("id = ? AND factory_id = ? AND organization_id = ?", o.ID, o.FactoryID, o.OrganizationID).First(&locked).Error
	if nonblocking && errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, &CodexConnectionBusyError{Provider: provider}
	}
	if err != nil {
		return uuid.Nil, err
	}
	owners, err := locked.ListAssignees(tx)
	if err != nil {
		return uuid.Nil, err
	}
	if len(owners) != 1 {
		return uuid.Nil, ErrSubscriptionOwnerRequired
	}
	if provider == SubscriptionProviderCursor {
		connection, err := cursorRunConnection(tx, o.OrganizationID, owners[0].UserID, true)
		if err != nil {
			return uuid.Nil, err
		}
		return connection.OwnerUserID, nil
	}
	eligible, err := SubscriptionOwnerEligibleFor(tx, provider, o.OrganizationID, o.FactoryID, owners[0].UserID)
	if err != nil {
		return uuid.Nil, err
	}
	if !eligible && provider == SubscriptionProviderClaude {
		c, err := FindClaudeConnection(tx, o.OrganizationID, owners[0].UserID)
		if err != nil && !errors.Is(err, ErrClaudeConnectionNotFound) {
			return uuid.Nil, err
		}
		if c != nil && c.LoginActive() {
			return uuid.Nil, &CodexConnectionBusyError{Provider: provider, TaskID: *c.LoginTaskID}
		}
		return uuid.Nil, ErrClaudeSubscriptionOwner
	}
	if !eligible {
		if _, err := ActiveCodexMember(tx, o.OrganizationID, owners[0].UserID); err != nil {
			if errors.Is(err, ErrCodexConnectionNotEligible) {
				return uuid.Nil, ErrSubscriptionOwnerInvalid
			}
			return uuid.Nil, err
		}
		c, lookupErr := FindCodexConnection(tx, o.OrganizationID, owners[0].UserID)
		if lookupErr != nil && !errors.Is(lookupErr, ErrCodexConnectionNotFound) {
			return uuid.Nil, lookupErr
		}
		if lookupErr == nil && c.RevocationPendingAt == nil && slices.Contains([]string{CodexConnectionStatusPending, CodexConnectionStatusFinishing}, c.Status) {
			login, err := FindCodexLoginLease(tx, c.ID)
			if err != nil {
				return uuid.Nil, err
			}
			if login != nil && login.RevokedAt == nil {
				return uuid.Nil, &CodexConnectionBusyError{TaskID: login.TaskID}
			}
		}
		return uuid.Nil, ErrSubscriptionOwnerInvalid
	}
	return owners[0].UserID, nil
}

func (o *FactoryWorkOrder) RequireExecutionOwner(tx *gorm.DB, nonblocking bool) error {
	provider, err := o.SubscriptionProvider(tx)
	if err != nil || provider == "" {
		return err
	}
	_, err = o.RequireSubscriptionOwnerFor(tx, provider, nonblocking)
	return err
}

// SubscriptionOwnershipBlocked includes pending and queued tasks, associated runs,
// and runners whose cancellation or provider termination is incomplete.
func (o *FactoryWorkOrder) SubscriptionOwnershipBlocked(tx *gorm.DB) (bool, error) {
	return o.subscriptionOwnershipBlocked(tx, nil)
}

// SubscriptionOwnershipBlockedForStart permits only the draft's planning run
// to finish after Start changes the owner. Other task work still blocks Start.
func (o *FactoryWorkOrder) SubscriptionOwnershipBlockedForStart(tx *gorm.DB) (bool, error) {
	if o.State != FactoryWorkOrderStateDraft {
		return o.SubscriptionOwnershipBlocked(tx)
	}
	session, err := FindPlanningSessionByDraftWorkOrder(tx, o.OrganizationID, o.FactoryID, o.ID)
	if errors.Is(err, ErrFactoryPlanningSessionNotFound) {
		return o.SubscriptionOwnershipBlocked(tx)
	}
	if err != nil {
		return false, err
	}
	if session.CanvasRunID == nil {
		return o.SubscriptionOwnershipBlocked(tx)
	}
	ignored := map[uuid.UUID]bool{*session.CanvasRunID: true}
	descendants, err := listDescendantRuns(tx, *session.CanvasRunID)
	if err != nil {
		return false, err
	}
	for _, run := range descendants {
		ignored[run.ID] = true
	}
	return o.subscriptionOwnershipBlocked(tx, ignored)
}

// DefaultSubscriptionAssignees applies only to implicit assignments. Explicit
// assignments go through ReplaceAssignees and are rejected without mutation.
func (f *Factory) DefaultSubscriptionAssignees(tx *gorm.DB, userID *uuid.UUID) ([]uuid.UUID, error) {
	if userID == nil {
		return nil, nil
	}
	provider := f.SubscriptionProvider()
	if provider == "" {
		return []uuid.UUID{*userID}, nil
	}
	eligible, err := SubscriptionOwnerEligibleFor(tx.Clauses(clause.Locking{Strength: "SHARE"}).Session(&gorm.Session{}), provider, f.OrganizationID, f.ID, *userID)
	if err != nil || !eligible {
		return nil, err
	}
	return []uuid.UUID{*userID}, nil
}

// FindSubscriptionWorkOrderForRun uses persisted associations and ancestors.
// Event payloads and agent-supplied task IDs are never authority for routing.
func FindSubscriptionWorkOrderForRun(tx *gorm.DB, orgID, factoryID, runID uuid.UUID) (*FactoryWorkOrder, error) {
	run, err := findSubscriptionRun(tx, orgID, factoryID, runID)
	if err != nil {
		return nil, err
	}
	if len(run.workOrders) != 1 {
		return nil, ErrSubscriptionTaskAssociation
	}
	return &run.workOrders[0], nil
}

// RequireSubscriptionRunOwner prefers execution-task owners. Taskless runs in
// round robin persist one owner before selecting a model or reserving a lease.
func RequireSubscriptionRunOwner(tx *gorm.DB, orgID, factoryID, runID uuid.UUID) (uuid.UUID, error) {
	return RequireSubscriptionRunOwnerFor(tx, SubscriptionProviderCodex, orgID, factoryID, runID)
}

// RequireSubscriptionRunOwnerFor resolves the run owner like
// RequireSubscriptionRunOwner and checks the provider's connection.
func RequireSubscriptionRunOwnerFor(tx *gorm.DB, provider SubscriptionProvider, orgID, factoryID, runID uuid.UUID) (uuid.UUID, error) {
	var ownerID uuid.UUID
	err := tx.Transaction(func(tx *gorm.DB) error {
		var err error
		ownerID, err = requireSubscriptionRunOwner(tx, provider, orgID, factoryID, runID, uuid.Nil)
		return err
	})
	return ownerID, err
}

// ResolveSubscriptionCatalogOwner returns the member whose catalog applies.
func (f *Factory) ResolveSubscriptionCatalogOwner(tx *gorm.DB, callerID uuid.UUID, taskRef string) (uuid.UUID, error) {
	return f.resolveSubscriptionCatalogOwner(tx, callerID, taskRef, false)
}

// ResolveLineSubscriptionCatalogOwner also previews the caller's subscription models
// for an unassigned draft that the caller could start.
func (f *Factory) ResolveLineSubscriptionCatalogOwner(tx *gorm.DB, callerID uuid.UUID, taskRef string) (uuid.UUID, error) {
	return f.resolveSubscriptionCatalogOwner(tx, callerID, taskRef, f.SubscriptionProvider() != "")
}

func (f *Factory) resolveSubscriptionCatalogOwner(tx *gorm.DB, callerID uuid.UUID, taskRef string, previewStarter bool) (uuid.UUID, error) {
	if f.SubscriptionProvider() == SubscriptionProviderCursor {
		if err := CheckCursorMemberForRead(tx, f.OrganizationID, callerID); err != nil {
			return uuid.Nil, err
		}
	} else if _, err := ActiveCodexMember(tx, f.OrganizationID, callerID); err != nil {
		return uuid.Nil, err
	}
	ownerID, err := f.subscriptionCatalogOwner(tx, callerID, taskRef, previewStarter)
	if err != nil || ownerID == uuid.Nil || taskRef == "" {
		return ownerID, err
	}
	eligible, err := SubscriptionOwnerEligibleFor(tx, f.SubscriptionProvider(), f.OrganizationID, f.ID, ownerID)
	if err != nil || !eligible {
		return uuid.Nil, err
	}
	return ownerID, nil
}

func (s *lineDispatchSubscriptions) validateStep(tx *gorm.DB, o *FactoryWorkOrder, step FactoryLineStep, dispatch *FactoryWorkOrderLineDispatch) error {
	if len(step.CursorChoices) == 0 {
		if err := s.validateCanvasModels(tx, o, step.AppID, step.Entrypoint, dispatch.subscriptionModelOverride); err != nil || step.CursorVariantOverride == "" {
			return err
		}
	}
	version, err := FindLiveCanvasVersionInTransaction(tx, step.AppID)
	if err != nil {
		return err
	}
	spec := LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}
	_, err = s.cursorChoices(tx, o, spec.NodesFromEntrypoint(step.Entrypoint), FactoryLineStartOptions{Model: dispatch.Model, CursorVariant: step.CursorVariantOverride}, step.CursorChoices)
	return err
}

// ValidateSubscriptionCanvasModels validates effective choices before admission.
// Historical dispatch snapshots remain unchanged when a catalog changes.
func (o *FactoryWorkOrder) ValidateSubscriptionCanvasModels(tx *gorm.DB, canvasID uuid.UUID, override string) error {
	var subscriptions lineDispatchSubscriptions
	return subscriptions.validateCanvasModels(tx, o, canvasID, "", func(SubscriptionProvider) string { return override })
}

func (s *lineDispatchSubscriptions) validateCanvasModels(tx *gorm.DB, o *FactoryWorkOrder, canvasID uuid.UUID, entrypoint string, modelOverride func(SubscriptionProvider) string) error {
	provider, err := s.workspaceProvider(tx, o)
	if err != nil || provider == "" {
		return err
	}
	ownerID, err := s.requireOwnerFor(tx, o, provider)
	if err != nil {
		return err
	}
	version, err := FindLiveCanvasVersionInTransaction(tx, canvasID)
	if err != nil {
		return err
	}
	managed := FactoryAppTemplateID(version.Nodes) != ""
	spec := LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}
	for _, node := range spec.NodesFromEntrypoint(entrypoint) {
		credentials, _ := node.Configuration["credentials"].(map[string]any)
		nodeProvider := SubscriptionProviderForRunner(node.ComponentName())
		if nodeProvider == "" || credentials["source"] != "subscription" {
			continue
		}
		if nodeProvider == SubscriptionProviderClaude && ClaudeRunsOnlyScriptSteps(node.Configuration) {
			continue
		}
		override := strings.TrimSpace(modelOverride(nodeProvider))
		model := override
		if model == "" {
			model, _ = node.Configuration["model"].(string)
			model = strings.TrimSpace(model)
		}
		// Expressions resolve later. Dispatch checks the resolved value.
		if strings.Contains(model, "{{") {
			continue
		}
		if nodeProvider == SubscriptionProviderCursor {
			catalog, err := s.cursorCatalog(tx, o)
			if err != nil {
				return err
			}
			if _, err := catalog.resolve(model); err != nil {
				return err
			}
			continue
		}
		if nodeProvider != provider {
			if _, err := o.RequireSubscriptionOwnerFor(tx, nodeProvider, true); err != nil {
				return err
			}
		}
		_, portable := node.Configuration[AutomationRequestedModelKey]
		if override != "" && (managed || portable) {
			route, err := ResolveAutomationModel(tx, o.OrganizationID, &o.FactoryID, ownerID, node.ComponentName(), node.Configuration, override)
			if errors.Is(err, ErrAutomationModelUnavailable) || errors.Is(err, ErrAutomationModelAmbiguous) || errors.Is(err, ErrSelectableLLMModelIncomplete) {
				return newSubscriptionAdmissionErrorKind(err.Error(), ErrSubscriptionModelUnavailable)
			}
			if err != nil {
				return err
			}
			model = route.Model
		}
		_, err := ResolveFactorySubscriptionModel(tx, nodeProvider, o.OrganizationID, o.FactoryID, ownerID, model)
		if err != nil {
			return err
		}
	}
	return nil
}

func (f *Factory) savedSubscriptionCatalogOwner(tx *gorm.DB, callerID uuid.UUID, taskRef string) (uuid.UUID, error) {
	return f.subscriptionCatalogOwner(tx, callerID, taskRef, false)
}

func (f *Factory) subscriptionCatalogOwner(tx *gorm.DB, callerID uuid.UUID, taskRef string, previewStarter bool) (uuid.UUID, error) {
	if taskRef == "" {
		return callerID, nil
	}
	order, err := f.FindWorkOrderByRef(tx, taskRef)
	if err != nil {
		return uuid.Nil, err
	}
	owners, err := order.ListAssignees(tx)
	if err != nil {
		return uuid.Nil, err
	}
	if previewStarter && len(owners) == 0 && order.State == FactoryWorkOrderStateDraft {
		blocked, err := order.SubscriptionOwnershipBlockedForStart(tx)
		if err != nil || blocked {
			return uuid.Nil, err
		}
		return callerID, nil
	}
	if len(owners) != 1 {
		return uuid.Nil, nil
	}
	return owners[0].UserID, nil
}

func (o *FactoryWorkOrder) subscriptionOwnershipBlocked(tx *gorm.DB, ignoredRuns map[uuid.UUID]bool) (bool, error) {
	var queued int64
	if err := tx.Model(&FactoryWorkOrderQueueItem{}).Where("work_order_id = ?", o.ID).Count(&queued).Error; err != nil {
		return false, err
	}
	if queued > 0 {
		return true, nil
	}
	var executions int64
	if err := tx.Model(&FactoryWorkOrderExecution{}).Where("work_order_id = ? AND status IN ?", o.ID, []string{FactoryWorkOrderExecutionStatusPending, FactoryWorkOrderExecutionStatusRunning}).Count(&executions).Error; err != nil {
		return false, err
	}
	if executions > 0 {
		return true, nil
	}
	runs, err := o.ListRuns(tx)
	if err != nil {
		return false, err
	}
	for _, run := range runs {
		if !ignoredRuns[run.ID] && run.State != CanvasRunStateFinished {
			return true, nil
		}
	}
	ids := make([]uuid.UUID, 0, len(runs))
	for _, run := range runs {
		if !ignoredRuns[run.ID] {
			ids = append(ids, run.ID)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	var active int64
	err = tx.Table("runner_tasks t").Joins("JOIN workflow_node_execution_kvs kv ON kv.key = 'task_id' AND kv.value = t.id::text").
		Joins("JOIN workflow_node_executions e ON e.id = kv.execution_id AND e.workflow_id = kv.workflow_id AND e.node_id = kv.node_id").
		Joins("LEFT JOIN runners r ON r.id = t.runner_id").
		Where("e.run_id IN ?", ids).
		Where("t.state IN ? OR (r.id IS NOT NULL AND r.provider_deleted_at IS NULL AND (t.cancel_requested_at IS NOT NULL OR t.state = ?))", []string{RunnerTaskStatePending, RunnerTaskStateQueued, RunnerTaskStateReserved, RunnerTaskStateRunning}, RunnerTaskStateLost).Count(&active).Error
	return active > 0, err
}

func requireSubscriptionRunOwner(tx *gorm.DB, provider SubscriptionProvider, orgID, factoryID, runID, leaseOwnerID uuid.UUID) (uuid.UUID, error) {
	if provider == SubscriptionProviderCursor {
		lease, err := cursorRunOwner(tx, orgID, factoryID, runID, nil)
		if err != nil {
			return uuid.Nil, err
		}
		return lease.OwnerUserID, nil
	}
	run, err := findSubscriptionRun(tx, orgID, factoryID, runID)
	if err != nil {
		return uuid.Nil, err
	}
	if len(run.workOrders) > 1 {
		return uuid.Nil, ErrSubscriptionTaskAssociation
	}
	if len(run.workOrders) == 1 {
		return run.workOrders[0].RequireSubscriptionOwnerFor(tx, provider, true)
	}
	var ownerID uuid.UUID
	switch {
	case run.assignment != nil:
		ownerID = run.assignment.OwnerUserID
	case run.factory.UsesSubscriptionRoundRobin():
		ownerID, err = pinSubscriptionRunOwner(tx, run.factory, run.rootID, leaseOwnerID)
	default:
		ownerID, err = findSubscriptionIntakeOwnerForRun(tx, orgID, factoryID, runID, provider)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			ownerID, err = subscriptionAutomationOwnerForRun(tx, orgID, factoryID, runID, leaseOwnerID)
		}
	}
	if err != nil {
		return uuid.Nil, err
	}
	connected, err := SubscriptionOwnerEligibleFor(tx, provider, orgID, factoryID, ownerID)
	if err != nil {
		return uuid.Nil, err
	}
	if !connected && provider == SubscriptionProviderClaude {
		return uuid.Nil, ErrClaudeSubscriptionOwner
	}
	if !connected {
		return uuid.Nil, ErrSubscriptionOwnerInvalid
	}
	return ownerID, nil
}

func subscriptionAutomationOwnerForRun(tx *gorm.DB, orgID, factoryID, runID, leaseOwnerID uuid.UUID) (uuid.UUID, error) {
	// Intake lookup also returns not found for missing data. Verify the run's
	// scope and version before authorizing an unrelated automation.
	var run CanvasRun
	err := tx.Joins("JOIN workflows w ON w.id = workflow_runs.workflow_id AND w.deleted_at IS NULL").
		Joins("JOIN workflow_versions v ON v.id = workflow_runs.version_id AND v.workflow_id = w.id").
		Where("workflow_runs.id = ? AND w.organization_id = ? AND w.factory_id = ?", runID, orgID, factoryID).
		First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, ErrSubscriptionTaskAssociation
	}
	if err != nil {
		return uuid.Nil, err
	}
	// A lease keeps the owner selected at reservation when the default changes.
	if leaseOwnerID != uuid.Nil {
		return leaseOwnerID, nil
	}
	factory, err := FindFactory(tx, orgID, factoryID)
	if err != nil {
		return uuid.Nil, err
	}
	owner := strings.TrimSpace(factory.OnboardingConfigValue().CodexDefaultOwnerID)
	if owner == "" {
		return uuid.Nil, ErrSubscriptionTaskAssociation
	}
	ownerID, err := uuid.Parse(owner)
	if err != nil || ownerID == uuid.Nil {
		return uuid.Nil, ErrSubscriptionOwnerInvalid
	}
	return ownerID, nil
}

type subscriptionRun struct {
	rootID     uuid.UUID
	factory    *Factory
	assignment *FactoryRunAssignment
	workOrders []FactoryWorkOrder
}

func findSubscriptionRun(tx *gorm.DB, orgID, factoryID, runID uuid.UUID) (*subscriptionRun, error) {
	rootID, err := subscriptionRootRunID(tx, orgID, factoryID, runID)
	if err != nil {
		return nil, err
	}
	factory, err := FindFactory(tx, orgID, factoryID)
	if err != nil {
		return nil, err
	}
	assignment, err := FindFactoryRunAssignment(tx, rootID, AssignmentPurposeCodexSubscription)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var orders []FactoryWorkOrder
	if assignment != nil || factory.UsesSubscriptionRoundRobin() {
		orders, err = subscriptionExecutionWorkOrdersForRun(tx, orgID, factoryID, runID)
	} else {
		orders, err = legacySubscriptionWorkOrdersForRun(tx, orgID, factoryID, runID)
	}
	if err != nil {
		return nil, err
	}
	return &subscriptionRun{rootID: rootID, factory: factory, assignment: assignment, workOrders: orders}, nil
}

func legacySubscriptionWorkOrdersForRun(tx *gorm.DB, orgID, factoryID, runID uuid.UUID) ([]FactoryWorkOrder, error) {
	var orders []FactoryWorkOrder
	// History excludes shared creator runs, but admission must see every
	// creator link so an ambiguous run cannot fall back to an intake owner.
	err := tx.Raw(factoryTaskRunAssociationsCTE+`
 , source_ancestors AS (
  SELECT id, parent_run_id FROM scoped_runs WHERE id = ?
  UNION
  SELECT r.id, r.parent_run_id FROM scoped_runs r
  JOIN source_ancestors a ON r.id = a.parent_run_id
 )
 SELECT DISTINCT o.* FROM factory_work_orders o
 WHERE o.id IN (SELECT work_order_id FROM associated_task_runs WHERE id = ?)
    OR o.source_run_id IN (SELECT id FROM source_ancestors)`, orgID, factoryID, runID, runID).Scan(&orders).Error
	if err != nil {
		return nil, err
	}
	for _, order := range orders {
		if order.OrganizationID != orgID || order.FactoryID != factoryID {
			return nil, ErrSubscriptionTaskAssociation
		}
	}
	return orders, nil
}

func (o *FactoryWorkOrder) validateSubscriptionAssignment(tx *gorm.DB, ids []uuid.UUID) error {
	return o.validateSubscriptionAssignmentWithStart(tx, ids, false)
}

func (o *FactoryWorkOrder) validateSubscriptionAssignmentWithStart(tx *gorm.DB, ids []uuid.UUID, start bool) error {
	provider, err := o.SubscriptionProvider(tx)
	if err != nil || provider == "" {
		return err
	}
	if err := o.LockForUpdate(tx); err != nil {
		return err
	}
	previous, err := o.ListAssignees(tx)
	if err != nil {
		return err
	}
	oldIDs := make([]uuid.UUID, 0, len(previous))
	for _, owner := range previous {
		oldIDs = append(oldIDs, owner.UserID)
	}
	if slices.Equal(oldIDs, ids) {
		return nil
	}
	if len(ids) > 1 {
		return ErrSubscriptionOwnerRequired
	}
	var blocked bool
	if start {
		blocked, err = o.SubscriptionOwnershipBlockedForStart(tx)
	} else {
		blocked, err = o.SubscriptionOwnershipBlocked(tx)
	}
	if err != nil {
		return err
	}
	if blocked {
		return ErrSubscriptionOwnerBusy
	}
	if len(ids) == 0 {
		return nil
	}
	eligible, err := SubscriptionOwnerEligibleFor(tx, provider, o.OrganizationID, o.FactoryID, ids[0])
	if err != nil {
		return err
	}
	if !eligible {
		return SubscriptionOwnerInvalidFor(provider)
	}
	return nil
}

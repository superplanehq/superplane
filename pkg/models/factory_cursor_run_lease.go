package models

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const CursorRunnerComponent = "runnerCursor"
const CursorFundingOwnerKey = "cursorFundingOwnerId"

var ErrCursorRunIneligible = newSubscriptionAdmissionError("Grok Build requires an eligible task and an ephemeral installation runner")
var ErrCursorRunConnection = newSubscriptionAdmissionError("The assigned member's Grok Build connection is no longer available")
var ErrCursorStreamBusy = errors.New("Grok Build stream is still open")

// FactoryCursorRunLease binds one runner task to its owner and connection version.
// For an automation without a task, WorkOrderID is zero and AssignedAt is the
// time the root run captured the automation owner.
type FactoryCursorRunLease struct {
	TaskID            uuid.UUID `gorm:"primaryKey"`
	ExecutionID       uuid.UUID
	WorkOrderID       uuid.UUID
	FactoryID         uuid.UUID
	OwnerUserID       uuid.UUID
	AssignedAt        time.Time
	ConnectionID      uuid.UUID
	CredentialVersion []byte
	Model             string
	Variant           *string `gorm:"-"` // Read from the immutable execution configuration. Empty selects no variant.
	RunnerVersion     string
	AdmittedRunnerID  *uuid.UUID
	GrantExpiresAt    *time.Time
	StreamID          *uuid.UUID
	UpstreamID        *uuid.UUID
	NextSequence      int64
}

func FindCursorRunLease(tx *gorm.DB, taskID uuid.UUID) (*FactoryCursorRunLease, error) {
	var lease FactoryCursorRunLease
	err := tx.Take(&lease, "task_id = ?", taskID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &lease, nil
}

// ResolveCursorRunLease checks the saved execution in the task creation transaction.
func ResolveCursorRunLease(tx *gorm.DB, organizationID uuid.UUID, execution *CanvasNodeExecution, requested string) (*FactoryCursorRunLease, error) {
	lease, err := cursorExecutionLease(tx, organizationID, execution, nil)
	if err != nil {
		return nil, err
	}
	lease.Variant = cursorExecutionVariant(execution)
	lease.Model, err = lease.validateChoice(tx, organizationID, requested)
	if err != nil {
		return nil, err
	}
	return lease, nil
}

// ReserveCursorRunLease uses the transaction that creates the runner task and
// records its execution association. The task foreign key is deferred.
func ReserveCursorRunLease(tx *gorm.DB, lease FactoryCursorRunLease, taskID uuid.UUID, runnerVersion string) error {
	lease.TaskID, lease.RunnerVersion = taskID, runnerVersion
	return tx.Create(&lease).Error
}

func (a *FactoryCursorRunLease) validateChoice(tx *gorm.DB, orgID uuid.UUID, requested string) (string, error) {
	selection, err := cursorOwnerModels(tx, orgID, a.FactoryID, a.OwnerUserID)
	if err != nil {
		return "", err
	}
	if a.Variant == nil || *a.Variant == "" {
		return selection.resolve(requested)
	}
	choice, err := selection.Choice(requested, *a.Variant)
	return choice.Model, err
}

func (f *RunnerFleet) RequireCursorSupport() error {
	if !f.Enabled || f.ScopeType != RunnerFleetScopeInstallation || f.ScopeID != nil || f.RunnerVersion == "" {
		return ErrCursorRunIneligible
	}
	return nil
}

// ReleaseFinishedCursorRunLeases keeps cleanup evidence until a lost or
// canceled task's runner is gone.
func ReleaseFinishedCursorRunLeases(tx *gorm.DB, limit int) error {
	finished := tx.Table("factory_cursor_run_leases l").Select("l.task_id").
		Joins("JOIN runner_tasks t ON t.id = l.task_id").
		Joins("LEFT JOIN runners r ON r.id = t.runner_id").
		Where("t.state NOT IN ?", []string{RunnerTaskStatePending, RunnerTaskStateQueued, RunnerTaskStateReserved, RunnerTaskStateRunning}).
		Where("r.id IS NULL OR r.provider_deleted_at IS NOT NULL OR (t.cancel_requested_at IS NULL AND t.state <> ?)", RunnerTaskStateLost).
		Order("l.task_id").Limit(limit)
	return tx.Where("task_id IN (?)", finished).Delete(&FactoryCursorRunLease{}).Error
}

func (a *FactoryCursorRunLease) RequireDelivery(tx *gorm.DB, t *RunnerTask, runner *Runner) error {
	if a.TaskID != t.ID || t.Backend != RunnerTaskBackendIntegrated || t.IsTerminal() || t.CancelRequestedAt != nil {
		return ErrCursorRunIneligible
	}
	if runner != nil && (runner.FleetID != t.FleetID || !runner.Ephemeral || runner.RunnerVersion != a.RunnerVersion ||
		(a.AdmittedRunnerID != nil && *a.AdmittedRunnerID != runner.ID)) {
		return ErrCursorRunIneligible
	}
	fleet, err := FindRunnerFleet(tx.Clauses(clause.Locking{Strength: "SHARE"}), t.FleetID)
	if err != nil {
		return err
	}
	// A fleet rollout affects new admissions. The admitted runner must still
	// match the version pinned to its lease.
	if a.AdmittedRunnerID == nil && fleet.RunnerVersion != a.RunnerVersion {
		return ErrCursorRunIneligible
	}
	execution, err := t.FindExecution(tx)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrCursorRunIneligible
	}
	if err != nil {
		return err
	}
	if execution.ID != a.ExecutionID {
		return ErrCursorRunIneligible
	}
	if component, err := execution.ComponentName(tx); err != nil || component != CursorRunnerComponent {
		return ErrCursorRunIneligible
	}
	if _, err := cursorExecutionLease(tx, t.OrganizationID, execution, a); err != nil {
		return err
	}
	a.Variant = cursorExecutionVariant(execution)
	if a.AdmittedRunnerID == nil {
		if _, err := a.validateChoice(tx, t.OrganizationID, a.Model); err != nil {
			if errors.Is(err, ErrCursorCatalogRefreshRequired) || errors.Is(err, ErrCursorModelChoiceRequired) {
				return ErrCursorRunConnection
			}
			return err
		}
	}
	return fleet.RequireCursorSupport()
}

func cursorExecutionVariant(execution *CanvasNodeExecution) *string {
	if variant, ok := execution.Configuration.Data()["cursorVariant"].(string); ok {
		variant = strings.TrimSpace(variant)
		return &variant
	}
	return nil
}

func cursorExecutionLease(tx *gorm.DB, organizationID uuid.UUID, execution *CanvasNodeExecution, expected *FactoryCursorRunLease) (*FactoryCursorRunLease, error) {
	if execution.State != CanvasNodeExecutionStateStarted {
		return nil, ErrCursorRunIneligible
	}
	canvas, err := FindCanvasInTransaction(tx, organizationID, execution.WorkflowID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCursorRunIneligible
	}
	if err != nil {
		return nil, err
	}
	if canvas.FactoryID == nil {
		return nil, ErrCursorRunIneligible
	}
	run, err := FindCanvasRunInTransaction(tx, canvas.ID, execution.RunID)
	if err != nil {
		return nil, err
	}
	if run.State == CanvasRunStateFinished || run.State == CanvasRunStateCancelling {
		return nil, ErrCursorRunIneligible
	}
	version, err := FindCanvasVersionInTransaction(tx, canvas.ID, run.VersionID)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(version.Nodes, func(node Node) bool {
		return node.ID == execution.NodeID && node.Type == NodeTypeComponent && node.ComponentName() == CursorRunnerComponent
	}) || (execution.FrozenComponentName() != "" && execution.FrozenComponentName() != CursorRunnerComponent) {
		return nil, ErrCursorRunIneligible
	}
	// Legacy assigned tasks predate workspace activation. New subscription
	// tasks must still belong to a Cursor workspace at the first claim.
	credentials, _ := execution.Configuration.Data()["credentials"].(map[string]any)
	if credentials["source"] == "subscription" && (expected == nil || expected.AdmittedRunnerID == nil) {
		factory, err := FindFactory(tx.Clauses(clause.Locking{Strength: "SHARE"}), organizationID, *canvas.FactoryID)
		if err != nil {
			return nil, err
		}
		if factory.SubscriptionProvider() != SubscriptionProviderCursor {
			return nil, ErrCursorRunIneligible
		}
	}
	lease, err := cursorRunOwner(tx, organizationID, *canvas.FactoryID, run.ID, expected)
	if err != nil {
		return nil, err
	}
	lease.ExecutionID = execution.ID
	return lease, nil
}

// Resolve from server-owned associations only. A task created by an automation
// records its source run for history. It cannot change who funds that run.
func cursorRunOwner(tx *gorm.DB, orgID, factoryID, runID uuid.UUID, expected *FactoryCursorRunLease) (*FactoryCursorRunLease, error) {
	rootID, err := subscriptionRootRunID(tx, orgID, factoryID, runID)
	if err != nil {
		return nil, err
	}
	linked, err := subscriptionExecutionWorkOrdersForRun(tx, orgID, factoryID, runID)
	if err != nil {
		return nil, err
	}
	admission := expected == nil || expected.AdmittedRunnerID == nil
	lease := &FactoryCursorRunLease{FactoryID: factoryID}
	switch len(linked) {
	case 0:
		lease.OwnerUserID, lease.AssignedAt, err = cursorAutomationOwner(tx, orgID, factoryID, rootID, admission)
	case 1:
		lease.WorkOrderID = linked[0].ID
		lease.OwnerUserID, lease.AssignedAt, err = cursorTaskOwner(tx, &linked[0], rootID, admission)
	default:
		return nil, ErrSubscriptionTaskAssociation
	}
	if err != nil {
		return nil, err
	}
	if expected != nil {
		if expected.FactoryID != factoryID || lease.WorkOrderID != expected.WorkOrderID {
			return nil, ErrSubscriptionTaskAssociation
		}
		if lease.OwnerUserID != expected.OwnerUserID || !lease.AssignedAt.Equal(expected.AssignedAt) {
			return nil, ErrSubscriptionOwnerRequired
		}
	}
	connection, err := cursorRunConnection(tx, orgID, lease.OwnerUserID, admission)
	if err != nil {
		return nil, err
	}
	version := sha256.Sum256(connection.CredentialCiphertext)
	if expected != nil && (connection.ID != expected.ConnectionID || !bytes.Equal(version[:], expected.CredentialVersion)) {
		return nil, ErrCursorRunConnection
	}
	lease.ConnectionID, lease.CredentialVersion = connection.ID, version[:]
	return lease, nil
}

func cursorOwnerLock(admission bool) string {
	if admission {
		return "UPDATE"
	}
	return "SHARE"
}

func cursorTaskOwner(tx *gorm.DB, order *FactoryWorkOrder, rootID uuid.UUID, admission bool) (uuid.UUID, time.Time, error) {
	// Do not wait on work-order updates that may request runner cancellation.
	err := tx.Clauses(clause.Locking{Strength: cursorOwnerLock(admission), Options: "SKIP LOCKED"}).Take(order, "id = ?", order.ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, time.Time{}, &CodexConnectionBusyError{Provider: SubscriptionProviderCursor}
	}
	if err != nil {
		return uuid.Nil, time.Time{}, err
	}
	if err := validateCursorTaskRun(tx, order, rootID); err != nil {
		return uuid.Nil, time.Time{}, err
	}
	owners, err := order.ListAssignees(tx)
	if err != nil {
		return uuid.Nil, time.Time{}, err
	}
	if len(owners) != 1 {
		return uuid.Nil, time.Time{}, ErrSubscriptionOwnerRequired
	}
	return owners[0].UserID, owners[0].CreatedAt, nil
}

func validateCursorTaskRun(tx *gorm.DB, order *FactoryWorkOrder, rootID uuid.UUID) error {
	root, err := FindUnscopedCanvasRun(tx, rootID)
	if err != nil {
		return err
	}
	if root.State == CanvasRunStateFinished || root.State == CanvasRunStateCancelling {
		return ErrCursorRunIneligible
	}
	if root.FactoryContext != nil && root.FactoryContext.Data().TemplateID == FactoryAppTemplateCustomAutomationID {
		// A taskless trigger cannot become task-funded by naming a task in its payload.
		version, err := FindCanvasVersionInTransaction(tx, root.WorkflowID, root.VersionID)
		if err != nil {
			return err
		}
		if cursorWorkspaceTrigger(version.Nodes, root.NodeID) {
			return ErrSubscriptionTaskAssociation
		}
		if order.State == FactoryWorkOrderStateDraft && root.FactoryContext.Data().StageKey == CanvasColumnKeyBacklog {
			return nil
		}
	}
	if order.State == FactoryWorkOrderStateOpen {
		return nil
	}
	if order.State != FactoryWorkOrderStateDraft {
		return ErrSubscriptionTaskAssociation
	}
	// A Planning run is a Backlog run linked to its draft task. It does not
	// open a planning session.
	planned, err := FindRefinementWorkOrder(tx, rootID)
	if err != nil && !errors.Is(err, ErrFactoryWorkOrderNotFound) {
		return err
	}
	if planned != nil && planned.ID == order.ID && planned.OrganizationID == order.OrganizationID && planned.FactoryID == order.FactoryID {
		return nil
	}
	session, err := FindPlanningSessionByRun(tx, rootID)
	if err != nil && !errors.Is(err, ErrFactoryPlanningSessionNotFound) {
		return err
	}
	if session == nil || !session.IsAnalysisSession() || session.State != PlanningSessionStateRunning ||
		session.OrganizationID != order.OrganizationID || session.FactoryID != order.FactoryID ||
		session.DraftWorkOrderID == nil || *session.DraftWorkOrderID != order.ID {
		return ErrSubscriptionTaskAssociation
	}
	return nil
}

func cursorRunConnection(tx *gorm.DB, orgID, owner uuid.UUID, admission bool) (*CursorConnection, error) {
	if _, err := activeCursorMember(tx, orgID, owner, cursorOwnerLock(admission)); err != nil {
		if errors.Is(err, ErrCursorMemberIneligible) {
			return nil, ErrCursorRunConnection
		}
		return nil, err
	}
	if admission {
		if err := RequireCursorAdmission(tx, orgID); err != nil {
			return nil, err
		}
	}
	connection, err := FindCursorConnection(tx.Clauses(clause.Locking{Strength: "SHARE"}), orgID, owner)
	if err != nil {
		return nil, err
	}
	if connection.Status(time.Now()) != "ready" {
		return nil, ErrCursorRunConnection
	}
	return connection, nil
}

// LockCursorRun serializes grant issuance with other grants and proxy requests.
func LockCursorRun(tx *gorm.DB, taskID, runnerID uuid.UUID) (*FactoryCursorRunLease, *CursorConnection, error) {
	return lockCursorRun(tx, taskID, runnerID, clause.Locking{Strength: "UPDATE"})
}

// AuthorizeCursorRun shares the assignment locks with other requests.
// Stream writes check the lease atomically before the transaction commits.
func AuthorizeCursorRun(tx *gorm.DB, taskID, runnerID uuid.UUID) (*FactoryCursorRunLease, *CursorConnection, error) {
	return lockCursorRun(tx, taskID, runnerID, clause.Locking{Strength: "SHARE"})
}

func lockCursorRun(tx *gorm.DB, taskID, runnerID uuid.UUID, lock clause.Locking) (*FactoryCursorRunLease, *CursorConnection, error) {
	runner, err := FindRunner(tx.Clauses(lock), runnerID)
	if err != nil {
		return nil, nil, err
	}
	if runner.State != RunnerStateBusy || runner.TerminatedAt != nil || runner.CurrentConnectionID == nil {
		return nil, nil, ErrCursorRunIneligible
	}
	task, err := FindRunnerTask(tx.Clauses(lock), taskID)
	if err != nil {
		return nil, nil, err
	}
	if task.RunnerID == nil || *task.RunnerID != runnerID || task.State != RunnerTaskStateRunning || task.StartedAt == nil {
		return nil, nil, ErrCursorRunIneligible
	}
	var credential RunnerCredential
	if err := tx.Where("runner_id = ? AND revoked_at IS NULL", runnerID).Take(&credential).Error; err != nil {
		return nil, nil, err
	}
	leaseQuery := tx
	if lock.Strength == "UPDATE" {
		leaseQuery = tx.Clauses(lock)
	}
	lease, err := FindCursorRunLease(leaseQuery, taskID)
	if err != nil {
		return nil, nil, err
	}
	if lease == nil {
		return nil, nil, ErrCursorRunIneligible
	}
	if err := lease.RequireDelivery(tx, task, runner); err != nil {
		return nil, nil, err
	}
	connection, err := FindCursorConnection(tx, task.OrganizationID, lease.OwnerUserID)
	if err != nil {
		return nil, nil, err
	}
	if connection == nil || connection.ID != lease.ConnectionID {
		return nil, nil, ErrCursorRunConnection
	}
	return lease, connection, nil
}

func (a *FactoryCursorRunLease) Admit(tx *gorm.DB, runner uuid.UUID, expires time.Time) error {
	return tx.Model(a).Updates(map[string]any{"admitted_runner_id": runner, "grant_expires_at": expires}).Error
}

func (a *FactoryCursorRunLease) OpenStream(tx *gorm.DB, id uuid.UUID) error {
	if a.StreamID != nil {
		return ErrCursorStreamBusy
	}
	upstream := uuid.New()
	a.UpstreamID = &upstream
	return cursorStreamWrite(tx.Model(a).Where("stream_id IS NULL").
		Updates(map[string]any{"stream_id": id, "upstream_id": upstream, "next_sequence": 0}), ErrCursorStreamBusy)
}

func (a *FactoryCursorRunLease) AppendStream(tx *gorm.DB, id uuid.UUID, seq int64) error {
	if a.StreamID == nil || *a.StreamID != id || a.UpstreamID == nil || a.NextSequence != seq {
		return ErrCursorRunIneligible
	}
	return cursorStreamWrite(tx.Model(a).
		Where("stream_id = ? AND upstream_id = ? AND next_sequence = ?", id, *a.UpstreamID, seq).
		Update("next_sequence", seq+1), ErrCursorRunIneligible)
}

func cursorStreamWrite(result *gorm.DB, conflict error) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return conflict
	}
	return nil
}

func CloseCursorStream(tx *gorm.DB, taskID, upstreamID uuid.UUID) error {
	return tx.Model(&FactoryCursorRunLease{}).Where("task_id = ? AND upstream_id = ?", taskID, upstreamID).Updates(map[string]any{"stream_id": nil, "upstream_id": nil, "next_sequence": 0}).Error
}

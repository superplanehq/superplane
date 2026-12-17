package models

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const CursorRunnerComponent = "runnerCursor"

var ErrCursorRunIneligible = newSubscriptionAdmissionError("Cursor requires an eligible task and an ephemeral installation runner")
var ErrCursorRunConnection = newSubscriptionAdmissionError("The assigned member's Cursor connection is no longer available")
var errCursorFleetUnsupported = newSubscriptionAdmissionErrorKind("The selected runner fleet does not support Cursor", ErrCursorRunIneligible)

// FactoryCursorRunLease binds one task to its assignee and connection version.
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
	order, err := cursorExecutionWorkOrder(tx, organizationID, execution)
	if err != nil {
		return nil, err
	}
	connection, assignedAt, err := cursorAssignedConnection(tx, order, nil, true)
	if err != nil {
		return nil, err
	}
	if order.State != FactoryWorkOrderStateOpen {
		return nil, ErrSubscriptionTaskAssociation
	}
	factory, err := FindFactory(tx, organizationID, order.FactoryID)
	if err != nil {
		return nil, err
	}
	model, err := ResolveFactoryCursorSubscriptionModel(tx, factory, connection.OwnerUserID, order.ID.String(), requested)
	if err != nil {
		return nil, err
	}
	version := sha256.Sum256(connection.CredentialCiphertext)
	return &FactoryCursorRunLease{
		ExecutionID: execution.ID, WorkOrderID: order.ID, FactoryID: factory.ID,
		OwnerUserID: connection.OwnerUserID, AssignedAt: assignedAt, ConnectionID: connection.ID,
		CredentialVersion: version[:], Model: model,
	}, nil
}

// ReserveCursorRunLease uses the transaction that creates the runner task and
// records its execution association. The task foreign key is deferred.
func ReserveCursorRunLease(tx *gorm.DB, lease FactoryCursorRunLease, taskID uuid.UUID, runnerVersion string) error {
	lease.TaskID, lease.RunnerVersion = taskID, runnerVersion
	return tx.Create(&lease).Error
}

// ValidateCursorLineSteps checks the saved assignment before starting a line
// with Cursor steps. The worker repeats this check against the saved execution.
func (o *FactoryWorkOrder) ValidateCursorLineSteps(tx *gorm.DB, steps []FactoryLineStep, requested string) error {
	appIDs := make([]uuid.UUID, 0, len(steps))
	for _, step := range steps {
		appIDs = append(appIDs, step.AppID)
	}
	specs, err := FindLiveCanvasSpecsByCanvasIDs(tx, appIDs)
	if err != nil {
		return err
	}
	var nodes []Node
	for _, step := range steps {
		nodes = append(nodes, specs[step.AppID].Nodes...)
	}
	return o.validateCursorModelsForNodes(tx, nodes, requested)
}

func (f *RunnerFleet) RequireCursorSupport() error {
	if !f.Enabled || f.ScopeType != RunnerFleetScopeInstallation || f.ScopeID != nil || f.RunnerVersion == "" {
		return ErrCursorRunIneligible
	}
	if !slices.Contains(f.Spec.Data().Capabilities, api.CursorSubscriptionCapability) {
		return errCursorFleetUnsupported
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

func (o *FactoryWorkOrder) validateCursorModelsForNodes(tx *gorm.DB, nodes []Node, requested string) error {
	if !slices.ContainsFunc(nodes, func(node Node) bool { return node.ComponentName() == CursorRunnerComponent }) {
		return nil
	}
	connection, _, err := cursorAssignedConnection(tx, o, nil, true)
	if err != nil {
		return err
	}
	factory, err := FindFactory(tx, o.OrganizationID, o.FactoryID)
	if err != nil {
		return err
	}
	for _, node := range nodes {
		if node.ComponentName() != CursorRunnerComponent {
			continue
		}
		model := requested
		if model == "" {
			model, _ = node.Configuration["model"].(string)
		}
		if strings.Contains(model, "{{") {
			model = ""
		}
		if _, err := ResolveFactoryCursorSubscriptionModel(tx, factory, connection.OwnerUserID, o.ID.String(), model); err != nil {
			return err
		}
	}
	return nil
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
	order, err := cursorExecutionWorkOrder(tx, t.OrganizationID, execution)
	if err != nil {
		return err
	}
	if order.ID != a.WorkOrderID || order.FactoryID != a.FactoryID {
		return ErrSubscriptionTaskAssociation
	}
	connection, _, err := cursorAssignedConnection(tx, order, a, a.AdmittedRunnerID == nil)
	if err != nil {
		return err
	}
	version := sha256.Sum256(connection.CredentialCiphertext)
	if connection.ID != a.ConnectionID || !bytes.Equal(version[:], a.CredentialVersion) {
		return ErrCursorRunConnection
	}
	if a.AdmittedRunnerID == nil {
		factory, err := FindFactory(tx, t.OrganizationID, a.FactoryID)
		if err != nil {
			return err
		}
		if _, err := ResolveFactoryCursorSubscriptionModel(tx, factory, a.OwnerUserID, a.WorkOrderID.String(), a.Model); err != nil {
			if errors.Is(err, ErrCursorCatalogRefreshRequired) || errors.Is(err, ErrCursorModelChoiceRequired) {
				return ErrCursorRunConnection
			}
			return err
		}
	}
	return fleet.RequireCursorSupport()
}

func cursorExecutionWorkOrder(tx *gorm.DB, organizationID uuid.UUID, execution *CanvasNodeExecution) (*FactoryWorkOrder, error) {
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
	order, err := FindSubscriptionWorkOrderForRun(tx, organizationID, *canvas.FactoryID, run.ID)
	if err != nil {
		return nil, err
	}
	// Creator links and taskless automation owners cannot authorize Cursor.
	linked, err := subscriptionExecutionWorkOrdersForRun(tx, organizationID, *canvas.FactoryID, run.ID)
	if err != nil {
		return nil, err
	}
	if len(linked) != 1 || linked[0].ID != order.ID {
		return nil, ErrSubscriptionTaskAssociation
	}
	return order, nil
}

func cursorAssignedConnection(tx *gorm.DB, order *FactoryWorkOrder, expected *FactoryCursorRunLease, newAdmission bool) (*CursorConnection, time.Time, error) {
	// Do not wait on work-order updates that may request runner cancellation.
	err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Take(order, "id = ?", order.ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, time.Time{}, &CodexConnectionBusyError{}
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	if order.State != FactoryWorkOrderStateOpen && (expected != nil || order.State != FactoryWorkOrderStateDraft) {
		return nil, time.Time{}, ErrSubscriptionTaskAssociation
	}
	owners, err := order.ListAssignees(tx)
	if err != nil {
		return nil, time.Time{}, err
	}
	if len(owners) != 1 || (expected != nil && (owners[0].UserID != expected.OwnerUserID || !owners[0].CreatedAt.Equal(expected.AssignedAt))) {
		return nil, time.Time{}, ErrSubscriptionOwnerRequired
	}
	owner := owners[0].UserID
	if _, err := ActiveCursorMember(tx, order.OrganizationID, owner); err != nil {
		if errors.Is(err, ErrCursorMemberIneligible) {
			return nil, time.Time{}, ErrCursorRunConnection
		}
		return nil, time.Time{}, err
	}
	if newAdmission {
		if err := RequireCursorAdmission(tx, order.OrganizationID); err != nil {
			return nil, time.Time{}, err
		}
	}
	connection, err := FindCursorConnection(tx.Clauses(clause.Locking{Strength: "SHARE"}), order.OrganizationID, owner)
	if err != nil {
		return nil, time.Time{}, err
	}
	if connection.Status(time.Now()) != "ready" {
		return nil, time.Time{}, ErrCursorRunConnection
	}
	return connection, owners[0].CreatedAt, nil
}

// LockCursorRun serializes grant issuance and stream updates on all API
// replicas. The caller must commit before any network request.
func LockCursorRun(tx *gorm.DB, taskID, runnerID uuid.UUID) (*FactoryCursorRunLease, *CursorConnection, error) {
	lock := clause.Locking{Strength: "UPDATE"}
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
	lease, err := FindCursorRunLease(tx.Clauses(lock), taskID)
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
		return ErrCursorRunIneligible
	}
	upstream := uuid.New()
	a.UpstreamID = &upstream
	return tx.Model(a).Updates(map[string]any{"stream_id": id, "upstream_id": upstream, "next_sequence": 0}).Error
}

func (a *FactoryCursorRunLease) AppendStream(tx *gorm.DB, id uuid.UUID, seq int64) error {
	if a.StreamID == nil || *a.StreamID != id || a.UpstreamID == nil || a.NextSequence != seq {
		return ErrCursorRunIneligible
	}
	return tx.Model(a).Update("next_sequence", seq+1).Error
}

func CloseCursorStream(tx *gorm.DB, taskID, upstreamID uuid.UUID) error {
	return tx.Model(&FactoryCursorRunLease{}).Where("task_id = ? AND upstream_id = ?", taskID, upstreamID).Updates(map[string]any{"stream_id": nil, "upstream_id": nil, "next_sequence": 0}).Error
}

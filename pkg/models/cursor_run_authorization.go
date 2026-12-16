package models

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const CursorRunnerComponent = "runnerCursor"

var ErrCursorRunIneligible = newSubscriptionAdmissionError("Cursor requires an eligible task and an enrolled disposable runner")
var ErrCursorRunConnection = newSubscriptionAdmissionError("The assigned member's Cursor connection is no longer available")

// CursorRunAuthorization binds one task to its assignee and connection version.
type CursorRunAuthorization struct {
	ExecutionID       uuid.UUID
	WorkOrderID       uuid.UUID
	FactoryID         uuid.UUID
	OwnerID           uuid.UUID
	AssignedAt        time.Time
	ConnectionID      uuid.UUID
	CredentialVersion [sha256.Size]byte
	Model             string
	RunnerVersion     string
}

type cursorRunnerEnrollment struct {
	FactoryID      uuid.UUID   `json:"factory_id"`
	FleetID        uuid.UUID   `json:"fleet_id"`
	RunnerVersion  string      `json:"runner_version"`
	CanvasVersions []uuid.UUID `json:"canvas_versions"`
}

func loadCursorRunnerEnrollment() cursorRunnerEnrollment {
	var enrollment cursorRunnerEnrollment
	if json.Unmarshal([]byte(os.Getenv("SUPERPLANE_CURSOR_RUNNER_ENROLLMENT")), &enrollment) != nil {
		return cursorRunnerEnrollment{}
	}
	return enrollment
}

// AuthorizeCursorDispatch binds the attempt before the worker creates its task.
// The caller holds the execution transaction.
func AuthorizeCursorDispatch(tx *gorm.DB, organizationID uuid.UUID, execution *CanvasNodeExecution, requested string) (*CursorRunAuthorization, error) {
	enrollment := loadCursorRunnerEnrollment()
	if enrollment.FleetID == uuid.Nil || enrollment.FactoryID == uuid.Nil || enrollment.RunnerVersion == "" {
		return nil, ErrCursorRunIneligible
	}
	order, err := enrollment.workOrder(tx, organizationID, execution)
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
	return &CursorRunAuthorization{
		ExecutionID: execution.ID, WorkOrderID: order.ID, FactoryID: factory.ID,
		OwnerID: connection.OwnerUserID, AssignedAt: assignedAt, ConnectionID: connection.ID,
		CredentialVersion: sha256.Sum256(connection.CredentialCiphertext), Model: model, RunnerVersion: enrollment.RunnerVersion,
	}, nil
}

// ValidateCursorLineStep checks the saved assignment before a new line step
// starts. The worker repeats this check against the persisted execution.
func (o *FactoryWorkOrder) ValidateCursorLineStep(tx *gorm.DB, version *CanvasVersion, requested string) error {
	if !slices.ContainsFunc(version.Nodes, func(node Node) bool { return node.ComponentName() == CursorRunnerComponent }) {
		return nil
	}
	enrollment := loadCursorRunnerEnrollment()
	if !enrollment.includes(o.FactoryID, version.ID) || enrollment.FleetID == uuid.Nil || enrollment.RunnerVersion == "" {
		return ErrCursorRunIneligible
	}
	connection, _, err := cursorAssignedConnection(tx, o, nil, true)
	if err != nil {
		return err
	}
	factory, err := FindFactory(tx, o.OrganizationID, o.FactoryID)
	if err != nil {
		return err
	}
	for _, node := range version.Nodes {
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

func (enrollment cursorRunnerEnrollment) includes(factoryID, versionID uuid.UUID) bool {
	return enrollment.FactoryID != uuid.Nil && enrollment.FactoryID == factoryID && slices.Contains(enrollment.CanvasVersions, versionID)
}

func IsCursorCanvasVersionEnrolled(factoryID, versionID uuid.UUID) bool {
	return loadCursorRunnerEnrollment().includes(factoryID, versionID)
}

func IsCursorWorkspaceEnrolled(factoryID uuid.UUID) bool {
	return factoryID != uuid.Nil && loadCursorRunnerEnrollment().FactoryID == factoryID
}

func (a *CursorRunAuthorization) CheckFleet(fleet *RunnerFleet) error {
	enrollment := loadCursorRunnerEnrollment()
	if enrollment.FactoryID != a.FactoryID || enrollment.FleetID != fleet.ID || !fleet.Enabled ||
		fleet.ScopeType != RunnerFleetScopeInstallation || fleet.ScopeID != nil ||
		a.RunnerVersion == "" || a.RunnerVersion != enrollment.RunnerVersion || fleet.RunnerVersion != a.RunnerVersion {
		return ErrCursorRunIneligible
	}
	return nil
}

func (t *RunnerTask) CheckCursorDelivery(tx *gorm.DB, runner *Runner) error {
	if t.CursorAuthorization.Data() == nil {
		return nil
	}
	_, err := t.cursorConnection(tx, runner)
	return err
}

// AdmitCursorCredential serializes the first release with flag changes and
// subsequent releases with membership, assignment and connection revocation.
// The caller locks the authenticated runner and task in that order.
func (t *RunnerTask) AdmitCursorCredential(tx *gorm.DB, runner *Runner) (*CursorConnection, error) {
	if t.State != RunnerTaskStateRunning || t.RunnerID == nil || *t.RunnerID != runner.ID ||
		t.StartedAt == nil || runner.State != RunnerStateBusy || runner.CurrentConnectionID == nil {
		return nil, ErrCursorRunIneligible
	}
	connection, err := t.cursorConnection(tx, runner)
	if err != nil {
		return nil, err
	}
	if t.CursorAdmittedRunnerID == nil {
		if err := tx.Model(t).UpdateColumn("cursor_admitted_runner_id", runner.ID).Error; err != nil {
			return nil, err
		}
	}
	return connection, nil
}

func (t *RunnerTask) cursorConnection(tx *gorm.DB, runner *Runner) (*CursorConnection, error) {
	a := t.CursorAuthorization.Data()
	if a == nil || t.Backend != RunnerTaskBackendIntegrated || t.IsTerminal() || t.CancelRequestedAt != nil {
		return nil, ErrCursorRunIneligible
	}
	if runner != nil && (runner.FleetID != t.FleetID || !runner.Ephemeral || runner.RunnerVersion != a.RunnerVersion ||
		(t.CursorAdmittedRunnerID != nil && *t.CursorAdmittedRunnerID != runner.ID)) {
		return nil, ErrCursorRunIneligible
	}
	fleet, err := FindRunnerFleet(tx.Clauses(clause.Locking{Strength: "SHARE"}), t.FleetID)
	if err != nil {
		return nil, err
	}
	if err := a.CheckFleet(fleet); err != nil {
		return nil, err
	}
	execution, err := t.FindExecution(tx)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCursorRunIneligible
	}
	if err != nil {
		return nil, err
	}
	if execution.ID != a.ExecutionID {
		return nil, ErrCursorRunIneligible
	}
	if component, err := execution.ComponentName(tx); err != nil || component != CursorRunnerComponent {
		return nil, ErrCursorRunIneligible
	}
	order, err := loadCursorRunnerEnrollment().workOrder(tx, t.OrganizationID, execution)
	if err != nil {
		return nil, err
	}
	if order.ID != a.WorkOrderID || order.FactoryID != a.FactoryID {
		return nil, ErrSubscriptionTaskAssociation
	}
	connection, _, err := cursorAssignedConnection(tx, order, a, t.CursorAdmittedRunnerID == nil)
	if err != nil {
		return nil, err
	}
	if connection.ID != a.ConnectionID || sha256.Sum256(connection.CredentialCiphertext) != a.CredentialVersion {
		return nil, ErrCursorRunConnection
	}
	if t.CursorAdmittedRunnerID == nil {
		factory, err := FindFactory(tx, t.OrganizationID, a.FactoryID)
		if err != nil {
			return nil, err
		}
		if _, err := ResolveFactoryCursorSubscriptionModel(tx, factory, a.OwnerID, a.WorkOrderID.String(), a.Model); err != nil {
			if errors.Is(err, ErrCursorCatalogRefreshRequired) || errors.Is(err, ErrCursorModelChoiceRequired) {
				return nil, ErrCursorRunConnection
			}
			return nil, err
		}
	}
	return connection, nil
}

func (enrollment cursorRunnerEnrollment) workOrder(tx *gorm.DB, organizationID uuid.UUID, execution *CanvasNodeExecution) (*FactoryWorkOrder, error) {
	if enrollment.FactoryID == uuid.Nil || execution.State != CanvasNodeExecutionStateStarted {
		return nil, ErrCursorRunIneligible
	}
	canvas, err := FindCanvasInTransaction(tx, organizationID, execution.WorkflowID)
	if err != nil {
		return nil, err
	}
	if canvas.FactoryID == nil || *canvas.FactoryID != enrollment.FactoryID {
		return nil, ErrCursorRunIneligible
	}
	run, err := FindCanvasRunInTransaction(tx, canvas.ID, execution.RunID)
	if err != nil {
		return nil, err
	}
	if run.State == CanvasRunStateFinished || run.State == CanvasRunStateCancelling || !enrollment.includes(*canvas.FactoryID, run.VersionID) {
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
	order, err := FindSubscriptionWorkOrderForRun(tx, organizationID, enrollment.FactoryID, run.ID)
	if err != nil {
		return nil, err
	}
	// Creator links and taskless automation owners cannot authorize Cursor.
	linked, err := subscriptionExecutionWorkOrdersForRun(tx, organizationID, enrollment.FactoryID, run.ID)
	if err != nil {
		return nil, err
	}
	if len(linked) != 1 || linked[0].ID != order.ID {
		return nil, ErrSubscriptionTaskAssociation
	}
	return order, nil
}

func cursorAssignedConnection(tx *gorm.DB, order *FactoryWorkOrder, expected *CursorRunAuthorization, newAdmission bool) (*CursorConnection, time.Time, error) {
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
	if len(owners) != 1 || (expected != nil && (owners[0].UserID != expected.OwnerID || !owners[0].CreatedAt.Equal(expected.AssignedAt))) {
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

package models

import (
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrCursorSubscriptionOwner = newSubscriptionAdmissionErrorKind("Select an active member with a connected Grok Build account and an available model", ErrSubscriptionOwnerInvalid)
	errCursorAutomationOwner   = newSubscriptionAdmissionErrorKind("Select a default owner with Grok Build connected before you run this automation", ErrSubscriptionOwnerRequired)
)

func (f *Factory) cursorOwnerEligible(tx *gorm.DB, ownerID uuid.UUID) (bool, error) {
	selection, err := SelectableCursorModels(tx, f.OrganizationID, f, ownerID, "")
	if errors.Is(err, ErrCursorMemberIneligible) {
		return false, nil
	}
	return len(selection.Models) > 0, err
}

// Only workspace triggers can use the rotation or the saved default.
// Task triggers must have a persisted execution link.
func cursorWorkspaceTrigger(nodes []Node, entry string) bool {
	return slices.ContainsFunc(nodes, func(node Node) bool {
		if node.Type != NodeTypeTrigger || node.ID != entry {
			return false
		}
		template, _ := node.Metadata[FactoryAppTemplateMetadataKey].(map[string]any)
		if template["id"] != FactoryAppTemplateCustomAutomationID {
			return false
		}
		switch node.ComponentName() {
		case "schedule", "onWebhook", "start":
			return true
		case "github.onPullRequest", "bitbucket.onPullRequest":
			return template["startMode"] == FactoryCustomAutomationPROpenedMode || node.Configuration["workspaceActivity"] == true
		default:
			return false
		}
	})
}

func cursorAutomationOwner(tx *gorm.DB, orgID, factoryID, rootID uuid.UUID, admission bool) (uuid.UUID, time.Time, error) {
	run, err := FindUnscopedCanvasRun(tx, rootID)
	if err != nil {
		return uuid.Nil, time.Time{}, err
	}
	if run.CreatedAt == nil || run.State == CanvasRunStateFinished || run.State == CanvasRunStateCancelling {
		return uuid.Nil, time.Time{}, ErrCursorRunIneligible
	}
	// The assignment must still match at claim. After admission, the original
	// owner can drain through workspace source and default changes.
	query := tx
	if admission {
		query = tx.Clauses(clause.Locking{Strength: "SHARE"}).Session(&gorm.Session{})
	}
	factory, err := FindFactory(query, orgID, factoryID)
	if errors.Is(err, ErrFactoryNotFound) {
		return uuid.Nil, time.Time{}, ErrSubscriptionTaskAssociation
	}
	if err != nil {
		return uuid.Nil, time.Time{}, err
	}
	if admission && factory.SubscriptionProvider() != SubscriptionProviderCursor {
		return uuid.Nil, time.Time{}, ErrSubscriptionTaskAssociation
	}
	owner, err := factory.cursorRotationOwner(tx, run, admission)
	if err != nil || owner != uuid.Nil {
		return owner, *run.CreatedAt, err
	}
	if run.FactoryContext != nil && run.FactoryContext.Data().TemplateID == FactoryAppTemplateCustomAutomationID {
		snapshot := run.FactoryContext.Data()
		if snapshot.FactoryID != factoryID.String() {
			return uuid.Nil, time.Time{}, ErrSubscriptionTaskAssociation
		}
		owner, err := uuid.Parse(snapshot.CursorOwnerID)
		if err != nil || owner == uuid.Nil || (admission && snapshot.CursorOwnerID != factory.OnboardingConfigValue().CodexDefaultOwnerID) {
			return uuid.Nil, time.Time{}, errCursorAutomationOwner
		}
		return owner, *run.CreatedAt, nil
	}

	owner, err = findSubscriptionIntakeOwnerForRun(tx, orgID, factoryID, rootID, SubscriptionProviderCursor)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, time.Time{}, ErrSubscriptionTaskAssociation
	}
	if errors.Is(err, ErrSubscriptionOwnerRequired) {
		return uuid.Nil, time.Time{}, errCursorAutomationOwner
	}
	if err != nil {
		return uuid.Nil, time.Time{}, err
	}
	if admission {
		if err := checkCursorIntakeOwner(tx, orgID, run, owner); err != nil {
			return uuid.Nil, time.Time{}, err
		}
	}
	return owner, *run.CreatedAt, nil
}

// A queued run must still have permission to use the selected account. A
// renewal keeps its original account and must never consume another turn.
func (f *Factory) cursorRotationOwner(tx *gorm.DB, run *CanvasRun, admission bool) (uuid.UUID, error) {
	rotating := f.UsesSubscriptionRoundRobin()
	// An assignment from another provider cannot authorize a Cursor run.
	if admission && rotating {
		if err := f.validateCursorRotationRun(tx, run); err != nil {
			return uuid.Nil, err
		}
	}
	assignment, err := FindFactoryRunAssignment(tx, run.ID, AssignmentPurposeCodexSubscription)
	var owner uuid.UUID
	switch {
	case err == nil:
		if assignment.FactoryID != f.ID {
			return uuid.Nil, ErrSubscriptionTaskAssociation
		}
		owner = assignment.OwnerUserID
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return uuid.Nil, err
	case !admission || !rotating:
		return uuid.Nil, nil
	default:
		owner, err = pinSubscriptionRunOwner(tx, f, run.ID, uuid.Nil)
		if err != nil {
			return uuid.Nil, err
		}
	}
	// Pinning can recover an earlier lease when rotation starts while a
	// run is queued. Check that owner against the current pool too.
	if admission && (!rotating || !slices.Contains(f.OnboardingConfigValue().CodexAssignmentMemberIDs, owner.String())) {
		return uuid.Nil, ErrCursorSubscriptionOwner
	}
	return owner, nil
}

func (f *Factory) validateCursorRotationRun(tx *gorm.DB, run *CanvasRun) error {
	if run.FactoryContext != nil && run.FactoryContext.Data().TemplateID == FactoryAppTemplateCustomAutomationID {
		snapshot := run.FactoryContext.Data()
		// Only a verified workspace trigger captures the Cursor owner.
		if snapshot.FactoryID != f.ID.String() || snapshot.CursorOwnerID == "" {
			return ErrSubscriptionTaskAssociation
		}
		return nil
	}
	_, _, err := subscriptionIntakeNodes(tx, f.OrganizationID, f.ID, run, SubscriptionProviderCursor)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrSubscriptionTaskAssociation
	}
	return err
}

func checkCursorIntakeOwner(tx *gorm.DB, orgID uuid.UUID, run *CanvasRun, owner uuid.UUID) error {
	canvas, err := FindCanvasInTransaction(tx.Clauses(clause.Locking{Strength: "SHARE"}), orgID, run.WorkflowID)
	if err != nil {
		return err
	}
	if canvas.LiveVersionID == nil {
		return errCursorAutomationOwner
	}
	if *canvas.LiveVersionID == run.VersionID {
		return nil
	}
	live, err := FindLiveCanvasVersionByCanvasInTransaction(tx, canvas)
	if err != nil {
		return err
	}
	current, err := subscriptionIntakeDefaultOwner(live.Nodes)
	if err != nil || current != owner {
		return errCursorAutomationOwner
	}
	return nil
}

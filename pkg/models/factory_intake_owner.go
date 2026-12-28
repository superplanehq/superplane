package models

import (
	"errors"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// FindSubscriptionIntakeOwnerForRun reads ownership from the run's persisted
// version. Event input and agent-supplied owner IDs cannot authorize intake.
// An unrelated automation returns gorm.ErrRecordNotFound.
func FindSubscriptionIntakeOwnerForRun(tx *gorm.DB, organizationID, factoryID, runID uuid.UUID) (uuid.UUID, error) {
	return findSubscriptionIntakeOwnerForRun(tx, organizationID, factoryID, runID, "")
}

func findSubscriptionIntakeOwnerForRun(tx *gorm.DB, organizationID, factoryID, runID uuid.UUID, provider SubscriptionProvider) (uuid.UUID, error) {
	run, err := FindUnscopedCanvasRun(tx, runID)
	if err != nil {
		return uuid.Nil, err
	}
	nodes, provider, err := subscriptionIntakeNodes(tx, organizationID, factoryID, run, provider)
	if err != nil {
		return uuid.Nil, err
	}
	ownerID, err := subscriptionIntakeDefaultOwner(nodes)
	if err != nil {
		return uuid.Nil, err
	}
	// Cursor admission locks the account before the member. Do not take a
	// shared member lock here and then try to upgrade it during admission.
	if provider == SubscriptionProviderCursor {
		if err := CheckCursorMemberForRead(tx, organizationID, ownerID); err != nil {
			if errors.Is(err, ErrCursorMemberIneligible) {
				return uuid.Nil, ErrCursorSubscriptionOwner
			}
			return uuid.Nil, err
		}
		return ownerID, nil
	}
	if _, err := ActiveCodexMember(tx, organizationID, ownerID); err != nil {
		if errors.Is(err, ErrCodexConnectionNotEligible) {
			return uuid.Nil, ErrSubscriptionOwnerInvalid
		}
		return uuid.Nil, err
	}
	return ownerID, nil
}

// Verify the intake independently of its default owner. A rotating intake
// can have no default, or a saved default outside the rotation.
func subscriptionIntakeNodes(tx *gorm.DB, organizationID, factoryID uuid.UUID, run *CanvasRun, provider SubscriptionProvider) ([]Node, SubscriptionProvider, error) {
	canvas, err := FindCanvasInTransaction(tx, organizationID, run.WorkflowID)
	if err != nil {
		return nil, "", err
	}
	if canvas.FactoryID == nil || *canvas.FactoryID != factoryID {
		return nil, "", ErrSubscriptionTaskAssociation
	}
	version, err := FindCanvasVersionInTransaction(tx, canvas.ID, run.VersionID)
	if err != nil {
		return nil, "", err
	}
	intake, err := FindFactoryIntakeByCanvasID(tx, canvas.ID)
	if err != nil && !errors.Is(err, ErrFactoryIntakeNotFound) {
		return nil, "", err
	}
	if intake != nil {
		if intake.OrganizationID != organizationID || intake.FactoryID != factoryID || !ValidFactoryIntakeSource(intake.Source) {
			return nil, "", ErrSubscriptionTaskAssociation
		}
	} else {
		if FactoryAppTemplateID(version.Nodes) != "scheduled-intake" {
			return nil, "", gorm.ErrRecordNotFound
		}
		if canvas.ColumnKey == nil || *canvas.ColumnKey != CanvasColumnKeyBacklog || run.NodeID != "schedule" {
			return nil, "", ErrSubscriptionTaskAssociation
		}
		// A source switch publishes a new live version. Queued executions still use
		// their saved agent, even when the new version uses a different provider.
		if provider == "" && canvas.LiveVersionID != nil && *canvas.LiveVersionID == run.VersionID {
			factory, err := FindFactory(tx, organizationID, factoryID)
			if err != nil {
				return nil, "", err
			}
			provider = factory.SubscriptionProvider()
		}
		var schedules, agents, markers int
		for _, node := range version.Nodes {
			if metadata, ok := node.Metadata[FactoryAppTemplateMetadataKey].(map[string]any); ok {
				markers++
				if node.ID != "schedule" || metadata["id"] != "scheduled-intake" {
					return nil, "", ErrSubscriptionTaskAssociation
				}
			}
			if node.ID == "schedule" && node.ComponentName() == "schedule" {
				schedules++
			}
			if node.ID == "scheduled-agent" {
				nodeProvider := SubscriptionProviderForRunner(node.ComponentName())
				if nodeProvider != "" && (provider == "" || nodeProvider == provider) {
					agents++
				}
			}
		}
		if schedules != 1 || agents != 1 || markers != 1 {
			return nil, "", ErrSubscriptionTaskAssociation
		}
	}
	return version.Nodes, provider, nil
}

// RunUsesSupersededVersion reports whether a newer live version replaced the
// version that the run started on. A model source switch publishes such a
// version, so a run that started before the switch reports true.
func RunUsesSupersededVersion(tx *gorm.DB, runID uuid.UUID) (bool, error) {
	run, err := FindUnscopedCanvasRun(tx, runID)
	if err != nil {
		return false, err
	}
	var canvas Canvas
	if err := tx.Select("live_version_id").Where("id = ?", run.WorkflowID).First(&canvas).Error; err != nil {
		return false, err
	}
	return canvas.LiveVersionID != nil && *canvas.LiveVersionID != run.VersionID, nil
}

// CreateIntakeWorkOrder preserves a configured active owner after their Codex
// disconnects. Interactive creation continues to require a connected owner.
func (f *Factory) CreateIntakeWorkOrder(tx *gorm.DB, title, description string, sourceRunID uuid.UUID, origin *WorkOrderOrigin) (*FactoryWorkOrder, error) {
	var order *FactoryWorkOrder
	err := tx.Transaction(func(tx *gorm.DB) error {
		ownerID, err := f.SubscriptionAssigneeForCreatedTask(tx, sourceRunID, true)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			ownerID, err = FindSubscriptionIntakeOwnerForRun(tx, f.OrganizationID, f.ID, sourceRunID)
		}
		if err != nil {
			return err
		}
		order, err = f.insertWorkOrder(tx, title, description, nil, []uuid.UUID{ownerID}, &sourceRunID, origin, nil)
		return err
	})
	return order, err
}

// ValidateSubscriptionIntakeOwners protects settings saved through the canvas
// editor as well as intake APIs. Existing active defaults can reconnect later.
func ValidateSubscriptionIntakeOwners(tx *gorm.DB, canvas *Canvas, draft, live *CanvasVersion) error {
	if canvas.FactoryID == nil || draft == nil {
		return nil
	}
	f, err := FindFactory(tx, canvas.OrganizationID, *canvas.FactoryID)
	if err != nil || !f.OnboardingConfigValue().CodexSubscription {
		return err
	}
	if f.UsesSubscriptionRoundRobin() {
		return nil
	}
	intake, err := FindFactoryIntakeByCanvasID(tx, canvas.ID)
	if err != nil && !errors.Is(err, ErrFactoryIntakeNotFound) {
		return err
	}
	scheduled := FactoryAppTemplateID(draft.Nodes) == "scheduled-intake" || (live != nil && FactoryAppTemplateID(live.Nodes) == "scheduled-intake")
	if intake == nil && !scheduled {
		return nil
	}
	ownerID, err := subscriptionIntakeDefaultOwner(draft.Nodes)
	if err != nil {
		return err
	}
	if _, err := ActiveCodexMember(tx, canvas.OrganizationID, ownerID); err != nil {
		if errors.Is(err, ErrCodexConnectionNotEligible) {
			return ErrSubscriptionOwnerInvalid
		}
		return err
	}
	if live != nil {
		previous, err := subscriptionIntakeDefaultOwner(live.Nodes)
		if err == nil && previous == ownerID {
			return nil
		}
	}
	eligible, err := SubscriptionOwnerEligibleFor(tx, f.SubscriptionProvider(), canvas.OrganizationID, *canvas.FactoryID, ownerID)
	if err != nil {
		return err
	}
	if !eligible {
		return SubscriptionOwnerInvalidFor(f.SubscriptionProvider())
	}
	return nil
}

func subscriptionIntakeDefaultOwner(nodes []Node) (uuid.UUID, error) {
	var ownerID uuid.UUID
	var creators int
	for _, node := range nodes {
		if node.ComponentName() != "createWorkOrder" {
			continue
		}
		creators++
		value, _ := node.Configuration["defaultOwnerId"].(string)
		id, err := uuid.Parse(strings.TrimSpace(value))
		if err != nil || id == uuid.Nil {
			return uuid.Nil, ErrSubscriptionOwnerRequired
		}
		ownerID = id
	}
	if creators != 1 {
		return uuid.Nil, ErrSubscriptionTaskAssociation
	}
	return ownerID, nil
}

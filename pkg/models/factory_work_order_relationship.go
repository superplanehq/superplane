package models

import (
	"errors"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	WorkOrderRelationParent    = "parent"
	WorkOrderRelationChild     = "child"
	WorkOrderRelationBlockedBy = "blocked_by"
	WorkOrderRelationBlocking  = "blocking"
)

var ErrInvalidWorkOrderRelationship = errors.New("invalid task relationship")

type WorkOrderRelationshipRef struct {
	ID     uuid.UUID
	Number int64
	Title  string
	State  string
	Result string
}

type WorkOrderRelationships struct {
	Parent    *WorkOrderRelationshipRef
	Children  []WorkOrderRelationshipRef
	BlockedBy []WorkOrderRelationshipRef
	Blocking  []WorkOrderRelationshipRef
}

// All writes lock the workspace before checking reachability. Otherwise concurrent
// requests could both pass the cycle check and together create a cycle.
func (f *Factory) UpdateWorkOrderRelationship(db *gorm.DB, orderID, relatedID uuid.UUID, relation string, remove bool) error {
	source, target, kind := orderID, relatedID, relation
	switch relation {
	case WorkOrderRelationChild:
		source, target, kind = relatedID, orderID, WorkOrderRelationParent
	case WorkOrderRelationBlocking:
		source, target, kind = relatedID, orderID, WorkOrderRelationBlockedBy
	case WorkOrderRelationBlockedBy, WorkOrderRelationParent:
	default:
		return fmt.Errorf("%w: choose parent, child, blocked_by, or blocking", ErrInvalidWorkOrderRelationship)
	}
	if source == target {
		return fmt.Errorf("%w: choose a different task", ErrInvalidWorkOrderRelationship)
	}
	return db.Transaction(func(tx *gorm.DB) error {
		// Lock a local value: callers can share their Factory across requests.
		var workspace Factory
		if err := tx.Select("id").Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).
			Where("id = ? AND organization_id = ?", f.ID, f.OrganizationID).First(&workspace).Error; err != nil {
			return err
		}
		var orders []FactoryWorkOrder
		if err := tx.Select("id", "state", "result").Where("factory_id = ? AND organization_id = ? AND id IN ?", f.ID, f.OrganizationID, []uuid.UUID{source, target}).
			Find(&orders).Error; err != nil {
			return err
		}
		if len(orders) != 2 {
			return ErrFactoryWorkOrderNotFound
		}
		if remove {
			return tx.Exec("DELETE FROM factory_work_order_relationships WHERE source_id = ? AND kind = ? AND target_id = ?", source, kind, target).Error
		}
		if orders[0].IsArchived() || orders[1].IsArchived() {
			return fmt.Errorf("%w: choose an active or completed task", ErrInvalidWorkOrderRelationship)
		}
		if kind == WorkOrderRelationParent {
			var existing []uuid.UUID
			if err := tx.Table("factory_work_order_relationships").Where("source_id = ? AND kind = ?", source, kind).Pluck("target_id", &existing).Error; err != nil {
				return err
			}
			if len(existing) > 0 && existing[0] != target {
				return fmt.Errorf("%w: remove the current parent before adding another", ErrInvalidWorkOrderRelationship)
			}
		}
		var cyclic bool
		if err := tx.Raw(`WITH RECURSIVE reachable(id) AS (
			SELECT ?::uuid
			UNION
			SELECT r.target_id FROM factory_work_order_relationships r
			JOIN reachable ON reachable.id = r.source_id WHERE r.kind = ?
		) SELECT EXISTS(SELECT 1 FROM reachable WHERE id = ?)`, target, kind, source).Scan(&cyclic).Error; err != nil {
			return err
		}
		if cyclic {
			return fmt.Errorf("%w: this link would create a cycle", ErrInvalidWorkOrderRelationship)
		}
		return tx.Exec(`INSERT INTO factory_work_order_relationships (source_id, kind, target_id)
			VALUES (?, ?, ?) ON CONFLICT (source_id,kind,target_id) DO NOTHING`, source, kind, target).Error
	})
}

func (f *Factory) WorkOrderRelationships(tx *gorm.DB, id uuid.UUID) (*WorkOrderRelationships, error) {
	byID, err := f.ListWorkOrderRelationships(tx, []uuid.UUID{id})
	if err != nil {
		return nil, err
	}
	return byID[id], nil
}

func (f *Factory) ListWorkOrderRelationships(tx *gorm.DB, ids []uuid.UUID) (map[uuid.UUID]*WorkOrderRelationships, error) {
	byID := make(map[uuid.UUID]*WorkOrderRelationships, len(ids))
	for _, id := range ids {
		byID[id] = &WorkOrderRelationships{}
	}
	if len(ids) == 0 {
		return byID, nil
	}
	var rows []struct {
		OrderID                  uuid.UUID
		Kind                     string
		WorkOrderRelationshipRef `gorm:"embedded"`
	}
	err := tx.Raw(`WITH links AS (
		SELECT source_id AS order_id, target_id AS related_id, kind FROM factory_work_order_relationships WHERE source_id IN ?
		UNION ALL
		SELECT target_id, source_id, CASE kind WHEN 'parent' THEN 'child' ELSE 'blocking' END FROM factory_work_order_relationships WHERE target_id IN ?
	)
	SELECT links.order_id, links.kind, w.id, w.number, w.title, w.state, w.result
	FROM links JOIN factory_work_orders w ON w.id = links.related_id
	WHERE w.factory_id = ? AND w.organization_id = ?
	ORDER BY w.number`, ids, ids, f.ID, f.OrganizationID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for i := range rows {
		row := &rows[i]
		// Both archive representations are unavailable through the task detail route.
		if isArchivedWorkOrder(row.State, row.Result) {
			row.Result = FactoryWorkOrderResultArchived
		}
		group := byID[row.OrderID]
		switch row.Kind {
		case WorkOrderRelationParent:
			group.Parent = &row.WorkOrderRelationshipRef
		case WorkOrderRelationChild:
			group.Children = append(group.Children, row.WorkOrderRelationshipRef)
		case WorkOrderRelationBlockedBy:
			group.BlockedBy = append(group.BlockedBy, row.WorkOrderRelationshipRef)
		case WorkOrderRelationBlocking:
			group.Blocking = append(group.Blocking, row.WorkOrderRelationshipRef)
		}
	}
	return byID, nil
}

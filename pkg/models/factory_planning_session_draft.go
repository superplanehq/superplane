package models

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

type FactoryPlanningSessionWorkOrder struct {
	SessionID   uuid.UUID `gorm:"primaryKey"`
	WorkOrderID uuid.UUID `gorm:"primaryKey"`
	CreatedAt   time.Time
}

func (FactoryPlanningSessionWorkOrder) TableName() string {
	return "factory_planning_session_work_orders"
}

func (s *FactoryPlanningSession) applyRefineNote(tx *gorm.DB, text string) (bool, error) {
	// "Refine KEY:" is an ordinary chat message. It does not replace the draft.
	return false, nil
}

func (s *FactoryPlanningSession) attachRefineDraft(tx *gorm.DB, order *FactoryWorkOrder) error {
	if err := s.attachCreatedWorkOrder(tx, order.ID); err != nil {
		return err
	}
	s.setDraft(PlanningSessionDraft{
		Title:       order.Title,
		Description: order.Description,
		WorkOrderID: order.ID.String(),
	})
	return s.saveDraft(tx)
}

func (s *FactoryPlanningSession) attachCreatedWorkOrder(tx *gorm.DB, orderID uuid.UUID) error {
	link := FactoryPlanningSessionWorkOrder{
		SessionID:   s.ID,
		WorkOrderID: orderID,
	}
	return tx.Where(link).Attrs(FactoryPlanningSessionWorkOrder{CreatedAt: time.Now()}).FirstOrCreate(&link).Error
}

func (s *FactoryPlanningSession) CreatedOrders(tx *gorm.DB) ([]FactoryWorkOrder, error) {
	var links []FactoryPlanningSessionWorkOrder
	if err := tx.Where("session_id = ?", s.ID).Order("created_at ASC").Find(&links).Error; err != nil {
		return nil, err
	}
	if len(links) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, 0, len(links))
	for _, link := range links {
		ids = append(ids, link.WorkOrderID)
	}
	var orders []FactoryWorkOrder
	if err := tx.Where("factory_id = ? AND id IN ?", s.FactoryID, ids).Find(&orders).Error; err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]FactoryWorkOrder, len(orders))
	for _, order := range orders {
		byID[order.ID] = order
	}
	ordered := make([]FactoryWorkOrder, 0, len(ids))
	for _, id := range ids {
		if order, ok := byID[id]; ok {
			ordered = append(ordered, order)
		}
	}
	return ordered, nil
}

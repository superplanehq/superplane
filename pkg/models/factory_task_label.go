package models

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/models/factory"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrTaskLabelsDisabled = errors.New("task labels are disabled")
var ErrInvalidTaskLabel = errors.New("invalid task label")
var ErrTaskLabelMembersChanged = errors.New("task label assignments changed during deletion")

const maxTaskLabels = 20

type FactoryTaskLabel struct {
	ID             uuid.UUID `json:"id"`
	FactoryID      uuid.UUID `json:"-"`
	Name           string    `json:"name"`
	NormalizedName string    `json:"-"`
}

type factoryWorkOrderLabel struct {
	FactoryID   uuid.UUID
	WorkOrderID uuid.UUID
	LabelID     uuid.UUID
}

type TaskLabelActor struct {
	UserID   uuid.UUID
	RunID    uuid.UUID
	CanvasID uuid.UUID
	Initial  bool
}

type TaskLabelChange struct {
	Added   []FactoryTaskLabel
	Removed []FactoryTaskLabel
}

func (c TaskLabelChange) Changed() bool { return len(c.Added)+len(c.Removed) > 0 }

// TaskLabelDisplayName returns the label name as it appears in the workspace.
func TaskLabelDisplayName(name string) string {
	return norm.NFC.String(strings.Join(strings.Fields(name), " "))
}

func orderedTaskLabels(tx *gorm.DB) *gorm.DB {
	return tx.Order("normalized_name")
}

func taskLabelKey(name string) string {
	return norm.NFC.String(cases.Fold().String(TaskLabelDisplayName(name)))
}

func taskLabelNames(names []string) (map[string]string, error) {
	result := make(map[string]string)
	for _, raw := range names {
		if strings.IndexFunc(raw, unicode.IsControl) >= 0 || !utf8.ValidString(raw) {
			return nil, fmt.Errorf("%w: use text without control characters", ErrInvalidTaskLabel)
		}
		display := TaskLabelDisplayName(raw)
		if display == "" || utf8.RuneCountInString(display) > 64 {
			return nil, fmt.Errorf("%w: use 1 to 64 characters", ErrInvalidTaskLabel)
		}
		key := taskLabelKey(display)
		if _, exists := result[key]; !exists {
			result[key] = display
		}
	}
	return result, nil
}

func requireTaskLabels(tx *gorm.DB, orgID uuid.UUID) error {
	enabled, err := OrganizationHasExperimentalFeatures(tx, orgID, features.FeatureFactoryTaskLabels)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrTaskLabelsDisabled
	}
	return nil
}

func loadWorkOrderPageLabels(tx *gorm.DB, orders []FactoryWorkOrder) error {
	page := make([]*FactoryWorkOrder, len(orders))
	for i := range orders {
		page[i] = &orders[i]
	}
	return loadTaskLabels(tx, page...)
}

// All orders on a page belong to one organization. A nil slice means labels
// are unavailable. An enabled workspace returns an empty slice for an unlabeled task.
func loadTaskLabels(tx *gorm.DB, orders ...*FactoryWorkOrder) error {
	if len(orders) == 0 {
		return nil
	}
	// Keep the transaction without inheriting clauses from the task query.
	tx = tx.Session(&gorm.Session{NewDB: true})
	err := requireTaskLabels(tx, orders[0].OrganizationID)
	if errors.Is(err, ErrTaskLabelsDisabled) {
		for _, o := range orders {
			o.Labels = nil
			o.LabelsRevision = 0
		}
		return nil
	}
	if err != nil {
		return err
	}
	return loadTaskLabelMemberships(tx, orders...)
}

func loadTaskLabelMemberships(tx *gorm.DB, orders ...*FactoryWorkOrder) error {
	byID := make(map[uuid.UUID]*FactoryWorkOrder)
	for _, o := range orders {
		o.Labels = []FactoryTaskLabel{}
		if o.LabelsRevision > 0 {
			byID[o.ID] = o
		}
	}
	if len(byID) == 0 {
		return nil
	}
	// Read membership and revision in one snapshot, including a concurrent
	// removal of the last label after the task was fetched.
	var rows []struct {
		FactoryTaskLabel `gorm:"embedded"`
		WorkOrderID      uuid.UUID
		LabelsRevision   int64
	}
	err := tx.Table("factory_work_orders AS task").
		Select("task.id AS work_order_id, task.labels_revision, label.*").
		Joins("LEFT JOIN factory_work_order_labels AS link ON link.work_order_id = task.id").
		Joins("LEFT JOIN factory_task_labels AS label ON label.id = link.label_id").
		Where("task.id IN ?", slices.Collect(maps.Keys(byID))).
		Order("label.normalized_name").Scan(&rows).Error
	if err != nil {
		return err
	}
	for _, row := range rows {
		o := byID[row.WorkOrderID]
		o.LabelsRevision = row.LabelsRevision
		if row.ID != uuid.Nil {
			o.Labels = append(o.Labels, row.FactoryTaskLabel)
		}
	}
	return nil
}

func (f *Factory) ListTaskLabels(tx *gorm.DB, search string, limit, offset int) ([]FactoryTaskLabel, int64, error) {
	if err := requireTaskLabels(tx, f.OrganizationID); err != nil {
		return nil, 0, err
	}
	query := tx.Model(&FactoryTaskLabel{}).Where("factory_id = ?", f.ID)
	if key := taskLabelKey(search); key != "" {
		query = query.Where("strpos(normalized_name, ?) > 0", key)
	}
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return nil, 0, err
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	labels := []FactoryTaskLabel{}
	err := orderedTaskLabels(query).Offset(offset).Limit(limit).Find(&labels).Error
	return labels, count, err
}

func (f *Factory) ListTaskLabelsByID(tx *gorm.DB, labelID uuid.UUID) ([]FactoryTaskLabel, error) {
	if err := requireTaskLabels(tx, f.OrganizationID); err != nil {
		return nil, err
	}
	var labels []FactoryTaskLabel
	err := tx.Where("factory_id = ? AND id = ?", f.ID, labelID).Find(&labels).Error
	return labels, err
}

// DeleteTaskLabel removes a workspace label and records its removal on every
// affected task. The foreign key cascades the deletion to the assignments.
func (f *Factory) DeleteTaskLabel(db *gorm.DB, labelID uuid.UUID, actor TaskLabelActor) error {
	// Bound retries if a busy workspace keeps changing this label.
	for range 5 {
		err := db.Transaction(func(tx *gorm.DB) error {
			return f.deleteTaskLabel(tx, labelID, actor)
		})
		if !errors.Is(err, ErrTaskLabelMembersChanged) {
			return err
		}
	}
	return ErrTaskLabelMembersChanged
}

func (f *Factory) deleteTaskLabel(tx *gorm.DB, labelID uuid.UUID, actor TaskLabelActor) error {
	if err := requireTaskLabels(tx, f.OrganizationID); err != nil {
		return err
	}
	// Match UpdateLabels' task-before-catalog lock order. Two deletions with
	// overlapping tasks must also lock those tasks in the same order.
	members := tx.Model(&factoryWorkOrderLabel{}).Select("work_order_id").
		Where("factory_id = ? AND label_id = ?", f.ID, labelID)
	lock := clause.Locking{Strength: "UPDATE"}
	var orders []factory.WorkOrderRef
	if err := tx.Model(&FactoryWorkOrder{}).Select("id", "title").Where("factory_id = ? AND id IN (?)", f.ID, members).
		Order("id").Clauses(lock).Find(&orders).Error; err != nil {
		return err
	}
	var label FactoryTaskLabel
	if err := tx.Clauses(lock).Where("factory_id = ? AND id = ?", f.ID, labelID).Take(&label).Error; err != nil {
		return err
	}

	// An edit might have committed while we waited. Restart with a fresh set
	// of locks instead of acquiring more task locks while holding the label.
	var current []uuid.UUID
	if err := members.Session(&gorm.Session{}).Order("work_order_id").Pluck("work_order_id", &current).Error; err != nil {
		return err
	}
	if !slices.EqualFunc(orders, current, func(order factory.WorkOrderRef, id uuid.UUID) bool { return order.ID == id }) {
		return ErrTaskLabelMembersChanged
	}
	if len(orders) > 0 {
		// LabelsRevision is read-only on the model. Only label mutations may advance it.
		result := tx.Table(FactoryWorkOrder{}.TableName()).Where("factory_id = ? AND id IN (?)", f.ID, members).
			UpdateColumn("labels_revision", gorm.Expr("labels_revision + 1"))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != int64(len(orders)) {
			return ErrTaskLabelMembersChanged
		}
		change := TaskLabelChange{Removed: []FactoryTaskLabel{label}}
		events := make([]*FactoryWorkOrderEvent, 0, len(orders))
		for i := range orders {
			payload := change.payload(&orders[i], actor)
			event, err := newWorkOrderEvent(orders[i].ID, factory.EventTypeOrderLabelsUpdated, payload)
			if err != nil {
				return err
			}
			events = append(events, event)
		}
		if err := tx.CreateInBatches(events, 500).Error; err != nil {
			return err
		}
	}
	return tx.Where("factory_id = ?", f.ID).Delete(&label).Error
}

func (f *Factory) applyWorkOrderLabelFilter(tx, query *gorm.DB, filters ListFactoryWorkOrdersFilters) *gorm.DB {
	if len(filters.LabelNames)+len(filters.LabelIDs) == 0 {
		return query
	}
	if err := requireTaskLabels(tx, f.OrganizationID); err != nil {
		query.AddError(err)
		return query
	}
	matches := query.Session(&gorm.Session{NewDB: true}).Table("factory_work_order_labels AS link").
		Select("1").Where("link.work_order_id = factory_work_orders.id AND link.factory_id = factory_work_orders.factory_id")
	if len(filters.LabelNames) == 0 {
		return query.Where("EXISTS (?)", matches.Where("link.label_id IN ?", filters.LabelIDs))
	}
	keys := make([]string, len(filters.LabelNames))
	for i, name := range filters.LabelNames {
		keys[i] = taskLabelKey(name)
	}
	matches = matches.Joins("JOIN factory_task_labels AS label ON label.id = link.label_id").
		Where("(label.normalized_name IN ? OR link.label_id IN ?)", keys, filters.LabelIDs)
	return query.Where("EXISTS (?)", matches)
}

// UpdateLabels applies a delta to the latest membership under the task lock.
// Only update the label revision. Changing updated_at would move a completed task.
func (o *FactoryWorkOrder) UpdateLabels(db *gorm.DB, add, remove []string, actor TaskLabelActor) (TaskLabelChange, error) {
	change := TaskLabelChange{Added: []FactoryTaskLabel{}, Removed: []FactoryTaskLabel{}}
	if len(add)+len(remove) == 0 {
		return change, fmt.Errorf("%w: specify labels to add or remove", ErrInvalidTaskLabel)
	}
	additions, err := taskLabelNames(add)
	if err != nil {
		return change, err
	}
	removals, err := taskLabelNames(remove)
	if err != nil {
		return change, err
	}
	for key := range removals {
		if _, both := additions[key]; both {
			return change, fmt.Errorf("%w: cannot add and remove the same label", ErrInvalidTaskLabel)
		}
	}
	var locked FactoryWorkOrder
	err = db.Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND factory_id = ?", o.ID, o.FactoryID).First(&locked).Error
		if err != nil {
			return err
		}
		if locked.IsArchived() {
			return ErrFactoryWorkOrderNotFound
		}
		if err := requireTaskLabels(tx, locked.OrganizationID); err != nil {
			return err
		}
		if err := loadTaskLabelMemberships(tx, &locked); err != nil {
			return err
		}
		for _, label := range locked.Labels {
			delete(additions, label.NormalizedName)
			if _, remove := removals[label.NormalizedName]; remove {
				change.Removed = append(change.Removed, label)
			}
		}
		if len(locked.Labels)+len(additions)-len(change.Removed) > maxTaskLabels {
			return fmt.Errorf("%w: a task can have up to %d labels", ErrInvalidTaskLabel, maxTaskLabels)
		}
		if len(additions) > 0 {
			change.Added, err = locked.addTaskLabels(tx, additions)
			if err != nil {
				return err
			}
		}
		if !change.Changed() {
			return nil
		}
		if len(change.Removed) > 0 {
			ids := make([]uuid.UUID, len(change.Removed))
			for i, label := range change.Removed {
				ids[i] = label.ID
			}
			if err := tx.Where("work_order_id = ? AND label_id IN ?", o.ID, ids).Delete(&factoryWorkOrderLabel{}).Error; err != nil {
				return err
			}
		}
		locked.LabelsRevision++
		if err := tx.Table(o.TableName()).Where("id = ?", o.ID).UpdateColumn("labels_revision", locked.LabelsRevision).Error; err != nil {
			return err
		}
		if err := locked.recordEvent(tx, factory.EventTypeOrderLabelsUpdated, change.payload(locked.Ref(), actor)); err != nil {
			return err
		}
		return loadTaskLabelMemberships(tx, &locked)
	})
	if err != nil {
		return TaskLabelChange{}, err
	}
	locked.CreatedBy = o.CreatedBy
	locked.Assignees = o.Assignees
	*o = locked
	return change, nil
}

func (o *FactoryWorkOrder) addTaskLabels(tx *gorm.DB, names map[string]string) ([]FactoryTaskLabel, error) {
	// Acquire shared catalog names in the same order for concurrent task edits.
	keys := slices.Sorted(maps.Keys(names))
	labels := make([]FactoryTaskLabel, 0, len(keys))
	for _, key := range keys {
		labels = append(labels, FactoryTaskLabel{ID: uuid.New(), FactoryID: o.FactoryID, Name: names[key], NormalizedName: key})
	}
	// Keep the original display name and hold each catalog row until the links
	// are saved. A separate lookup after DO NOTHING can miss a concurrent deletion.
	conflict := clause.OnConflict{
		Columns:   []clause.Column{{Name: "factory_id"}, {Name: "normalized_name"}},
		DoUpdates: clause.Assignments(map[string]any{"name": gorm.Expr("factory_task_labels.name")}),
	}
	if err := tx.Clauses(conflict, clause.Returning{}).Create(&labels).Error; err != nil {
		return nil, err
	}
	links := make([]factoryWorkOrderLabel, 0, len(labels))
	for _, label := range labels {
		links = append(links, factoryWorkOrderLabel{FactoryID: o.FactoryID, WorkOrderID: o.ID, LabelID: label.ID})
	}
	return labels, tx.Create(&links).Error
}

func (c TaskLabelChange) payload(order *factory.WorkOrderRef, actor TaskLabelActor) factory.WorkOrderLabelsUpdated {
	data := factory.WorkOrderLabelsUpdated{Order: order, Initial: actor.Initial}
	if actor.UserID != uuid.Nil {
		data.User = &factory.UserRef{ID: actor.UserID}
	}
	if actor.RunID != uuid.Nil {
		data.Run = &factory.RunRef{ID: actor.RunID}
	}
	if actor.CanvasID != uuid.Nil {
		data.App = &factory.AppRef{ID: actor.CanvasID}
	}
	for _, label := range c.Added {
		data.Added = append(data.Added, factory.TaskLabelRef{ID: label.ID, Name: label.Name})
	}
	for _, label := range c.Removed {
		data.Removed = append(data.Removed, factory.TaskLabelRef{ID: label.ID, Name: label.Name})
	}
	return data
}

// AddLabelsToPayload exposes only public label fields when the organization enables labels.
func (o *FactoryWorkOrder) AddLabelsToPayload(payload map[string]any) {
	if o.Labels == nil {
		return
	}
	result := make([]any, 0, len(o.Labels))
	for _, label := range o.Labels {
		result = append(result, map[string]any{"id": label.ID.String(), "name": label.Name})
	}
	payload["labels"] = result
}

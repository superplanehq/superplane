package models

import (
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// AssignConfigurationIDs persists missing IDs for this line during YAML export.
// The caller holds the workspace lock and commits the complete export atomically.
func (l *FactoryLine) AssignConfigurationIDs(tx *gorm.DB) error {
	stages, err := l.executionStages(tx)
	if err != nil {
		return err
	}
	if err := l.retainConfigurationStageIDs(tx, stages); err != nil {
		return err
	}
	var ids []string
	if err := tx.Raw(`SELECT stage->>'configuration_id'
		FROM factory_lines line, jsonb_array_elements(line.stages) stage
		WHERE line.factory_id = ? AND stage->>'configuration_id' IS NOT NULL`, l.FactoryID).Scan(&ids).Error; err != nil {
		return err
	}
	taken := make(map[string]bool, len(ids)+len(stages))
	for _, id := range ids {
		taken[id] = true
	}
	for _, stage := range stages {
		taken[stage.ConfigurationID] = true
	}
	changed := len(l.Stages) == 0
	for i := range stages {
		if stages[i].ConfigurationID == "" {
			stages[i].ConfigurationID = availableConfigurationID(stages[i].Name, taken)
			taken[stages[i].ConfigurationID] = true
			changed = true
		}
	}
	if !changed {
		return nil
	}
	l.Stages = datatypes.JSONSlice[FactoryLineStage](stages)
	return tx.Model(l).UpdateColumn("stages", l.Stages).Error
}

// AssignConfigurationAutomationIDs adopts existing automations without publishing new revisions.
// Assignment reads current workspace state after taking the workspace lock.
func (f *Factory) AssignConfigurationAutomationIDs(tx *gorm.DB) error {
	return tx.Transaction(func(tx *gorm.DB) error {
		if err := f.LockForUpdate(tx); err != nil {
			return err
		}
		canvases, err := f.ListCanvases(tx)
		if err != nil {
			return err
		}
		if err := removeDeletedFactoryConfigurationAutomations(tx, f.ID); err != nil {
			return err
		}
		owners, err := ListFactoryConfigurationAutomations(tx, f.OrganizationID, f.ID)
		if err != nil {
			return err
		}
		taken := make(map[string]bool, len(owners)+len(canvases))
		byCanvas := make(map[uuid.UUID]bool, len(owners))
		for _, owner := range owners {
			taken[owner.ManifestID] = true
			byCanvas[owner.CanvasID] = true
		}
		lines, err := f.ListLines(tx)
		if err != nil {
			return err
		}
		slices.SortFunc(lines, func(a, b FactoryLine) int { return strings.Compare(a.ID.String(), b.ID.String()) })
		if len(lines) == 0 && len(canvases) > len(byCanvas) {
			return fmt.Errorf("a public automation ID requires a workspace line")
		}
		missing := make([]FactoryConfigurationAutomation, 0, len(canvases))
		for _, canvas := range canvases {
			if byCanvas[canvas.ID] {
				continue
			}
			lineID, stageKey := configurationAutomationContext(canvas, lines)
			id := availableConfigurationID(canvas.Name, taken)
			taken[id] = true
			missing = append(missing, FactoryConfigurationAutomation{
				OrganizationID: f.OrganizationID, FactoryID: f.ID, LineID: lineID,
				StageKey: stageKey, ManifestID: id, CanvasID: canvas.ID, Binding: datatypes.JSONMap{},
			})
		}
		if len(missing) == 0 {
			return nil
		}
		return tx.Create(&missing).Error
	})
}

func configurationAutomationContext(canvas Canvas, lines []FactoryLine) (uuid.UUID, string) {
	key := CanvasColumnKeyBacklog
	if canvas.ColumnKey != nil && *canvas.ColumnKey != "" {
		key = *canvas.ColumnKey
	}
	if key == CanvasColumnKeyImplement {
		key = "phase-0"
	}
	for _, line := range lines {
		for _, stage := range line.StagesValue() {
			if stage.StepIndex != nil && *stage.StepIndex >= 0 && *stage.StepIndex < len(line.Steps) && line.Steps[*stage.StepIndex].AppID == canvas.ID {
				return line.ID, stage.Key
			}
		}
	}
	for _, line := range lines {
		for _, stage := range line.StagesValue() {
			if stage.Key == key {
				return line.ID, key
			}
		}
	}
	return lines[0].ID, key
}

func (l *FactoryLine) retainConfigurationStageIDs(tx *gorm.DB, stages []FactoryLineStage) error {
	factory := &Factory{ID: l.FactoryID, OrganizationID: l.OrganizationID}
	if err := factory.LockForUpdate(tx); err != nil {
		return err
	}
	var ids []string
	if err := tx.Raw(`
		SELECT stage->>'configuration_id'
		FROM factory_lines line, jsonb_array_elements(line.stages) stage
		WHERE line.factory_id = ? AND line.id <> ?
		  AND stage->>'configuration_id' IS NOT NULL
	`, l.FactoryID, l.ID).Scan(&ids).Error; err != nil {
		return err
	}
	taken := make(map[string]bool, len(ids))
	for _, id := range ids {
		taken[id] = true
	}
	var saved FactoryLine
	if err := tx.Select("stages").Where("id = ?", l.ID).Find(&saved).Error; err != nil {
		return err
	}
	existing := map[uuid.UUID]string{}
	for _, stage := range saved.Stages {
		existing[stage.ID] = stage.ConfigurationID
	}
	for i := range stages {
		stage := &stages[i]
		if stage.ConfigurationID == "" {
			stage.ConfigurationID = existing[stage.ID]
		}
		if stage.ConfigurationID == "" {
			continue
		}
		if err := validateConfigurationID(stage.ConfigurationID); err != nil {
			return err
		}
		if taken[stage.ConfigurationID] {
			return fmt.Errorf("stage ID %q is already used in this workspace", stage.ConfigurationID)
		}
		taken[stage.ConfigurationID] = true
	}
	return nil
}

func validateConfigurationID(id string) error {
	if id == "" || strings.TrimSpace(id) != id {
		return fmt.Errorf("use a nonempty public ID without surrounding whitespace")
	}
	return nil
}

func availableConfigurationID(name string, taken map[string]bool) string {
	base := Slugify(name)
	for suffix := 1; ; suffix++ {
		candidate := base
		if suffix > 1 {
			candidate = fmt.Sprintf("%s-%d", base, suffix)
		}
		if !taken[candidate] {
			return candidate
		}
	}
}

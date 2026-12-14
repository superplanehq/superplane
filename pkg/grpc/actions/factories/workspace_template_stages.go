package factories

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
)

// A new template line uses the first and last stages for Backlog and Done.
// Its declared phase runners determine step indices in manifest order.
func reviewedTemplateStages(manifest *factoryConfigurationManifest, workspaceID uuid.UUID) ([]models.FactoryLineStage, error) {
	if len(manifest.Stages) < 2 || len(manifest.Stages) > factoryLineStageMaxCount {
		return nil, invalidArgument("The workspace requires Backlog and Done stages and supports up to 64 stages.")
	}
	stages := make([]models.FactoryLineStage, 0, len(manifest.Stages))
	names := map[string]bool{}
	ids := map[string]bool{}
	nextStep := 0
	for index, stage := range manifest.Stages {
		if stage.ID == "" || stage.ID != strings.TrimSpace(stage.ID) || ids[stage.ID] {
			return nil, invalidArgument("Use a unique nonempty stage ID without surrounding spaces.")
		}
		ids[stage.ID] = true
		if stage.Name == "" || stage.Name != strings.TrimSpace(stage.Name) || utf8.RuneCountInString(stage.Name) > factoryLineStageNameMaxLength || names[strings.ToLower(stage.Name)] {
			return nil, invalidArgument("Use a unique stage name of 1 through 64 characters without surrounding spaces.")
		}
		names[strings.ToLower(stage.Name)] = true
		id := uuid.NewSHA1(workspaceID, []byte("configuration-stage\x00"+stage.ID))
		dest := models.FactoryLineStage{ID: id, Key: "custom-" + id.String(), Kind: models.FactoryLineStagePhase, ConfigurationID: stage.ID, Name: stage.Name, AutoAdvance: stage.AutoAdvance}
		switch {
		case index == 0:
			dest.Kind, dest.Key = models.FactoryLineStageBacklog, models.CanvasColumnKeyBacklog
		case index == len(manifest.Stages)-1:
			dest.Kind, dest.Key = models.FactoryLineStageDone, models.CanvasColumnKeyDone
		case stage.ID == models.CanvasColumnKeyVerify:
			dest.Key = models.CanvasColumnKeyVerify
		}
		if stage.Run != "" {
			valid := slices.ContainsFunc(stage.Automations, func(a factoryConfigurationAutomation) bool {
				return a.ID == stage.Run && a.Uses == "@superplane/implement"
			})
			if dest.Kind != models.FactoryLineStagePhase || !valid {
				return nil, invalidArgument("A phase runner must reference its Implement automation.")
			}
			step := nextStep
			dest.StepIndex, dest.Key = &step, fmt.Sprintf("phase-%d", step)
			nextStep++
		}
		stages = append(stages, dest)
	}
	return stages, nil
}

package factories

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

func resolveFactoryConfigurationStages(target *factoryConfigurationTarget, manifest *factoryConfigurationManifest) *pb.FactoryConfigurationDiagnostic {
	if target.factory.IsAwaitingFirstApply() {
		return resolveFirstApplyConfigurationStages(target, manifest)
	}
	if len(manifest.Stages) > factoryLineStageMaxCount {
		return configurationDiagnostic("stages", "A line cannot have more than 64 stages.")
	}
	byID := map[string]*factoryConfigurationStageTarget{}
	removedKeys := map[string]bool{}
	for _, stage := range target.stages {
		byID[stage.stage.ConfigurationID] = stage
		removedKeys[stage.stage.Key] = true
	}
	otherLineIDs := map[string]bool{}
	for _, line := range target.reads.lines {
		if line.ID == target.line.ID {
			continue
		}
		for _, stage := range line.Stages {
			otherLineIDs[stage.ConfigurationID] = true
		}
	}
	seenIDs, seenNames := map[string]bool{}, map[string]bool{}
	requests := make([]*pb.FactoryLine_Stage, 0, len(manifest.Stages))
	for i, stage := range manifest.Stages {
		field := fmt.Sprintf("stages[%d]", i)
		if stage.ID == "" || strings.TrimSpace(stage.ID) != stage.ID || seenIDs[stage.ID] {
			return configurationDiagnostic(field+".id", "Use a unique nonempty stage ID without surrounding spaces.")
		}
		if otherLineIDs[stage.ID] {
			return configurationDiagnostic(field+".id", "This stage ID already belongs to another workspace line.")
		}
		seenIDs[stage.ID] = true
		if stage.Name == "" || strings.TrimSpace(stage.Name) != stage.Name || utf8.RuneCountInString(stage.Name) > factoryLineStageNameMaxLength || seenNames[strings.ToLower(stage.Name)] {
			return configurationDiagnostic(field+".name", "Use a unique stage name of 1 through 64 characters without surrounding spaces.")
		}
		seenNames[strings.ToLower(stage.Name)] = true
		request := &pb.FactoryLine_Stage{Name: stage.Name, AutoAdvance: stage.AutoAdvance}
		if live := byID[stage.ID]; live != nil {
			if stage.Run != live.run {
				return configurationDiagnostic(field+".run", "Keep the existing phase runner binding.")
			}
			request = serializeFactoryLineStages([]models.FactoryLineStage{live.stage})[0]
			request.Name, request.AutoAdvance = stage.Name, stage.AutoAdvance
		} else if stage.Run != "" {
			return configurationDiagnostic(field+".run", "New board stages cannot define a phase runner.")
		}
		requests = append(requests, request)
	}
	for _, stage := range target.stages {
		custom := strings.HasPrefix(stage.stage.Key, "custom-") && stage.stage.Kind == models.FactoryLineStagePhase && stage.stage.StepIndex == nil
		if !seenIDs[stage.stage.ConfigurationID] && !custom {
			return configurationDiagnostic("stages", fmt.Sprintf("Keep the existing stage %q and its ID. Only custom board stages can be removed.", stage.stage.Name))
		}
	}
	resolved, err := parseFactoryLineStages(target.line, requests)
	if err != nil {
		field := "stages"
		if len(requests) > 0 && requests[0].Kind != pb.FactoryLine_STAGE_KIND_BACKLOG {
			field = "stages[0]"
		}
		return configurationDiagnostic(field, joinedErrorMessage(err, err.Error()))
	}
	for i := range manifest.Stages {
		stage := &manifest.Stages[i]
		live := byID[stage.ID]
		stage.resolved = &factoryConfigurationStageTarget{}
		if live != nil {
			*stage.resolved = *live
		} else {
			// Stable within a line so plan and apply compile the same placement.
			resolved[i].ID = uuid.NewSHA1(target.line.ID, []byte("configuration-stage\x00"+stage.ID))
			resolved[i].Key = "custom-" + resolved[i].ID.String()
			stage.resolved.key = resolved[i].Key
		}
		resolved[i].ConfigurationID = stage.ID
		stage.resolved.stage = resolved[i]
		stage.Key = stage.resolved.key
		delete(removedKeys, resolved[i].Key)
	}
	for i := range manifest.Stages {
		entry := &manifest.Stages[i]
		stage := &entry.resolved.stage
		if removedKeys[stage.AgentDisplayKey] {
			stage.AgentDisplayKey = ""
		}
		if entry.AgentDisplayStage != nil {
			field := fmt.Sprintf("stages[%d].agent_display_stage", i)
			if entry.Run == "" {
				return configurationDiagnostic(field, "Only stages with a phase runner can set its display stage.")
			}
			key, ok := manifest.displayKey(*entry.AgentDisplayStage, stage.Key, false)
			if !ok {
				return configurationDiagnostic(field, "Use the ID of a display stage on this line.")
			}
			stage.AgentDisplayKey = key
		}
	}
	return nil
}

func (manifest *factoryConfigurationManifest) displayKey(id, origin string, allowBacklog bool) (string, bool) {
	if id == "" {
		return "", true
	}
	for _, stage := range manifest.Stages {
		if stage.ID == id {
			key := stage.resolved.stage.Key
			return displayOverride(origin, key), allowBacklog || key != "backlog" || key == origin
		}
	}
	return "", false
}

func (manifest *factoryConfigurationManifest) resolvedStages() []models.FactoryLineStage {
	stages := make([]models.FactoryLineStage, 0, len(manifest.Stages))
	for _, stage := range manifest.Stages {
		stages = append(stages, stage.resolved.stage)
	}
	return stages
}

func factoryConfigurationStagesByKey(manifest *factoryConfigurationManifest) map[string]*factoryConfigurationStageTarget {
	stages := make(map[string]*factoryConfigurationStageTarget, len(manifest.Stages))
	for _, stage := range manifest.Stages {
		stages[stage.Key] = stage.resolved
	}
	return stages
}

func withFactoryConfigurationStageInputs(tx *gorm.DB, target *factoryConfigurationTarget, manifest *factoryConfigurationManifest) *gorm.DB {
	// Compile against the desired stages while retaining the live state for tokens.
	reads := *target.reads
	reads.lines = slices.Clone(reads.lines)
	for i := range reads.lines {
		if reads.lines[i].ID == target.line.ID {
			reads.lines[i].Stages = manifest.resolvedStages()
			break
		}
	}
	return withFactoryAutomationReadInputs(tx, &reads)
}

package canvases

import (
	"fmt"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/configuration/canvasconfig"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/canvases"
	"github.com/superplanehq/superplane/pkg/registry"
	"gorm.io/gorm"
)

// Load compact evidence once per canvas in the page, not once per run. Full
// output payloads remain on the execution detail endpoint.
func attachExecutionSummaries(db *gorm.DB, runs []models.CanvasRun, serialized []*pb.CanvasRun, executionsByRun map[string][]models.CanvasNodeExecution) error {
	var reg *registry.Registry
	byCanvas := map[uuid.UUID][]int{}
	for i, run := range runs {
		byCanvas[run.WorkflowID] = append(byCanvas[run.WorkflowID], i)
	}
	for canvasID, indices := range byCanvas {
		versionIDs := []uuid.UUID{}
		executionIDs := []uuid.UUID{}
		for _, i := range indices {
			versionIDs = append(versionIDs, runs[i].VersionID)
			for _, execution := range serialized[i].Executions {
				id, err := uuid.Parse(execution.Id)
				if err != nil {
					return fmt.Errorf("read execution summary: %w", err)
				}
				executionIDs = append(executionIDs, id)
			}
		}
		if len(executionIDs) == 0 {
			continue
		}
		if reg == nil {
			reg = registry.RegisteredComponents()
		}
		versions, err := models.FindCanvasVersionsByIDsInTransaction(db, canvasID, versionIDs)
		if err != nil {
			return fmt.Errorf("load run versions: %w", err)
		}
		channels, err := models.ListExecutionOutputChannels(db, canvasID, executionIDs)
		if err != nil {
			return fmt.Errorf("load execution output channels: %w", err)
		}
		channelsByExecution := map[string][]string{}
		for _, output := range channels {
			channelsByExecution[output.ExecutionID.String()] = append(channelsByExecution[output.ExecutionID.String()], output.Channel)
		}
		for _, i := range indices {
			components := map[string]string{}
			version := versions[runs[i].VersionID]
			if version != nil {
				for _, node := range version.Nodes {
					components[node.ID] = node.ComponentName()
				}
			}
			for j, ref := range serialized[i].Executions {
				execution := executionsByRun[serialized[i].Id][j]
				fields, known := executionSchema(reg, version, execution)
				ref.ResultMessage = safeExecutionMessage(execution, known && !canvasconfig.HasSensitiveFields(fields))
				ref.OutputChannels = channelsByExecution[ref.Id]
				ref.ComponentName = components[ref.NodeId]
			}
		}
	}
	return nil
}

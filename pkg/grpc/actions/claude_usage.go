package actions

import (
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// SerializeClaudeUsageWindow converts one saved Claude usage window.
func SerializeClaudeUsageWindow(window models.ClaudeUsageWindow) *pb.ClaudeUsageWindow {
	view := &pb.ClaudeUsageWindow{Id: window.ID, Label: window.Label, UsedPercent: window.UsedPercent}
	if window.ResetsAt != nil {
		view.ResetsAt = timestamppb.New(*window.ResetsAt)
	}
	return view
}

// ClaudeModelIDs lists the model IDs of a Claude subscription.
func ClaudeModelIDs(available []models.ClaudeModel) []string {
	ids := make([]string, 0, len(available))
	for _, model := range available {
		ids = append(ids, model.ID)
	}
	return models.CompactModelIDs(ids)
}

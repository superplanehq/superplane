package mcpserver

import (
	"context"
	"math"

	"github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
)

func labelNamesSchema(description string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": description}
}

func (rt *Runtime) listTaskLabels(ctx context.Context, claims *AccessClaims, args map[string]any) (ToolResult, error) {
	workspace, err := rt.beginWorkspaceCall(ctx, claims, args, scopeRead)
	if err != nil {
		return ToolResult{}, err
	}
	search, err := optionalStringArg(args, "search")
	if err != nil {
		return ToolResult{}, err
	}
	req := &pb.ListTaskLabelsRequest{FactoryId: workspace.ID.String(), Search: search}
	if raw := args["limit"]; raw != nil {
		limit, ok := wholeNumber(raw)
		if !ok || limit < 1 || limit > 100 {
			return ToolResult{}, ToolError("limit must be from 1 to 100")
		}
		req.Limit = uint32(limit)
	}
	if raw := args["offset"]; raw != nil {
		offset, ok := wholeNumber(raw)
		if !ok || offset < 0 || offset > math.MaxUint32 {
			return ToolResult{}, ToolError("offset must be a nonnegative integer")
		}
		req.Offset = uint32(offset)
	}
	resp, err := factories.ListTaskLabels(toolContext(ctx, claims), claims.OrgID.String(), req)
	if err != nil {
		return ToolResult{}, actionError(err)
	}
	return TextResult(mustJSON(map[string]any{"labels": resp.Labels, "total": resp.TotalCount})), nil
}

func (rt *Runtime) updateTaskLabels(ctx context.Context, claims *AccessClaims, args map[string]any) (ToolResult, error) {
	workspace, err := rt.beginWorkspaceCall(ctx, claims, args, scopeUpdate)
	if err != nil {
		return ToolResult{}, err
	}
	task, err := stringArg(args, "task")
	if err != nil {
		return ToolResult{}, err
	}
	add, err := optionalStringListArg(args, "add")
	if err != nil {
		return ToolResult{}, err
	}
	remove, err := optionalStringListArg(args, "remove")
	if err != nil {
		return ToolResult{}, err
	}
	resp, err := factories.UpdateWorkOrderLabels(toolContext(ctx, claims), claims.OrgID.String(), &pb.UpdateWorkOrderLabelsRequest{
		FactoryId: workspace.ID.String(), OrderId: task, Add: add, Remove: remove,
	})
	if err != nil {
		return ToolResult{}, actionError(err)
	}
	return TextResult(mustJSON(map[string]any{
		"id": resp.Order.GetId(), "key": resp.Order.GetKey(), "labels": resp.Order.GetLabels(), "added": resp.Added, "removed": resp.Removed,
	})), nil
}

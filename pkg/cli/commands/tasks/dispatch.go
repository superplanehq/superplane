package tasks

import (
	"fmt"
	"io"
	"strings"

	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type taskDispatchCommand struct {
	workspace *string
	taskID    *string
	line      *string
	model     *string
}

func (c *taskDispatchCommand) Execute(ctx core.CommandContext) error {
	rawTaskID := taskRef(c.taskID)
	if rawTaskID == "" {
		return errTaskRequired
	}

	lineName := strings.TrimSpace(stringValue(c.line))
	if lineName == "" {
		return fmt.Errorf("--line is required")
	}

	workspaceID, err := resolveWorkspace(ctx, c.workspace)
	if err != nil {
		return err
	}

	taskID, err := resolveTaskID(rawTaskID)
	if err != nil {
		return err
	}
	described, _, err := ctx.API.FactoryAPI.FactoriesDescribeWorkOrder(ctx.Context, workspaceID, taskID).Execute()
	if err != nil {
		return err
	}
	current := described.GetOrder()
	model := strings.TrimSpace(stringValue(c.model))
	if current.HasPendingHandoff() {
		handoff := current.GetPendingHandoff()
		if err := validateHandoffLine(ctx, workspaceID, lineName, handoff.GetLineId()); err != nil {
			return err
		}
		return resumeTaskHandoff(ctx, workspaceID, taskID, model)
	}

	body := openapi_client.NewFactoriesDispatchWorkOrderBody()
	body.SetLineName(lineName)
	if model != "" {
		body.SetModel(model)
	}

	response, _, err := ctx.API.FactoryAPI.
		FactoriesDispatchWorkOrder(ctx.Context, workspaceID, taskID).
		Body(*body).
		Execute()
	if err != nil {
		return err
	}

	task := response.GetOrder()
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(task)
	}

	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		_, err := fmt.Fprintf(
			stdout,
			"Task dispatched: %s -> line %q (state: %s)\n",
			taskDisplayID(&task),
			lineName,
			formatTaskState(task.GetState()),
		)
		return err
	})
}

func validateHandoffLine(ctx core.CommandContext, workspaceID, requestedName, savedLineID string) error {
	workspace, err := workspaces.DescribeWorkspace(ctx, workspaceID)
	if err != nil {
		return err
	}
	for _, line := range workspace.GetLines() {
		if line.GetId() != savedLineID {
			continue
		}
		if line.GetName() != requestedName {
			return fmt.Errorf("the pending handoff uses line %q; pass --line %q", line.GetName(), line.GetName())
		}
		return nil
	}
	return fmt.Errorf("the saved handoff line is no longer available")
}

func resumeTaskHandoff(ctx core.CommandContext, workspaceID, taskID, model string) error {
	body := openapi_client.NewFactoriesResumeHandOffWorkOrderBody()
	if model != "" {
		body.SetModel(model)
	}
	response, _, err := ctx.API.FactoriesAPI.
		FactoriesResumeHandOffWorkOrder(ctx.Context, workspaceID, taskID).
		Body(*body).
		Execute()
	if err != nil {
		return err
	}
	task := response.GetOrder()
	if response.GetColumn() == "backlog" {
		return fmt.Errorf("task %s did not start and returned to Backlog: no handoff pull request is open", taskDisplayID(&task))
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(task)
	}
	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		_, err := fmt.Fprintf(stdout, "Task handoff resumed: %s (state: %s)\n", taskDisplayID(&task), formatTaskState(task.GetState()))
		return err
	})
}

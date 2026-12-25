package tasks

import (
	"fmt"
	"io"
	"strings"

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
	taskID := taskRef(c.taskID)
	if taskID == "" {
		return errTaskRequired
	}

	workspaceID, err := resolveWorkspace(ctx, c.workspace)
	if err != nil {
		return err
	}

	line := strings.TrimSpace(stringValue(c.line))
	model := strings.TrimSpace(stringValue(c.model))

	body := openapi_client.NewFactoriesDispatchWorkOrderBody()
	if line != "" {
		body.SetLineName(line)
	}
	if model != "" {
		body.SetModel(model)
	}

	response, _, err := ctx.API.FactoryAPI.
		FactoriesDispatchWorkOrder(ctx.Context, workspaceID, taskID).
		Body(*body).
		Execute()
	if core.HasErrorReason(err, "PENDING_HANDOFF") {
		return resumeTaskHandoff(ctx, workspaceID, taskID, line, model)
	}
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
			"Task dispatched: %s (state: %s)\n",
			taskDisplayID(&task),
			formatTaskState(task.GetState()),
		)
		return err
	})
}

func resumeTaskHandoff(ctx core.CommandContext, workspaceID, taskID, line, model string) error {
	body := openapi_client.NewFactoriesResumeHandOffWorkOrderBody()
	if line != "" {
		body.SetLineName(line)
	}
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

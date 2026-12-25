package tasks

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

const taskLineFlagHelp = "line name (default: saved handoff line or the workspace's only line)"

type taskModelsCommand struct {
	workspace string
	taskID    string
	line      string
}

func newTaskModelsCommand(options core.BindOptions) *cobra.Command {
	models := &taskModelsCommand{}
	cmd := &cobra.Command{
		Use:     "models",
		Short:   "List selectable AI models for a task",
		Example: "  superplane tasks models --task 1934",
		Args:    cobra.NoArgs,
	}
	cmd.Flags().StringVar(&models.workspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(cmd, &models.taskID)
	cmd.Flags().StringVar(&models.line, "line", "", taskLineFlagHelp)
	core.Bind(cmd, models, options)
	return cmd
}

func (c *taskModelsCommand) Execute(ctx core.CommandContext) error {
	taskID := taskRef(&c.taskID)
	if taskID == "" {
		return errTaskRequired
	}
	workspaceID, err := resolveWorkspace(ctx, &c.workspace)
	if err != nil {
		return err
	}
	request := ctx.API.FactoryAPI.FactoriesListFactoryLineRunnerModels(ctx.Context, workspaceID).OrderId(taskID)
	if line := strings.TrimSpace(c.line); line != "" {
		request = request.LineName(line)
	}
	response, _, err := request.Execute()
	if err != nil {
		return err
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(response)
	}
	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		if len(response.GetModels()) == 0 {
			_, err := fmt.Fprintln(stdout, "No selectable models found.")
			return err
		}
		writer := tabwriter.NewWriter(stdout, 0, 8, 2, ' ', 0)
		_, _ = fmt.Fprintln(writer, "ID\tNAME")
		for _, model := range response.GetModels() {
			_, _ = fmt.Fprintf(writer, "%s\t%s\n", model.GetId(), model.GetName())
		}
		return writer.Flush()
	})
}

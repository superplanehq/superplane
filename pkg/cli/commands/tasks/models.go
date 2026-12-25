package tasks

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

type taskModelsCommand struct {
	workspace string
	taskID    string
	line      string
}

func newTaskModelsCommand(options core.BindOptions) *cobra.Command {
	models := &taskModelsCommand{}
	cmd := &cobra.Command{
		Use:   "models",
		Short: "List models available to start a task on a line",
		Args:  cobra.NoArgs,
	}
	cmd.Flags().StringVar(&models.workspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(cmd, &models.taskID)
	cmd.Flags().StringVar(&models.line, "line", "", "workspace line name (required)")
	core.Bind(cmd, models, options)
	return cmd
}

func (c *taskModelsCommand) Execute(ctx core.CommandContext) error {
	taskID := taskRef(&c.taskID)
	if taskID == "" {
		return errTaskRequired
	}
	line := strings.TrimSpace(c.line)
	if line == "" {
		return fmt.Errorf("--line is required")
	}
	workspaceID, err := resolveWorkspace(ctx, &c.workspace)
	if err != nil {
		return err
	}
	response, _, err := ctx.API.FactoryAPI.FactoriesListFactoryLineRunnerModels(ctx.Context, workspaceID).
		LineName(line).OrderId(taskID).Execute()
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

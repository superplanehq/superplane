package tasks

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type taskLabelsCommand struct {
	workspace   string
	taskID      string
	search      string
	add, remove []string
}

func newTaskLabelsCommand(options core.BindOptions) *cobra.Command {
	c := &taskLabelsCommand{}
	cmd := &cobra.Command{
		Use: "labels", Short: "List workspace labels or update the labels on a task", Args: cobra.NoArgs,
		Example: `  superplane tasks labels --search security
  superplane tasks labels --task SP-42 --add security --remove triage`,
	}
	cmd.Flags().StringVar(&c.workspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	bindTaskIDFlag(cmd, &c.taskID)
	cmd.Flags().StringVar(&c.search, "search", "", "find workspace labels by name")
	cmd.Flags().StringArrayVar(&c.add, "add", nil, "add a label by name (repeatable)")
	cmd.Flags().StringArrayVar(&c.remove, "remove", nil, "remove a label by name (repeatable)")
	core.Bind(cmd, c, options)
	return cmd
}

func (c *taskLabelsCommand) Execute(ctx core.CommandContext) error {
	workspace, err := resolveWorkspace(ctx, &c.workspace)
	if err != nil {
		return err
	}
	if len(c.add)+len(c.remove) == 0 {
		if c.taskID != "" {
			return fmt.Errorf("specify --add or --remove to edit a task")
		}
		return c.list(ctx, workspace)
	}
	if c.search != "" {
		return fmt.Errorf("use --search only when listing workspace labels")
	}
	raw := taskRef(&c.taskID)
	if raw == "" {
		return errTaskRequired
	}
	id, err := resolveTaskID(raw)
	if err != nil {
		return err
	}
	body := openapi_client.NewFactoriesUpdateWorkOrderLabelsBody()
	body.SetAdd(c.add)
	body.SetRemove(c.remove)
	resp, _, err := ctx.API.FactoryAPI.FactoriesUpdateWorkOrderLabels(ctx.Context, workspace, id).Body(*body).Execute()
	if err != nil {
		return err
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(resp)
	}
	task := resp.GetOrder()
	return ctx.Renderer.RenderText(func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "%s\t%s\n", taskDisplayID(&task), formatTaskLabels(task.GetLabels()))
		return err
	})
}

func (c *taskLabelsCommand) list(ctx core.CommandContext, workspace string) error {
	labels := []openapi_client.FactoriesTaskLabel{}
	for {
		page, _, err := ctx.API.FactoryAPI.FactoriesListTaskLabels(ctx.Context, workspace).Search(c.search).Offset(int64(len(labels))).Execute()
		if err != nil {
			return err
		}
		labels = append(labels, page.GetLabels()...)
		if len(page.GetLabels()) == 0 || len(labels) >= int(page.GetTotalCount()) {
			break
		}
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(labels)
	}
	return ctx.Renderer.RenderText(func(w io.Writer) error {
		for _, label := range labels {
			if _, err := fmt.Fprintln(w, label.GetName()); err != nil {
				return err
			}
		}
		return nil
	})
}

func formatTaskLabels(labels []openapi_client.FactoriesTaskLabel) string {
	names := make([]string, len(labels))
	for i, label := range labels {
		names[i] = label.GetName()
	}
	return strings.Join(names, ", ")
}

package workspaces

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type listCommand struct{ full bool }

func (c *listCommand) Execute(ctx core.CommandContext) error {
	response, _, err := ctx.API.FactoryAPI.FactoriesListFactories(ctx.Context).Execute()
	if err != nil {
		return err
	}

	workspaces := response.GetFactories()
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(workspaces)
	}

	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		return renderWorkspaceListText(stdout, workspaces, activeWorkspaceID(ctx), c.full)
	})
}

func renderWorkspaceListText(stdout io.Writer, workspaces []openapi_client.FactoriesFactory, activeID string, full bool) error {
	if len(workspaces) == 0 {
		_, err := fmt.Fprintln(stdout, "No workspaces found.")
		return err
	}

	writer := tabwriter.NewWriter(stdout, 0, 8, 2, ' ', 0)
	header := "KEY\tNAME"
	if full {
		header += "\tACTIVE\tID"
	}
	_, _ = fmt.Fprintln(writer, header)
	for _, workspace := range workspaces {
		active := ""
		if activeID != "" && (workspace.GetId() == activeID || strings.EqualFold(workspace.GetKey(), activeID)) {
			active = "*"
		}
		if !full {
			_, _ = fmt.Fprintf(writer, "%s\t%s\n", workspace.GetKey(), strings.TrimSpace(workspace.GetName()+" "+active))
			continue
		}
		_, _ = fmt.Fprintf(
			writer,
			"%s\t%s\t%s\t%s\n",
			workspace.GetKey(),
			workspace.GetName(),
			active,
			workspace.GetId(),
		)
	}
	return writer.Flush()
}

func activeWorkspaceID(ctx core.CommandContext) string {
	if ctx.Config == nil {
		return ""
	}
	return ctx.Config.GetActiveWorkspace()
}

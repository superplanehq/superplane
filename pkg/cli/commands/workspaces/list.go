package workspaces

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type ListedWorkspace struct {
	openapi_client.FactoriesFactory
	Organization   string
	OrganizationID string
}

func (w ListedWorkspace) MarshalJSON() ([]byte, error) {
	fields, err := w.FactoriesFactory.ToMap()
	if err != nil {
		return nil, err
	}
	if w.OrganizationID != "" {
		fields["organization"] = w.Organization
		fields["organizationId"] = w.OrganizationID
	}
	return json.Marshal(fields)
}

type listCommand struct {
	full bool
	list func(*core.CommandContext) ([]ListedWorkspace, bool, error)
}

func (c *listCommand) Execute(ctx core.CommandContext) error {
	workspaces, allOrganizations, err := c.fetch(&ctx)
	if err != nil {
		return err
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(workspaces)
	}

	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		return renderWorkspaceListText(stdout, workspaces, activeWorkspaceID(ctx), c.full, allOrganizations)
	})
}

func (c *listCommand) fetch(ctx *core.CommandContext) ([]ListedWorkspace, bool, error) {
	if c.list != nil {
		return c.list(ctx)
	}
	response, _, err := ctx.API.FactoryAPI.FactoriesListFactories(ctx.Context).Execute()
	if err != nil {
		return nil, false, err
	}
	workspaces := make([]ListedWorkspace, 0, len(response.GetFactories()))
	for _, workspace := range response.GetFactories() {
		workspaces = append(workspaces, ListedWorkspace{FactoriesFactory: workspace})
	}
	return workspaces, false, nil
}

func renderWorkspaceListText(stdout io.Writer, workspaces []ListedWorkspace, activeID string, full, allOrganizations bool) error {
	if len(workspaces) == 0 {
		_, err := fmt.Fprintln(stdout, "No workspaces found.")
		return err
	}

	writer := tabwriter.NewWriter(stdout, 0, 8, 2, ' ', 0)
	header := "KEY\tNAME"
	if allOrganizations {
		header = "ORGANIZATION\t" + header
	}
	if full {
		header += "\tACTIVE\tID"
	}
	_, _ = fmt.Fprintln(writer, header)
	for _, workspace := range workspaces {
		if allOrganizations {
			_, _ = fmt.Fprintf(writer, "%s\t", workspace.Organization)
		}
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

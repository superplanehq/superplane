package cli

import (
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cli/display"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type listModelSourcesCommand struct{}

func newModelSourcesCommand(options core.BindOptions) *cobra.Command {
	root := &cobra.Command{Use: "model-sources", Short: "Browse organization model sources"}
	list := &cobra.Command{
		Use:   "list",
		Short: "List model sources, connections, and workspace creation eligibility",
		Long:  "List model sources for the selected organization and signed-in user. No repository or workspace is required.",
		Example: `  superplane model-sources list
  superplane model-sources list --org acme -o json`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{ignoreWorkspaceDefaults: "true"},
	}
	var workspace string
	core.BindWorkspaceFlag(list, &workspace)
	list.Flags().Lookup("workspace").Usage += " (selects the organization only)"
	core.Bind(list, listModelSourcesCommand{}, options)
	root.AddCommand(list)
	return root
}

func (listModelSourcesCommand) Execute(ctx core.CommandContext) error {
	result, _, err := ctx.API.FactoriesAPI.FactoriesListModelSources(ctx.Context).Execute()
	if err != nil {
		return err
	}
	sources := result.GetSources()
	if sources == nil {
		sources = []openapi_client.FactoriesModelSourceStatus{}
	}
	defaultSource := result.GetDefaultSource()
	defaultUnavailableReason := result.GetDefaultSourceUnavailableReason()
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(struct {
			Sources                        []openapi_client.FactoriesModelSourceStatus `json:"sources"`
			DefaultSource                  string                                      `json:"defaultSource,omitempty"`
			DefaultSourceUnavailableReason string                                      `json:"defaultSourceUnavailableReason,omitempty"`
		}{sources, defaultSource, defaultUnavailableReason})
	}
	return ctx.Renderer.RenderText(func(out io.Writer) error {
		if defaultSource == "" {
			defaultSource = "none"
			if defaultUnavailableReason != "" {
				defaultSource = defaultUnavailableReason
			}
		}
		if _, err := fmt.Fprintln(out, "Workspace creation default:", display.TerminalText(defaultSource)); err != nil {
			return err
		}
		writer := tabwriter.NewWriter(out, 0, 8, 2, ' ', 0)
		_, _ = fmt.Fprintln(writer, "SOURCE ID\tNAME\tCONNECTION\tWORKSPACE CREATION\tREASON")
		for _, source := range sources {
			_, _ = fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n", display.TerminalText(source.GetId()),
				display.TerminalText(source.GetDisplayName()), display.TerminalText(source.GetConnectionStatus()),
				display.TerminalText(source.GetWorkspaceCreation()), display.TerminalText(source.GetReason()))
		}
		return writer.Flush()
	})
}

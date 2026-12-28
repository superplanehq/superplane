package workspaces

import (
	"errors"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

type templatesCommand struct{}

func newTemplatesCommand(options core.BindOptions) *cobra.Command {
	root := &cobra.Command{Use: "templates", Short: "Browse workspace templates"}
	list := &cobra.Command{Use: "list", Short: "List available templates for workspace init --template", Args: cobra.NoArgs}
	core.Bind(list, &templatesCommand{}, options)
	root.AddCommand(list)
	return root
}

func (*templatesCommand) Execute(ctx core.CommandContext) error {
	result, _, err := ctx.API.FactoriesAPI.FactoriesListWorkspaceTemplates(ctx.Context).Execute()
	if err != nil {
		return err
	}
	templates := result.GetTemplates()
	if !ctx.Renderer.IsText() {
		if templates == nil {
			templates = []openapi_client.FactoriesWorkspaceTemplate{}
		}
		return ctx.Renderer.Render(templates)
	}
	return ctx.Renderer.RenderText(func(out io.Writer) error {
		writer := tabwriter.NewWriter(out, 0, 8, 2, ' ', 0)
		_, _ = fmt.Fprintln(writer, "HANDLE\tNAME\tDESCRIPTION")
		for _, item := range templates {
			_, _ = fmt.Fprintf(writer, "%s\t%s\t%s\n", terminalText(item.GetHandle()), terminalText(item.GetName()), terminalText(item.GetDescription()))
		}
		return writer.Flush()
	})
}

type repositoriesCommand struct {
	search, cursor, host string
	limit                int64
}

func newRepositoriesCommand(options core.BindOptions) *cobra.Command {
	root := &cobra.Command{Use: "repositories", Short: "Browse repositories"}
	list := &cobra.Command{Use: "list", Short: "List available repositories for workspace init --repo", Args: cobra.NoArgs}
	c := &repositoriesCommand{}
	list.Flags().StringVar(&c.search, "search", "", "filter repositories by name")
	list.Flags().StringVar(&c.cursor, "cursor", "", "next cursor from the previous page")
	list.Flags().StringVar(&c.host, "host", "", "repository host (default github.com)")
	list.Flags().Int64Var(&c.limit, "limit", 0, "maximum repositories per page (default set by server)")
	core.Bind(list, c, options)
	root.AddCommand(list)
	return root
}

func (c *repositoriesCommand) Execute(ctx core.CommandContext) error {
	request := ctx.API.FactoriesAPI.FactoriesListWorkspaceSetupRepositories(ctx.Context)
	if c.host != "" {
		host, valid := workspaceconfig.WorkspaceRepositoryHost(c.host)
		if !valid {
			return fmt.Errorf("use --host with github.com, bitbucket.org, or a GitHub Enterprise Cloud host")
		}
		request = request.RepositoryHost(host)
	}
	if c.search != "" {
		request = request.Search(c.search)
	}
	if c.cursor != "" {
		request = request.Cursor(c.cursor)
	}
	if ctx.Cmd.Flags().Changed("limit") {
		request = request.Limit(c.limit)
	}
	result, _, err := request.Execute()
	if err != nil {
		return err
	}
	names := result.GetRepositories()
	next := result.GetNextCursor()
	if !ctx.Renderer.IsText() {
		if names == nil {
			names = []string{}
		}
		return ctx.Renderer.Render(struct {
			Repositories []string `json:"repositories"`
			NextCursor   string   `json:"nextCursor,omitempty"`
		}{names, next})
	}
	return ctx.Renderer.RenderText(func(out io.Writer) error {
		if _, err := fmt.Fprintln(out, "REPOSITORY"); err != nil {
			return err
		}
		for _, name := range names {
			if _, err := fmt.Fprintln(out, terminalText(name)); err != nil {
				return err
			}
		}
		if next != "" {
			_, err := fmt.Fprintln(out, "Next cursor:", terminalText(next))
			return err
		}
		return nil
	})
}

type modelSourcesCommand struct {
	repository, host string
}

func newModelSourcesCommand(options core.BindOptions) *cobra.Command {
	root := &cobra.Command{Use: "model-sources", Short: "Browse workspace model sources"}
	list := &cobra.Command{Use: "list", Short: "List ready source IDs for workspace init --model-source", Args: cobra.NoArgs}
	c := &modelSourcesCommand{}
	list.Flags().StringVar(&c.repository, "repo", "", "repository (owner/name or HTTPS URL)")
	list.Flags().StringVar(&c.host, "host", "", "repository host (default github.com)")
	_ = list.MarkFlagRequired("repo")
	core.Bind(list, c, options)
	root.AddCommand(list)
	return root
}

func (c *modelSourcesCommand) Execute(ctx core.CommandContext) error {
	repository, host, err := normalizeWorkspaceRepository(c.repository, c.host)
	if err != nil {
		return err
	}
	if repository == "" {
		return errors.New("supply a repository with --repo")
	}
	check, err := checkWorkspaceSetup(ctx, repository, host)
	if err != nil {
		return err
	}
	if check.browser == grantRepositoryAccess || check.browser == completeBilling {
		return errors.New(check.browser.requiredAction())
	}
	return renderModelSources(ctx.Renderer, check.sources)
}

func renderModelSources(renderer core.Renderer, sources *openapi_client.FactoriesWorkspaceModelSources) error {
	ready := sources.GetReady()
	output := struct {
		Ready         []string `json:"ready"`
		DefaultSource string   `json:"defaultSource,omitempty"`
	}{Ready: make([]string, 0, len(ready))}
	for _, source := range ready {
		output.Ready = append(output.Ready, source.GetId())
	}
	if source, err := readyModelSource(sources, ""); err == nil {
		output.DefaultSource = source.GetId()
	}
	if !renderer.IsText() {
		return renderer.Render(output)
	}
	return renderer.RenderText(func(out io.Writer) error {
		if len(output.Ready) == 0 {
			_, err := fmt.Fprintln(out, "No model sources are ready.")
			return err
		}
		for _, id := range output.Ready {
			line := terminalText(id)
			if output.DefaultSource != "" && id == output.DefaultSource {
				line += " (default)"
			}
			if _, err := fmt.Fprintln(out, line); err != nil {
				return err
			}
		}
		return nil
	})
}

package workspaces

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

type initCommand struct {
	template   string
	repository string
	pr         bool
	sync       bool
	key        string
}

func newInitCommand(options core.BindOptions) *cobra.Command {
	c := &initCommand{}
	cmd := &cobra.Command{
		Use: "init", Short: "Create a workspace from a reviewed template",
		Long: "Create a workspace from a reviewed template. Run interactively to choose a template and repository. To resume an interrupted setup, pass its ID with --idempotency-key.",
		Args: cobra.NoArgs,
	}
	f := cmd.Flags()
	f.StringVar(&c.template, "template", "", "registered template handle (@owner/name)")
	f.StringVar(&c.repository, "repo", "", "GitHub repository (owner/name, defaults to the local GitHub remote)")
	f.BoolVar(&c.pr, "pr", false, "open a pull request for the template files")
	f.BoolVar(&c.sync, "sync", false, "sync the workspace from the default branch")
	f.StringVar(&c.key, "idempotency-key", "", "setup ID (UUID) to use or resume")
	core.Bind(cmd, c, options)
	return cmd
}

func (c *initCommand) Execute(ctx core.CommandContext) error {
	err := c.run(ctx)
	if err != nil && ctx.Renderer.Format() == core.OutputFormatJSON {
		if renderErr := ctx.Renderer.Render(map[string]string{"error": core.FormatCommandError(err).Error()}); renderErr != nil {
			return renderErr
		}
	}
	return err
}

func (c *initCommand) run(ctx core.CommandContext) error {
	request := openapi_client.NewFactoriesWorkspaceSetupRequest()
	key := c.key
	if ctx.Cmd.Flags().Changed("idempotency-key") {
		if _, err := uuid.Parse(key); err != nil {
			return fmt.Errorf("--idempotency-key must be a UUID")
		}
	} else {
		key = uuid.NewString()
	}
	request.SetIdempotencyKey(key)
	resume := c.key != "" && !slices.ContainsFunc([]string{"template", "repo", "pr", "sync"}, ctx.Cmd.Flags().Changed)
	if !resume {
		if err := c.collectOptions(ctx, request); err != nil {
			return err
		}
	}
	progress := ctx.Cmd.ErrOrStderr()
	if _, err := fmt.Fprintf(progress, "Setup ID: %s\nResume with: superplane workspace init --idempotency-key %s\n", key, key); err != nil {
		return err
	}
	previewRequest := func() (*openapi_client.FactoriesWorkspaceSetupResult, *http.Response, error) {
		return ctx.API.FactoriesAPI.FactoriesPreviewWorkspaceSetup(ctx.Context).Body(*request).Execute()
	}
	preview, response, err := previewRequest()
	if resume && response != nil && response.StatusCode == http.StatusNotFound {
		fmt.Fprintln(progress, "No saved setup has this ID.")
		if err := c.collectOptions(ctx, request); err != nil {
			return err
		}
		preview, _, err = previewRequest()
	}
	if err != nil {
		return err
	}
	if preview.GetSourceSha() == "" || preview.GetBaseSha() == "" {
		return fmt.Errorf("workspace setup preview is missing a commit SHA")
	}
	fmt.Fprintf(progress, "Template %s at %s\nDestination %s on %s at %s\n", preview.GetTemplate(), preview.GetSourceSha(), preview.GetRepository(), preview.GetBranch(), preview.GetBaseSha())
	for _, file := range preview.GetFiles() {
		printSetupDiff(progress, file)
	}
	request.SetSourceSha(preview.GetSourceSha())
	request.SetBaseSha(preview.GetBaseSha())
	result, _, err := ctx.API.FactoriesAPI.FactoriesCreateWorkspaceSetup(ctx.Context).Body(*request).Execute()
	if err != nil {
		return err
	}
	if result.GetFactoryId() == "" || result.GetWorkspaceKey() == "" {
		return fmt.Errorf("workspace setup response is missing the workspace ID or key")
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(result)
	}
	return ctx.Renderer.RenderText(func(out io.Writer) error {
		fmt.Fprintf(out, "Workspace %s is ready (%s).\n", result.GetWorkspaceKey(), result.GetFactoryId())
		if result.GetPullRequestUrl() != "" {
			fmt.Fprintln(out, result.GetPullRequestUrl())
		} else if result.GetPr() {
			fmt.Fprintln(out, "The template files already match.")
		}
		if result.GetSync() {
			fmt.Fprintf(out, "Sync %s on %s: %s\n", result.GetManifestPath(), result.GetBranch(), result.GetSyncState())
		}
		if result.GetSyncError() != "" {
			fmt.Fprintln(out, result.GetSyncError())
		}
		return nil
	})
}

func (c *initCommand) collectOptions(ctx core.CommandContext, request *openapi_client.FactoriesWorkspaceSetupRequest) error {
	flags := ctx.Cmd.Flags()
	repository := strings.TrimSpace(c.repository)
	if !flags.Changed("repo") {
		repository = localGitHubRepository(ctx.Context)
	}
	template := strings.TrimSpace(c.template)
	if !ctx.IsInteractive() {
		var missing []string
		if template == "" {
			missing = append(missing, "--template")
		}
		if repository == "" {
			missing = append(missing, "--repo")
		}
		if !flags.Changed("pr") {
			missing = append(missing, "--pr")
		}
		if !flags.Changed("sync") {
			missing = append(missing, "--sync")
		}
		if len(missing) != 0 {
			return fmt.Errorf("stdin is not a terminal. Supply %s", strings.Join(missing, ", "))
		}
	}
	reader := bufio.NewReader(ctx.Cmd.InOrStdin())
	progress := ctx.Cmd.ErrOrStderr()
	if ctx.IsInteractive() && !flags.Changed("template") {
		catalog, _, err := ctx.API.FactoriesAPI.FactoriesListWorkspaceTemplates(ctx.Context).Execute()
		if err != nil {
			return err
		}
		templates := catalog.GetTemplates()
		if len(templates) == 0 {
			return fmt.Errorf("no workspace templates are registered")
		}
		for i, t := range templates {
			fmt.Fprintf(progress, "%d. %s  %s\n", i+1, t.GetHandle(), t.GetDescription())
		}
		answer, err := setupPrompt(reader, progress, "Template number or handle", "")
		if err != nil {
			return err
		}
		template = answer
		if i, err := strconv.Atoi(answer); err == nil && i > 0 && i <= len(templates) {
			template = templates[i-1].GetHandle()
		}
	}
	if ctx.IsInteractive() && !flags.Changed("repo") {
		var err error
		repository, err = setupPrompt(reader, progress, "GitHub repository (owner/name)", repository)
		if err != nil {
			return err
		}
	}
	if template == "" {
		return fmt.Errorf("enter a template handle")
	}
	repository = githubRepository(repository)
	if repository == "" {
		return fmt.Errorf("enter a GitHub repository as owner/name or a GitHub remote URL")
	}
	request.SetTemplate(template)
	request.SetRepository(repository)
	pr, sync := c.pr, c.sync
	if !flags.Changed("pr") {
		var err error
		pr, err = setupBool(reader, progress, "Open a pull request?")
		if err != nil {
			return err
		}
	}
	if !flags.Changed("sync") {
		var err error
		sync, err = setupBool(reader, progress, "Enable GitHub sync?")
		if err != nil {
			return err
		}
	}
	request.SetPr(pr)
	request.SetSync(sync)
	return nil
}

func setupPrompt(reader *bufio.Reader, out io.Writer, question, fallback string) (string, error) {
	fmt.Fprint(out, question)
	if fallback != "" {
		fmt.Fprintf(out, " [%s]", fallback)
	}
	fmt.Fprint(out, ": ")
	answer, err := reader.ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("read setup answer: %w", err)
	}
	if answer = strings.TrimSpace(answer); answer == "" {
		return fallback, nil
	}
	return answer, nil
}

func setupBool(reader *bufio.Reader, out io.Writer, question string) (bool, error) {
	for {
		answer, err := setupPrompt(reader, out, question+" [y/N]", "")
		if err != nil {
			return false, err
		}
		switch strings.ToLower(answer) {
		case "y", "yes", "true":
			return true, nil
		case "", "n", "no", "false":
			return false, nil
		}
		fmt.Fprintln(out, "Enter yes or no.")
	}
}

func githubRepository(remote string) string {
	name := strings.TrimSpace(remote)
	switch {
	case strings.HasPrefix(name, "git@github.com:"):
		name = strings.TrimPrefix(name, "git@github.com:")
	case strings.Contains(name, "://"):
		u, err := url.Parse(name)
		if err != nil || !strings.EqualFold(u.Hostname(), "github.com") {
			return ""
		}
		name = strings.TrimPrefix(u.Path, "/")
	}
	name = strings.TrimSuffix(strings.TrimSuffix(name, "/"), ".git")
	if !workspaceconfig.ValidCatalogRepository(name) {
		return ""
	}
	return name
}

func localGitHubRepository(ctx context.Context) string {
	output, err := exec.CommandContext(ctx, "git", "remote", "-v").Output()
	if err != nil {
		return ""
	}
	var repos []string
	for line := range strings.SplitSeq(string(output), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || fields[2] != "(fetch)" {
			continue
		}
		// Local filesystem remotes can also look like owner/name.
		if !strings.Contains(fields[1], ":") {
			continue
		}
		name := githubRepository(fields[1])
		if name == "" {
			continue
		}
		if fields[0] == "origin" {
			return name
		}
		if !slices.Contains(repos, name) {
			repos = append(repos, name)
		}
	}
	if len(repos) == 1 {
		return repos[0]
	}
	return ""
}

func printSetupDiff(out io.Writer, file openapi_client.FactoriesWorkspaceSetupFile) {
	path, before, after := file.GetPath(), file.GetBefore(), file.GetAfter()
	if file.GetExists() && before == after {
		fmt.Fprintf(out, "%s (already matches)\n", path)
		return
	}
	base := "/dev/null"
	if file.GetExists() {
		base = "a/" + path
	}
	fmt.Fprintf(out, "--- %s\n+++ b/%s\n@@ -%s +%s @@\n", base, path, setupDiffRange(before), setupDiffRange(after))
	for _, side := range []struct{ prefix, content string }{{"-", before}, {"+", after}} {
		for line := range strings.SplitAfterSeq(side.content, "\n") {
			if line == "" {
				continue
			}
			fmt.Fprint(out, side.prefix, line)
			if !strings.HasSuffix(line, "\n") {
				fmt.Fprintln(out, "\n\\ No newline at end of file")
			}
		}
	}
}

func setupDiffRange(content string) string {
	if content == "" {
		return "0,0"
	}
	return fmt.Sprintf("1,%d", 1+strings.Count(strings.TrimSuffix(content, "\n"), "\n"))
}

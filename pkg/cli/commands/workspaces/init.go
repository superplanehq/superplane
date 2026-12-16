package workspaces

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

var ErrInteractiveSetupRequired = errors.New("run superplane workspace init without flags in a terminal to complete setup")

type SetupSession struct {
	OrganizationID  string
	billingRequired bool
	Open            func(repository string) (string, error)
}

type InitOptions struct {
	core.BindOptions
	Resolve func(*core.CommandContext, bool) (*SetupSession, error)
}

type initCommand struct {
	options    InitOptions
	template   string
	repository string
}

func newInitCommand(options InitOptions) *cobra.Command {
	c := &initCommand{options: options}
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create an empty workspace and download its template",
		Long: `Create an empty workspace and download its template to .superplane/.
Run superplane auth login first. Select an organization and a GitHub repository.
If setup requires GitHub access or billing, complete those steps in the browser.
Review the template in the terminal before you create the workspace.

Use --repo and --template together to skip the wizard and browser.
If the download fails after creation, a retry can create another workspace.`,
		Args: cobra.NoArgs,
	}
	f := cmd.Flags()
	f.StringVar(&c.template, "template", "", "registered template handle (@owner/name)")
	f.StringVar(&c.repository, "repo", "", "GitHub repository (owner/name)")
	core.Bind(cmd, c, options.BindOptions)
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

type workspaceSetupPreview struct {
	result *openapi_client.FactoriesWorkspaceSetupResult
	files  []openapi_client.FactoriesFactoryConfigurationFile
}

func (c *initCommand) run(ctx core.CommandContext) error {
	if ctx.Config == nil {
		return errors.New("no organization selected. Run superplane context <organization> to select one. To connect the CLI, run superplane connect <base-url> <api-token>")
	}
	request := openapi_client.NewFactoriesWorkspaceSetupRequest()
	repository, template := strings.TrimSpace(c.repository), strings.TrimSpace(c.template)
	if repository != "" {
		repository = githubRepository(repository)
		if repository == "" {
			return fmt.Errorf("use --repo with a GitHub repository in owner/name format")
		}
		request.SetRepository(repository)
	}
	if template != "" {
		request.SetTemplate(template)
	}
	unattended := repository != "" && template != ""
	if !unattended && !ctx.IsInteractive() {
		var missing []string
		if repository == "" {
			missing = append(missing, "--repo")
		}
		if template == "" {
			missing = append(missing, "--template")
		}
		return fmt.Errorf("supply %s for unattended workspace setup", strings.Join(missing, " and "))
	}

	var session *SetupSession
	if c.options.Resolve != nil {
		var err error
		session, err = c.options.Resolve(&ctx, unattended)
		if err != nil {
			return err
		}
	}
	if err := session.prepare(ctx, request, unattended); err != nil {
		return err
	}
	if unattended {
		preview, err := previewWorkspaceSetup(ctx.Context, ctx.API, request)
		if err != nil {
			return err
		}
		return finishWorkspaceSetup(ctx, request, preview)
	}

	preview, err := runWorkspaceInitWizard(ctx, request, session)
	if err != nil || preview.result == nil {
		return err
	}
	request.SetRepository(preview.result.GetRepository())
	request.SetTemplate(preview.result.GetTemplate())
	return finishWorkspaceSetup(ctx, request, preview)
}

func (s *SetupSession) prepare(ctx core.CommandContext, request *openapi_client.FactoriesWorkspaceSetupRequest, unattended bool) error {
	if s == nil {
		// API tokens already identify the organization and use the normal preview checks.
		return nil
	}
	repository := request.GetRepository()
	if s.OrganizationID != "" {
		check, _, err := ctx.API.FactoriesAPI.FactoriesCheckWorkspaceSetup(ctx.Context).Repository(repository).Execute()
		if err != nil {
			return err
		}
		// Keep repository selection in the terminal when only billing is missing.
		if !check.GetRepositoryAccessRequired() && (repository == "" || !check.GetBillingRequired()) {
			s.billingRequired = check.GetBillingRequired()
			return nil
		}
	}
	if unattended {
		return ErrInteractiveSetupRequired
	}
	verified, err := s.Open(repository)
	if err != nil {
		return err
	}
	request.SetRepository(verified)
	return nil
}

func workspaceSetupError(response *http.Response, err error) error {
	if response != nil && response.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("%w. Run superplane connect <base-url> <api-token> to reconnect the CLI", core.FormatCommandError(err))
	}
	return err
}

func previewWorkspaceSetup(ctx context.Context, api *openapi_client.APIClient, request *openapi_client.FactoriesWorkspaceSetupRequest) (workspaceSetupPreview, error) {
	result, response, err := api.FactoriesAPI.FactoriesPreviewWorkspaceSetup(ctx).Body(*request).Execute()
	if err != nil {
		return workspaceSetupPreview{}, workspaceSetupError(response, err)
	}
	if result.GetSourceSha() == "" || result.GetWorkspaceName() == "" {
		return workspaceSetupPreview{}, fmt.Errorf("workspace setup preview is missing its template revision or workspace name")
	}
	files, err := validateSetupBundle(result)
	if err != nil {
		return workspaceSetupPreview{}, err
	}
	return workspaceSetupPreview{result: result, files: files}, nil
}

func validateSetupBundle(result *openapi_client.FactoriesWorkspaceSetupResult) ([]openapi_client.FactoriesFactoryConfigurationFile, error) {
	files := make([]openapi_client.FactoriesFactoryConfigurationFile, 0, len(result.GetFiles()))
	for _, source := range result.GetFiles() {
		file := openapi_client.NewFactoriesFactoryConfigurationFileWithDefaults()
		file.SetPath(source.GetPath())
		file.SetContent(source.GetContent())
		files = append(files, *file)
	}
	ordered, err := validateConfigurationBundle(result.GetManifestPath(), files)
	if err != nil {
		return nil, err
	}
	if err := mapConfigurationExportPaths(ordered, configurationManifestPath); err != nil {
		return nil, err
	}
	return ordered, nil
}

func finishWorkspaceSetup(ctx core.CommandContext, request *openapi_client.FactoriesWorkspaceSetupRequest, preview workspaceSetupPreview) error {
	if err := checkWorkspaceSetupDestinations(preview.files); err != nil {
		return err
	}
	request.SetSourceSha(preview.result.GetSourceSha())
	request.SetWorkspaceName(preview.result.GetWorkspaceName())
	created, response, err := ctx.API.FactoriesAPI.FactoriesCreateWorkspaceSetup(ctx.Context).Body(*request).Execute()
	if err != nil {
		return workspaceSetupError(response, err)
	}
	if created.GetFactoryId() == "" || created.GetWorkspaceKey() == "" || created.GetWorkspaceUrl() == "" {
		return fmt.Errorf("workspace setup response is missing the workspace ID, key, or URL")
	}
	createdFiles, err := validateSetupBundle(created)
	if err != nil {
		return createdWorkspaceError(created, err)
	}
	if !matchesWorkspaceSetup(preview, created, createdFiles) {
		return createdWorkspaceError(created, fmt.Errorf("the created workspace does not match the preview"))
	}
	if err := writeConfigurationFiles(".", preview.files, rejectConfigurationConflicts); err != nil {
		return createdWorkspaceError(created, fmt.Errorf("could not download the template: %w", err))
	}
	return renderWorkspaceSetup(ctx, created)
}

// createdWorkspaceError tells the user which workspace exists when the download failed afterwards.
func createdWorkspaceError(result *openapi_client.FactoriesWorkspaceSetupResult, err error) error {
	return fmt.Errorf("created empty workspace %s (key %s, %s), but %w", terminalText(result.GetWorkspaceName()), terminalText(result.GetWorkspaceKey()), terminalText(result.GetWorkspaceUrl()), err)
}

func matchesWorkspaceSetup(preview workspaceSetupPreview, result *openapi_client.FactoriesWorkspaceSetupResult, files []openapi_client.FactoriesFactoryConfigurationFile) bool {
	return preview.result.GetSourceSha() == result.GetSourceSha() &&
		strings.EqualFold(preview.result.GetRepository(), result.GetRepository()) &&
		preview.result.GetWorkspaceName() == result.GetWorkspaceName() &&
		slices.EqualFunc(preview.files, files, func(a, b openapi_client.FactoriesFactoryConfigurationFile) bool {
			return a.GetPath() == b.GetPath() && a.GetContent() == b.GetContent()
		})
}

func checkWorkspaceSetupDestinations(files []openapi_client.FactoriesFactoryConfigurationFile) error {
	directory, err := openConfigurationInputDirectory(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	for _, file := range files {
		filename := file.GetPath()
		for parent := path.Dir(filename); parent != "."; parent = path.Dir(parent) {
			info, err := directory.Lstat(parent)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return fmt.Errorf("check %s: %w", filename, err)
			}
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("unsafe template directory: %s must be a directory without symbolic links", parent)
			}
		}
		if _, err := checkConfigurationFile(directory, filename, filename, rejectConfigurationConflicts); err != nil {
			return fmt.Errorf("check template destination: %w", err)
		}
	}
	return nil
}

type workspaceSetupOutput struct {
	WorkspaceKey     string   `json:"workspace_key" yaml:"workspace_key"`
	WorkspaceURL     string   `json:"workspace_url" yaml:"workspace_url"`
	Repository       string   `json:"repository" yaml:"repository"`
	TemplateRevision string   `json:"template_revision" yaml:"template_revision"`
	ManifestPath     string   `json:"manifest_path" yaml:"manifest_path"`
	NextCommands     []string `json:"next_commands" yaml:"next_commands"`
}

func renderWorkspaceSetup(ctx core.CommandContext, result *openapi_client.FactoriesWorkspaceSetupResult) error {
	output := workspaceSetupOutput{
		WorkspaceKey:     result.GetWorkspaceKey(),
		WorkspaceURL:     result.GetWorkspaceUrl(),
		Repository:       result.GetRepository(),
		TemplateRevision: result.GetSourceSha(),
		ManifestPath:     result.GetManifestPath(),
		NextCommands: []string{
			"superplane workspace plan --workspace " + result.GetWorkspaceKey(),
			"superplane workspace apply --workspace " + result.GetWorkspaceKey(),
		},
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(output)
	}
	return ctx.Renderer.RenderText(func(out io.Writer) error {
		_, err := fmt.Fprintf(out, "✓ Created workspace %s\n  Workspace key: %s\n  Repository:    %s\n  Template:      %s\n\nEdit the files in .superplane/ if needed.\n\nPreview your changes:\n  %s\n\nApply your changes:\n  %s\n",
			terminalText(result.GetWorkspaceName()), terminalText(output.WorkspaceKey), terminalText(output.Repository), output.ManifestPath, terminalText(output.NextCommands[0]), terminalText(output.NextCommands[1]))
		return err
	})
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

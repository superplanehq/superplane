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

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

type initCommand struct {
	template    string
	repository  string
	key         string
	saveContext func(string, string, string, string) error
}

func newInitCommand(options core.BindOptions) *cobra.Command {
	c := &initCommand{saveContext: options.SaveWorkspaceInitContext}
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create an empty workspace and download its template",
		Long:  "Create an empty workspace and download its template to .superplane/. Run with --repo and --template to skip the wizard. To recover an interrupted download, pass its setup ID with --idempotency-key.",
		Args:  cobra.NoArgs,
	}
	f := cmd.Flags()
	f.StringVar(&c.template, "template", "", "registered template handle (@owner/name)")
	f.StringVar(&c.repository, "repo", "", "GitHub repository (owner/name)")
	f.StringVar(&c.key, "idempotency-key", "", "setup ID (UUID) to use or recover")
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

type workspaceSetupPreview struct {
	result *openapi_client.FactoriesWorkspaceSetupResult
	files  []openapi_client.FactoriesFactoryConfigurationFile
}

func (c *initCommand) run(ctx core.CommandContext) error {
	request := openapi_client.NewFactoriesWorkspaceSetupRequest()
	request.SetIdempotencyKey(uuid.NewString())
	if ctx.Cmd.Flags().Changed("idempotency-key") {
		key, err := uuid.Parse(c.key)
		if err != nil {
			return fmt.Errorf("--idempotency-key must be a UUID")
		}
		request.SetIdempotencyKey(key.String())
	}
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
	recoverByID := c.key != "" && repository == "" && template == ""
	if recoverByID {
		preview, response, err := previewWorkspaceSetup(ctx.Context, ctx.API, request)
		if err == nil {
			return finishWorkspaceSetup(ctx, request, preview)
		}
		if response == nil || (response.StatusCode != http.StatusNotFound && (!ctx.IsInteractive() || response.StatusCode != http.StatusUnauthorized)) {
			return err
		}
	}
	if repository != "" && template != "" {
		preview, _, err := previewWorkspaceSetup(ctx.Context, ctx.API, request)
		if err != nil {
			return err
		}
		return finishWorkspaceSetup(ctx, request, preview)
	}
	if !ctx.IsInteractive() {
		var missing []string
		if repository == "" {
			missing = append(missing, "--repo")
		}
		if template == "" {
			missing = append(missing, "--template")
		}
		return fmt.Errorf("supply %s for unattended workspace setup", strings.Join(missing, " and "))
	}

	preview, err := runWorkspaceInitWizard(ctx, request, recoverByID, c.saveContext)
	if err != nil || preview.result == nil {
		return err
	}
	request.SetRepository(preview.result.GetRepository())
	request.SetTemplate(preview.result.GetTemplate())
	return finishWorkspaceSetup(ctx, request, preview)
}

func previewWorkspaceSetup(ctx context.Context, api *openapi_client.APIClient, request *openapi_client.FactoriesWorkspaceSetupRequest) (workspaceSetupPreview, *http.Response, error) {
	result, response, err := api.FactoriesAPI.FactoriesPreviewWorkspaceSetup(ctx).Body(*request).Execute()
	if err != nil {
		return workspaceSetupPreview{}, response, err
	}
	if result.GetId() != request.GetIdempotencyKey() || result.GetSourceSha() == "" || result.GetWorkspaceName() == "" {
		return workspaceSetupPreview{}, response, fmt.Errorf("workspace setup preview is missing its setup ID, template revision, or workspace name")
	}
	files, err := validateSetupBundle(result)
	if err != nil {
		return workspaceSetupPreview{}, response, err
	}
	return workspaceSetupPreview{result: result, files: files}, response, nil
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
	result := preview.result
	if !result.GetRecovered() {
		if err := checkWorkspaceSetupDestinations(preview.files); err != nil {
			return err
		}
		key := request.GetIdempotencyKey()
		if _, err := fmt.Fprintf(ctx.Cmd.ErrOrStderr(), "Setup ID: %s\nRecover with: superplane workspace init --idempotency-key %s\n", key, key); err != nil {
			return err
		}
		request.SetSourceSha(result.GetSourceSha())
		request.SetWorkspaceName(result.GetWorkspaceName())
		created, _, err := ctx.API.FactoriesAPI.FactoriesCreateWorkspaceSetup(ctx.Context).Body(*request).Execute()
		if err != nil {
			return err
		}
		createdFiles, err := validateSetupBundle(created)
		if err != nil {
			return err
		}
		if !matchesWorkspaceSetup(preview, created, createdFiles) {
			return fmt.Errorf("the created workspace does not match the preview. Recover with --idempotency-key %s", key)
		}
		result = created
	}
	if result.GetFactoryId() == "" || result.GetWorkspaceKey() == "" || result.GetWorkspaceUrl() == "" {
		return fmt.Errorf("workspace setup response is missing the workspace ID, key, or URL")
	}
	conflicts := rejectConfigurationConflicts
	if result.GetRecovered() {
		conflicts = preserveConfigurationFiles
	}
	if err := writeConfigurationFiles(".", preview.files, conflicts); err != nil {
		return fmt.Errorf("could not download the template. Recover with --idempotency-key %s: %w", result.GetId(), err)
	}
	return renderWorkspaceSetup(ctx, result)
}

func matchesWorkspaceSetup(preview workspaceSetupPreview, result *openapi_client.FactoriesWorkspaceSetupResult, files []openapi_client.FactoriesFactoryConfigurationFile) bool {
	return preview.result.GetId() == result.GetId() &&
		preview.result.GetSourceSha() == result.GetSourceSha() &&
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
	SetupID          string   `json:"setup_id" yaml:"setup_id"`
	NextCommands     []string `json:"next_commands" yaml:"next_commands"`
}

func renderWorkspaceSetup(ctx core.CommandContext, result *openapi_client.FactoriesWorkspaceSetupResult) error {
	output := workspaceSetupOutput{
		WorkspaceKey:     result.GetWorkspaceKey(),
		WorkspaceURL:     result.GetWorkspaceUrl(),
		Repository:       result.GetRepository(),
		TemplateRevision: result.GetSourceSha(),
		ManifestPath:     result.GetManifestPath(),
		SetupID:          result.GetId(),
		NextCommands: []string{
			"superplane workspace plan --workspace " + result.GetWorkspaceKey(),
			"superplane workspace apply --workspace " + result.GetWorkspaceKey(),
		},
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(output)
	}
	return ctx.Renderer.RenderText(func(out io.Writer) error {
		action := "Created"
		if result.GetRecovered() {
			action = "Recovered"
		}
		_, err := fmt.Fprintf(out, "✓ %s workspace %s\n  Workspace key: %s\n  Repository:    %s\n  Template:      %s\n\nEdit the files in .superplane/ if needed.\n\nPreview your changes:\n  %s\n\nApply your changes:\n  %s\n",
			action, terminalText(result.GetWorkspaceName()), terminalText(output.WorkspaceKey), terminalText(output.Repository), output.ManifestPath, terminalText(output.NextCommands[0]), terminalText(output.NextCommands[1]))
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

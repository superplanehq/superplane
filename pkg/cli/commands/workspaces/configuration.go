package workspaces

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

const (
	configurationManifestPath = workspaceconfig.ManifestPath
	configurationCoverage     = workspaceconfig.Coverage
)

type configurationTarget struct {
	workspace string
}

func (t *configurationTarget) bind(cmd *cobra.Command) {
	core.BindWorkspaceFlag(cmd, &t.workspace)
}

func (t configurationTarget) resolve(ctx core.CommandContext) (string, error) {
	if ctx.Workspace != "" {
		return ctx.Workspace, nil
	}
	if ref := strings.TrimSpace(t.workspace); ref != "" {
		return ref, nil
	}
	return "", fmt.Errorf("pass --workspace or set SUPERPLANE_WORKSPACE")
}

type configurationInput struct {
	configurationTarget
	configurationFiles
	diff bool
}

type configurationFiles struct {
	file string
	root string
}

func (c *configurationInput) bind(cmd *cobra.Command) {
	c.configurationTarget.bind(cmd)
	c.configurationFiles.bind(cmd)
	cmd.Flags().BoolVar(&c.diff, "diff", false, "show all change details in the text plan")
}

func (c *configurationFiles) bind(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&c.file, "file", "f", configurationManifestPath, "Factory manifest file (- for stdin)")
	cmd.Flags().StringVar(&c.root, "root", "", "bundle root for the manifest and automation files")
}

func (c configurationFiles) readBundle(ctx core.CommandContext) (openapi_client.FactoriesFactoryConfigurationBundle, error) {
	bundle := openapi_client.NewFactoriesFactoryConfigurationBundle()
	if strings.TrimSpace(c.file) == "" {
		return *bundle, fmt.Errorf("pass -f with a Factory manifest file")
	}
	manifestPath := configurationManifestPath
	var content string
	var directory *os.Root
	var err error
	if c.file == "-" {
		var input []byte
		input, err = io.ReadAll(ctx.Cmd.InOrStdin())
		content = string(input)
	} else {
		manifestFile, absErr := filepath.Abs(c.file)
		if absErr != nil {
			return *bundle, absErr
		}
		rootPath := filepath.Dir(manifestFile)
		manifestPath = filepath.Base(manifestFile)
		if c.root != "" {
			rootPath, err = filepath.Abs(c.root)
			if err != nil {
				return *bundle, err
			}
			relative, relErr := filepath.Rel(rootPath, manifestFile)
			if relErr != nil {
				return *bundle, fmt.Errorf("resolve manifest inside --root: %w", relErr)
			}
			manifestPath, err = workspaceconfig.NormalizePath(filepath.ToSlash(relative))
			if err != nil {
				return *bundle, fmt.Errorf("manifest must be inside --root: %w", err)
			}
		}
		manifestPath, err = workspaceconfig.NormalizePath(manifestPath)
		if err != nil {
			return *bundle, fmt.Errorf("invalid manifest path: %w", err)
		}
		directory, err = openConfigurationInputDirectory(rootPath)
		if err != nil {
			return *bundle, fmt.Errorf("open manifest root for %q: %w", c.file, err)
		}
		defer directory.Close()
		content, err = readConfigurationReference(directory, manifestPath)
	}
	if err != nil {
		return *bundle, fmt.Errorf("read Factory manifest %q: %w", c.file, err)
	}
	references, err := workspaceconfig.ManifestReferences(content, manifestPath)
	if err != nil {
		return *bundle, configurationFileError{file: c.file, field: "$", cause: err}
	}
	if c.file == "-" && len(references) != 0 {
		return *bundle, configurationFileError{file: c.file, field: "stages.automations.uses", cause: fmt.Errorf("custom automation references require -f with a manifest file path")}
	}
	file := openapi_client.NewFactoriesFactoryConfigurationFile()
	file.SetPath(manifestPath)
	file.SetContent(content)
	bundle.SetManifestPath(manifestPath)
	files := []openapi_client.FactoriesFactoryConfigurationFile{*file}
	for _, reference := range references {
		content, err := readConfigurationReference(directory, reference)
		if err != nil {
			return *bundle, configurationFileError{file: reference, field: "stages.automations.uses", cause: fmt.Errorf("read custom automation: %w", err)}
		}
		if _, err := automationspec.Parse(content); err != nil {
			return *bundle, configurationFileError{file: reference, field: "$", cause: err}
		}
		file := openapi_client.NewFactoriesFactoryConfigurationFile()
		file.SetPath(reference)
		file.SetContent(content)
		files = append(files, *file)
	}
	bundle.SetFiles(files)
	return *bundle, nil
}

type configurationPlanCommand struct {
	configurationInput
}

func newConfigurationPlanCommand(options core.BindOptions) *cobra.Command {
	command := &configurationPlanCommand{}
	cmd := &cobra.Command{
		Use: "plan", Short: "Plan workspace name, stage, and automation changes",
		Long: "Plan workspace name, stage, and automation changes. Select repositories and integrations in settings.", Args: cobra.NoArgs,
	}
	command.bind(cmd)
	core.Bind(cmd, command, options)
	return cmd
}

func (c *configurationPlanCommand) Execute(ctx core.CommandContext) error {
	input, err := c.configurationInput.resolveTarget(ctx)
	if err != nil {
		return err
	}
	bundle, err := input.readBundle(ctx)
	if err != nil {
		return err
	}
	_, err = previewFactoryConfiguration(ctx, input, bundle)
	return err
}

func (c configurationInput) resolveTarget(ctx core.CommandContext) (configurationInput, error) {
	workspace, err := c.configurationTarget.resolve(ctx)
	c.workspace = workspace
	return c, err
}

func previewFactoryConfiguration(ctx core.CommandContext, input configurationInput, bundle openapi_client.FactoriesFactoryConfigurationBundle) (*openapi_client.FactoriesPlanFactoryConfigurationResponse, error) {
	body := openapi_client.NewFactoriesPlanFactoryConfigurationBody()
	body.SetBundle(bundle)
	plan, _, err := ctx.API.FactoryAPI.
		FactoriesPlanFactoryConfiguration(ctx.Context, strings.TrimSpace(input.workspace)).Body(*body).Execute()
	if err != nil {
		return nil, err
	}
	if plan == nil || plan.GetCoverage() != configurationCoverage {
		return nil, fmt.Errorf("invalid plan response: expected %s", configurationCoverage)
	}
	if err := renderConfigurationPlan(ctx, input, bundle, plan); err != nil {
		return nil, err
	}
	if len(plan.GetDiagnostics()) != 0 {
		ctx.Cmd.SilenceUsage, ctx.Cmd.SilenceErrors = true, true
		return nil, &core.ReportedError{Err: errors.New("workspace manifest has errors")}
	}
	if len(plan.GetChanges()) != 0 && strings.TrimSpace(plan.GetBaseStateToken()) == "" {
		return nil, fmt.Errorf("invalid plan response: missing base-state token")
	}
	return plan, nil
}

func renderConfigurationPlan(ctx core.CommandContext, input configurationInput, bundle openapi_client.FactoriesFactoryConfigurationBundle, plan *openapi_client.FactoriesPlanFactoryConfigurationResponse) error {
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(plan)
	}
	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		manifest := bundle.GetFiles()[0].GetContent()
		preview := newConfigurationPreview(manifest, plan.GetChanges())
		output := configurationPlanText{
			color: terminalStylesEnabled(stdout), diff: input.diff,
			manifestPath: bundle.GetManifestPath(), inputPath: input.file,
		}
		output.render(strings.TrimSpace(input.workspace), preview, plan.GetDiagnostics())
		_, err := io.WriteString(stdout, output.String())
		return err
	})
}

type configurationApplyCommand struct {
	configurationInput
	yes bool
}

func newConfigurationApplyCommand(options core.BindOptions) *cobra.Command {
	command := &configurationApplyCommand{}
	cmd := &cobra.Command{
		Use: "apply", Short: "Apply workspace name, stage, and automation changes",
		Long: "Apply workspace name, stage, and automation changes. Select repositories and integrations in settings.", Args: cobra.NoArgs,
	}
	command.bind(cmd)
	cmd.Flags().BoolVar(&command.yes, "yes", false, "apply the displayed plan without confirmation")
	core.Bind(cmd, command, options)
	return cmd
}

func (c *configurationApplyCommand) Execute(ctx core.CommandContext) error {
	input, err := c.configurationInput.resolveTarget(ctx)
	if err != nil {
		return err
	}
	bundle, err := input.readBundle(ctx)
	if err != nil {
		return err
	}
	previewCtx := ctx
	if !ctx.Renderer.IsText() {
		previewCtx.Renderer, err = core.NewRenderer(string(ctx.Renderer.Format()), ctx.Cmd.ErrOrStderr())
		if err != nil {
			return err
		}
	}
	plan, err := previewFactoryConfiguration(previewCtx, input, bundle)
	if err != nil {
		return err
	}
	if len(plan.GetChanges()) == 0 {
		if !ctx.Renderer.IsText() {
			return ctx.Renderer.Render(plan)
		}
		return nil
	}
	if !c.yes {
		if err := confirmFactoryConfiguration(ctx); err != nil {
			return err
		}
	}
	body := openapi_client.NewFactoriesApplyFactoryConfigurationBody()
	body.SetBundle(bundle)
	body.SetBaseStateToken(plan.GetBaseStateToken())
	response, _, err := ctx.API.FactoryAPI.
		FactoriesApplyFactoryConfiguration(ctx.Context, input.workspace).Body(*body).Execute()
	if err != nil {
		return err
	}
	if response == nil || response.GetCoverage() != configurationCoverage {
		return fmt.Errorf("invalid apply response: expected %s", configurationCoverage)
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(response)
	}
	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		if response.GetChanged() {
			_, err := fmt.Fprintln(stdout, "Applied workspace configuration.")
			return err
		}
		_, err := fmt.Fprintln(stdout, "No changes.")
		return err
	})
}

func confirmFactoryConfiguration(ctx core.CommandContext) error {
	if !ctx.IsInteractive() || !ctx.Renderer.IsText() {
		return fmt.Errorf("confirmation requires an interactive terminal with text output; pass --yes for noninteractive use")
	}
	if _, err := fmt.Fprint(ctx.Cmd.OutOrStdout(), "\nApply these changes? [y/N]: "); err != nil {
		return err
	}
	answer, err := bufio.NewReader(ctx.Cmd.InOrStdin()).ReadString('\n')
	if err != nil {
		return fmt.Errorf("could not read confirmation; pass --yes for noninteractive use: %w", err)
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	if answer != "y" && answer != "yes" {
		return fmt.Errorf("apply canceled")
	}
	return nil
}

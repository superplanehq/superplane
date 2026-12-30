package workspaces

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

var ErrInteractiveSetupRequired = errors.New(core.OrganizationSelectionHint)

type SetupSession struct {
	OrganizationID string
	Organizations  []cliauth.Organization
	Select         func(*core.CommandContext, string) error
	Resume         func(*core.CommandContext, cliauth.Onboarding) (*cliauth.Onboarding, string, error)
	Create         func(ctx context.Context, selection cliauth.Onboarding) (string, error)
	Open           func(ctx context.Context, selection cliauth.Onboarding, show func(string)) (cliauth.Onboarding, error)
}

type InitOptions struct {
	core.BindOptions
	Resolve func(*core.CommandContext, bool) (*SetupSession, error)
}

type initCommand struct {
	options     InitOptions
	template    string
	repository  string
	host        string
	modelSource string
}

func newInitCommand(options InitOptions) *cobra.Command {
	c := &initCommand{options: options}
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create an empty workspace and download its template",
		Long: `Create an empty workspace and download its template to .superplane/.
Run superplane auth login first. Select an organization and a repository.
Use --org or a qualified --workspace to select the organization for this command.
If required, grant repository access, complete billing, or connect an agent in the browser.
If SuperPlane offers multiple model sources, select one in the terminal.
Review the template in the terminal before you create the workspace.

Use superplane organizations list to find an organization to select.
Use superplane workspace repositories list and superplane workspace templates list
to find values for --repo and --template. Supply both flags to skip the wizard.
Use superplane model-sources list to discover source IDs and check their eligibility.
Use --model-source with a ready source ID to override the default for the new workspace.
The organization default stays the same.
If multiple sources are ready without a default, supply --model-source.
If your CLI sign-in requires browser setup, the command prints
a setup URL and exits with status 1. Open the URL within 30 minutes.
After setup, run the same command again.
If the download fails after creation, a retry can create another workspace.`,
		Args: cobra.NoArgs,
	}
	f := cmd.Flags()
	f.StringVar(&c.template, "template", "", "registered template handle (@owner/name)")
	f.StringVar(&c.repository, "repo", "", "repository (owner/name or HTTPS URL)")
	f.StringVar(&c.host, "host", "", "repository host (default github.com)")
	f.StringVar(&c.modelSource, "model-source", "", "ready model source ID for the new workspace (overrides the organization default)")
	core.BindOrganizationWorkspaceFlag(cmd)
	core.Bind(cmd, c, options.BindOptions)
	return cmd
}

func (c *initCommand) Execute(ctx core.CommandContext) error {
	err := c.run(ctx)
	if err == nil {
		return nil
	}
	var reported *core.ReportedError
	if !errors.As(err, &reported) {
		if ctx.Renderer.IsText() {
			return err
		}
		err = core.FormatCommandError(err)
		if renderErr := ctx.Renderer.Render(map[string]string{"error": err.Error()}); renderErr != nil {
			return renderErr
		}
		reported = &core.ReportedError{Err: err}
	}
	ctx.Cmd.SilenceUsage, ctx.Cmd.SilenceErrors = true, true
	return reported
}

type workspaceSetupPreview struct {
	result    *openapi_client.FactoriesWorkspaceSetupResult
	files     []openapi_client.FactoriesFactoryConfigurationFile
	originals map[string]workspaceFileSnapshot
}

func (c *initCommand) run(ctx core.CommandContext) error {
	if ctx.Config == nil {
		return errors.New("no organization selected. " + core.OrganizationSelectionHint + " To connect the CLI, run superplane connect <base-url> <api-token>.")
	}
	repository, host, err := normalizeWorkspaceRepository(c.repository, c.host)
	if err != nil {
		return err
	}
	request := openapi_client.NewFactoriesWorkspaceSetupRequest()
	if repository != "" {
		request.SetRepository(repository)
	}
	if host != workspaceconfig.GitHubRepositoryHost || c.host != "" {
		request.SetRepositoryHost(host)
	}
	template := strings.TrimSpace(c.template)
	if template != "" {
		request.SetTemplate(template)
	}
	if ctx.Cmd.Flags().Changed("model-source") {
		source := strings.TrimSpace(c.modelSource)
		if source == "" {
			return errors.New("pass a ready source ID with --model-source")
		}
		request.SetModelSource(source)
	}
	unattended := repository != "" && template != ""
	var session *SetupSession
	if c.options.Resolve != nil {
		session, err = c.options.Resolve(&ctx, unattended)
		if err != nil {
			return err
		}
	}
	if session != nil {
		selection := cliauth.Onboarding{Repository: repository, RepositoryHost: request.GetRepositoryHost()}
		if session.Resume != nil && (unattended || session.OrganizationID == "") {
			completed, link, err := session.Resume(&ctx, selection)
			if err != nil {
				return err
			}
			if link != "" {
				return renderWorkspaceHandoff(ctx, repository, link)
			}
			if completed != nil && selection.RepositoryHost == "" && completed.RepositoryHost != "" {
				request.SetRepositoryHost(completed.RepositoryHost)
			}
		}
		if session.OrganizationID == "" && (unattended || !ctx.IsInteractive()) {
			memberships := session.Organizations
			if len(memberships) > 1 || (len(memberships) == 1 && !memberships[0].PendingWorkspaceSetup) {
				return ErrInteractiveSetupRequired
			}
			return session.handoff(ctx, repository, template, request.GetRepositoryHost())
		}
	}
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

	if unattended {
		check, err := checkWorkspaceSetup(ctx, repository, request.GetRepositoryHost(), request.GetModelSource())
		if err != nil {
			return err
		}
		if check.browser != skipBrowser {
			if session == nil {
				return check.browser.requiredActionError()
			}
			return session.handoff(ctx, repository, template, request.GetRepositoryHost())
		}
		source, err := readyModelSource(check.sources, request.GetModelSource())
		if err != nil {
			return err
		}
		request.SetModelSource(source.GetId())
		preview, err := previewWorkspaceSetup(ctx.Context, ctx.API, request)
		if err != nil {
			return err
		}
		return finishWorkspaceSetup(ctx, request, preview)
	}

	preview, err := runWorkspaceInitWizard(&ctx, request, session)
	if err != nil || preview.result == nil {
		return err
	}
	request.SetRepository(preview.result.GetRepository())
	request.SetTemplate(preview.result.GetTemplate())
	return finishWorkspaceSetup(ctx, request, preview)
}

func (s *SetupSession) handoff(ctx core.CommandContext, repository, template, host string) error {
	if s.OrganizationID != "" {
		// Preview requires repository access. Check the handle before asking the user to grant it.
		catalog, _, err := ctx.API.FactoriesAPI.FactoriesListWorkspaceTemplates(ctx.Context).Execute()
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(catalog.GetTemplates(), func(item openapi_client.FactoriesWorkspaceTemplate) bool {
			return strings.EqualFold(item.GetHandle(), template)
		}) {
			return errors.New("workspace template is not registered. Run superplane workspace templates list")
		}
	}
	link, err := s.Create(ctx.Context, cliauth.Onboarding{OrganizationID: s.OrganizationID, Repository: repository, RepositoryHost: host})
	if err != nil {
		return err
	}
	return renderWorkspaceHandoff(ctx, repository, link)
}

func renderWorkspaceHandoff(ctx core.CommandContext, repository, link string) error {
	var err error
	if ctx.Renderer.IsText() {
		err = ctx.Renderer.RenderText(func(out io.Writer) error {
			_, err := fmt.Fprintf(out, "Complete workspace setup in your browser.\n\n%s\n\nAfter setup, run the same command again.\n", link)
			return err
		})
	} else {
		err = ctx.Renderer.Render(map[string]any{"status": "needs_user_action", "repository": repository, "next_action": map[string]string{"type": "open_url", "url": link}})
	}
	if err != nil {
		return err
	}
	return &core.ReportedError{Err: errors.New("complete workspace setup in your browser")}
}

type workspaceBrowserStep int

const (
	skipBrowser workspaceBrowserStep = iota
	grantRepositoryAccess
	completeBilling
	connectAgent
)

func (step workspaceBrowserStep) requiredActionError() error {
	if action := step.requiredAction(); action != "" {
		return fmt.Errorf("%s, then run superplane workspace init again", action)
	}
	return errors.New("workspace setup is incomplete")
}

func (step workspaceBrowserStep) requiredAction() string {
	switch step {
	case grantRepositoryAccess:
		return "grant repository access to this organization in SuperPlane"
	case completeBilling:
		return "ask your organization admin to complete billing setup in SuperPlane"
	case connectAgent:
		return "connect an agent in SuperPlane"
	default:
		return ""
	}
}

type workspaceSetupRequirements struct {
	browser workspaceBrowserStep
	sources *openapi_client.FactoriesWorkspaceModelSources
}

func checkWorkspaceSetup(ctx core.CommandContext, repository, host, requestedSource string) (workspaceSetupRequirements, error) {
	request := ctx.API.FactoriesAPI.FactoriesCheckWorkspaceSetup(ctx.Context).Repository(repository)
	if host != "" {
		request = request.RepositoryHost(host)
	}
	check, response, err := request.Execute()
	if err != nil {
		return workspaceSetupRequirements{}, workspaceSetupError(response, err)
	}
	// Select a repository in the terminal before opening billing or agent setup.
	result := workspaceSetupRequirements{sources: check.ModelSources}
	switch {
	case check.GetRepositoryAccessRequired():
		result.browser = grantRepositoryAccess
	case repository != "" && check.GetBillingRequired():
		result.browser = completeBilling
	case repository != "" && needsModelSourceHandoff(result.sources, requestedSource):
		result.browser = connectAgent
	case repository != "" && requestedSource != "":
		if _, err := readyModelSource(result.sources, requestedSource); err != nil {
			return workspaceSetupRequirements{}, fmt.Errorf("%w. Run %s to check model sources for this organization", err, modelSourceListCommand(ctx))
		}
	}
	return result, nil
}

func needsModelSourceHandoff(sources *openapi_client.FactoriesWorkspaceModelSources, requested string) bool {
	if !sources.GetBrowserSetupRequired() {
		return false
	}
	return requested == "" || slices.ContainsFunc(sources.GetConnectable(), func(source openapi_client.FactoriesWorkspaceModelSource) bool {
		return source.GetId() == requested
	})
}

func readyModelSource(sources *openapi_client.FactoriesWorkspaceModelSources, requested string) (*openapi_client.FactoriesWorkspaceModelSource, error) {
	ready := sources.GetReady()
	id := requested
	if id == "" {
		id = sources.GetDefaultSource()
	}
	var ids []string
	for i, source := range ready {
		if source.GetId() == id {
			return &ready[i], nil
		}
		ids = append(ids, terminalText(source.GetId()))
	}
	if requested != "" {
		if len(ids) == 0 {
			return nil, fmt.Errorf("model source %q is not ready", terminalText(requested))
		}
		return nil, fmt.Errorf("model source %q is not ready. Use --model-source with a ready source ID (%s)", terminalText(requested), strings.Join(ids, ", "))
	}
	if len(ready) == 0 {
		return nil, errors.New("no model source is ready. Ask your organization administrator to connect an agent")
	}
	if len(ready) == 1 {
		return &ready[0], nil
	}
	return nil, fmt.Errorf("use --model-source with a ready source ID (%s)", strings.Join(ids, ", "))
}

func modelSourceListCommand(ctx core.CommandContext) string {
	command := "superplane model-sources list"
	if base := workspaceCommandInstallation(ctx); base != "" {
		command += " --hostname " + core.QuoteShellArgument(base)
	}
	if org := configuredWorkspaceOrganizationID(ctx); org != "" {
		command += " --org " + core.QuoteShellArgument(org)
	}
	return command + credentialCommandArgs(ctx)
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
	if result.GetModelSource() != request.GetModelSource() {
		return workspaceSetupPreview{}, errors.New("the model source changed. Run superplane workspace init again")
	}
	host, _ := workspaceconfig.WorkspaceRepositoryHost(request.GetRepositoryHost())
	if host != workspaceconfig.GitHubRepositoryHost && host != workspaceconfig.BitbucketRepositoryHost && result.GetEnterpriseRepositoryId() == "" {
		return workspaceSetupPreview{}, errors.New("the workspace setup preview is missing its GitHub Enterprise repository ID")
	}
	if host == workspaceconfig.BitbucketRepositoryHost && result.GetBitbucketRepositoryId() == "" {
		return workspaceSetupPreview{}, errors.New("the workspace setup preview is missing its Bitbucket repository ID")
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
	directory, err := openConfigurationInputDirectory(".")
	if err != nil {
		return err
	}
	defer directory.Close()
	if err := checkWorkspaceSetupDestinations(directory, preview); err != nil {
		return err
	}
	request.SetSourceSha(preview.result.GetSourceSha())
	request.SetWorkspaceName(preview.result.GetWorkspaceName())
	if id := preview.result.GetEnterpriseRepositoryId(); id != "" {
		request.SetEnterpriseRepositoryId(id)
	}
	if id := preview.result.GetBitbucketRepositoryId(); id != "" {
		request.SetBitbucketRepositoryId(id)
	}
	created, response, err := ctx.API.FactoriesAPI.FactoriesCreateWorkspaceSetup(ctx.Context).Body(*request).Execute()
	if err != nil {
		return workspaceSetupError(response, err)
	}
	if created.GetFactoryId() == "" || created.GetWorkspaceKey() == "" || created.GetWorkspaceUrl() == "" {
		return fmt.Errorf("workspace setup response is missing the workspace ID, key, or URL")
	}
	target := created.GetFactoryId()
	var targetArgs string
	if organization := configuredWorkspaceOrganizationID(ctx); organization != "" {
		target = workspaceURL(workspaceCommandInstallation(ctx), organization, target)
		if target != "" {
			targetArgs = workspaceCommandArgs(ctx, target)
		}
	} else {
		targetArgs = workspaceIDCommandArgs(ctx, target)
	}
	if targetArgs == "" {
		return createdWorkspaceError(created, errors.New("could not build a workspace target"))
	}
	createdFiles, err := validateSetupBundle(created)
	if err != nil {
		return createdWorkspaceError(created, err)
	}
	if !matchesWorkspaceSetup(preview, created, createdFiles) {
		return createdWorkspaceError(created, fmt.Errorf("the created workspace does not match the preview"))
	}
	if err := installWorkspaceSetupFiles(directory, preview); err != nil {
		return createdWorkspaceError(created, fmt.Errorf("could not download the template: %w. Resolve the download error. Remove the empty workspace before you run superplane workspace init again", err))
	}
	return renderWorkspaceSetup(ctx, created, target, targetArgs)
}

// createdWorkspaceError tells the user which workspace exists when the download failed afterwards.
func createdWorkspaceError(result *openapi_client.FactoriesWorkspaceSetupResult, err error) error {
	return fmt.Errorf("created empty workspace %s (key %s, %s), but %w", terminalText(result.GetWorkspaceName()), terminalText(result.GetWorkspaceKey()), terminalText(result.GetWorkspaceUrl()), err)
}

func matchesWorkspaceSetup(preview workspaceSetupPreview, result *openapi_client.FactoriesWorkspaceSetupResult, files []openapi_client.FactoriesFactoryConfigurationFile) bool {
	return preview.result.GetSourceSha() == result.GetSourceSha() &&
		preview.result.GetModelSource() == result.GetModelSource() &&
		strings.EqualFold(preview.result.GetRepository(), result.GetRepository()) &&
		preview.result.GetEnterpriseRepositoryId() == result.GetEnterpriseRepositoryId() &&
		preview.result.GetBitbucketRepositoryId() == result.GetBitbucketRepositoryId() &&
		preview.result.GetWorkspaceName() == result.GetWorkspaceName() &&
		slices.EqualFunc(preview.files, files, func(a, b openapi_client.FactoriesFactoryConfigurationFile) bool {
			return a.GetPath() == b.GetPath() && a.GetContent() == b.GetContent()
		})
}

type workspaceSetupOutput struct {
	WorkspaceKey     string   `json:"workspace_key" yaml:"workspace_key"`
	WorkspaceURL     string   `json:"workspace_url" yaml:"workspace_url"`
	WorkspaceTarget  string   `json:"workspace_target" yaml:"workspace_target"`
	Repository       string   `json:"repository" yaml:"repository"`
	TemplateRevision string   `json:"template_revision" yaml:"template_revision"`
	ManifestPath     string   `json:"manifest_path" yaml:"manifest_path"`
	NextCommands     []string `json:"next_commands" yaml:"next_commands"`
}

func renderWorkspaceSetup(ctx core.CommandContext, result *openapi_client.FactoriesWorkspaceSetupResult, target, targetArgs string) error {
	output := workspaceSetupOutput{
		WorkspaceKey:     result.GetWorkspaceKey(),
		WorkspaceURL:     result.GetWorkspaceUrl(),
		WorkspaceTarget:  target,
		Repository:       result.GetRepository(),
		TemplateRevision: result.GetSourceSha(),
		ManifestPath:     result.GetManifestPath(),
		NextCommands: []string{
			"superplane workspace plan" + targetArgs,
			"superplane workspace apply" + targetArgs,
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

func normalizeWorkspaceRepository(repository, hostFlag string) (string, string, error) {
	host, valid := workspaceconfig.WorkspaceRepositoryHost(hostFlag)
	if !valid {
		return "", "", errors.New("use --host with github.com, bitbucket.org, or a GitHub Enterprise Cloud host")
	}
	if strings.TrimSpace(repository) == "" {
		return "", host, nil
	}
	name, remoteHost := workspaceRepositoryReference(repository, host)
	if name == "" || (hostFlag != "" && remoteHost != host) {
		return "", "", errors.New("use --repo with owner/name or a repository URL that matches --host")
	}
	return name, remoteHost, nil
}

func workspaceRepositoryReference(remote, defaultHost string) (string, string) {
	name := strings.TrimSpace(remote)
	host := defaultHost
	switch {
	case strings.HasPrefix(name, "git@"):
		host, name, _ = strings.Cut(strings.TrimPrefix(name, "git@"), ":")
	case strings.Contains(name, "://"):
		u, err := url.Parse(name)
		if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "ssh") {
			return "", ""
		}
		host = u.Host
		if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "ssh" && u.Port() == "22") {
			host = u.Hostname()
		}
		name = strings.TrimPrefix(u.Path, "/")
	}
	name = strings.TrimSuffix(strings.TrimSuffix(name, "/"), ".git")
	if host == "" {
		return "", ""
	}
	host, valid := workspaceconfig.WorkspaceRepositoryHost(host)
	if !valid || !workspaceconfig.ValidWorkspaceRepository(host, name) {
		return "", ""
	}
	return name, host
}

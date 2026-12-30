package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/superplanehq/superplane/pkg/cli/commands/runs"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

const (
	envHost      = "SUPERPLANE_HOST"
	envOrg       = "SUPERPLANE_ORG"
	envWorkspace = "SUPERPLANE_WORKSPACE"
)

type workspaceTarget struct{ host, org, ref string }

func parseWorkspaceTarget(raw string) (workspaceTarget, error) {
	invalid := errors.New("use a workspace key, ID, [HOST/]ORG/WORKSPACE, or workspace URL")
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return workspaceTarget{}, invalid
		}
		escaped := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
		path := make([]string, len(escaped))
		for i, part := range escaped {
			decoded, err := url.PathUnescape(part)
			if err != nil || decoded == "" || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\") {
				return workspaceTarget{}, invalid
			}
			path[i] = decoded
		}
		route := -1
		for i := 1; i+1 < len(path); i++ {
			if path[i] != "workspaces" || !validTargetPart(path[i-1]) || !validTargetPart(path[i+1]) ||
				strings.EqualFold(path[i+1], "new") || !isWorkspacePage(path[i+2:]) {
				continue
			}
			if route != -1 {
				return workspaceTarget{}, invalid
			}
			route = i
		}
		if route == -1 {
			return workspaceTarget{}, invalid
		}
		u.Path, u.RawPath = "", ""
		if route > 1 {
			u.Path = "/" + strings.Join(path[:route-1], "/")
			u.RawPath = "/" + strings.Join(escaped[:route-1], "/")
		}
		u.RawQuery, u.Fragment, u.ForceQuery = "", "", false
		return workspaceTarget{host: u.String(), org: path[route-1], ref: path[route+1]}, nil
	}

	parts := strings.Split(raw, "/")
	for _, part := range parts {
		if !validTargetPart(part) {
			return workspaceTarget{}, invalid
		}
	}
	switch len(parts) {
	case 1:
		return workspaceTarget{ref: parts[0]}, nil
	case 2:
		return workspaceTarget{org: parts[0], ref: parts[1]}, nil
	case 3:
		return workspaceTarget{host: parts[0], org: parts[1], ref: parts[2]}, nil
	default:
		return workspaceTarget{}, invalid
	}
}

func isWorkspacePage(suffix []string) bool {
	if len(suffix) == 0 {
		return true
	}
	switch suffix[0] {
	case "setup", "onboarding", "overview", "missions", "wiki", "velocity", "metrics", "more":
		return len(suffix) == 1
	case "task", "work-order", "lines":
		return len(suffix) == 2
	case "agent", "tasks", "work-orders", "line", "automations", "apps", "settings", "organization":
		return true
	default:
		return false
	}
}

func validTargetPart(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.ContainsAny(value, " \\?#\t\r\n")
}

type commandTarget struct {
	credential              ConfigContext
	selected                ConfigContext
	workspace               string
	environment             bool
	organizationSelected    bool
	organizationResolved    bool
	organizationRef         string
	organizationLookupError error
}

func resolveCommandTarget(ctx core.CommandContext) (commandTarget, error) {
	host, org := flagTarget(ctx, "hostname"), flagTarget(ctx, "org")
	workspace := flagTarget(ctx, "workspace")
	workspaceCommand := usesWorkspaceDefaults(ctx) && !isWorkspaceActive(ctx)
	if parent := ctx.Cmd.Parent(); parent != nil && parent.Name() == "workspace" &&
		(ctx.Cmd.Name() == "describe" || ctx.Cmd.Name() == "active") && len(ctx.Args) == 1 {
		if ctx.Cmd.Flags().Changed("workspace") {
			return commandTarget{}, errors.New("pass a workspace argument or --workspace, not both")
		}
		workspace = strings.TrimSpace(ctx.Args[0])
	}
	if ctx.Cmd.Flags().Changed("workspace") && workspace == "" {
		return commandTarget{}, errors.New("pass a workspace with --workspace")
	}
	installation, _ := ctx.Cmd.Flags().GetBool("installation")
	if installation && org != "" {
		return commandTarget{}, errors.New("pass --org or --installation, not both")
	}

	var explicit, environment workspaceTarget
	var err error
	if workspace != "" {
		explicit, err = parseWorkspaceTarget(workspace)
		if err != nil {
			return commandTarget{}, err
		}
		if ctx.Cmd.Annotations[core.IgnoreWorkspaceDefaults] == "true" {
			if explicit.org == "" {
				return commandTarget{}, errors.New("use [HOST/]ORG/WORKSPACE or a workspace URL to select the organization")
			}
			explicit.ref = ""
		}
	}
	if host != "" && explicit.host != "" && !compatibleHosts(host, explicit.host) {
		return commandTarget{}, errors.New("--hostname conflicts with the workspace host")
	}
	var environmentWorkspaceHost string
	envOrganization := strings.TrimSpace(os.Getenv(envOrg))
	usesEnvironmentOrg := !installation && org == "" && explicit.org == "" && envOrganization != ""
	usesWorkspaceDefault := workspace == "" && workspaceCommand && usesEnvironmentWorkspace(ctx)
	if raw := strings.TrimSpace(os.Getenv(envWorkspace)); raw != "" {
		parsed, parseErr := parseWorkspaceTarget(raw)
		if parseErr != nil && (usesWorkspaceDefault || usesEnvironmentOrg) {
			return commandTarget{}, fmt.Errorf("invalid %s: %w", envWorkspace, parseErr)
		}
		// Even an unused workspace can scope the environment organization default.
		environmentWorkspaceHost = parsed.host
		if usesWorkspaceDefault {
			environment = parsed
		}
	}
	credentialID := flagTarget(ctx, "credential-id")
	explicitHost := mostSpecificHost(explicit.host, host)
	envHostname := strings.TrimSpace(os.Getenv(envHost))
	environmentTargetHost := environment.host
	if usesEnvironmentOrg {
		// Select the installation that scopes SUPERPLANE_ORG, even without a workspace flag.
		environmentTargetHost = environmentWorkspaceHost
	}
	if environmentTargetHost != "" && envHostname != "" && !compatibleHosts(envHostname, environmentTargetHost) {
		if credentialID == "" && (explicitHost == "" ||
			(compatibleHosts(explicitHost, envHostname) && compatibleHosts(explicitHost, environmentTargetHost))) {
			return commandTarget{}, errors.New("SUPERPLANE_HOST conflicts with SUPERPLANE_WORKSPACE; pass a full installation URL with --hostname or --workspace")
		}
		// An explicit installation or credential takes precedence over SUPERPLANE_HOST.
		envHostname = ""
	}
	environmentHost := mostSpecificHost(environmentTargetHost, envHostname)
	environmentURL := normalizeBaseURL(os.Getenv(EnvURL))
	if environmentHost == "" || compatibleHosts(environmentHost, environmentURL) {
		// Use the credential's full installation URL to scope unqualified defaults.
		environmentHost = mostSpecificHost(environmentHost, environmentURL)
	}
	installationOverride := explicitHost != "" || credentialID != ""
	usesUnqualifiedEnvironmentWorkspace := environment.ref != "" && environment.host == ""
	usesHostScopedEnvironmentOrg := usesEnvironmentOrg && environmentHost != ""
	if installationOverride && !strings.Contains(environmentHost, "://") && (usesUnqualifiedEnvironmentWorkspace || usesHostScopedEnvironmentOrg) {
		// Bind environment defaults to the installation selected without command overrides.
		defaultCredential, _, err := credentialForTarget(environmentHost, "")
		if err != nil && usesUnqualifiedEnvironmentWorkspace {
			return commandTarget{}, fmt.Errorf("could not resolve the installation for SUPERPLANE_WORKSPACE; pass --workspace: %w", err)
		}
		if err != nil {
			// An explicit installation can still be used without an unresolved organization default.
			envOrganization = ""
		} else {
			environmentHost = defaultCredential.URL
		}
	}
	credentialHost := explicitHost
	if credentialID == "" && (explicitHost == "" || compatibleHosts(explicitHost, environmentHost)) {
		credentialHost = mostSpecificHost(explicitHost, environmentHost)
	}
	credential, envCredential, err := credentialForTarget(credentialHost, credentialID)
	if err != nil {
		return commandTarget{}, err
	}
	if host != "" && explicit.host != "" && (!compatibleHosts(host, credential.URL) || !compatibleHosts(explicit.host, credential.URL)) {
		return commandTarget{}, errors.New("--hostname conflicts with the workspace host")
	}
	environmentHostOverridden := environmentHost != "" && !compatibleHosts(environmentHost, credential.URL)
	if environmentHostOverridden && environment.ref != "" {
		return commandTarget{}, errors.New("SUPERPLANE_WORKSPACE belongs to a different installation; pass --workspace for the selected installation")
	}
	if environmentHostOverridden || (environmentWorkspaceHost != "" && !compatibleHosts(environmentWorkspaceHost, credential.URL)) {
		envOrganization = ""
	}
	workspaceCredential := credential
	if environment.ref != "" && firstTarget(environment.org, envOrganization) == "" && credentialID != "" {
		defaultCredential, _, err := credentialForTarget(credential.URL, "")
		if err != nil {
			return commandTarget{}, err
		}
		workspaceCredential = defaultCredential
	}
	orgRef := firstTarget(explicit.org, org, environment.org, envOrganization)
	if !installation && orgRef != "" && !envCredential && credentialID == "" {
		credential, err = savedInlineTokenForOrganization(credential, orgRef)
		if err != nil {
			return commandTarget{}, err
		}
	}
	result := commandTarget{credential: credential, selected: credential, environment: envCredential, workspace: firstTarget(explicit.ref, environment.ref)}
	if installation {
		return result, nil
	}
	if orgRef != "" {
		result.organizationSelected = true
		selected, err := resolveOrganization(ctx.Context, credential, orgRef)
		if err != nil {
			var lookup tokenOrganizationLookupError
			parent := ctx.Cmd.Parent()
			if parent != nil && parent.Name() == "workspace" && ctx.Cmd.Name() == "list" && errors.As(err, &lookup) {
				result.organizationRef = orgRef
				result.organizationLookupError = err
				return result, nil
			}
			return commandTarget{}, err
		}
		result.selected = selected
		result.organizationResolved = !strings.EqualFold(credential.OrganizationID, orgRef)
	}
	if explicit.org != "" && org != "" && !strings.EqualFold(explicit.org, org) {
		flagOrg, err := resolveOrganization(ctx.Context, result.selected, org)
		if err != nil {
			return commandTarget{}, fmt.Errorf("could not verify --org against the workspace organization: %w", err)
		}
		if flagOrg.OrganizationID != result.selected.OrganizationID {
			return commandTarget{}, errors.New("--org conflicts with the workspace organization")
		}
	}
	workspaceOrg := firstTarget(environment.org, envOrganization)
	if environment.ref != "" && workspaceOrg == "" && (org != "" || credentialID != "") {
		defaultOrganizationID := workspaceCredential.OrganizationID
		if defaultOrganizationID == "" && workspaceCredential.credentialType() == apiTokenCredential &&
			workspaceCredential.URL == result.selected.URL && workspaceCredential.APIToken == result.selected.APIToken &&
			workspaceCredential.CredentialID == result.selected.CredentialID {
			// Resolving the organization also proved the default token's scope.
			defaultOrganizationID = result.selected.OrganizationID
		}
		if defaultOrganizationID == "" || !strings.EqualFold(defaultOrganizationID, result.selected.OrganizationID) {
			if org != "" {
				return commandTarget{}, errors.New("--org conflicts with SUPERPLANE_WORKSPACE; pass --workspace for the selected organization")
			}
			return commandTarget{}, errors.New("--credential-id conflicts with SUPERPLANE_WORKSPACE; pass --workspace for the selected organization")
		}
	}
	if environment.ref != "" && org != "" && workspaceOrg != "" && !strings.EqualFold(org, workspaceOrg) {
		envOrg, err := resolveOrganization(ctx.Context, result.selected, workspaceOrg)
		if err != nil {
			return commandTarget{}, fmt.Errorf("could not verify --org against the SUPERPLANE_WORKSPACE organization; pass --workspace: %w", err)
		}
		if envOrg.OrganizationID != result.selected.OrganizationID {
			return commandTarget{}, errors.New("--org conflicts with SUPERPLANE_WORKSPACE; pass --workspace for the selected organization")
		}
	}
	if result.selected.OrganizationID != credential.OrganizationID {
		result.selected.App, result.selected.Canvas = nil, nil
		result.selected.Workspace, result.selected.Factory = nil, nil
	}
	return result, nil
}

func isWorkspaceActive(ctx core.CommandContext) bool {
	return ctx.Cmd.Name() == "active" && ctx.Cmd.Parent() != nil && ctx.Cmd.Parent().Name() == "workspace"
}

func usesWorkspaceDefaults(ctx core.CommandContext) bool {
	return ctx.Cmd.Flags().Lookup("workspace") != nil && ctx.Cmd.Annotations[core.IgnoreWorkspaceDefaults] != "true"
}

func usesEnvironmentWorkspace(ctx core.CommandContext) bool {
	if flagTarget(ctx, "automation") == "" {
		return true
	}
	// Workspace history treats --automation as a filter, not as the target.
	parent := ctx.Cmd.Parent()
	if parent == nil || parent.Name() != "runs" {
		return false
	}
	switch ctx.Cmd.Name() {
	case "list":
		return runs.ListUsesWorkspaceFlags(ctx.Cmd)
	case "describe":
		return runs.DescribeUsesWorkspaceFlags(ctx.Cmd)
	default:
		return false
	}
}

func flagTarget(ctx core.CommandContext, name string) string {
	if !ctx.Cmd.Flags().Changed(name) {
		return ""
	}
	value, _ := ctx.Cmd.Flags().GetString(name)
	return strings.TrimSpace(value)
}

func firstTarget(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

// A full installation URL constrains the scheme and path as well as the host.
func mostSpecificHost(first, second string) string {
	if strings.Contains(second, "://") && !strings.Contains(first, "://") {
		return second
	}
	return firstTarget(first, second)
}

type tokenOrganizationLookupError struct{ error }

func (e tokenOrganizationLookupError) Unwrap() error { return e.error }

func resolveOrganization(ctx context.Context, credential ConfigContext, ref string) (ConfigContext, error) {
	if credential.credentialType() == deviceCredential {
		if strings.EqualFold(credential.OrganizationID, ref) {
			return credential, nil
		}
		return describeDeviceOrganization(ctx, credential, ref)
	}
	client, err := clientForContext(credential)
	if err != nil {
		return ConfigContext{}, err
	}
	identity, _, err := client.MeAPI.MeMe(ctx).Execute()
	if err != nil {
		return ConfigContext{}, tokenOrganizationLookupError{err}
	}
	id := identity.User.GetOrganizationId()
	if strings.TrimSpace(id) == "" {
		return ConfigContext{}, tokenOrganizationLookupError{errors.New("organization id not found for authenticated user")}
	}
	if id != credential.OrganizationID {
		credential.OrganizationID, credential.OrganizationSlug, credential.Organization = id, "", ""
	}
	if strings.EqualFold(id, ref) {
		return credential, nil
	}
	slug := identity.User.GetOrganizationSlug()
	name := ""
	if slug == "" {
		// Older installations do not include the slug in the identity response.
		org, err := describeOrganization(ctx, client, id)
		if err != nil {
			return ConfigContext{}, tokenOrganizationLookupError{err}
		}
		slug, name = org.Slug, org.Name
	}
	if !strings.EqualFold(slug, ref) {
		return ConfigContext{}, fmt.Errorf("the API token does not belong to organization %q", ref)
	}
	credential.OrganizationID, credential.OrganizationSlug, credential.Organization = id, slug, name
	return credential, nil
}

func configureIdentityTarget(ctx *core.CommandContext) error {
	target, err := resolveCommandTarget(*ctx)
	if err != nil {
		return err
	}
	return target.configure(ctx)
}

func configureOrganizationTarget(ctx *core.CommandContext) error {
	target, err := resolveCommandTarget(*ctx)
	if err != nil {
		return err
	}
	installation, _ := ctx.Cmd.Flags().GetBool("installation")
	if err := target.configure(ctx); err != nil {
		return err
	}
	if shouldInferWorkspace(*ctx, target) {
		if err := target.inferWorkspace(*ctx); err != nil {
			return err
		}
		if target.workspace != "" {
			return target.configure(ctx)
		}
	}
	if !installation && target.selected.credentialType() == deviceCredential && target.selected.OrganizationID == "" {
		return errors.New("no organization selected. " + core.OrganizationSelectionHint)
	}
	return nil
}

func shouldInferWorkspace(ctx core.CommandContext, target commandTarget) bool {
	if target.workspace != "" || ctx.Config == nil || ctx.Config.GetActiveWorkspace() != "" ||
		!usesWorkspaceDefaults(ctx) {
		return false
	}
	parent := ctx.Cmd.Parent()
	if parent == nil {
		return false
	}
	switch parent.Name() + " " + ctx.Cmd.Name() {
	case "workspace active", "workspace apply", "workspace plan", "workspace export", "runs describe", "automations list":
		return false
	case "runs list":
		automation := flagTarget(ctx, "automation")
		return runs.ListUsesWorkspace(ctx, &automation)
	default:
		return flagTarget(ctx, "automation") == ""
	}
}

func (target commandTarget) configure(ctx *core.CommandContext) error {
	api, err := clientForContext(target.selected)
	if err != nil {
		return err
	}
	ctx.API, ctx.Workspace = api, target.workspace
	ctx.InstallationURL = target.selected.URL
	ctx.VerifiedOrganizationID = ""
	if target.organizationSelected && target.organizationLookupError == nil && target.selected.credentialType() == apiTokenCredential {
		ctx.VerifiedOrganizationID = target.selected.OrganizationID
	}
	if target.environment {
		ctx.Config = NewEnvironmentContext(target.selected)
	} else if target.credential.CredentialID != "" || target.credential.APIToken != "" {
		ctx.Config = &CurrentContext{context: target.selected, saved: &target.credential, organizationSelected: target.organizationSelected}
	}
	return nil
}

func clientForContext(selected ConfigContext) (*openapi_client.APIClient, error) {
	deviceSession := selected.credentialType() == deviceCredential
	config := clientConfigForURL(selected.URL, !deviceSession)
	if deviceSession {
		if _, err := cliAuthInstallationURL(selected.URL); err != nil {
			return nil, err
		}
		config.credential = &selected
		config.OrganizationID = selected.OrganizationID
	} else {
		token, err := selected.loadCredential()
		if err != nil {
			return nil, fmt.Errorf("could not load saved credentials: %w", err)
		}
		config.APIToken = token
	}
	return NewAPIClient(config), nil
}

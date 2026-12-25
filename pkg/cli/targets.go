package cli

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

const (
	envHost                 = "SUPERPLANE_HOST"
	envOrg                  = "SUPERPLANE_ORG"
	envWorkspace            = "SUPERPLANE_WORKSPACE"
	ignoreWorkspaceDefaults = "ignore-workspace-defaults"
)

type workspaceTarget struct{ host, org, ref string }

func parseWorkspaceTarget(raw string) (workspaceTarget, error) {
	invalid := errors.New("use a workspace key, ID, [HOST/]ORG/WORKSPACE, or workspace URL")
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return workspaceTarget{}, invalid
		}
		path := strings.Split(strings.Trim(u.Path, "/"), "/")
		n := len(path)
		if n < 3 || path[n-2] != "workspaces" || !validTargetPart(path[n-3]) || !validTargetPart(path[n-1]) {
			return workspaceTarget{}, invalid
		}
		if n == 3 {
			u.Path = ""
		} else {
			u.Path = "/" + strings.Join(path[:n-3], "/")
		}
		u.RawPath, u.RawQuery, u.Fragment, u.ForceQuery = "", "", "", false
		return workspaceTarget{host: u.String(), org: path[n-3], ref: path[n-1]}, nil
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

func validTargetPart(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.ContainsAny(value, " \\?#\t\r\n")
}

type commandTarget struct {
	credential  ConfigContext
	selected    ConfigContext
	workspace   string
	environment bool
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
	if workspace != "" && flagTarget(ctx, "automation") != "" && ctx.Cmd.Parent() != nil &&
		ctx.Cmd.Parent().Name() == "runs" && ctx.Cmd.Name() == "list" {
		return commandTarget{}, errors.New("pass --workspace or --automation, not both")
	}
	installation, _ := ctx.Cmd.Flags().GetBool("installation")
	if installation && org != "" {
		return commandTarget{}, errors.New("pass --org or --installation, not both")
	}

	var explicit, environment workspaceTarget
	var err error
	if workspace != "" {
		explicit, err = parseWorkspaceTarget(workspace)
	} else if raw := strings.TrimSpace(os.Getenv(envWorkspace)); workspaceCommand && raw != "" && flagTarget(ctx, "automation") == "" {
		environment, err = parseWorkspaceTarget(raw)
	}
	if err != nil {
		return commandTarget{}, err
	}
	if host != "" && explicit.host != "" && !compatibleHosts(host, explicit.host) {
		return commandTarget{}, errors.New("--hostname conflicts with the workspace host")
	}
	explicitHost := firstTarget(explicit.host, host)
	if environment.host != "" && explicitHost != "" && !compatibleHosts(explicitHost, environment.host) {
		environment = workspaceTarget{}
	}
	envHostname := strings.TrimSpace(os.Getenv(envHost))
	if environment.host != "" && envHostname != "" && !compatibleHosts(envHostname, environment.host) {
		environment = workspaceTarget{}
	}
	credential, envCredential, err := credentialForHost(firstTarget(explicitHost, environment.host, envHostname))
	if err != nil {
		return commandTarget{}, err
	}
	result := commandTarget{credential: credential, selected: credential, environment: envCredential, workspace: firstTarget(explicit.ref, environment.ref)}
	if installation {
		return result, nil
	}
	envOrganization := strings.TrimSpace(os.Getenv(envOrg))
	orgRef := firstTarget(explicit.org, org, environment.org, envOrganization)
	if orgRef != "" {
		result.selected, err = resolveOrganization(ctx.Context, credential, orgRef)
		if err != nil {
			return commandTarget{}, err
		}
	}
	if explicit.org != "" && org != "" && !contextMatchesOrgRef(result.selected, org) {
		return commandTarget{}, errors.New("--org conflicts with the workspace organization")
	}
	if org != "" && environment.org != "" && !contextMatchesOrgRef(result.selected, environment.org) {
		result.workspace = explicit.ref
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
	return ctx.Cmd.Flags().Lookup("workspace") != nil && ctx.Cmd.Annotations[ignoreWorkspaceDefaults] != "true"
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

func contextMatchesOrgRef(selected ConfigContext, ref string) bool {
	return ref != "" && (strings.EqualFold(selected.OrganizationID, ref) || strings.EqualFold(selected.OrganizationSlug, ref))
}

func resolveOrganization(ctx context.Context, credential ConfigContext, ref string) (ConfigContext, error) {
	if contextMatchesOrgRef(credential, ref) {
		return credential, nil
	}
	if credential.credentialType() == deviceCredential {
		return describeDeviceOrganization(ctx, credential, ref)
	}
	client, err := clientForContext(credential)
	if err != nil {
		return ConfigContext{}, err
	}
	org, err := tokenOrganization(ctx, client)
	if err != nil {
		return ConfigContext{}, err
	}
	credential.OrganizationID, credential.OrganizationSlug, credential.Organization = org.ID, org.Slug, org.Name
	if !contextMatchesOrgRef(credential, ref) {
		return ConfigContext{}, fmt.Errorf("the API token does not belong to organization %q", ref)
	}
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
	if !usesWorkspaceDefaults(ctx) || target.workspace != "" || ctx.Config == nil || ctx.Config.GetActiveWorkspace() != "" || flagTarget(ctx, "automation") != "" {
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
		return ctx.Config.GetActiveApp() == ""
	default:
		return true
	}
}

func (target commandTarget) configure(ctx *core.CommandContext) error {
	api, err := clientForContext(target.selected)
	if err != nil {
		return err
	}
	ctx.API, ctx.Workspace = api, target.workspace
	if target.environment {
		ctx.Config = NewEnvironmentContext(target.selected)
	} else if target.credential.CredentialID != "" || target.credential.APIToken != "" {
		ctx.Config = &CurrentContext{context: target.selected, saved: &target.credential}
	}
	return nil
}

func clientForContext(selected ConfigContext) (*openapi_client.APIClient, error) {
	config := clientConfigForURL(selected.URL)
	if selected.credentialType() == deviceCredential {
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

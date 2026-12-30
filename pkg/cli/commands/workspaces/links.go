package workspaces

import (
	"net/url"
	"strings"

	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

func configuredWorkspaceOrganizationID(ctx core.CommandContext) string {
	config := ctx.API.GetConfig()
	if org := config.DefaultHeader["x-organization-id"]; org != "" {
		return org
	}
	if config, ok := ctx.Config.(interface{ GetOrganizationID() string }); ok {
		return strings.TrimSpace(config.GetOrganizationID())
	}
	return ""
}

func workspaceOrganizationID(ctx core.CommandContext) (string, error) {
	if org := configuredWorkspaceOrganizationID(ctx); org != "" {
		return org, nil
	}
	return core.ResolveOrganizationID(ctx)
}

func WorkspaceLink(ctx core.CommandContext, workspace openapi_client.FactoriesFactory) string {
	org, err := workspaceOrganizationID(ctx)
	if err != nil {
		return ""
	}
	return WorkspaceLinkForOrganization(ctx, org, workspaceLinkSegment(workspace))
}

func workspaceLinkSegment(workspace openapi_client.FactoriesFactory) string {
	segment := strings.ToLower(workspace.GetKey())
	if segment != "" && workspace.GetUrlId() != "" {
		segment += "-" + workspace.GetUrlId()
	}
	if segment == "" {
		segment = workspace.GetId()
	}
	return segment
}

func WorkspaceLinkForOrganization(ctx core.CommandContext, org, workspace string) string {
	base, err := ctx.API.GetConfig().ServerURL(0, nil)
	if err != nil || base == "" {
		return ""
	}
	return workspaceURL(base, org, workspace)
}

func workspaceURL(base, org, workspace string) string {
	// JoinPath normalizes dot segments even after PathEscape.
	if base == "" || org == "" || org == "." || org == ".." || workspace == "" || workspace == "." || workspace == ".." {
		return ""
	}
	link, _ := url.JoinPath(base, url.PathEscape(org), "workspaces", url.PathEscape(workspace))
	return link
}

// WorkspaceLinkAndFollowupArgs resolves both targets with the same organization lookup.
func WorkspaceLinkAndFollowupArgs(ctx core.CommandContext, workspace openapi_client.FactoriesFactory) (link, args string) {
	org, err := workspaceOrganizationID(ctx)
	if err != nil {
		return "", workspaceIDCommandArgs(ctx, workspace.GetId())
	}
	link = WorkspaceLinkForOrganization(ctx, org, workspaceLinkSegment(workspace))
	if target := workspaceURL(workspaceCommandInstallation(ctx), org, workspace.GetId()); target != "" {
		args = workspaceCommandArgs(ctx, target)
	}
	return link, args
}

func workspaceIDCommandArgs(ctx core.CommandContext, id string) string {
	base := workspaceCommandInstallation(ctx)
	if base == "" || id == "" {
		return ""
	}
	return " --hostname " + core.QuoteShellArgument(base) + workspaceCommandArgs(ctx, id)
}

func workspaceCommandInstallation(ctx core.CommandContext) string {
	if ctx.InstallationURL != "" {
		return ctx.InstallationURL
	}
	base, _ := ctx.API.GetConfig().ServerURL(0, nil)
	return base
}

func workspaceCommandArgs(ctx core.CommandContext, target string) string {
	return " --workspace " + core.QuoteShellArgument(target) + credentialCommandArgs(ctx)
}

func credentialCommandArgs(ctx core.CommandContext) string {
	args := ""
	if id, _ := ctx.Cmd.Flags().GetString("credential-id"); strings.TrimSpace(id) != "" {
		args += " --credential-id " + core.QuoteShellArgument(strings.TrimSpace(id))
	}
	return args + core.ConfigFlagArgs(ctx.Cmd)
}

func TaskLink(workspaceLink, number string) string {
	if workspaceLink == "" || number == "" || number == "0" {
		return ""
	}
	return workspaceLink + "/task/" + url.PathEscape(number)
}

func StageRunLink(workspaceLink, runID string) string {
	return stageRunLink(workspaceLink, runID, "stageRun")
}

func ExactStageRunLink(workspaceLink, runID string) string {
	return stageRunLink(workspaceLink, runID, "stageRunExact")
}

func stageRunLink(workspaceLink, runID, param string) string {
	if workspaceLink == "" || runID == "" {
		return ""
	}
	return workspaceLink + "?" + url.Values{param: {runID}}.Encode()
}

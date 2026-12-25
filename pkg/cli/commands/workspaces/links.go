package workspaces

import (
	"net/url"
	"strings"

	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

func workspaceOrganizationID(ctx core.CommandContext) (string, error) {
	config := ctx.API.GetConfig()
	if org := config.DefaultHeader["x-organization-id"]; org != "" {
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
	// JoinPath normalizes dot segments even after PathEscape.
	if org == "" || org == "." || org == ".." || workspace == "" || workspace == "." || workspace == ".." {
		return ""
	}
	link, _ := url.JoinPath(base, url.PathEscape(org), "workspaces", url.PathEscape(workspace))
	return link
}

// WorkspaceFollowupArgs scopes a copied command to the resolved workspace.
func WorkspaceFollowupArgs(ctx core.CommandContext, workspaceID string) string {
	org, err := workspaceOrganizationID(ctx)
	if err != nil {
		return ""
	}
	target := WorkspaceLinkForOrganization(ctx, org, workspaceID)
	if target == "" {
		return ""
	}
	return workspaceCommandArgs(ctx, target)
}

func workspaceCommandArgs(ctx core.CommandContext, target string) string {
	args := " --workspace " + quoteShellArgument(target)
	if id, _ := ctx.Cmd.Flags().GetString("credential-id"); strings.TrimSpace(id) != "" {
		args += " --credential-id " + quoteShellArgument(strings.TrimSpace(id))
	}
	if path, _ := ctx.Cmd.Flags().GetString("config"); ctx.Cmd.Flags().Changed("config") && path != "" {
		args += " --config " + quoteShellArgument(path)
	}
	return args
}

func quoteShellArgument(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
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

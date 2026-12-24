package workspaces

import (
	"net/url"
	"strings"

	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

func WorkspaceLink(ctx core.CommandContext, workspace openapi_client.FactoriesFactory) string {
	config := ctx.API.GetConfig()
	org := config.DefaultHeader["x-organization-id"]
	if org == "" {
		var err error
		org, err = core.ResolveOrganizationID(ctx)
		if err != nil {
			return ""
		}
	}
	segment := strings.ToLower(workspace.GetKey())
	if segment != "" && workspace.GetUrlId() != "" {
		segment += "-" + workspace.GetUrlId()
	}
	if segment == "" {
		segment = workspace.GetId()
	}
	return WorkspaceLinkForOrganization(ctx, org, segment)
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

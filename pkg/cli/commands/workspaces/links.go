package workspaces

import (
	"net/url"
	"strings"

	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

func WorkspaceLink(ctx core.CommandContext, workspace openapi_client.FactoriesFactory) string {
	config := ctx.API.GetConfig()
	base, err := config.ServerURL(0, nil)
	if err != nil || base == "" {
		return ""
	}
	org := config.DefaultHeader["x-organization-id"]
	if org == "" {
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
	// JoinPath normalizes dot segments even after PathEscape.
	if org == "." || org == ".." || segment == "" || segment == "." || segment == ".." {
		return ""
	}
	link, _ := url.JoinPath(base, url.PathEscape(org), "workspaces", url.PathEscape(segment))
	return link
}

func TaskLink(workspaceLink, number string) string {
	if workspaceLink == "" || number == "" || number == "0" {
		return ""
	}
	return workspaceLink + "/task/" + url.PathEscape(number)
}

func StageRunLink(workspaceLink, runID string) string {
	if workspaceLink == "" || runID == "" {
		return ""
	}
	return workspaceLink + "?" + url.Values{"stageRun": {runID}}.Encode()
}

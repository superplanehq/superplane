package runs

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type ListRunsCommand struct {
	AppID   *string
	Limit   *int64
	Before  *string
	States  *[]string
	Results *[]string

	workspace string
	task      string
	stage     string
	status    string
	since     string
	cursor    string
	all       bool
}

var listWorkspaceFlags = []string{"workspace", "task", "stage", "status", "since", "cursor", "all"}

// ListUsesWorkspaceFlags reports whether the flags select workspace run history.
func ListUsesWorkspaceFlags(cmd *cobra.Command) bool {
	return hasAnyFlag(cmd, listWorkspaceFlags...)
}

// ListUsesWorkspace reports whether the list command will read workspace history.
func ListUsesWorkspace(ctx core.CommandContext, automation *string) bool {
	if ctx.Workspace != "" || ListUsesWorkspaceFlags(ctx.Cmd) {
		return true
	}
	if automation != nil && strings.TrimSpace(*automation) != "" {
		return false
	}
	return ctx.Config == nil || strings.TrimSpace(ctx.Config.GetActiveApp()) == ""
}

func (c *ListRunsCommand) Execute(ctx core.CommandContext) error {
	if ListUsesWorkspace(ctx, c.AppID) {
		return c.listWorkspace(ctx)
	}
	appID, err := core.ResolveAppID(ctx, *c.AppID)
	if err != nil {
		return err
	}

	request := ctx.API.CanvasRunAPI.
		CanvasesListRuns(ctx.Context, appID)

	if c.Limit != nil && *c.Limit > 0 {
		request = request.Limit(*c.Limit)
	}

	if c.Before != nil && *c.Before != "" {
		beforeTime, err := time.Parse(time.RFC3339, *c.Before)
		if err != nil {
			return fmt.Errorf("invalid --before value %q: expected RFC3339 timestamp", *c.Before)
		}
		request = request.Before(beforeTime)
	}

	if c.States != nil && len(*c.States) > 0 {
		request = request.States(*c.States)
	}

	if c.Results != nil && len(*c.Results) > 0 {
		request = request.Results(*c.Results)
	}

	response, _, err := request.Execute()
	if err != nil {
		return err
	}

	if !ctx.Renderer.IsText() {
		runs := response.GetRuns()
		summary := make([]map[string]any, len(runs))
		for i, run := range runs {
			summary[i] = runListSummary(run)
		}
		return ctx.Renderer.Render(summary)
	}

	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		runs := response.GetRuns()
		if len(runs) == 0 {
			_, err := fmt.Fprintln(stdout, "No runs found.")
			return err
		}

		writer := tabwriter.NewWriter(stdout, 0, 8, 2, ' ', 0)
		_, _ = fmt.Fprintln(writer, "ID\tNODE_ID\tCUSTOM_NAME\tSTATE\tRESULT\tEXECUTIONS\tCREATED")
		for _, run := range runs {
			nodeID, customName := runRootEventFields(run)
			_, _ = fmt.Fprintf(
				writer,
				"%s\t%s\t%s\t%s\t%s\t%d\t%s\n",
				run.GetId(),
				nodeID,
				formatRunCustomName(customName),
				formatRunState(run.GetState()),
				formatRunResult(run.GetResult()),
				len(run.GetExecutions()),
				formatRelativeTime(run.GetCreatedAt()),
			)
		}

		return writer.Flush()
	})
}

func runListSummary(run openapi_client.CanvasesCanvasRun) map[string]any {
	nodeID, customName := runRootEventFields(run)
	return map[string]any{
		"id": run.GetId(), "nodeId": nodeID, "customName": formatRunCustomName(customName),
		"state": formatRunState(run.GetState()), "result": formatRunResult(run.GetResult()),
		"executions": len(run.GetExecutions()), "createdAt": formatTimestamp(run.GetCreatedAt()),
	}
}

func runRootEventFields(run openapi_client.CanvasesCanvasRun) (nodeID, customName string) {
	rootEvent, ok := run.GetRootEventOk()
	if !ok || rootEvent == nil {
		return "", ""
	}

	return rootEvent.GetNodeId(), rootEvent.GetCustomName()
}

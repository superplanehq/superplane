package runs

import (
	"strings"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

func NewCommand(options core.BindOptions) *cobra.Command {
	root := &cobra.Command{
		Use:     "runs",
		Short:   "List, inspect, and retry automation runs",
		Aliases: []string{"run"},
	}

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List runs for a workspace or automation",
		Args:  cobra.NoArgs,
		Example: "  superplane runs list --workspace DEMO --task DEMO-7 --all\n" +
			"  superplane runs list --workspace DEMO --stage backlog --status failed --since 2h\n" +
			"  superplane runs list --automation AUTOMATION_ID -o json",
	}
	list := &ListRunsCommand{AppID: new(string), Limit: new(int64), Before: new(string), States: new([]string), Results: new([]string)}
	core.BindAutomationFlag(listCmd, list.AppID, "automation ID")
	bindWorkspaceFlag(listCmd, &list.workspace)
	listCmd.Flags().Int64Var(list.Limit, "limit", 20, "maximum number of runs per page")
	listCmd.Flags().StringVar(list.Before, "before", "", "return runs created before this RFC 3339 timestamp")
	listCmd.Flags().StringSliceVar(list.States, "state", nil, "filter automation runs by state (repeatable, e.g. STATE_STARTED)")
	listCmd.Flags().StringSliceVar(list.Results, "result", nil, "filter automation runs by result (repeatable, e.g. RESULT_FAILED)")
	listCmd.Flags().StringVar(&list.task, "task", "", "filter workspace runs by task key, number, or UUID")
	listCmd.Flags().StringVar(&list.stage, "stage", "", "filter by recorded stage key")
	listCmd.Flags().StringVar(&list.status, "status", "", "filter by status: active, queued, running, cancelling, completed, failed, or cancelled")
	listCmd.Flags().StringVar(&list.since, "since", "", "return runs created at or after this RFC 3339 timestamp or duration ago (e.g. 2h)")
	listCmd.Flags().StringVar(&list.cursor, "cursor", "", "continue a workspace run list from this cursor")
	listCmd.Flags().BoolVar(&list.all, "all", false, "read all workspace run pages")
	core.Bind(listCmd, list, options)

	describeCmd := &cobra.Command{
		Use:   "describe RUN_ID",
		Short: "Show run details and step attempts",
		Long: "Show run details and step attempts. Pass the run UUID to find its workspace in the current organization.\n" +
			"To limit the lookup to a workspace or automation, pass --workspace or --automation.",
		Args: cobra.ExactArgs(1),
		Example: "  superplane runs describe RUN_ID\n" +
			"  superplane runs describe RUN_ID --attempts\n" +
			"  superplane runs describe RUN_ID --full -o json",
	}
	describe := &DescribeRunCommand{AppID: new(string)}
	core.BindAutomationFlag(describeCmd, describe.AppID, "automation ID")
	describeCmd.Flags().StringVar(&describe.workspace, "workspace", "", "limit the lookup to a workspace key or UUID")
	describeCmd.Flags().BoolVar(&describe.attempts, "attempts", false, "show workspace run attempts")
	describeCmd.Flags().BoolVar(&describe.full, "full", false, "include run context, event, and queue details")
	core.Bind(describeCmd, describe, options)

	trace := &DescribeRunCommand{trace: true}
	traceCmd := &cobra.Command{Use: "trace RUN_ID", Short: "Show workspace run and attempt IDs", Args: cobra.ExactArgs(1), Example: "  superplane runs trace RUN_ID -o json"}
	bindWorkspaceFlag(traceCmd, &trace.workspace)
	core.Bind(traceCmd, trace, options)
	root.AddCommand(listCmd, describeCmd, traceCmd, newLogsCommand(options), newRetryCommand(options))

	return root
}

func bindWorkspaceFlag(cmd *cobra.Command, workspace *string) {
	cmd.Flags().StringVar(workspace, "workspace", "", "workspace key or UUID (default: active workspace)")
}

func useWorkspace(ctx core.CommandContext, automation *string, workspaceFlags ...string) bool {
	for _, name := range workspaceFlags {
		if ctx.Cmd.Flags().Changed(name) {
			return true
		}
	}
	if automation != nil && strings.TrimSpace(*automation) != "" {
		return false
	}
	return ctx.Config == nil || strings.TrimSpace(ctx.Config.GetActiveApp()) == ""
}

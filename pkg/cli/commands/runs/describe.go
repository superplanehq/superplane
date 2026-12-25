package runs

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type DescribeRunCommand struct {
	AppID     *string
	workspace string
	attempts  bool
	full      bool
	trace     bool
}

// DescribeUsesWorkspaceFlags reports whether the flags select workspace run details.
func DescribeUsesWorkspaceFlags(cmd *cobra.Command) bool {
	return hasAnyFlag(cmd, "workspace", "attempts", "full")
}

func (c *DescribeRunCommand) Execute(ctx core.CommandContext) error {
	if c.trace || !c.hasExplicitAutomation() || ctx.Workspace != "" || DescribeUsesWorkspaceFlags(ctx.Cmd) {
		return c.describeWorkspace(ctx)
	}
	return c.describeAutomation(ctx, strings.TrimSpace(*c.AppID))
}

func (c *DescribeRunCommand) describeAutomation(ctx core.CommandContext, appID string) error {
	runID := ctx.Args[0]
	response, httpResponse, err := ctx.API.CanvasRunAPI.
		CanvasesDescribeRun(ctx.Context, appID, runID).
		Execute()
	if err != nil {
		if !c.hasExplicitAutomation() || httpResponse == nil || httpResponse.StatusCode != http.StatusNotFound {
			return err
		}
		id, parseErr := uuid.Parse(strings.TrimSpace(runID))
		if parseErr != nil {
			return err
		}
		// The automation endpoint only describes persisted runs.
		queued, _, lookupErr := workspaces.TraceStageRun(ctx, "", id.String())
		if lookupErr != nil || queued.GetQueuedAutomationId() == "" {
			return err
		}
		return c.renderWorkspaceRun(ctx, "", id, queued)
	}

	run, ok := response.GetRunOk()
	if !ok || run == nil {
		return fmt.Errorf("run %q not found", runID)
	}

	rootEvent, _ := run.GetRootEventOk()
	hasRootEvent := rootEvent != nil && rootEvent.GetId() != ""
	executions := run.GetExecutions()
	runErrors := run.GetErrors()

	description := map[string]any{
		"id":         run.GetId(),
		"appId":      run.GetCanvasId(),
		"versionId":  run.GetVersionId(),
		"state":      formatRunState(run.GetState()),
		"result":     formatRunResult(run.GetResult()),
		"createdAt":  formatTimestamp(run.GetCreatedAt()),
		"updatedAt":  formatTimestamp(run.GetUpdatedAt()),
		"finishedAt": formatTimestamp(run.GetFinishedAt()),
		"executions": describeExecutionRefs(executions),
	}
	if hasRootEvent {
		description["rootEvent"] = rootEvent
	}
	if len(runErrors) > 0 {
		description["errors"] = runErrors
	}

	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(description)
	}

	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		writer := tabwriter.NewWriter(stdout, 0, 8, 2, ' ', 0)
		writeAlignedField(writer, "ID", run.GetId())
		if hasRootEvent {
			writeAlignedField(writer, "Custom Name", formatRunCustomName(rootEvent.GetCustomName()))
			writeAlignedField(writer, "Node ID", rootEvent.GetNodeId())
		} else if run.GetNodeId() != "" {
			writeAlignedField(writer, "Node ID", run.GetNodeId())
		}
		writeAlignedField(writer, "State", formatRunState(run.GetState()))
		writeAlignedField(writer, "Result", formatRunResult(run.GetResult()))
		writeAlignedField(writer, "Created", formatRelativeTime(run.GetCreatedAt()))
		writeAlignedField(writer, "Finished", formatRelativeTime(run.GetFinishedAt()))
		writeAlignedField(writer, "Duration", formatRunDuration(run.GetCreatedAt(), run.GetFinishedAt()))
		if len(runErrors) > 0 {
			writeAlignedField(writer, "Errors", strings.Join(runErrors, "; "))
		}

		if err := writer.Flush(); err != nil {
			return err
		}

		if hasRootEvent {
			_, _ = fmt.Fprintln(stdout, "\nEvent:")
			writeEventPayload(stdout, rootEvent.GetData())
		}

		_, _ = fmt.Fprintln(stdout)
		if len(executions) == 0 {
			_, err := fmt.Fprintln(stdout, "Executions: none")
			return err
		}

		_, _ = fmt.Fprintln(stdout, "Executions:")
		executionWriter := tabwriter.NewWriter(stdout, 0, 8, 2, ' ', 0)
		_, _ = fmt.Fprintln(executionWriter, "  ID\tNODE_ID\tSTATE\tRESULT\tCREATED")
		for _, execution := range executions {
			_, _ = fmt.Fprintf(
				executionWriter,
				"  %s\t%s\t%s\t%s\t%s\n",
				execution.GetId(),
				execution.GetNodeId(),
				formatExecutionState(execution.GetState()),
				formatExecutionResult(execution.GetResult()),
				formatRelativeTime(execution.GetCreatedAt()),
			)
		}

		return executionWriter.Flush()
	})
}

func (c *DescribeRunCommand) hasExplicitAutomation() bool {
	return c.AppID != nil && strings.TrimSpace(*c.AppID) != ""
}

func formatTimestamp(value time.Time) string {
	if value.IsZero() {
		return ""
	}

	return value.Format(time.RFC3339Nano)
}

func describeExecutionRefs(executions []openapi_client.CanvasesCanvasNodeExecutionRef) []map[string]any {
	described := make([]map[string]any, len(executions))
	for i, execution := range executions {
		described[i] = map[string]any{
			"id":        execution.GetId(),
			"nodeId":    execution.GetNodeId(),
			"state":     formatExecutionState(execution.GetState()),
			"result":    formatExecutionResult(execution.GetResult()),
			"createdAt": formatTimestamp(execution.GetCreatedAt()),
		}
	}

	return described
}

func formatRootEventPayload(data map[string]interface{}) string {
	if len(data) == 0 {
		return "-"
	}

	payload, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return "-"
	}

	return string(payload)
}

func writeAlignedField(w io.Writer, label, value string) {
	_, _ = fmt.Fprintf(w, "%s\t%s\n", label, value)
}

func writeEventPayload(w io.Writer, data map[string]interface{}) {
	formatted := formatRootEventPayload(data)
	for _, line := range strings.Split(formatted, "\n") {
		_, _ = fmt.Fprintf(w, "  %s\n", line)
	}
}

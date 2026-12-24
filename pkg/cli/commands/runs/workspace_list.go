package runs

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

func (c *ListRunsCommand) listWorkspace(ctx core.CommandContext) error {
	ref, err := workspaces.ScopedWorkspaceRef(ctx, c.workspace)
	if err != nil {
		return err
	}
	if ctx.Cmd.Flags().Changed("state") || ctx.Cmd.Flags().Changed("result") {
		return fmt.Errorf("use --status to filter workspace runs")
	}
	if ctx.Cmd.Flags().Changed("task") && strings.TrimSpace(c.task) == "" {
		return fmt.Errorf("--task requires a task key, number, or UUID")
	}
	var since, before time.Time
	if ctx.Cmd.Flags().Changed("since") {
		since, err = parseRunSince(c.since, time.Now())
		if err != nil {
			return err
		}
	}
	if c.Before != nil && *c.Before != "" {
		before, err = time.Parse(time.RFC3339, *c.Before)
		if err != nil {
			return fmt.Errorf("invalid --before value %q: expected RFC 3339 timestamp", *c.Before)
		}
	}
	if c.Limit != nil && *c.Limit <= 0 {
		return fmt.Errorf("--limit must be positive")
	}
	workspaceID := ref
	request := ctx.API.FactoriesAPI.FactoriesListFactoryStageRuns(ctx.Context, ref).WorkspaceHistory(true)
	if c.task != "" {
		request = request.WorkOrderId(c.task).TaskHistory(true)
	}
	if c.stage != "" {
		request = request.StageKey(c.stage)
	}
	if c.status != "" {
		request = request.Status(c.status)
	}
	if c.AppID != nil && strings.TrimSpace(*c.AppID) != "" {
		request = request.AutomationId(strings.TrimSpace(*c.AppID))
	}
	if c.Limit != nil {
		request = request.Limit(min(*c.Limit, 100))
	}
	if ctx.Cmd.Flags().Changed("since") {
		request = request.Since(since)
	}
	if c.Before != nil && *c.Before != "" {
		request = request.Before(before)
	}
	rows := []openapi_client.FactoriesFactoryStageRun{}
	cursor := c.cursor
	seen := map[string]bool{}
	var totalCount int64
	for {
		seen[cursor] = true
		page := request
		if cursor != "" {
			page = page.Cursor(cursor)
		}
		response, _, err := page.Execute()
		if err != nil {
			return err
		}
		rows = append(rows, response.GetRuns()...)
		if id := response.GetWorkspaceId(); id != "" {
			workspaceID = id
		}
		totalCount = response.GetTotalCount()
		cursor = response.GetNextCursor()
		if !c.all || cursor == "" {
			break
		}
		if seen[cursor] {
			return fmt.Errorf("server returned a repeated workspace run cursor")
		}
	}
	if !ctx.Renderer.IsText() {
		summaries := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			run := row.GetRun()
			summary := runListSummary(run)
			summary["automationId"] = run.GetCanvasId()
			summary["automationName"] = row.GetAutomationName()
			summary["stageKey"] = row.GetStageKey()
			summary["status"] = row.GetStatus()
			summaries = append(summaries, summary)
		}
		return ctx.Renderer.Render(map[string]any{"workspaceId": workspaceID, "runs": summaries, "totalCount": totalCount, "nextCursor": cursor})
	}
	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		writer := tabwriter.NewWriter(stdout, 0, 8, 2, ' ', 0)
		if len(rows) == 0 {
			_, _ = fmt.Fprintln(writer, "No runs found.")
		} else {
			_, _ = fmt.Fprintln(writer, "ID\tAUTOMATION ID\tSTAGE\tSTATUS\tCREATED")
			for _, row := range rows {
				run := row.GetRun()
				_, _ = fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n", run.GetId(), run.GetCanvasId(), row.GetStageKey(), row.GetStatus(), formatTimestamp(run.GetCreatedAt()))
			}
		}
		if cursor != "" {
			_, _ = fmt.Fprintln(writer, "Next cursor:", cursor)
		}
		return writer.Flush()
	})
}

func parseRunSince(value string, now time.Time) (time.Time, error) {
	if timestamp, err := time.Parse(time.RFC3339, value); err == nil {
		return timestamp, nil
	}
	if duration, err := time.ParseDuration(value); err == nil && duration > 0 {
		return now.Add(-duration), nil
	}
	return time.Time{}, fmt.Errorf("invalid --since value %q: expected a positive duration or RFC 3339 timestamp", value)
}

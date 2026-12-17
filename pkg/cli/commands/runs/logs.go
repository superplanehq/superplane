package runs

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type logsCommand struct{ workspace string }

func newLogsCommand(options core.BindOptions) *cobra.Command {
	command := &logsCommand{}
	cmd := &cobra.Command{Use: "logs RUN_ID", Short: "Read runner logs for a workspace run", Args: cobra.ExactArgs(1)}
	cmd.Flags().StringVar(&command.workspace, "workspace", "", "workspace key or UUID (default: active workspace)")
	core.Bind(cmd, command, options)
	return cmd
}

type attemptLogs struct {
	Step        string `json:"step"`
	Attempt     int    `json:"attempt"`
	ExecutionID string `json:"execution_id"`
	Status      string `json:"status"`
	Logs        string `json:"logs,omitempty"`
	Error       string `json:"error,omitempty"`
}

func (c *logsCommand) Execute(ctx core.CommandContext) error {
	ref, err := workspaces.ScopedWorkspaceRef(ctx, c.workspace)
	if err != nil {
		return err
	}
	runID, err := uuid.Parse(strings.TrimSpace(ctx.Args[0]))
	if err != nil {
		return fmt.Errorf("run ID must be a UUID")
	}
	workspaceID, err := workspaces.FindWorkspaceID(ctx, ref)
	if err != nil {
		return err
	}
	stage, _, err := workspaces.DescribeStageRun(ctx, workspaceID, runID.String())
	if err != nil {
		return err
	}
	run := stage.GetRun()
	canvasID, err := uuid.Parse(run.GetCanvasId())
	if err != nil {
		return fmt.Errorf("server returned an invalid run canvas ID")
	}
	reader, err := newRunnerLogReader(ctx, canvasID)
	if err != nil {
		return err
	}
	logs, logErr := readRunAttempts(ctx, reader, run.GetExecutions())
	if !ctx.Renderer.IsText() {
		return errors.Join(ctx.Renderer.Render(map[string]any{"run_id": runID.String(), "run_status": stage.GetStatus(), "attempts": logs}), logErr)
	}
	return errors.Join(ctx.Renderer.RenderText(func(w io.Writer) error { return writeRunLogs(w, logs) }), logErr)
}

func readRunAttempts(ctx core.CommandContext, reader runnerLogReader, executions []openapi_client.CanvasesCanvasNodeExecutionRef) ([]attemptLogs, error) {
	slices.SortStableFunc(executions, func(a, b openapi_client.CanvasesCanvasNodeExecutionRef) int {
		return cmp.Or(strings.Compare(a.GetNodeId(), b.GetNodeId()), a.GetCreatedAt().Compare(b.GetCreatedAt()), strings.Compare(a.GetId(), b.GetId()))
	})
	attempts := map[string]int{}
	seen := map[string]bool{}
	logs := []attemptLogs{}
	var logErrors error
	for _, execution := range executions {
		component := execution.GetComponentName()
		// Older execution records can lack component identity. Let the server check them.
		if component != "" && !strings.HasPrefix(component, "runner") {
			continue
		}
		id := execution.GetId()
		if seen[id] {
			continue
		}
		seen[id] = true
		step := execution.GetNodeId()
		attempts[step]++
		attempt := attemptLogs{Step: step, Attempt: attempts[step], ExecutionID: id}
		var err error
		attempt.Logs, attempt.Status, err = reader.read(ctx.Context, id)
		if err != nil {
			attempt.Error = err.Error()
			logErrors = errors.Join(logErrors, fmt.Errorf("%s attempt %d: %w", step, attempt.Attempt, err))
		}
		if attempt.Status != "not-runner" {
			logs = append(logs, attempt)
		}
	}
	return logs, logErrors
}

func writeRunLogs(w io.Writer, logs []attemptLogs) error {
	if len(logs) == 0 {
		_, err := fmt.Fprintln(w, "No runner logs for this run.")
		return err
	}
	for _, attempt := range logs {
		if _, err := fmt.Fprintf(w, "== %s (attempt %d) ==\n", attempt.Step, attempt.Attempt); err != nil {
			return err
		}
		if attempt.Logs == "" {
			if _, err := fmt.Fprintf(w, "Logs: %s\n", attempt.Status); err != nil {
				return err
			}
			continue
		}
		if err := writeLogRecords(w, attempt.Logs); err != nil {
			return err
		}
	}
	return nil
}

const runnerLogRequestTimeout = 30 * time.Second

func newRunnerLogReader(ctx core.CommandContext, canvasID uuid.UUID) (runnerLogReader, error) {
	config := ctx.API.GetConfig()
	base, err := config.ServerURL(0, nil)
	if err != nil {
		return runnerLogReader{}, err
	}
	endpoint, err := url.JoinPath(base, "api/v1/canvases", url.PathEscape(canvasID.String()), "node-executions")
	if err != nil {
		return runnerLogReader{}, err
	}
	client := http.Client{Timeout: runnerLogRequestTimeout}
	if config.HTTPClient != nil {
		client = *config.HTTPClient
	}
	client.CheckRedirect = rejectLogRedirect
	return runnerLogReader{endpoint: endpoint, client: &client, headers: config.DefaultHeader}, nil
}

func rejectLogRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

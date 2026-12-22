package automations

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type runCommand struct {
	workspaceAutomationScope
	task  string
	watch bool
}

func newRunCommand(options core.BindOptions) *cobra.Command {
	command := &runCommand{}
	cmd := &cobra.Command{Use: "run ID", Short: "Start an automation for a workspace or task", Args: cobra.ExactArgs(1),
		Long: "Start an automation once. Pass --task to start it for a specific task.\nPass --watch to follow its steps and tasks. Ctrl+C stops the local watch without canceling the run."}
	command.bind(cmd)
	cmd.Flags().StringVar(&command.task, "task", "", "task key, number, or UUID")
	cmd.Flags().BoolVar(&command.watch, "watch", false, "wait for the run result and show created tasks")
	core.Bind(cmd, command, options)
	return cmd
}

func (c *runCommand) Execute(ctx core.CommandContext) error {
	hasTask := ctx.Cmd.Flags().Changed("task")
	task := strings.TrimSpace(c.task)
	if hasTask && task == "" {
		return fmt.Errorf("--task requires a task key, number, or UUID")
	}
	ref, err := workspaces.ScopedWorkspaceRef(ctx, c.workspace)
	if err != nil {
		return err
	}
	workspace, err := workspaces.DescribeWorkspace(ctx, ref)
	if err != nil {
		return err
	}
	workspaceID := workspace.GetId()
	automation, err := findWorkspaceAutomation(ctx, workspaceID, strings.TrimSpace(ctx.Args[0]))
	if err != nil {
		return err
	}
	if !hasTask {
		if err := requireWorkspaceManualStart(ctx, workspaceID, automation); err != nil {
			return err
		}
	}
	workspaceLink := workspaces.WorkspaceLink(ctx, workspace)
	runID, err := startAutomationRun(ctx, workspaceID, automation.GetId(), task)
	if err != nil {
		return err
	}
	result := runResult{RunID: runID, Link: workspaces.StageRunLink(workspaceLink, runID), TaskOutcome: "unknown", CreatedTasks: []runTask{}}
	if !c.watch {
		if !ctx.Renderer.IsText() {
			return ctx.Renderer.Render(result)
		}
		return ctx.Renderer.RenderText(result.writeReceipt)
	}

	watchCtx, stop := signal.NotifyContext(ctx.Context, os.Interrupt)
	defer stop()
	ctx.Context = watchCtx
	progress := ctx.Cmd.ErrOrStderr()
	if ctx.Renderer.IsText() {
		progress = ctx.Cmd.OutOrStdout()
	}
	// Even if progress cannot be written, preserve the receipt in structured output.
	if err := result.writeReceipt(progress); err != nil {
		return errors.Join(result.render(ctx), err)
	}
	watchErr := result.follow(ctx, workspaceID, automation.GetId(), workspaceLink, progress)
	if watchErr != nil && watchCtx.Err() != nil {
		result.Detached = true
		_, _ = fmt.Fprintln(progress, "Detached. The remote run was not canceled.")
		watchErr = nil
	}
	if watchErr != nil {
		key := workspace.GetKey()
		if key == "" {
			key = workspaceID
		}
		result.LogsCommand = fmt.Sprintf("superplane runs logs %s --workspace %s", runID, key)
		result.Error = watchErr.Error()
	}
	return errors.Join(result.render(ctx), watchErr)
}

func requireWorkspaceManualStart(ctx core.CommandContext, workspaceID string, automation openapi_client.FactoryAutomation) error {
	details, err := describeAutomation(ctx, workspaceID, automation)
	if err != nil {
		return err
	}
	if details.Settings == nil {
		return fmt.Errorf("workspace start is unavailable: %s", details.Unavailable)
	}
	if !details.ManualStart {
		return fmt.Errorf("this automation cannot start from the workspace; it requires a task or another trigger")
	}
	return nil
}

func startAutomationRun(ctx core.CommandContext, workspaceID, automationID, task string) (string, error) {
	// A redirect can replay a POST. Do not follow it for this start request.
	config := *ctx.API.GetConfig()
	client := http.Client{Timeout: 30 * time.Second}
	if config.HTTPClient != nil {
		client = *config.HTTPClient
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	config.HTTPClient = &client
	api := openapi_client.NewAPIClient(&config)
	body := openapi_client.NewFactoriesRunFactoryCustomAutomationBody()
	if task != "" {
		body.SetWorkOrderId(task)
	}
	response, status, err := api.FactoryAPI.FactoriesRunFactoryCustomAutomation(ctx.Context, workspaceID, automationID).
		Body(*body).Execute()
	if err != nil {
		err = core.FormatCommandError(err)
		if status != nil && status.StatusCode >= 400 && status.StatusCode < 500 && status.StatusCode != http.StatusRequestTimeout {
			return "", err
		}
		return "", fmt.Errorf("could not confirm whether the run started; check the workspace run history before trying again: %w", err)
	}
	if response.GetRunId() == "" {
		return "", fmt.Errorf("the server did not return a run ID; check the workspace run history before trying again")
	}
	return response.GetRunId(), nil
}

type runTask struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Title string `json:"title"`
	Link  string `json:"link,omitempty"`
}

type runResult struct {
	RunID        string    `json:"run_id"`
	Link         string    `json:"link,omitempty"`
	Status       string    `json:"status,omitempty"`
	TaskOutcome  string    `json:"task_outcome"`
	CreatedTasks []runTask `json:"created_tasks"`
	FailedStep   string    `json:"failed_step,omitempty"`
	Failure      string    `json:"failure,omitempty"`
	LogsCommand  string    `json:"logs_command,omitempty"`
	Error        string    `json:"error,omitempty"`
	Detached     bool      `json:"detached,omitempty"`
}

func (r *runResult) writeReceipt(w io.Writer) error {
	if _, err := fmt.Fprintln(w, "Run:", r.RunID); err != nil {
		return err
	}
	if r.Link != "" {
		_, err := fmt.Fprintln(w, "Link:", r.Link)
		return err
	}
	return nil
}

func (r *runResult) render(ctx core.CommandContext) error {
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(r)
	}
	return ctx.Renderer.RenderText(func(w io.Writer) error {
		if r.FailedStep != "" {
			_, _ = fmt.Fprintln(w, "Failed step:", r.FailedStep)
		}
		if r.Failure != "" {
			_, _ = fmt.Fprintln(w, "Failure:", r.Failure)
		}
		switch r.TaskOutcome {
		case "no-task":
			_, _ = fmt.Fprintln(w, "No tasks created.")
		case "unknown":
			_, _ = fmt.Fprintln(w, "Task outcome: unknown.")
		}
		if r.LogsCommand != "" {
			_, _ = fmt.Fprintln(w, "Read logs:", r.LogsCommand)
		}
		return nil
	})
}

func (r *runResult) follow(ctx core.CommandContext, workspaceID, canvasID, workspaceLink string, progress io.Writer) error {
	seenTasks := map[string]bool{}
	seenStates := map[runProgress]bool{}
	failures := 0
	retriedFinishedRun := false
	for {
		stage, response, err := workspaces.DescribeStageRun(ctx, workspaceID, r.RunID)
		delay := time.Second
		if err != nil {
			failures++
			if !transientRunRead(response) || failures >= 4 {
				return fmt.Errorf("could not read run %s: %w", r.RunID, core.FormatCommandError(err))
			}
			delay <<= failures - 1
		} else {
			failures = 0
			run := stage.GetRun()
			if run.GetCanvasId() != canvasID {
				return fmt.Errorf("server returned a run for another automation")
			}
			r.update(stage, workspaceLink, progress, seenTasks, seenStates)
			switch r.Status {
			case "completed":
				return nil
			case "failed", "cancelled":
				return fmt.Errorf("run %s", r.Status)
			}
			if run.GetState() == "STATE_FINISHED" {
				// The API reads the status before the run details. Poll once for the final status and task outcome.
				statusIsActive := slices.Contains([]string{"queued", "running", "cancelling"}, r.Status)
				if retriedFinishedRun || !statusIsActive {
					return fmt.Errorf("run finished with an unknown result")
				}
				retriedFinishedRun = true
			}
		}
		select {
		case <-ctx.Context.Done():
			return ctx.Context.Err()
		case <-time.After(delay):
		}
	}
}

func transientRunRead(response *http.Response) bool {
	if response == nil {
		return true
	}
	code := response.StatusCode
	return code == http.StatusRequestTimeout || code == http.StatusTooManyRequests || code >= 500
}

type runProgress struct{ kind, id, state string }

func (r *runResult) update(stage openapi_client.FactoriesFactoryStageRun, workspaceLink string, progress io.Writer, seenTasks map[string]bool, seenStates map[runProgress]bool) {
	report := func(kind, id, label, state string) {
		key := runProgress{kind, id, state}
		if !seenStates[key] && state != "" {
			seenStates[key] = true
			_, _ = fmt.Fprintf(progress, "%s: %s\n", label, state)
		}
	}
	r.Status = stage.GetStatus()
	report("run", r.RunID, "Status", r.Status)
	run := stage.GetRun()
	for _, item := range run.GetQueueItems() {
		report("queue", item.GetId(), item.GetNodeId(), "queued")
	}
	for _, execution := range run.GetExecutions() {
		state := string(execution.GetState())
		result := string(execution.GetResult())
		// A runner can complete its execution while its command emits the failed channel.
		if slices.Contains(execution.GetOutputChannels(), "failed") {
			result = "RESULT_FAILED"
		}
		if result != "" && result != "RESULT_UNKNOWN" {
			state = result
		}
		step := execution.GetNodeId()
		report("step", execution.GetId(), step, strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(state, "STATE_"), "RESULT_")))
		if r.Status == "failed" && result == "RESULT_FAILED" {
			r.FailedStep = step
			r.Failure = execution.GetResultMessage()
		}
	}
	for _, task := range stage.GetCreatedTasks() {
		id := task.GetId()
		if id == "" || seenTasks[id] {
			continue
		}
		seenTasks[id] = true
		created := runTask{ID: id, Key: task.GetKey(), Title: task.GetTitle(), Link: workspaces.TaskLink(workspaceLink, task.GetNumber())}
		r.CreatedTasks = append(r.CreatedTasks, created)
		_, _ = fmt.Fprintln(progress, "Task:", created.Key, created.Title, created.Link)
	}
	switch {
	case len(r.CreatedTasks) != 0:
		r.TaskOutcome = "created"
	case stage.GetTaskOutcome() == "no-task", stage.GetTaskOutcome() == "created":
		r.TaskOutcome = stage.GetTaskOutcome()
	default:
		r.TaskOutcome = "unknown"
	}
}

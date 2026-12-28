package automations

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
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
		Long: "Start an automation once. Pass --task to start it for a specific task.\nPass --watch to follow the steps and tasks of every run. Ctrl+C stops the local watch without canceling the runs."}
	command.bind(cmd)
	cmd.Flags().StringVar(&command.task, "task", "", "task key, number, or UUID")
	cmd.Flags().BoolVar(&command.watch, "watch", false, "wait for all run results and show created tasks")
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
	started, err := startAutomationRun(ctx, workspaceID, automation.GetId(), task)
	if err != nil {
		return err
	}
	results := newRunResults(started, workspaceLink)
	if !c.watch {
		if !ctx.Renderer.IsText() {
			return results.render(ctx)
		}
		return ctx.Renderer.RenderText(results.writeReceipts)
	}

	watchCtx, stop := signal.NotifyContext(ctx.Context, os.Interrupt)
	defer stop()
	ctx.Context = watchCtx
	progress := ctx.Cmd.ErrOrStderr()
	if ctx.Renderer.IsText() {
		progress = ctx.Cmd.OutOrStdout()
	}
	// Even if progress cannot be written, preserve the receipt in structured output.
	if err := results.writeReceipts(progress); err != nil {
		return errors.Join(results.render(ctx), err)
	}
	workspaceKey := workspace.GetKey()
	if workspaceKey == "" {
		workspaceKey = workspaceID
	}
	for i := range results {
		results[i].workspaceRestart = !hasTask
		// Task starts in custom stages create line steps, which support retry by run ID.
		if !strings.HasPrefix(automation.GetColumnKey(), "custom-") {
			results[i].taskRestart = task
		}
	}
	watchErr := results.watch(ctx, workspaceID, workspaceKey, automation.GetId(), workspaceLink, progress)
	return errors.Join(results.render(ctx), watchErr)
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

func startAutomationRun(ctx core.CommandContext, workspaceID, automationID, task string) (*openapi_client.FactoriesRunFactoryCustomAutomationResponse, error) {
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
			return nil, err
		}
		return nil, fmt.Errorf("could not confirm whether the run started; check the workspace run history before trying again: %w", err)
	}
	if response.GetRunId() == "" && len(response.GetRunIds()) == 0 && response.GetQueueItemId() == "" {
		return nil, fmt.Errorf("the server did not return a run or queue item ID; check the workspace run history before trying again")
	}
	return response, nil
}

type runTask struct {
	ID    string `json:"id"`
	Key   string `json:"key"`
	Title string `json:"title"`
	Link  string `json:"link,omitempty"`
}

type runResult struct {
	RunID        string    `json:"run_id,omitempty"`
	QueueItemID  string    `json:"queue_item_id,omitempty"`
	Link         string    `json:"link,omitempty"`
	Status       string    `json:"status,omitempty"`
	TaskOutcome  string    `json:"task_outcome"`
	CreatedTasks []runTask `json:"created_tasks"`
	FailedStep   string    `json:"failed_step,omitempty"`
	Failure      string    `json:"failure,omitempty"`
	LogsCommand  string    `json:"logs_command,omitempty"`
	Error        string    `json:"error,omitempty"`
	Detached     bool      `json:"detached,omitempty"`

	taskRestart      string
	workspaceRestart bool
	exactRunLink     bool
}

// WatchRun follows a workspace run, including a run that is waiting for admission.
// It returns the latest identity and status even if the watch fails or detaches.
func WatchRun(ctx core.CommandContext, workspaceID, workspaceKey, canvasID, workspaceLink, runID, queueItemID string, progress io.Writer) (string, string, bool, error) {
	watchCtx, stop := signal.NotifyContext(ctx.Context, os.Interrupt)
	defer stop()
	ctx.Context = watchCtx
	result := runResult{RunID: runID, QueueItemID: queueItemID, TaskOutcome: "unknown", exactRunLink: true}
	if runID == "" {
		result.Status = "queued"
	}
	err := result.watch(ctx, workspaceID, workspaceKey, canvasID, workspaceLink, progress)
	return result.RunID, result.Status, result.Detached, err
}

type runResults []runResult

func newRunResults(started *openapi_client.FactoriesRunFactoryCustomAutomationResponse, workspaceLink string) runResults {
	runIDs := started.GetRunIds()
	if len(runIDs) == 0 {
		runIDs = []string{started.GetRunId()}
	}
	results := make(runResults, len(runIDs))
	for i, id := range runIDs {
		results[i] = runResult{
			RunID: id, Link: workspaces.StageRunLink(workspaceLink, id),
			TaskOutcome: "unknown", CreatedTasks: []runTask{},
		}
	}
	results[0].QueueItemID = started.GetQueueItemId()
	if results[0].RunID == "" {
		results[0].Status = "queued"
	}
	return results
}

func (rs runResults) writeReceipts(w io.Writer) error {
	for i := range rs {
		if err := rs[i].writeReceipt(w); err != nil {
			return err
		}
	}
	return nil
}

func (rs runResults) watch(ctx core.CommandContext, workspaceID, workspaceKey, canvasID, workspaceLink string, progress io.Writer) error {
	if len(rs) == 1 {
		return rs[0].watch(ctx, workspaceID, workspaceKey, canvasID, workspaceLink, progress)
	}
	var watches sync.WaitGroup
	var progressMu sync.Mutex
	watchErrors := make([]error, len(rs))
	for i := range rs {
		watches.Go(func() {
			r := &rs[i]
			output := runOutput{Writer: progress, id: r.RunID, mu: &progressMu}
			if err := r.watch(ctx, workspaceID, workspaceKey, canvasID, workspaceLink, output); err != nil {
				watchErrors[i] = fmt.Errorf("%s: %w", r.RunID, err)
			}
		})
	}
	watches.Wait()
	return errors.Join(watchErrors...)
}

type runOutput struct {
	io.Writer
	id string
	mu *sync.Mutex
}

func (w runOutput) Write(p []byte) (int, error) {
	if w.mu != nil {
		w.mu.Lock()
		defer w.mu.Unlock()
	}
	if _, err := fmt.Fprintf(w.Writer, "[%s] ", w.id); err != nil {
		return 0, err
	}
	return w.Writer.Write(p)
}

func (r *runResult) watch(ctx core.CommandContext, workspaceID, workspaceKey, canvasID, workspaceLink string, progress io.Writer) error {
	err := r.follow(ctx, workspaceID, canvasID, workspaceLink, progress)
	if err == nil {
		return nil
	}
	if ctx.Context.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		r.Detached = true
		_, _ = fmt.Fprintln(progress, "Detached. The automation was not canceled.")
		return nil
	}
	if r.RunID != "" {
		r.LogsCommand = fmt.Sprintf("superplane runs logs %s --workspace %s", r.RunID, workspaceKey)
	}
	if r.Status == "failed" && r.RunID != "" {
		switch {
		case r.workspaceRestart:
			_, _ = fmt.Fprintf(progress, "Run again in the workspace: superplane automations run %s --workspace %s\n", canvasID, workspaceKey)
		case r.taskRestart != "":
			_, _ = fmt.Fprintf(progress, "Run again for the task: superplane automations run %s --workspace %s --task %s\n", canvasID, workspaceKey, r.taskRestart)
		default:
			_, _ = fmt.Fprintf(progress, "Retry: superplane runs retry %s --workspace %s\n", r.RunID, workspaceKey)
		}
	}
	r.Error = err.Error()
	return err
}

func (r *runResult) writeReceipt(w io.Writer) error {
	if r.RunID == "" {
		_, err := fmt.Fprintln(w, "Queued:", r.QueueItemID)
		return err
	}
	if _, err := fmt.Fprintln(w, "Run:", r.RunID); err != nil {
		return err
	}
	if r.Link != "" {
		_, err := fmt.Fprintln(w, "Link:", r.Link)
		return err
	}
	return nil
}

func (rs runResults) render(ctx core.CommandContext) error {
	if !ctx.Renderer.IsText() {
		if len(rs) == 1 {
			return ctx.Renderer.Render(rs[0])
		}
		return ctx.Renderer.Render(struct {
			runResult
			Runs runResults `json:"runs"`
		}{runResult: rs[0], Runs: rs})
	}
	return ctx.Renderer.RenderText(func(w io.Writer) error {
		for i := range rs {
			output := w
			if len(rs) > 1 {
				output = runOutput{Writer: w, id: rs[i].RunID}
			}
			rs[i].writeSummary(output)
		}
		return nil
	})
}

func (r *runResult) writeSummary(w io.Writer) {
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
}

func (r *runResult) follow(ctx core.CommandContext, workspaceID, canvasID, workspaceLink string, progress io.Writer) error {
	seenTasks := map[string]bool{}
	seenStates := map[runProgress]bool{}
	failures := 0
	retriedFinishedRun := false
	for {
		stage, response, err := r.readWatchedRun(ctx, workspaceID, canvasID)
		delay := time.Second
		run := stage.GetRun()
		if err != nil {
			failures++
			if !transientRunRead(response) || failures >= 4 {
				if r.RunID == "" {
					if response != nil && response.StatusCode == http.StatusNotFound {
						r.Status = "unknown"
						return fmt.Errorf("queue item %s is no longer queued and no run was found", r.QueueItemID)
					}
					return fmt.Errorf("could not read queue item %s: %w", r.QueueItemID, core.FormatCommandError(err))
				}
				return fmt.Errorf("could not read run %s: %w", r.RunID, core.FormatCommandError(err))
			}
			delay <<= failures - 1
		} else {
			failures = 0
		}
		if err == nil && r.RunID == "" && run.GetId() == "" && stage.GetStatus() == "failed" {
			r.Status = "failed"
			_, _ = fmt.Fprintln(progress, "Status: failed")
			return fmt.Errorf("queue item %s could not start", r.QueueItemID)
		}
		if err == nil && run.GetId() != "" {
			if run.GetCanvasId() != canvasID {
				return fmt.Errorf("server returned a run for another automation")
			}
			if r.RunID == "" {
				r.RunID = run.GetId()
				r.Link = workspaces.StageRunLink(workspaceLink, r.RunID)
				if r.exactRunLink {
					r.Link = workspaces.ExactStageRunLink(workspaceLink, r.RunID)
				}
				_ = r.writeReceipt(progress)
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

func (r *runResult) readWatchedRun(ctx core.CommandContext, workspaceID, canvasID string) (openapi_client.FactoriesFactoryStageRun, *http.Response, error) {
	if r.RunID != "" {
		return workspaces.DescribeStageRun(ctx, workspaceID, r.RunID)
	}
	response, httpResponse, err := ctx.API.FactoriesAPI.FactoriesDescribeFactoryStageRun(ctx.Context, workspaceID, r.QueueItemID).
		IncludeQueued(true).ExactRun(true).Execute()
	if err != nil {
		return openapi_client.FactoriesFactoryStageRun{}, httpResponse, err
	}
	stage := response.GetRun()
	run := stage.GetRun()
	if run.GetId() == r.QueueItemID || (run.GetId() == "" && response.GetQueuedAutomationId() == canvasID) {
		return stage, httpResponse, nil
	}
	return openapi_client.FactoriesFactoryStageRun{}, httpResponse, fmt.Errorf("server did not return the requested queue item or run")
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

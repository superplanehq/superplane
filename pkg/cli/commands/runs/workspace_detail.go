package runs

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type workspaceRunDetail struct {
	ID             string                                       `json:"id,omitempty"`
	OrganizationID string                                       `json:"organizationId,omitempty"`
	WorkspaceID    string                                       `json:"workspaceId"`
	AutomationID   string                                       `json:"automationId"`
	TaskIDs        []string                                     `json:"taskIds,omitempty"`
	QueueItemID    string                                       `json:"queueItemId,omitempty"`
	Status         string                                       `json:"status"`
	CreatedAt      string                                       `json:"createdAt,omitempty"`
	UpdatedAt      string                                       `json:"updatedAt,omitempty"`
	FinishedAt     string                                       `json:"finishedAt,omitempty"`
	ParentRunID    string                                       `json:"parentRunId,omitempty"`
	Link           string                                       `json:"link,omitempty"`
	Errors         []string                                     `json:"errors,omitempty"`
	Attempts       []workspaceRunAttempt                        `json:"attempts"`
	Context        *workspaceRunContext                         `json:"context,omitempty"`
	RootEvent      *openapi_client.CanvasesCanvasEvent          `json:"rootEvent,omitempty"`
	QueueItems     []openapi_client.CanvasesCanvasNodeQueueItem `json:"queueItems,omitempty"`
}

type workspaceRunContext struct {
	AutomationName string   `json:"automationName,omitempty"`
	StageKey       string   `json:"stageKey,omitempty"`
	StageName      string   `json:"stageName,omitempty"`
	Trigger        string   `json:"trigger,omitempty"`
	InitiatorID    string   `json:"initiatorId,omitempty"`
	InitiatorName  string   `json:"initiatorName,omitempty"`
	TemplateID     string   `json:"templateId,omitempty"`
	VersionID      string   `json:"versionId,omitempty"`
	Errors         []string `json:"errors,omitempty"`
}

type workspaceRunAttempt struct {
	Step           string   `json:"step"`
	Attempt        int      `json:"attempt"`
	ExecutionID    string   `json:"executionId"`
	RunnerTaskID   string   `json:"runnerTaskId,omitempty"`
	RunnerID       string   `json:"runnerId,omitempty"`
	FleetID        string   `json:"fleetId,omitempty"`
	State          string   `json:"state"`
	Result         string   `json:"result"`
	CreatedAt      string   `json:"createdAt,omitempty"`
	UpdatedAt      string   `json:"updatedAt,omitempty"`
	CancelledAt    string   `json:"cancelledAt,omitempty"`
	Duration       string   `json:"duration,omitempty"`
	FailureReason  string   `json:"failureReason,omitempty"`
	FailureMessage string   `json:"failureMessage,omitempty"`
	ChildRunIDs    []string `json:"childRunIds,omitempty"`
}

func (c *DescribeRunCommand) describeWorkspace(ctx core.CommandContext) error {
	var ref string
	if c.trace || ctx.Workspace != "" || ctx.Cmd.Flags().Changed("workspace") {
		var err error
		ref, err = workspaces.ScopedWorkspaceRef(ctx, c.workspace)
		if err != nil {
			return err
		}
	}
	id, err := uuid.Parse(strings.TrimSpace(ctx.Args[0]))
	if err != nil {
		return fmt.Errorf("run or queue item ID must be a UUID")
	}
	response, httpResponse, err := workspaces.TraceStageRun(ctx, ref, id.String())
	if err != nil {
		if ref == "" && !c.hasExplicitAutomation() && !c.attempts && !c.full &&
			canDescribeActiveAutomation(httpResponse, err) && ctx.Config != nil {
			if appID := strings.TrimSpace(ctx.Config.GetActiveApp()); appID != "" {
				return c.describeAutomation(ctx, appID)
			}
		}
		return err
	}
	return c.renderWorkspaceRun(ctx, ref, id, response)
}

func (c *DescribeRunCommand) renderWorkspaceRun(ctx core.CommandContext, ref string, id uuid.UUID, response *openapi_client.FactoriesDescribeFactoryStageRunResponse) error {
	detail := projectWorkspaceRun(ref, response)
	if c.hasExplicitAutomation() && !strings.EqualFold(strings.TrimSpace(*c.AppID), detail.AutomationID) {
		return fmt.Errorf("run or queue item %q does not belong to automation %q", id, strings.TrimSpace(*c.AppID))
	}
	if c.trace && detail.ID != "" && detail.OrganizationID != "" {
		detail.Link = workspaces.ExactStageRunLink(workspaces.WorkspaceLinkForOrganization(ctx, detail.OrganizationID, detail.WorkspaceID), detail.ID)
	}
	if c.full && detail.ID != "" {
		stage := response.GetRun()
		run := stage.GetRun()
		detail.Context = &workspaceRunContext{
			AutomationName: stage.GetAutomationName(), StageKey: stage.GetStageKey(), StageName: stage.GetStageName(),
			Trigger: stage.GetTrigger(), InitiatorID: stage.GetInitiatorId(), InitiatorName: stage.GetInitiatorName(),
			TemplateID: stage.GetTemplateId(), VersionID: run.GetVersionId(), Errors: detail.Errors,
		}
		detail.RootEvent, _ = run.GetRootEventOk()
		detail.QueueItems = run.GetQueueItems()
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(detail)
	}
	return ctx.Renderer.RenderText(detail.writeText)
}

func canDescribeActiveAutomation(response *http.Response, err error) bool {
	if response == nil {
		return false
	}
	if response.StatusCode == http.StatusNotFound {
		return true
	}
	var apiErr *openapi_client.GenericOpenAPIError
	if response.StatusCode != http.StatusForbidden || !errors.As(err, &apiErr) {
		return false
	}
	// The UUID route gates only the Factories feature.
	var status openapi_client.GooglerpcStatus
	return json.Unmarshal(apiErr.Body(), &status) == nil && status.GetMessage() == "required experimental feature is not enabled"
}

func projectWorkspaceRun(workspaceID string, response *openapi_client.FactoriesDescribeFactoryStageRunResponse) workspaceRunDetail {
	stage := response.GetRun()
	run := stage.GetRun()
	trace := response.GetTrace()
	if trace.GetWorkspaceId() != "" {
		workspaceID = trace.GetWorkspaceId()
	}
	detail := workspaceRunDetail{
		ID: run.GetId(), AutomationID: run.GetCanvasId(), OrganizationID: trace.GetOrganizationId(), WorkspaceID: workspaceID,
		TaskIDs: trace.GetTaskIds(), Status: stage.GetStatus(), QueueItemID: trace.GetQueueItemId(),
		CreatedAt: formatTimestamp(run.GetCreatedAt()), UpdatedAt: formatTimestamp(run.GetUpdatedAt()), FinishedAt: formatTimestamp(run.GetFinishedAt()),
		Attempts: projectRunAttempts(run.GetExecutions(), trace.GetAttempts()), Errors: run.GetErrors(),
	}
	parent := run.GetParent()
	detail.ParentRunID = parent.GetId()
	if detail.QueueItemID != "" {
		detail.AutomationID = response.GetQueuedAutomationId()
		detail.CreatedAt = formatTimestamp(trace.GetQueuedAt())
		detail.Status = "queued"
	}
	return detail
}

func projectRunAttempts(executions []openapi_client.CanvasesCanvasNodeExecutionRef, correlations []openapi_client.FactoriesFactoryStageRunAttempt) []workspaceRunAttempt {
	byID := make(map[string]openapi_client.FactoriesFactoryStageRunAttempt, len(correlations))
	for _, correlation := range correlations {
		byID[correlation.GetExecutionId()] = correlation
	}
	slices.SortFunc(executions, func(a, b openapi_client.CanvasesCanvasNodeExecutionRef) int {
		return cmp.Or(a.GetCreatedAt().Compare(b.GetCreatedAt()), strings.Compare(a.GetId(), b.GetId()))
	})
	counts := map[string]int{}
	attempts := make([]workspaceRunAttempt, 0, len(executions))
	for _, execution := range executions {
		step, id := execution.GetNodeId(), execution.GetId()
		counts[step]++
		correlation := byID[id]
		created, updated, cancelled := execution.GetCreatedAt(), execution.GetUpdatedAt(), correlation.GetCancelledAt()
		result := formatExecutionResult(execution.GetResult())
		switch {
		case correlation.GetCompletionStatus() == "canceled":
			result = "Cancelled"
		case slices.Contains(execution.GetOutputChannels(), "failed"):
			result = "Failed"
		}
		attempt := workspaceRunAttempt{
			Step: step, Attempt: counts[step], ExecutionID: id,
			RunnerTaskID: correlation.GetRunnerTaskId(), RunnerID: correlation.GetRunnerId(), FleetID: correlation.GetFleetId(),
			State: formatExecutionState(execution.GetState()), Result: result,
			CreatedAt: formatTimestamp(created), UpdatedAt: formatTimestamp(updated), CancelledAt: formatTimestamp(cancelled),
		}
		finished := correlation.GetFinishedAt()
		if attempt.State == "Finished" && !created.IsZero() && !finished.IsZero() && !finished.Before(created) {
			attempt.Duration = finished.Sub(created).String()
		}
		if result == "Failed" {
			reason := strings.TrimPrefix(string(execution.GetResultReason()), "RESULT_REASON_")
			if reason != "OK" {
				attempt.FailureReason = strings.ToLower(reason)
			}
			attempt.FailureMessage = cmp.Or(execution.GetResultMessage(), correlation.GetFailureMessage())
		}
		for _, child := range execution.GetRuns() {
			attempt.ChildRunIDs = append(attempt.ChildRunIDs, child.GetId())
		}
		attempts = append(attempts, attempt)
	}
	return attempts
}

func (d workspaceRunDetail) writeText(stdout io.Writer) error {
	w := tabwriter.NewWriter(stdout, 0, 8, 2, ' ', 0)
	writeFields := func(fields ...string) {
		for i := 0; i < len(fields); i += 2 {
			if fields[i+1] != "" {
				writeAlignedField(w, fields[i], fields[i+1])
			}
		}
	}
	writeFields("Run ID", d.ID, "Queue item ID", d.QueueItemID, "Status", d.Status, "Organization ID", d.OrganizationID,
		"Workspace ID", d.WorkspaceID, "Automation ID", d.AutomationID, "Task IDs", strings.Join(d.TaskIDs, ", "),
		"Created", d.CreatedAt, "Updated", d.UpdatedAt, "Finished", d.FinishedAt, "Parent run ID", d.ParentRunID, "Run link", d.Link,
		"Errors", strings.Join(d.Errors, "; "))
	if d.Context != nil {
		c := d.Context
		writeFields("Automation", c.AutomationName, "Stage", c.StageKey, "Stage name", c.StageName, "Trigger", c.Trigger,
			"Initiator", c.InitiatorName, "Initiator ID", c.InitiatorID, "Template ID", c.TemplateID, "Version ID", c.VersionID)
	}
	for _, attempt := range d.Attempts {
		_, _ = fmt.Fprintf(w, "\n%s (attempt %d)\n", attempt.Step, attempt.Attempt)
		writeFields("Execution ID", attempt.ExecutionID, "State", attempt.State, "Result", attempt.Result,
			"Created", attempt.CreatedAt, "Updated", attempt.UpdatedAt, "Cancelled", attempt.CancelledAt,
			"Duration", attempt.Duration, "Failure reason", attempt.FailureReason, "Failure message", attempt.FailureMessage,
			"Runner task ID", attempt.RunnerTaskID, "Runner ID", attempt.RunnerID, "Fleet ID", attempt.FleetID,
			"Child run IDs", strings.Join(attempt.ChildRunIDs, ", "))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if d.RootEvent != nil {
		_, _ = fmt.Fprintf(stdout, "\nEvent %s:\n", d.RootEvent.GetId())
		writeEventPayload(stdout, d.RootEvent.GetData())
	}
	for _, item := range d.QueueItems {
		_, _ = fmt.Fprintf(stdout, "\nQueue item %s (%s, %s):\n", item.GetId(), item.GetNodeId(), formatTimestamp(item.GetCreatedAt()))
		writeEventPayload(stdout, item.GetInput())
	}
	return nil
}

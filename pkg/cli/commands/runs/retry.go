package runs

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/commands/automations"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type retryCommand struct {
	workspace string
	watch     bool
}

func newRetryCommand(options core.BindOptions) *cobra.Command {
	command := &retryCommand{}
	cmd := &cobra.Command{Use: "retry RUN_ID", Short: "Retry a workspace run", Args: cobra.ExactArgs(1)}
	bindWorkspaceFlag(cmd, &command.workspace)
	cmd.Flags().BoolVar(&command.watch, "watch", false, "wait for the new run to finish")
	core.Bind(cmd, command, options)
	return cmd
}

type retryReceipt struct {
	RetriedRunID string `json:"retried_run_id"`
	RunID        string `json:"run_id,omitempty"`
	QueueItemID  string `json:"queue_item_id,omitempty"`
	Link         string `json:"link,omitempty"`
	Status       string `json:"status,omitempty"`
	Detached     bool   `json:"detached,omitempty"`
}

func (c *retryCommand) Execute(ctx core.CommandContext) error {
	ref, err := workspaces.ScopedWorkspaceRef(ctx, c.workspace)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(strings.TrimSpace(ctx.Args[0]))
	if err != nil {
		return fmt.Errorf("run ID must be a UUID")
	}
	workspaceID, err := workspaces.FindWorkspaceID(ctx, ref)
	if err != nil {
		return err
	}
	started, err := requestRunRetry(ctx, workspaceID, id.String())
	if err != nil {
		return err
	}
	receipt := retryReceipt{RetriedRunID: started.GetRetriedRunId(), RunID: started.GetRunId(), QueueItemID: started.GetQueueItemId(), Link: started.GetLink()}
	var workspaceLink string
	if receipt.Link == "" && (c.watch || receipt.RunID != "") {
		workspaceLink = workspaces.WorkspaceLink(ctx, openapi_client.FactoriesFactory{Id: &workspaceID})
		receipt.Link = workspaces.ExactStageRunLink(workspaceLink, receipt.RunID)
	}
	if !c.watch {
		if ctx.Renderer.IsText() {
			return ctx.Renderer.RenderText(receipt.write)
		}
		return ctx.Renderer.Render(receipt)
	}

	progress := ctx.Cmd.ErrOrStderr()
	if ctx.Renderer.IsText() {
		progress = ctx.Cmd.OutOrStdout()
	}
	if err := receipt.write(progress); err != nil {
		if !ctx.Renderer.IsText() {
			return errors.Join(ctx.Renderer.Render(receipt), err)
		}
		return err
	}
	receipt.RunID, receipt.Status, receipt.Detached, err = automations.WatchRun(ctx, workspaceID, ref, started.GetAutomationId(), workspaceLink, receipt.RunID, receipt.QueueItemID, progress)
	if receipt.Link == "" {
		receipt.Link = workspaces.ExactStageRunLink(workspaceLink, receipt.RunID)
	}
	if !ctx.Renderer.IsText() {
		return errors.Join(ctx.Renderer.Render(receipt), err)
	}
	return err
}

func (r retryReceipt) write(w io.Writer) error {
	if _, err := fmt.Fprintln(w, "Retried run:", r.RetriedRunID); err != nil {
		return err
	}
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

func requestRunRetry(ctx core.CommandContext, workspaceID, runID string) (*openapi_client.FactoriesRetryFactoryStageRunResponse, error) {
	// A redirect can replay a POST. Make only one retry request.
	config := *ctx.API.GetConfig()
	client := http.Client{Timeout: 30 * time.Second}
	if config.HTTPClient != nil {
		client = *config.HTTPClient
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	config.HTTPClient = &client
	api := openapi_client.NewAPIClient(&config)
	started, response, err := api.FactoriesAPI.FactoriesRetryFactoryStageRun(ctx.Context, workspaceID, runID).Execute()
	if err != nil {
		err = core.FormatCommandError(err)
		if response != nil && response.StatusCode >= 400 && response.StatusCode < 500 && response.StatusCode != http.StatusRequestTimeout {
			return nil, err
		}
		return nil, fmt.Errorf("could not confirm whether the retry started; check the workspace run history before trying again: %w", err)
	}
	if started.GetRetriedRunId() != runID || (started.GetRunId() == "" && started.GetQueueItemId() == "") {
		return nil, fmt.Errorf("the server did not return a retry receipt; check the workspace run history before trying again")
	}
	return started, nil
}

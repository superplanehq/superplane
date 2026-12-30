package pulls

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/google/go-github/v84/github"
	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

func publishPullRequestCheckRun(ctx context.Context, client *common.Client, state *reviewCheckState) error {
	target := state.checkRunTarget()
	if target.ID == 0 {
		// GitHub may have accepted creation before the worker saved its receipt.
		opts := &github.ListCheckRunsOptions{CheckName: &state.Configuration.Context, Filter: github.Ptr("all"), ListOptions: github.ListOptions{PerPage: 100}}
		var match *github.CheckRun
		for {
			runs, response, err := client.ListCheckRunsForRef(ctx, state.Configuration.Repository, state.SHA, opts)
			if err != nil {
				return fmt.Errorf("find assessment check run: %w", err)
			}
			for _, run := range runs.CheckRuns {
				if len(state.Retired) > 0 && state.CheckRun != nil && run.GetID() == state.CheckRun.ID {
					continue
				}
				if run.GetExternalID() == target.ExternalID && run.GetHeadSHA() == state.SHA && run.GetName() == state.Configuration.Context {
					// Prefer a late running creation over an earlier completed recovery.
					if match == nil || run.GetStatus() != "completed" {
						match = run
					}
				}
			}
			if match != nil && match.GetStatus() != "completed" || response == nil || response.NextPage == 0 {
				break
			}
			opts.Page = response.NextPage
		}
		if match != nil {
			target.ID = match.GetID()
		}
	}
	status := "in_progress"
	var conclusion *string
	if state.State != "pending" {
		status = "completed"
		conclusion = github.Ptr("failure")
		if state.State == "success" {
			conclusion = github.Ptr("success")
		}
		if state.Configuration.Context == CodeReviewCheckName && state.State == "neutral" {
			conclusion = github.Ptr("neutral")
		}
		if state.Configuration.Context == FeedbackCheckName && state.Configuration.followsRunnerStep() && state.State != "success" {
			conclusion = github.Ptr("neutral")
		}
	}
	resultURL := state.resultURL()
	summary := state.Description
	title := state.Configuration.Context
	if title == CodeReviewCheckName {
		title = state.Description
		if details := reviewDetailsURL(resultURL); details != "" {
			resultURL = details
			const assets = "https://raw.githubusercontent.com/superplanehq/superplane/main/pkg/components/runner/review/assets/"
			summary += "\n\n[![View in SuperPlane](" + assets + "view.svg)](" + details + "?view=task) &nbsp; " +
				"[![Retrigger](" + assets + "retrigger.svg)](" + details + "?retrigger=review)"
		}
	} else if resultURL != "" {
		summary += "\n\n[View SuperPlane run](" + resultURL + ")"
	}
	output := &github.CheckRunOutput{Title: &title, Summary: &summary}
	if target.ID != 0 {
		_, _, err := client.UpdateCheckRun(ctx, state.Configuration.Repository, target.ID, github.UpdateCheckRunOptions{
			Name: state.Configuration.Context, Status: &status, Conclusion: conclusion, DetailsURL: &resultURL, Output: output,
		})
		if err != nil {
			return fmt.Errorf("update assessment check run: %w", err)
		}
		return nil
	}
	run, _, err := client.CreateCheckRun(ctx, state.Configuration.Repository, github.CreateCheckRunOptions{
		Name: state.Configuration.Context, HeadSHA: state.SHA, ExternalID: &target.ExternalID,
		Status: &status, Conclusion: conclusion, DetailsURL: &resultURL, Output: output,
	})
	if err != nil {
		return fmt.Errorf("create assessment check run: %w", err)
	}
	if run.GetID() == 0 {
		return fmt.Errorf("GitHub returned no check run ID")
	}
	target.ID = run.GetID()
	return nil
}

// run().url selects a run in the canvas. Open the run inspector directly.
func reviewDetailsURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	run, err := uuid.Parse(u.Query().Get("run"))
	if err != nil || !strings.Contains(u.Path, "/automations/") {
		return ""
	}
	u.RawQuery, u.Fragment = "", ""
	return u.JoinPath("runs", url.PathEscape(run.String())).String()
}

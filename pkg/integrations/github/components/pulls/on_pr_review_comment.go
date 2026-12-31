package pulls

import (
	"fmt"
	"net/http"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

type OnPRReviewComment struct{}

func (p *OnPRReviewComment) Name() string {
	return "github.onPRReviewComment"
}

func (p *OnPRReviewComment) Label() string {
	return "On PR Review Comment"
}

func (p *OnPRReviewComment) Description() string {
	return "Listen to pull request review comment events"
}

func (p *OnPRReviewComment) Documentation() string {
	return `The On PR Review Comment trigger starts a workflow execution when review comments are created or edited on pull requests.

The content filter checks the current comment body. Adding a matching mention in an edit can start a run. For comments that require a mention, removing it does not start a run. Each matching edit remains eligible. The comment scope and author filters also apply to edits.

When review submissions are enabled, this trigger also accepts submitted reviews. Edits to submitted reviews do not start a run.

## Use Cases

- **Code review automation**: React to line-level review comments
- **Review workflows**: Trigger follow-up workflows when a review is submitted
- **Notification systems**: Notify teams when new review comments are posted

## Configuration

- **Repository**: Select the GitHub repository to monitor
- **Content Filter**: Optional filter on comment/review body. Mentions that start with @ match as an exact GitHub username. Other values are regular expressions.
- **Include Review Submissions**: Also start a run when a pull request review is submitted
- **Comment Scope**: All comments, or replies only
- **Ignore Bots**: Skip comments and reviews written by GitHub Apps and bots
- **Allowed Bots**: React to comments and reviews from these GitHub Apps or bots even when they do not match the content filter. Enter the bot login, for example coderabbitai.

## Event Data

This trigger handles two GitHub webhook events:
- **pull_request_review_comment**: created and edited line-level code review comments (` + "`comment`" + ` and ` + "`pull_request`" + `)
- **pull_request_review**: submitted review comments (` + "`review`" + ` and ` + "`pull_request`" + `)

SuperPlane passes through the full GitHub webhook payload under data.

Common expression paths:
- PR number: ` + "`root().data.pull_request.number`" + `
- Branch name: ` + "`root().data.pull_request.head.ref`" + `
- Head SHA: ` + "`root().data.pull_request.head.sha`" + `
- Review comment body: ` + "`root().data.comment.body`" + ` (pull_request_review_comment)
- Review submission body: ` + "`root().data.review.body`" + ` (pull_request_review)

The Example Data below shows the pull_request_review_comment shape. A pull_request_review submission replaces ` + "`comment`" + ` with a ` + "`review`" + ` object instead, e.g.:

` + "```json" + `
{
  "action": "submitted",
  "review": {
    "id": 987654321,
    "body": "LGTM! Nice cleanup on the title rename.",
    "state": "approved",
    "html_url": "` + common.DotCom().RepoURL("acme-labs/snaketoy") + `/pull/42#pullrequestreview-987654321",
    "user": { "login": "jules-ramirez" }
  },
  "pull_request": { "number": 42, "html_url": "` + common.DotCom().RepoURL("acme-labs/snaketoy") + `/pull/42" }
}
` + "```" + `

## Webhook Setup

This trigger automatically sets up a GitHub webhook when configured. The webhook is managed by SuperPlane and will be cleaned up when the trigger is removed.`
}

func (p *OnPRReviewComment) Icon() string {
	return "github"
}

func (p *OnPRReviewComment) Color() string {
	return "gray"
}

func (p *OnPRReviewComment) Configuration() []configuration.Field {
	return prReviewCommentConfigurationFields()
}

func (p *OnPRReviewComment) Setup(ctx core.TriggerContext) error {
	config, err := decodePRCommentConfiguration(ctx.Configuration)
	if err != nil {
		return err
	}

	webhookConfig := common.WebhookConfiguration{
		EventTypes: []string{"pull_request_review_comment", "pull_request_review"},
	}
	if !config.includeReviewSubmissions() {
		webhookConfig.EventTypes = nil
		webhookConfig.EventType = "pull_request_review_comment"
	}

	return setupPRCommentTrigger(ctx, webhookConfig)
}

func (p *OnPRReviewComment) Hooks() []core.Hook {
	return []core.Hook{}
}

func (p *OnPRReviewComment) HandleHook(ctx core.TriggerHookContext) (map[string]any, error) {
	return nil, nil
}

func (p *OnPRReviewComment) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	ctx = common.WithWebhookLogger(ctx, p.Name())
	ctx.Logger.Infof("Received GitHub webhook")

	config, err := decodePRCommentConfiguration(ctx.Configuration)
	if err != nil {
		ctx.Logger.Errorf("Failed to decode configuration: %v", err)
		return http.StatusInternalServerError, nil, fmt.Errorf("failed to decode configuration: %w", err)
	}

	eventType, err := extractGitHubEventType(ctx.Headers)
	if err != nil {
		ctx.Logger.Errorf("Failed to extract GitHub event type: %v", err)
		return http.StatusBadRequest, nil, fmt.Errorf("failed to extract GitHub event type: %w", err)
	}

	if eventType != "pull_request_review_comment" && eventType != "pull_request_review" {
		ctx.Logger.Infof("Ignoring event - event type %q is not a pull_request_review_comment or pull_request_review event", eventType)
		return http.StatusOK, nil, nil
	}

	data, code, err := verifyAndParseWebhookData(ctx)
	if err != nil {
		ctx.Logger.Errorf("Failed to verify and parse webhook data: %v", err)
		return code, nil, fmt.Errorf("failed to verify and parse webhook data: %w", err)
	}

	if !isExpectedPRCommentAction(eventType, data) {
		action, _ := common.ExtractAction(data)
		ctx.Logger.Infof("Ignoring event - action %q is not supported", action)
		return http.StatusOK, nil, nil
	}

	if eventType == "pull_request_review" && !config.includeReviewSubmissions() {
		ctx.Logger.Info("Ignoring event - review submissions are disabled")
		return http.StatusOK, nil, nil
	}

	if eventType == "pull_request_review_comment" &&
		config.commentScope() == prCommentScopeReplies &&
		!isReviewReply(data) {
		ctx.Logger.Info("Ignoring event - comment is not a reply")
		return http.StatusOK, nil, nil
	}

	ignore, bypassFilter := prCommentAuthorDecision(config, eventType, data, connectedGitHubAppLogins(ctx.Integration, data))
	if ignore {
		ctx.Logger.Info("Ignoring event - author is excluded")
		return http.StatusOK, nil, nil
	}

	matched := bypassFilter
	if !bypassFilter {
		matched, code, err = applyPRCommentContentFilter(config.ContentFilter, eventType, data)
		if err != nil {
			ctx.Logger.Errorf("Failed to apply PR comment content filter: %v", err)
			return code, nil, fmt.Errorf("failed to apply PR comment content filter: %w", err)
		}
	} else {
		ctx.Logger.Info("Author bypasses the content filter")
	}

	if !matched {
		ctx.Logger.Info("Ignoring event - content filter did not match")
		return http.StatusOK, nil, nil
	}

	authorized, err := prFeedbackAuthorAuthorized(ctx, config.Repository, eventType, data, bypassFilter)
	if err != nil {
		return http.StatusInternalServerError, nil, err
	}
	if !authorized {
		ctx.Logger.Info("Ignoring event - author access is not confirmed")
		return http.StatusOK, nil, nil
	}

	if err := ctx.Events.Emit("github.prReviewComment", data); err != nil {
		ctx.Logger.Errorf("Failed to emit event: %v", err)
		return http.StatusInternalServerError, nil, fmt.Errorf("error emitting event: %v", err)
	}

	return http.StatusOK, nil, nil
}

func (p *OnPRReviewComment) Cleanup(ctx core.TriggerContext) error {
	return nil
}

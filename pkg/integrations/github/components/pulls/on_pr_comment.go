package pulls

import (
	"fmt"
	"net/http"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

type OnPRComment struct{}

func (p *OnPRComment) Name() string {
	return "github.onPRComment"
}

func (p *OnPRComment) Label() string {
	return "On PR Comment"
}

func (p *OnPRComment) Description() string {
	return "Listen to PR conversation comment events"
}

func (p *OnPRComment) Documentation() string {
	return `The On PR Comment trigger starts a workflow execution when comments are created or edited in a pull request conversation.

The content filter checks the current comment body. Adding a matching mention in an edit can start a run. For comments that require a mention, removing it does not start a run. Each matching edit remains eligible.

## Use Cases

- **Command processing**: Process slash commands in PR conversation comments (e.g., /deploy, /test)
- **Bot interactions**: Respond to comments with automated actions
- **Notification systems**: Notify teams when important PR conversation comments are added

## Configuration

- **Repository**: Select the GitHub repository to monitor
- **Content Filter**: Optional filter on comments. Mentions that start with @ match as an exact GitHub username. Other values are regular expressions.
- **Ignore Bots**: Skip comments written by GitHub Apps and bots
- **Allowed Bots**: React to comments from these GitHub Apps or bots even when the comment does not match the content filter. Enter the bot login, for example coderabbitai.

## Event Data

Each comment event includes:
- **comment**: Comment information including body, author, created timestamp
- **issue**: Issue/PR information; for this trigger it is always a pull request issue
- **repository**: Repository information
- **sender**: User who created or edited the comment

SuperPlane passes through the full GitHub webhook payload under data for the issue_comment event type.

Common expression paths:
- PR number: ` + "`root().data.issue.number`" + `
- PR title: ` + "`root().data.issue.title`" + `
- PR URL: ` + "`root().data.issue.pull_request.html_url`" + `
- Comment body: ` + "`root().data.comment.body`" + `

## Webhook Setup

This trigger automatically sets up a GitHub webhook when configured. The webhook is managed by SuperPlane and will be cleaned up when the trigger is removed.`
}

func (p *OnPRComment) Icon() string {
	return "github"
}

func (p *OnPRComment) Color() string {
	return "gray"
}

func (p *OnPRComment) Configuration() []configuration.Field {
	return prCommentConfigurationFields()
}

func (p *OnPRComment) Setup(ctx core.TriggerContext) error {
	return setupPRCommentTrigger(ctx, common.WebhookConfiguration{EventType: "issue_comment"})
}

func (p *OnPRComment) Hooks() []core.Hook {
	return []core.Hook{}
}

func (p *OnPRComment) HandleHook(ctx core.TriggerHookContext) (map[string]any, error) {
	return nil, nil
}

func (p *OnPRComment) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	ctx = common.WithWebhookLogger(ctx, p.Name())
	ctx.Logger.Infof("Received GitHub webhook")

	config, err := decodePRCommentConfiguration(ctx.Configuration)
	if err != nil {
		ctx.Logger.Errorf("Failed to decode configuration: %v", err)
		return http.StatusInternalServerError, nil, err
	}

	eventType, err := extractGitHubEventType(ctx.Headers)
	if err != nil {
		ctx.Logger.Errorf("Failed to extract GitHub event type: %v", err)
		return http.StatusBadRequest, nil, fmt.Errorf("failed to extract GitHub event type: %w", err)
	}

	if eventType != "issue_comment" {
		ctx.Logger.Infof("Ignoring event - event type %q is not a issue_comment event", eventType)
		return http.StatusOK, nil, nil
	}

	data, code, err := verifyAndParseWebhookData(ctx)
	if err != nil {
		ctx.Logger.Errorf("Failed to verify and parse webhook data: %v", err)
		return code, nil, err
	}

	if !isPRIssueComment(data) {
		ctx.Logger.Info("Ignoring event - it is not attached to a pull request")
		return http.StatusOK, nil, nil
	}

	if !isExpectedPRCommentAction(eventType, data) {
		action, _ := common.ExtractAction(data)
		ctx.Logger.Infof("Ignoring event - action %q is not supported", action)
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
			return code, nil, err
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

	if err := ctx.Events.Emit("github.prComment", data); err != nil {
		ctx.Logger.Errorf("Failed to emit event: %v", err)
		return http.StatusInternalServerError, nil, fmt.Errorf("error emitting event: %v", err)
	}

	return http.StatusOK, nil, nil
}

func (p *OnPRComment) Cleanup(ctx core.TriggerContext) error {
	return nil
}

package issues

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

type AddIssueAssignee struct{}

type AddIssueAssigneeConfiguration struct {
	Repository  string   `json:"repository" mapstructure:"repository"`
	IssueNumber string   `json:"issueNumber" mapstructure:"issueNumber"`
	Assignees   []string `json:"assignees" mapstructure:"assignees"`
}

func (c *AddIssueAssignee) Name() string {
	return "github.addIssueAssignee"
}

func (c *AddIssueAssignee) Label() string {
	return "Add Issue Assignee"
}

func (c *AddIssueAssignee) Description() string {
	return "Add assignees to a GitHub issue"
}

func (c *AddIssueAssignee) Documentation() string {
	return `The Add Issue Assignee component adds one or more assignees to an existing GitHub issue without affecting existing assignees.

## Use Cases

- **Auto-assignment**: Automatically assign issues to team members based on workflow triggers
- **Escalation**: Add additional assignees when issues require attention from specific people
- **On-call routing**: Assign issues to the current on-call engineer

## Configuration

- **Repository**: Select the GitHub repository containing the issue
- **Issue Number**: The issue number to add assignees to (supports expressions)
- **Assignees**: List of GitHub usernames to assign to the issue

## Output

Returns the updated issue object with all current information.`
}

func (c *AddIssueAssignee) Icon() string {
	return "github"
}

func (c *AddIssueAssignee) Color() string {
	return "gray"
}

func (c *AddIssueAssignee) OutputChannels(configuration any) []core.OutputChannel {
	return []core.OutputChannel{core.DefaultOutputChannel}
}

func (c *AddIssueAssignee) Configuration() []configuration.Field {
	return []configuration.Field{
		{
			Name:     "repository",
			Label:    "Repository",
			Type:     configuration.FieldTypeIntegrationResource,
			Required: true,
			TypeOptions: &configuration.TypeOptions{
				Resource: &configuration.ResourceTypeOptions{
					Type:           "repository",
					UseNameAsValue: true,
				},
			},
		},
		{
			Name:        "issueNumber",
			Label:       "Issue Number",
			Type:        configuration.FieldTypeString,
			Required:    true,
			Description: "The issue number to add assignees to",
		},
		{
			Name:        "assignees",
			Label:       "Assignees",
			Type:        configuration.FieldTypeList,
			Required:    true,
			Description: "GitHub usernames to assign (e.g. octocat)",
			TypeOptions: &configuration.TypeOptions{
				List: &configuration.ListTypeOptions{
					ItemLabel: "Assignee",
					ItemDefinition: &configuration.ListItemDefinition{
						Type: configuration.FieldTypeString,
					},
				},
			},
		},
	}
}

func (c *AddIssueAssignee) Setup(ctx core.SetupContext) error {
	var config AddIssueAssigneeConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return fmt.Errorf("failed to decode configuration: %w", err)
	}

	if config.Repository == "" {
		return errors.New("repository is required")
	}

	if config.IssueNumber == "" {
		return errors.New("issue number is required")
	}

	if len(config.Assignees) == 0 {
		return errors.New("at least one assignee is required")
	}

	return common.EnsureRepoInMetadata(
		ctx.Metadata,
		ctx.Integration,
		ctx.HTTP,
		ctx.Configuration,
	)
}

func (c *AddIssueAssignee) Execute(ctx core.ExecutionContext) error {
	result, err := c.Call(core.ActionCallFromExecution(ctx))
	if err != nil {
		return err
	}
	return ctx.ExecutionState.Emit(core.DefaultOutputChannel.Name, "github.issue", []any{result})
}

func (c *AddIssueAssignee) Call(ctx core.ActionCallContext) (any, error) {
	var config AddIssueAssigneeConfiguration
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return nil, &core.ActionInputError{Err: fmt.Errorf("failed to decode configuration: %w", err)}
	}

	issueNumber, err := strconv.Atoi(config.IssueNumber)
	if err != nil {
		return nil, &core.ActionInputError{Err: fmt.Errorf("issue number is not a number: %v", err)}
	}

	client, err := common.NewClient(ctx.Integration, ctx.HTTP)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize GitHub client: %w", err)
	}

	issue, _, err := client.AddIssueAssignees(ctx.Context, config.Repository, issueNumber, common.SanitizeAssignees(config.Assignees))
	if err != nil {
		return nil, fmt.Errorf("failed to add assignees to issue: %w", err)
	}

	return issue, nil
}

func (c *AddIssueAssignee) HandleWebhook(ctx core.WebhookRequestContext) (int, *core.WebhookResponseBody, error) {
	return 200, nil, nil
}

func (c *AddIssueAssignee) Cancel(ctx core.ExecutionContext) error {
	return nil
}

func (c *AddIssueAssignee) Cleanup(ctx core.SetupContext) error {
	return nil
}

func (c *AddIssueAssignee) Hooks() []core.Hook {
	return []core.Hook{}
}

func (c *AddIssueAssignee) HandleHook(ctx core.ActionHookContext) error {
	return nil
}

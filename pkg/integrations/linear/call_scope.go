package linear

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/core"
)

func emitCall(ctx core.ExecutionContext, payloadType string, call func(core.ActionCallContext) (any, error)) error {
	result, err := call(core.ActionCallFromExecution(ctx))
	if err != nil {
		return err
	}
	return ctx.ExecutionState.Emit(core.DefaultOutputChannel.Name, payloadType, []any{result})
}

func inputError(message string) error {
	return &core.ActionInputError{Err: errors.New(message)}
}

var ErrPartialLabelMutation = errors.New("Linear applied some label changes before the action failed")

func labelMutationError(changed bool, err error) error {
	if changed {
		return fmt.Errorf("%w: %w", ErrPartialLabelMutation, err)
	}
	return err
}

func (c *Client) scopedIssue(reference string, scope IssueScope) (*Issue, error) {
	if err := scope.Validate(); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	issue, err := c.GetIssue(reference)
	if err != nil {
		return nil, err
	}
	if issue.ID == "" || !scope.Contains(*issue) {
		return nil, inputError("issue is outside the selected scope")
	}
	return issue, nil
}

func (c *Client) requireProjectTeam(project, team string) error {
	project = strings.TrimSpace(project)
	if project == "" {
		return nil
	}
	teams, err := c.ProjectTeamIDs([]string{project})
	if err != nil {
		return err
	}
	if !slices.Contains(teams, team) {
		return inputError("project is outside the selected team")
	}
	return nil
}

type childResource string

const (
	commentResource    childResource = "comment"
	attachmentResource childResource = "attachment"
)

func (c *Client) requireChildIssue(resource childResource, id, issueReference string) error {
	issueReference = strings.TrimSpace(issueReference)
	if issueReference == "" {
		return nil
	}
	query := fmt.Sprintf(`query ChildIssue($id: String!) { %s(id: $id) { id issue { id identifier } } }`, resource)
	var result map[string]*struct {
		ID    string        `json:"id"`
		Issue *CommentIssue `json:"issue"`
	}
	if err := c.execute(query, map[string]any{"id": id}, &result); err != nil {
		return err
	}
	child := result[string(resource)]
	if child == nil || !strings.EqualFold(child.ID, id) || child.Issue == nil ||
		(!strings.EqualFold(child.Issue.ID, issueReference) && !strings.EqualFold(child.Issue.Identifier, issueReference)) {
		return inputError("resource does not belong to the supplied issue")
	}
	return nil
}

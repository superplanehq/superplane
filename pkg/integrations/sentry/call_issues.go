package sentry

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/superplanehq/superplane/pkg/core"
)

func (*GetIssue) Call(ctx core.ActionCallContext) (any, error) {
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	issue, err := checkedIssue(client, callText(ctx, "issueId"), callText(ctx, "project"))
	if err != nil {
		return nil, err
	}
	issue.Events, err = client.ListIssueEvents(issue.ID)
	if err != nil {
		return nil, err
	}
	return issue, nil
}

func (*EnrichIssue) Call(ctx core.ActionCallContext) (any, error) {
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	issue, err := checkedIssue(client, callText(ctx, "issueId"), callText(ctx, "project"))
	if err != nil {
		return nil, err
	}
	event, partial, eventErr := client.preferredIssueEvent(issue.ID)
	warnings := []string{}
	switch {
	case eventErr != nil || event == nil:
		warnings = append(warnings, "Sentry did not return an issue event.")
	case !event.HasStack():
		warnings = append(warnings, "The available issue event has no stack trace.")
	}
	if partial {
		warnings = append(warnings, "Sentry did not return one of the requested event versions.")
	}
	return map[string]any{
		"issue": issue, "event": diagnosticEvent(issue, event),
		"description": IssueDescription(issue, event), "warnings": warnings,
	}, nil
}

func (*UpdateIssue) Call(ctx core.ActionCallContext) (any, error) {
	input := ctx.Configuration.(map[string]any)
	patch := map[string]any{}
	for _, field := range []string{"status", "priority", "hasSeen", "isPublic", "isSubscribed"} {
		if value, ok := input[field]; ok {
			patch[field] = value
		}
	}
	assignee := callText(ctx, "assignedTo")
	if _, ok := input["assignedTo"]; ok {
		patch["assignedTo"] = assignee
	}
	if len(patch) == 0 {
		return nil, inputError("Supply at least one issue field to update.")
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	issue, err := checkedIssue(client, callText(ctx, "issueId"), callText(ctx, "project"))
	if err != nil {
		return nil, err
	}
	if assignee != "" {
		if issue.Project == nil {
			return nil, inputError("The Sentry issue has no project.")
		}
		if err := validateProjectTarget(client, issue.Project.Slug, assignee); err != nil {
			return nil, err
		}
	}
	return client.updateSingleIssue(issue.ID, patch)
}

var githubRepository = regexp.MustCompile(`^[A-Za-z0-9_-]+/[A-Za-z0-9_.-]+$`)

func (*LinkGitHubIssue) Call(ctx core.ActionCallContext) (any, error) {
	integrationID := callText(ctx, "githubIntegrationId")
	repo := callText(ctx, "repo")
	issueNumber, err := strconv.Atoi(callText(ctx, "externalIssue"))
	if err != nil || issueNumber <= 0 || !githubRepository.MatchString(repo) || !sentryID.MatchString(integrationID) {
		return nil, inputError("Enter a GitHub integration ID, an owner/repository name, and a positive issue number.")
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	issue, err := checkedIssue(client, callText(ctx, "issueId"), callText(ctx, "project"))
	if err != nil {
		return nil, err
	}
	integration, err := client.getOrganizationIntegration(integrationID)
	if err != nil {
		return nil, err
	}
	if integration.ID != integrationID || integration.Provider.Key != "github" || !strings.EqualFold(integration.Status, "active") {
		return nil, inputError("The GitHub integration is unavailable in the selected Sentry organization.")
	}
	allowed, err := client.integrationHasRepository(integrationID, repo)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, inputError("The GitHub integration does not have access to the repository.")
	}
	return client.LinkExternalIssue(issue.ID, integrationID, LinkExternalIssueRequest{
		Repo: repo, ExternalIssue: issueNumber, Comment: callText(ctx, "comment"),
	})
}

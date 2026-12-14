package sentry

import (
	"math"
	"net/url"
	"slices"

	"github.com/superplanehq/superplane/pkg/core"
)

func (*ListAlerts) Call(ctx core.ActionCallContext) (any, error) {
	return withPage(ctx, func(client *Client, query url.Values) (any, error) {
		project := callText(ctx, "project")
		if project != "" && !projectSlug.MatchString(project) {
			return nil, inputError("Enter a valid Sentry project slug.")
		}
		return callPage(client, client.organizationPath()+"/alert-rules/", query, func(alert MetricAlertRule) bool {
			return project == "" || alertRuleContainsProject(alert, project)
		})
	})
}

func checkedAlert(client *Client, id, project string) (*MetricAlertRule, error) {
	if !sentryID.MatchString(id) {
		return nil, inputError("Enter a numeric Sentry alert ID.")
	}
	rule, err := client.GetAlertRule(id)
	if err != nil {
		return nil, err
	}
	if rule.ID != id || (project != "" && !alertRuleContainsProject(*rule, project)) {
		return nil, inputError("The alert does not match the requested alert or project.")
	}
	return rule, nil
}

func (*GetAlert) Call(ctx core.ActionCallContext) (any, error) {
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	return checkedAlert(client, callText(ctx, "alertId"), callText(ctx, "project"))
}

func (*DeleteAlert) Call(ctx core.ActionCallContext) (any, error) {
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	rule, err := checkedAlert(client, callText(ctx, "alertId"), callText(ctx, "project"))
	if err != nil {
		return nil, err
	}
	if err := client.DeleteAlertRule(rule.ID); err != nil {
		return nil, err
	}
	return DeleteAlertOutput{ID: rule.ID, Name: rule.Name, Deleted: true}, nil
}

func (*CreateAlert) Call(ctx core.ActionCallContext) (any, error) {
	config, err := decodeCreateAlertConfiguration(ctx.Configuration)
	if err != nil || !wholeMinutes(config.TimeWindow) {
		return nil, inputError("Enter a valid alert configuration and use whole minutes for timeWindow.")
	}
	if config.Warning.Threshold == nil && (config.Warning.ResolveThreshold != nil || config.Warning.Notification != (AlertNotificationConfiguration{})) {
		return nil, inputError("Supply a threshold when adding a warning trigger.")
	}
	request, err := createAlertRequest(config)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if suppliedEmptyEventTypes(ctx.Configuration.(map[string]any)) {
		request.EventTypes = []string{}
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := checkedProject(client, config.Project); err != nil {
		return nil, err
	}
	if err := validateAlertTargets(client, request.Projects, config.Critical, config.Warning); err != nil {
		return nil, err
	}
	return client.CreateAlertRule(request)
}

func (*UpdateAlert) Call(ctx core.ActionCallContext) (any, error) {
	input := ctx.Configuration.(map[string]any)
	config, err := decodeUpdateAlertConfiguration(input)
	if err != nil || (config.TimeWindow != nil && !wholeMinutes(*config.TimeWindow)) {
		return nil, inputError("Enter a valid alert configuration and use whole minutes for timeWindow.")
	}
	changes := len(input) - 1 // alertId identifies the alert.
	if _, exists := input["project"]; exists {
		changes--
	}
	if changes == 0 {
		return nil, inputError("Supply at least one alert field to update.")
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	rule, err := checkedAlert(client, config.AlertID, config.Project)
	if err != nil {
		return nil, err
	}
	request, err := alertCallUpdate(*rule, config, input)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if err := validateAlertTargets(client, request.Projects, config.Critical, config.Warning); err != nil {
		return nil, err
	}
	return client.updateAlertRule(rule.ID, request)
}

func wholeMinutes(value float64) bool {
	return value > 0 && value <= math.MaxInt32 && math.Trunc(value) == value
}

func suppliedEmptyEventTypes(input map[string]any) bool {
	switch values := input["eventTypes"].(type) {
	case []any:
		return len(values) == 0
	case []string:
		return len(values) == 0
	default:
		return false
	}
}

func validateAlertTargets(client *Client, projects []string, thresholds ...AlertThresholdConfiguration) error {
	for _, threshold := range thresholds {
		target := threshold.Notification
		if target == (AlertNotificationConfiguration{}) {
			continue
		}
		if !sentryID.MatchString(target.TargetIdentifier) {
			return inputError("Enter a numeric Sentry notification target ID.")
		}
		for _, project := range projects {
			if err := validateProjectTarget(client, project, target.TargetType+":"+target.TargetIdentifier); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateProjectTarget(client *Client, project, target string) error {
	if !projectSlug.MatchString(project) {
		return inputError("The issue or alert has no valid project.")
	}
	assignees, err := client.ListProjectAssignees(project)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(assignees, func(assignee AssigneeResource) bool { return assignee.ID == target }) {
		return inputError("The user or team is unavailable in the Sentry project.")
	}
	return nil
}

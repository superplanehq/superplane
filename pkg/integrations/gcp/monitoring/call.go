package monitoring

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
)

var (
	policySchema = core.ObjectCallSchema("GCPAlertPolicy", map[string]any{
		"name": map[string]any{"type": "string"}, "displayName": map[string]any{"type": "string"}, "enabled": map[string]any{"type": "boolean"},
		"notificationChannels": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	})
	snoozeSchema = common.StringFieldsSchema("GCPMonitoringSnooze", "name", "displayName", "startTime", "endTime")
)

func (u *UpdateAlertingPolicy) RunnerConfiguration() []configuration.Field {
	fields := u.Configuration()
	for i := range fields {
		if fields[i].Name == "enabled" {
			fields[i].Type = configuration.FieldTypeBool
			fields[i].TypeOptions = nil
		}
	}
	return fields
}

func (*GetAlertingPolicy) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: policySchema, ReadOnly: true}
}
func (*DeleteAlertingPolicy) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("GCPAlertPolicyDeletion", map[string]any{
		"name": map[string]any{"type": "string"}, "deleted": map[string]any{"type": "boolean"},
	}, "name", "deleted")}
}
func (*GetSnooze) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: snoozeSchema, ReadOnly: true}
}
func (*ExpireSnooze) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: snoozeSchema}
}

func validateMonitoringProject(client Client) error {
	return common.ValidateResourceSegments(client.ProjectID())
}

func callMonitoringName(resolve func(string, string) (string, error), value, project string) (string, error) {
	name, err := resolve(value, project)
	if err != nil {
		return "", &core.ActionInputError{Err: err}
	}
	return name, common.ValidateResourceSegments(strings.Split(name, "/")...)
}

func monitoringResource(ctx core.ActionCallContext, key string, resolve func(string, string) (string, error)) (Client, string, error) {
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, "", err
	}
	value, _ := ctx.Configuration.(map[string]any)[key].(string)
	name, err := callMonitoringName(resolve, value, client.ProjectID())
	return client, name, err
}

func (*GetAlertingPolicy) Call(ctx core.ActionCallContext) (any, error) {
	client, name, err := monitoringResource(ctx, "alertPolicy", resolvePolicyName)
	if err != nil {
		return nil, err
	}
	body, err := client.GetURL(ctx.Context, monitoringBaseURL+"/"+name)
	if err != nil {
		return nil, err
	}
	var policy alertPolicy
	if err := json.Unmarshal(body, &policy); err != nil {
		return nil, err
	}
	return policyPayload(&policy), nil
}

func (*DeleteAlertingPolicy) Call(ctx core.ActionCallContext) (any, error) {
	client, name, err := monitoringResource(ctx, "alertPolicy", resolvePolicyName)
	if err != nil {
		return nil, err
	}
	if _, err := client.DeleteURL(ctx.Context, monitoringBaseURL+"/"+name); err != nil {
		return nil, err
	}
	return map[string]any{"name": name, "deleted": true}, nil
}

func (*GetSnooze) Call(ctx core.ActionCallContext) (any, error) {
	client, name, err := monitoringResource(ctx, "snooze", resolveSnoozeName)
	if err != nil {
		return nil, err
	}
	result, err := readSnooze(ctx, client, name)
	if err != nil {
		return nil, err
	}
	return snoozePayload(result), nil
}

func readSnooze(ctx core.ActionCallContext, client Client, name string) (*snooze, error) {
	body, err := client.GetURL(ctx.Context, monitoringBaseURL+"/"+name)
	if err != nil {
		return nil, err
	}
	var result snooze
	return &result, json.Unmarshal(body, &result)
}

func (*ExpireSnooze) Call(ctx core.ActionCallContext) (any, error) {
	client, name, err := monitoringResource(ctx, "snooze", resolveSnoozeName)
	if err != nil {
		return nil, err
	}
	existing, err := readSnooze(ctx, client, name)
	if err != nil {
		return nil, err
	}
	query := url.Values{"updateMask": {"interval.endTime"}}
	endpoint := fmt.Sprintf("%s/%s?%s", monitoringBaseURL, name, query.Encode())
	body, err := client.PatchURL(ctx.Context, endpoint, map[string]any{
		"interval": map[string]any{"endTime": expireEndTime(existing, time.Now().UTC())},
	})
	if err != nil {
		return nil, err
	}
	var result snooze
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, err
	}
	return snoozePayload(&result), nil
}

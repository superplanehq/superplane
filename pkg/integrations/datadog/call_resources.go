package datadog

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

const (
	monitorsPath = "/api/v1/monitor"
	downtimePath = "/api/v2/downtime"
	incidentPath = "/api/v2/incidents"
)

func monitorActions() []runnerAction {
	monitor := core.ObjectCallSchema("DatadogMonitor", object{
		"id": stringSchema, "name": stringSchema, "type": stringSchema, "query": stringSchema,
		"message": stringSchema, "overall_state": stringSchema, "tags": arraySchema(stringSchema),
		"options": core.ObjectCallSchema("", object{"notify_no_data": boolSchema, "new_group_delay": numberSchema, "include_tags": boolSchema}),
	}, "id")
	options := objectField("options", fields{
		field("notify_no_data", configuration.FieldTypeBool, false), field("include_tags", configuration.FieldTypeBool, false),
		field("require_full_window", configuration.FieldTypeBool, false), boundedInt("new_group_delay", 0, 86400),
		boundedInt("renotify_interval", 0, 10080), stringsField("renotify_statuses"),
		objectField("thresholds", fields{field("critical", configuration.FieldTypeNumber, false), field("warning", configuration.FieldTypeNumber, false),
			field("critical_recovery", configuration.FieldTypeNumber, false), field("warning_recovery", configuration.FieldTypeNumber, false)}),
	})
	common := fields{text("message", false), stringsField("tags"), stringsField("restricted_roles"), boundedInt("priority", 1, 5), options}
	createFields := append(fields{text("type", true), text("query", true), text("name", true)}, common...)
	updateFields := append(fields{text("id", true), text("query", false), text("name", false)}, common...)
	return []runnerAction{
		listAction("listMonitors", "List a page of monitors.", "monitors", monitor, fields{text("name", false)}, monitorPage),
		{"getMonitor", "Get monitor configuration and state.", fields{text("id", true)}, core.ActionCallDefinition{ReadOnly: true, OutputSchema: monitor}, func(c *Client, input object) (any, error) {
			id, err := numericID(input, "id")
			if err != nil {
				return nil, err
			}
			return c.runnerMonitor(http.MethodGet, monitorsPath+"/"+id, nil)
		}},
		{"createMonitor", "Create a monitor.", createFields, core.ActionCallDefinition{OutputSchema: monitor}, func(c *Client, input object) (any, error) {
			if err := validateMonitorOptions(input); err != nil {
				return nil, err
			}
			return c.runnerMonitor(http.MethodPost, monitorsPath, input)
		}},
		{"updateMonitor", "Update only supplied monitor fields. Updating options also requires monitor read access.", updateFields, core.ActionCallDefinition{OutputSchema: monitor, PartialUpdate: true}, updateRunnerMonitor},
		deleteAction("deleteMonitor", "Delete a monitor by ID.", monitorsPath, "deleted", func(input object) (string, error) { return numericID(input, "id") }),
		downtimeMutation("muteMonitor", "Mute one monitor with a downtime. Save the returned downtime ID for unmute.", false, true),
		deleteAction("unmuteMonitor", "Cancel only the downtime identified by the ID returned from muteMonitor.", downtimePath, "canceled", resourceID),
	}
}

func validateMonitorOptions(input object) error {
	if _, err := integerInput(input, "priority", 0); err != nil {
		return err
	}
	options, ok := input["options"].(map[string]any)
	if !ok {
		return nil
	}
	for _, key := range []string{"new_group_delay", "renotify_interval"} {
		if _, err := integerInput(options, key, 0); err != nil {
			return err
		}
	}
	return nil
}

func updateRunnerMonitor(c *Client, input object) (any, error) {
	id, err := numericID(input, "id")
	if err != nil {
		return nil, err
	}
	if len(input) == 1 {
		return nil, invalidInput("Supply at least one monitor field to update.")
	}
	if err := validateMonitorOptions(input); err != nil {
		return nil, err
	}
	path := monitorsPath + "/" + id
	patch := maps.Clone(input)
	delete(patch, "id")
	options, ok := patch["options"].(map[string]any)
	if !ok {
		return c.runnerMonitor(http.MethodPut, path, patch)
	}
	if len(options) == 0 {
		return nil, invalidInput("Supply at least one monitor option to update.")
	}
	if c.withResourceLock == nil {
		return nil, errors.New("Datadog monitor option updates require a resource lock")
	}
	// Different integration connections can refer to the same Datadog monitor.
	return c.withResourceLock("datadog:monitor:"+c.Site+":"+id, func(httpContext core.HTTPContext) (any, error) {
		lockedClient := *c
		lockedClient.http = httpContext
		current, err := lockedClient.runnerMonitor(http.MethodGet, path, nil)
		if err != nil {
			return nil, err
		}
		existing, _ := current["options"].(map[string]any)
		patch["options"] = mergeObject(existing, options)
		return lockedClient.runnerMonitor(http.MethodPut, path, patch)
	})
}

func mergeObject(existing, patch object) object {
	result := make(object, len(existing)+len(patch))
	maps.Copy(result, existing)
	for key, value := range patch {
		if nested, ok := value.(map[string]any); ok {
			previous, _ := result[key].(map[string]any)
			value = mergeObject(previous, nested)
		}
		result[key] = value
	}
	return result
}

func (c *Client) runnerMonitor(method, path string, payload object) (object, error) {
	var monitor object
	if err := c.runnerRequest(method, path, nil, payload, &monitor); err != nil {
		return nil, err
	}
	return normalizeMonitor(monitor)
}

func normalizeMonitor(monitor object) (object, error) {
	id, ok := monitor["id"].(json.Number)
	if !ok {
		return nil, errors.New("Datadog returned no monitor ID")
	}
	monitor["id"] = id.String()
	return monitor, nil
}

func monitorPage(c *Client, input object, page, limit int) ([]object, bool, error) {
	query := url.Values{"page": {strconv.Itoa(page)}, "page_size": {strconv.Itoa(limit)}}
	if name, _ := input["name"].(string); name != "" {
		query.Set("name", name)
	}
	var monitors []object
	if err := c.runnerRequest(http.MethodGet, monitorsPath, query, nil, &monitors); err != nil {
		return nil, false, err
	}
	for _, monitor := range monitors {
		if _, err := normalizeMonitor(monitor); err != nil {
			return nil, false, err
		}
	}
	return monitors, len(monitors) >= limit, nil
}

var downtimeSchema = resourceSchema("DatadogDowntime", core.ObjectCallSchema("", object{
	"scope": stringSchema, "message": stringSchema, "status": stringSchema,
	"schedule": core.ObjectCallSchema("", object{"start": stringSchema, "end": stringSchema}),
}))

func downtimeActions() []runnerAction {
	return []runnerAction{
		downtimeMutation("createDowntime", "Schedule downtime for one monitor. Use getDowntime to check its state.", false, false),
		listAction("listDowntimes", "List a page of downtimes.", "downtimes", downtimeSchema, fields{field("current_only", configuration.FieldTypeBool, false)}, jsonAPIPage(downtimePath, "page[limit]")),
		getResourceAction("getDowntime", "Get a downtime and its current state.", downtimePath, downtimeSchema),
		downtimeMutation("updateDowntime", "Update only supplied downtime attributes.", true, false),
		deleteAction("cancelDowntime", "Cancel one downtime by ID.", downtimePath, "canceled", resourceID),
	}
}

func downtimeMutation(name, description string, update, immediate bool) runnerAction {
	inputFields := fields{text("monitorId", !update), text("scope", !update && !immediate), text("message", false),
		field("mute_first_recovery_notification", configuration.FieldTypeBool, false),
		stringsField("notify_end_states"), stringsField("notify_end_types")}
	if !immediate {
		inputFields = append(inputFields, objectField("schedule", fields{text("start", false), text("end", false)}))
	}
	if update {
		inputFields = append(inputFields, text("id", true))
	}
	return runnerAction{name, description, inputFields, core.ActionCallDefinition{OutputSchema: downtimeSchema, PartialUpdate: update}, func(c *Client, input object) (any, error) {
		attributes := maps.Clone(input)
		delete(attributes, "id")
		delete(attributes, "monitorId")
		if _, present := input["monitorId"]; present {
			id, err := numericID(input, "monitorId")
			if err != nil {
				return nil, err
			}
			attributes["monitor_identifier"] = object{"monitor_id": json.Number(id)}
		}
		if schedule, ok := input["schedule"].(map[string]any); ok {
			encoded, err := downtimeSchedule(schedule)
			if err != nil {
				return nil, err
			}
			attributes["schedule"] = encoded
		}
		if immediate {
			if scope, _ := input["scope"].(string); strings.TrimSpace(scope) == "" {
				attributes["scope"] = "*"
			}
		}
		return c.mutateResource(downtimePath, "downtime", input, attributes, update)
	}}
}

func downtimeSchedule(schedule object) (object, error) {
	if len(schedule) == 0 {
		return nil, invalidInput("Supply a downtime start or end time.")
	}
	times := map[string]time.Time{}
	encoded := object{}
	for name, value := range schedule {
		parsed, err := time.Parse(time.RFC3339, value.(string))
		if err != nil {
			return nil, invalidInput("Use RFC 3339 for downtime times.")
		}
		times[name] = parsed
		encoded[name] = parsed.UTC().Format(time.RFC3339Nano)
	}
	if start, end := times["start"], times["end"]; !start.IsZero() && !end.IsZero() && !end.After(start) {
		return nil, invalidInput("The downtime end must follow its start.")
	}
	return encoded, nil
}

func incidentActions() []runnerAction {
	incident := resourceSchema("DatadogIncident", core.ObjectCallSchema("", object{
		"title": stringSchema, "public_id": numberSchema, "customer_impacted": boolSchema, "severity": stringSchema,
		"state": object{"anyOf": []object{stringSchema, {"type": "null"}}}, "is_test": boolSchema,
	}))
	return []runnerAction{
		listAction("listIncidents", "List a page of incidents.", "incidents", incident, nil, jsonAPIPage(incidentPath, "page[size]")),
		getResourceAction("getIncident", "Get an incident by ID.", incidentPath, incident),
		incidentMutation("createIncident", "Declare a Datadog incident.", incident, false),
		incidentMutation("updateIncident", "Update only supplied incident attributes.", incident, true),
	}
}

func incidentMutation(name, description string, schema object, update bool) runnerAction {
	inputFields := fields{text("title", !update), field("customer_impacted", configuration.FieldTypeBool, !update), text("customer_impact_scope", false),
		choice("severity", "SEV-0", "SEV-1", "SEV-2", "SEV-3", "SEV-4", "SEV-5", "UNKNOWN")}
	if update {
		inputFields = append(inputFields, text("id", true), choice("state", "active", "stable", "resolved", "completed"))
	} else {
		inputFields = append(inputFields, field("is_test", configuration.FieldTypeBool, false))
	}
	return runnerAction{name, description, inputFields, core.ActionCallDefinition{OutputSchema: schema, PartialUpdate: update}, func(c *Client, input object) (any, error) {
		attributes := maps.Clone(input)
		delete(attributes, "id")
		incidentFields := object{}
		for _, key := range []string{"severity", "state"} {
			if value, present := attributes[key]; present {
				incidentFields[key] = object{"type": "dropdown", "value": value}
				delete(attributes, key)
			}
		}
		if len(incidentFields) > 0 {
			attributes["fields"] = incidentFields
		}
		return c.mutateResource(incidentPath, "incidents", input, attributes, update)
	}}
}

func (c *Client) mutateResource(path, kind string, input, attributes object, update bool) (object, error) {
	data := object{"type": kind, "attributes": attributes}
	method := http.MethodPost
	if update {
		id, err := resourceID(input)
		if err != nil {
			return nil, err
		}
		if len(attributes) == 0 {
			return nil, invalidInput("Supply at least one resource field to update.")
		}
		data["id"] = id
		path += "/" + id
		method = http.MethodPatch
	}
	return c.jsonAPIResource(method, path, object{"data": data})
}

func getResourceAction(name, description, path string, schema object) runnerAction {
	return runnerAction{name, description, fields{text("id", true)}, core.ActionCallDefinition{ReadOnly: true, OutputSchema: schema}, func(c *Client, input object) (any, error) {
		id, err := resourceID(input)
		if err != nil {
			return nil, err
		}
		return c.jsonAPIResource(http.MethodGet, path+"/"+id, nil)
	}}
}

type fetchPage func(*Client, object, int, int) ([]object, bool, error)

func listAction(name, description, resultKey string, schema object, filters fields, fetch fetchPage) runnerAction {
	position := "offset"
	if resultKey == "monitors" {
		position = "page"
	}
	output := core.ObjectCallSchema("", object{resultKey: arraySchema(schema), "next": numberSchema, "hasMore": boolSchema}, resultKey, "hasMore")
	inputFields := append(fields{boundedInt(position, 0, 1000000), boundedInt("limit", 1, 100)}, filters...)
	return runnerAction{name, description, inputFields, core.ActionCallDefinition{ReadOnly: true, OutputSchema: output}, func(c *Client, input object) (any, error) {
		start, err := integerInput(input, position, 0)
		if err != nil {
			return nil, err
		}
		limit, err := integerInput(input, "limit", 50)
		if err != nil {
			return nil, err
		}
		items, hasMore, err := fetch(c, input, start, limit)
		if err != nil {
			return nil, err
		}
		if items == nil {
			items = []object{}
		}
		result := object{resultKey: items, "hasMore": hasMore}
		if hasMore {
			step := len(items)
			if position == "page" {
				step = 1
			}
			result["next"] = start + step
		}
		return result, nil
	}}
}

func jsonAPIPage(path, limitKey string) fetchPage {
	return func(c *Client, input object, offset, limit int) ([]object, bool, error) {
		query := url.Values{"page[offset]": {strconv.Itoa(offset)}, limitKey: {strconv.Itoa(limit)}}
		if current, ok := input["current_only"].(bool); ok {
			query.Set("current_only", strconv.FormatBool(current))
		}
		var response struct{ Data []object }
		if err := c.runnerRequest(http.MethodGet, path, query, nil, &response); err != nil {
			return nil, false, err
		}
		return response.Data, len(response.Data) >= limit, nil
	}
}

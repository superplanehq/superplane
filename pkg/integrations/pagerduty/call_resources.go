package pagerduty

import (
	"net/http"
	"net/url"
	"time"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

var (
	userSchema     = core.ObjectCallSchema("PagerDutyUser", map[string]any{"id": stringSchema, "name": stringSchema, "email": stringSchema, "html_url": stringSchema}, "id")
	serviceSchema  = core.ObjectCallSchema("PagerDutyService", map[string]any{"id": stringSchema, "name": stringSchema, "status": stringSchema, "html_url": stringSchema}, "id")
	teamSchema     = core.ObjectCallSchema("PagerDutyTeam", map[string]any{"id": stringSchema, "name": stringSchema, "html_url": stringSchema}, "id")
	scheduleSchema = core.ObjectCallSchema("PagerDutySchedule", map[string]any{"id": stringSchema, "name": stringSchema, "time_zone": stringSchema, "users": arraySchema(refSchema)}, "id")
	policySchema   = core.ObjectCallSchema("PagerDutyEscalationPolicy", map[string]any{"id": stringSchema, "name": stringSchema, "num_loops": intSchema, "teams": arraySchema(refSchema)}, "id")
	oncallSchema   = core.ObjectCallSchema("PagerDutyOnCall", map[string]any{"user": refSchema, "schedule": nullable(refSchema), "escalation_policy": refSchema, "escalation_level": intSchema, "start": nullable(stringSchema), "end": nullable(stringSchema)})
	windowSchema   = core.ObjectCallSchema("PagerDutyMaintenanceWindow", map[string]any{
		"id": stringSchema, "start_time": stringSchema, "end_time": stringSchema, "description": nullable(stringSchema), "services": arraySchema(refSchema),
	}, "id")
	windowID = textField("maintenanceWindowId", "Maintenance window ID", true)
)

func nullable(schema map[string]any) map[string]any {
	return map[string]any{"anyOf": []any{schema, map[string]any{"type": "null"}}}
}

func (*PagerDuty) RunnerActions() []core.CallableIntegrationAction {
	search := []configuration.Field{textField("query", "Search by name", false)}
	searchFilter := func(q url.Values, i callInput) error { copyQuery(q, i, "query"); return nil }
	return []core.CallableIntegrationAction{
		getIncidentAction(), assignIncidentAction(),
		listResources("listUsers", "Find PagerDuty users.", "users", userSchema, search, searchFilter),
		listResources("listServices", "Find PagerDuty services.", "services", serviceSchema, search, searchFilter),
		listResources("listTeams", "Find PagerDuty teams.", "teams", teamSchema, search, searchFilter),
		listResources("listSchedules", "Find PagerDuty schedules.", "schedules", scheduleSchema, search, searchFilter),
		getResource("getSchedule", "Read a PagerDuty schedule.", "/schedules/", "scheduleId", "schedule", scheduleSchema, "since", "until"),
		listResources("listEscalationPolicies", "Find PagerDuty escalation policies.", "escalation_policies", policySchema, search, searchFilter),
		getResource("getEscalationPolicy", "Read a PagerDuty escalation policy.", "/escalation_policies/", "escalationPolicyId", "escalation_policy", policySchema),
		listOnCallsAction(), listMaintenanceWindowsAction(),
		getResource("getMaintenanceWindow", "Read a PagerDuty maintenance window.", "/maintenance_windows/", windowID.Name, "maintenance_window", windowSchema),
		writeMaintenanceWindowAction(true), writeMaintenanceWindowAction(false), deleteMaintenanceWindowAction(),
		requestRespondersAction(), getResponderRequestAction(), cancelResponderRequestAction(),
	}
}

func listOnCallsAction() runnerAction {
	fields := []configuration.Field{
		textField("since", "Start time (RFC 3339)", false), textField("until", "End time (RFC 3339)", false),
		{Name: "earliest", Label: "Earliest only", Description: "Return only the earliest on-call entry for each user, policy, and escalation level.", Type: configuration.FieldTypeBool},
		listField("users", "User IDs", false), listField("schedules", "Schedule IDs", false), listField("escalationPolicies", "Escalation policy IDs", false),
	}
	return listResources("listOnCalls", "Read a page of on-call assignments.", "oncalls", oncallSchema, fields, func(q url.Values, i callInput) error {
		copyQuery(q, i, "since", "until", "earliest")
		for _, field := range [][2]string{{"users", "user_ids[]"}, {"schedules", "schedule_ids[]"}, {"escalationPolicies", "escalation_policy_ids[]"}} {
			if err := listQuery(q, i, field[0], field[1]); err != nil {
				return err
			}
		}
		return nil
	})
}

func listMaintenanceWindowsAction() runnerAction {
	fields := []configuration.Field{selectField("filter", "Maintenance window state", false, "past", "future", "ongoing", "open", "all"), listField("services", "Service IDs", false)}
	return listResources("listMaintenanceWindows", "Read a page of maintenance windows.", "maintenance_windows", windowSchema, fields, func(q url.Values, i callInput) error {
		copyQuery(q, i, "filter")
		return listQuery(q, i, "services", "service_ids[]")
	})
}

func writeMaintenanceWindowAction(create bool) runnerAction {
	fields := []configuration.Field{textField("startTime", "Start time (RFC 3339)", create), textField("endTime", "End time (RFC 3339)", create),
		textField("description", "Maintenance window description", false), listField("services", "Service IDs", create)}
	name, description, method := "updateMaintenanceWindow", "Update only the supplied maintenance window fields.", http.MethodPut
	if create {
		name, description, method = "createMaintenanceWindow", "Schedule a maintenance window for one or more services.", http.MethodPost
		fields = append(fields, actorField)
	} else {
		fields = append(fields, windowID)
	}
	return runnerAction{name, core.ActionCallDefinition{Description: description, InputFields: fields, PartialUpdate: !create,
		OutputSchema: wrappedSchema("PagerDutyMaintenanceWindowResult", "maintenance_window", windowSchema)},
		func(ctx core.ActionCallContext) (any, error) {
			return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
				payload, err := maintenanceWindowPayload(i)
				if err != nil {
					return nil, err
				}
				path, actor := "/maintenance_windows", ""
				if create {
					actor, err = i.actor(c)
					if err != nil {
						return nil, err
					}
				} else {
					path += "/" + url.PathEscape(i.text(windowID.Name))
				}
				var response map[string]any
				if err := c.requestJSON(method, path, actor, map[string]any{"maintenance_window": payload}, &response); err != nil {
					return nil, err
				}
				return resourceResponse(response, "maintenance_window")
			})
		}}
}

func maintenanceWindowPayload(i callInput) (map[string]any, error) {
	payload := map[string]any{"type": "maintenance_window"}
	var start, end time.Time
	var err error
	if _, ok := i["startTime"]; ok {
		start, err = time.Parse(time.RFC3339, i.text("startTime"))
		if err != nil {
			return nil, inputError("enter startTime in RFC 3339 format")
		}
		payload["start_time"] = i["startTime"]
	}
	if _, ok := i["endTime"]; ok {
		end, err = time.Parse(time.RFC3339, i.text("endTime"))
		if err != nil || !end.After(time.Now()) {
			return nil, inputError("enter a future endTime in RFC 3339 format")
		}
		if !end.After(start) {
			return nil, inputError("endTime must be after startTime")
		}
		payload["end_time"] = i["endTime"]
	}
	if value, ok := i["description"]; ok {
		payload["description"] = value
	}
	if _, ok := i["services"]; ok {
		ids, err := i.strings("services")
		if err != nil || len(ids) == 0 {
			return nil, inputError("supply at least one service ID in services")
		}
		services := make([]ServiceReference, 0, len(ids))
		for _, id := range ids {
			services = append(services, ServiceReference{ID: id, Type: "service_reference"})
		}
		payload["services"] = services
	}
	if len(payload) == 1 {
		return nil, inputError("supply at least one maintenance window field to update")
	}
	return payload, nil
}

func deleteMaintenanceWindowAction() runnerAction {
	return runnerAction{"deleteMaintenanceWindow", core.ActionCallDefinition{Description: "Delete a future maintenance window or end an active one. PagerDuty rejects deletion of ended windows.",
		InputFields: []configuration.Field{windowID}, OutputSchema: core.ObjectCallSchema("PagerDutyMaintenanceWindowDeleteResult", map[string]any{"maintenanceWindowId": stringSchema}, "maintenanceWindowId")},
		func(ctx core.ActionCallContext) (any, error) {
			return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
				id := i.text(windowID.Name)
				if err := c.requestJSON(http.MethodDelete, "/maintenance_windows/"+url.PathEscape(id), "", nil, nil); err != nil {
					return nil, err
				}
				return map[string]any{windowID.Name: id}, nil
			})
		}}
}

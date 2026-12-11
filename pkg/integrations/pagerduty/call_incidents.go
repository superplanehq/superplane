package pagerduty

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

func (*CreateIncident) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: incidentResult}
}

func (*CreateIncident) Call(ctx core.ActionCallContext) (any, error) {
	return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
		actor, err := i.actor(c)
		if err != nil {
			return nil, err
		}
		return incidentResponse(c.CreateIncident(i.text("title"), i.text("service"), i.text("urgency"), i.text("description"), actor))
	})
}

func (a *UpdateIncident) CallDefinition() core.ActionCallDefinition {
	fields := append(a.Configuration(), selectField("urgency", "Incident urgency", false, "high", "low"))
	return core.ActionCallDefinition{Description: "Change only the supplied incident fields. Pass an empty description or assignee list to send a clear request.", InputFields: fields, OutputSchema: incidentResult, PartialUpdate: true}
}

func (*UpdateIncident) Call(ctx core.ActionCallContext) (any, error) {
	return callIncidentUpdate(ctx, func(i callInput) (UpdateIncidentPayload, error) {
		payload := UpdateIncidentPayload{Title: i.text("title"), Status: i.text("status"), Urgency: i.text("urgency")}
		for _, key := range []string{"title", "status", "priority", "escalationPolicy", "urgency"} {
			if _, ok := i[key]; ok && strings.TrimSpace(i.text(key)) == "" {
				return payload, inputError("%s cannot be empty", key)
			}
		}
		if value := i.text("priority"); value != "" {
			payload.Priority = &PriorityReference{ID: value, Type: "priority_reference"}
		}
		if value := i.text("escalationPolicy"); value != "" {
			payload.EscalationPolicy = &EscalationPolicyRef{ID: value, Type: "escalation_policy_reference"}
		}
		if _, ok := i["description"]; ok {
			payload.Body = &IncidentBody{Type: "incident_body", Details: i.text("description")}
		}
		if _, ok := i["assignees"]; ok {
			ids, err := i.strings("assignees")
			if err != nil {
				return payload, err
			}
			if payload.EscalationPolicy != nil {
				return payload, inputError("supply assignees or an escalation policy, not both")
			}
			payload.Assignments = incidentAssignments(ids)
		}
		if payload == (UpdateIncidentPayload{}) {
			return payload, inputError("supply at least one incident field to update")
		}
		return payload, nil
	})
}

func callIncidentUpdate(ctx core.ActionCallContext, build func(callInput) (UpdateIncidentPayload, error)) (any, error) {
	return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
		payload, err := build(i)
		if err != nil {
			return nil, err
		}
		actor, err := i.actor(c)
		if err != nil {
			return nil, err
		}
		return incidentResponse(c.updateIncident(i.text("incidentId"), actor, payload))
	})
}

func (*AcknowledgeIncident) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: incidentResult}
}

func (*AcknowledgeIncident) Call(ctx core.ActionCallContext) (any, error) {
	return callIncidentUpdate(ctx, func(callInput) (UpdateIncidentPayload, error) {
		return UpdateIncidentPayload{Status: "acknowledged"}, nil
	})
}

func (*ResolveIncident) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: incidentResult}
}

func (*ResolveIncident) Call(ctx core.ActionCallContext) (any, error) {
	return callIncidentUpdate(ctx, func(i callInput) (UpdateIncidentPayload, error) {
		resolution, ok := i["resolution"].(string)
		if !ok {
			return resolutionPayload(nil), nil
		}
		return resolutionPayload(&resolution), nil
	})
}

func resolutionPayload(resolution *string) UpdateIncidentPayload {
	return UpdateIncidentPayload{Status: "resolved", Resolution: resolution}
}

func (*EscalateIncident) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: incidentResult}
}

func (*EscalateIncident) Call(ctx core.ActionCallContext) (any, error) {
	return callIncidentUpdate(ctx, func(i callInput) (UpdateIncidentPayload, error) {
		level, err := strconv.Atoi(i.text("escalationLevel"))
		if err != nil || level < 1 || level > 10 {
			return UpdateIncidentPayload{}, inputError("escalationLevel must be from 1 to 10")
		}
		return UpdateIncidentPayload{EscalationLevel: &level}, nil
	})
}

func (*AnnotateIncident) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{Description: "Add an incident note, then read the incident. If the read fails, the note can already exist.", OutputSchema: incidentResult}
}

func (*AnnotateIncident) Call(ctx core.ActionCallContext) (any, error) {
	return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
		actor, err := i.actor(c)
		if err != nil {
			return nil, err
		}
		id := i.text("incidentId")
		if err := c.AddIncidentNote(id, actor, i.text("content")); err != nil {
			return nil, err
		}
		return incidentResponse(c.GetIncident(id))
	})
}

func (*SnoozeIncident) CallDefinition() core.ActionCallDefinition {
	duration := numberField("duration", "Seconds to snooze an acknowledged incident", 1, 604800)
	duration.Default = 3600
	return core.ActionCallDefinition{InputFields: []configuration.Field{incidentIDField, actorField, duration}, OutputSchema: incidentResult}
}

func (*SnoozeIncident) Call(ctx core.ActionCallContext) (any, error) {
	return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
		duration, err := strconv.Atoi(fmt.Sprint(i["duration"]))
		if err != nil {
			return nil, inputError("duration must be a whole number of seconds")
		}
		actor, err := i.actor(c)
		if err != nil {
			return nil, err
		}
		return incidentResponse(c.SnoozeIncident(i.text("incidentId"), actor, duration))
	})
}

func (*ListIncidents) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{Description: "Read a page of incidents. The default statuses are triggered and acknowledged.",
		InputFields: append(pageFields(), listField("services", "Service IDs", false), listField("statuses", "Incident statuses: triggered, acknowledged, or resolved", false),
			textField("since", "Start time (RFC 3339)", false), textField("until", "End time (RFC 3339)", false)),
		OutputSchema: pageSchema("PagerDutyIncidentPage", "incidents", incidentSchema), ReadOnly: true}
}

func (*ListIncidents) Call(ctx core.ActionCallContext) (any, error) {
	return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
		query, err := i.pageQuery()
		if err != nil {
			return nil, err
		}
		statuses, err := i.strings("statuses")
		if err != nil {
			return nil, err
		}
		if statuses == nil {
			statuses = []string{"triggered", "acknowledged"}
		}
		for _, status := range statuses {
			switch status {
			case "triggered", "acknowledged", "resolved":
				query.Add("statuses[]", status)
			default:
				return nil, inputError("enter triggered, acknowledged, or resolved in statuses")
			}
		}
		copyQuery(query, i, "since", "until")
		if err := listQuery(query, i, "services", "service_ids[]"); err != nil {
			return nil, err
		}
		return c.readPage("/incidents", "incidents", query)
	})
}

func (*ListNotes) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: wrappedSchema("PagerDutyNoteList", "notes", arraySchema(noteSchema)), ReadOnly: true}
}

func (*ListNotes) Call(ctx core.ActionCallContext) (any, error) {
	return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
		notes, err := c.listIncidentNotes(i.text("incidentId"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"notes": notes}, nil
	})
}

func (*ListLogEntries) CallDefinition() core.ActionCallDefinition {
	fields := pageFields()
	fields[0].Default = defaultLogEntriesLimit
	return core.ActionCallDefinition{InputFields: append(fields, incidentIDField), OutputSchema: pageSchema("PagerDutyIncidentLogPage", "log_entries", logSchema), ReadOnly: true}
}

func (*ListLogEntries) Call(ctx core.ActionCallContext) (any, error) {
	return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
		query, err := i.pageQuery()
		if err != nil {
			return nil, err
		}
		return c.readPage(incidentPath(i.text("incidentId"))+"/log_entries", "log_entries", query)
	})
}

func assignIncidentAction() runnerAction {
	return runnerAction{"assignIncident", core.ActionCallDefinition{Description: "Assign an incident to one or more PagerDuty users.",
		InputFields: []configuration.Field{incidentIDField, actorField, listField("assignees", "PagerDuty user IDs", true)}, OutputSchema: incidentResult},
		func(ctx core.ActionCallContext) (any, error) {
			return callIncidentUpdate(ctx, func(i callInput) (UpdateIncidentPayload, error) {
				ids, err := i.strings("assignees")
				if err != nil || len(ids) == 0 {
					return UpdateIncidentPayload{}, inputError("supply at least one user ID in assignees")
				}
				return UpdateIncidentPayload{Assignments: incidentAssignments(ids)}, nil
			})
		}}
}

func getIncidentAction() runnerAction {
	return runnerAction{"getIncident", core.ActionCallDefinition{Description: "Get an incident by ID.", InputFields: []configuration.Field{incidentIDField}, OutputSchema: incidentResult, ReadOnly: true},
		func(ctx core.ActionCallContext) (any, error) {
			return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
				return incidentResponse(c.GetIncident(i.text("incidentId")))
			})
		}}
}

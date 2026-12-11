package pagerduty

import (
	"fmt"
	"net/http"
	"time"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type responderTarget struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

var (
	requesterField  = textField("requesterId", "PagerDuty user ID of the requester", true)
	responderSchema = core.ObjectCallSchema("PagerDutyIncidentResponder", map[string]any{
		"state": stringSchema, "user": refSchema, "requested_at": stringSchema, "updated_at": stringSchema,
	})
	responderTargetSchema = core.ObjectCallSchema("PagerDutyResponderTarget", map[string]any{
		"id": stringSchema, "type": stringSchema, "incident_responders": arraySchema(responderSchema), "incidents_responders": arraySchema(responderSchema),
	}, "id", "type")
	responderRequestSchema = core.ObjectCallSchema("PagerDutyResponderRequest", map[string]any{
		"id": stringSchema, "requested_at": stringSchema, "incident": refSchema, "requester": refSchema,
		"responder_request_targets": arraySchema(core.ObjectCallSchema("PagerDutyResponderRequestTarget", map[string]any{
			"id": stringSchema, "type": stringSchema, "responder_request_target": responderTargetSchema,
		})),
	})
)

func responderTargetsField() configuration.Field {
	field := listField("targets", "Responder targets", true)
	field.TypeOptions.List.ItemDefinition = &configuration.ListItemDefinition{Type: configuration.FieldTypeObject, Schema: []configuration.Field{
		textField("id", "User or escalation policy ID", true),
		selectField("type", "PagerDuty reference type", true, "user_reference", "escalation_policy_reference"),
	}}
	return field
}

func (i callInput) responderTargets() ([]responderTarget, error) {
	var targets []responderTarget
	if err := mapstructure.Decode(i["targets"], &targets); err != nil || len(targets) == 0 {
		return nil, inputError("supply at least one responder target")
	}
	for _, target := range targets {
		if !validResourceID(target.ID) || (target.Type != "user_reference" && target.Type != "escalation_policy_reference") {
			return nil, inputError("enter a valid user or escalation policy reference for each target")
		}
	}
	return targets, nil
}

func requestRespondersAction() runnerAction {
	return runnerAction{"requestResponders", core.ActionCallDefinition{
		Description: "Send a responder request. Acceptance does not indicate that a responder joined.",
		InputFields: []configuration.Field{incidentIDField, requesterField, textField("message", "Message to the responders", true), responderTargetsField()},
		OutputSchema: core.ObjectCallSchema("PagerDutyAcceptedResponderRequest", map[string]any{
			"incidentId": stringSchema, "responderRequestId": stringSchema, "requestedAt": stringSchema,
			"accepted": boolSchema, "responder_request": responderRequestSchema,
		}, "incidentId", "accepted", "responder_request"),
	}, func(ctx core.ActionCallContext) (any, error) { return callWithClient(ctx, requestResponders) }}
}

func requestResponders(c *Client, i callInput) (any, error) {
	targets, err := i.responderTargets()
	if err != nil {
		return nil, err
	}
	wrapped := make([]map[string]responderTarget, 0, len(targets))
	for _, target := range targets {
		wrapped = append(wrapped, map[string]responderTarget{"responder_request_target": target})
	}
	id := i.text("incidentId")
	payload := map[string]any{"requester_id": i.text("requesterId"), "message": i.text("message"), "responder_request_targets": wrapped}
	var response struct {
		Request map[string]any `json:"responder_request"`
	}
	if err := c.requestJSON(http.MethodPost, incidentPath(id)+"/responder_requests", "", payload, &response); err != nil {
		return nil, err
	}
	if len(response.Request) == 0 {
		return nil, fmt.Errorf("PagerDuty did not return an accepted responder request")
	}
	result := map[string]any{"incidentId": id, "accepted": true, "responder_request": response.Request}
	if ref, _ := response.Request["id"].(string); ref != "" {
		result["responderRequestId"] = ref
	}
	if timestamp, _ := response.Request["requested_at"].(string); timestamp != "" {
		result["requestedAt"] = timestamp
	}
	return result, nil
}

func getResponderRequestAction() runnerAction {
	selectors := []configuration.Field{
		textField("responderRequestId", "PagerDuty responder request ID", false),
		textField("requestedAt", "Exact provider timestamp in RFC 3339 format", false),
	}
	minLength := 1
	for i := range selectors {
		selectors[i].TypeOptions = &configuration.TypeOptions{String: &configuration.StringTypeOptions{MinLength: &minLength}}
	}
	return runnerAction{"getResponderRequest", core.ActionCallDefinition{
		Description:  "Read observed responder state on an incident. Supply exactly one selector: responderRequestId or requestedAt.",
		InputFields:  append([]configuration.Field{incidentIDField}, selectors...),
		ExactlyOneOf: []string{"responderRequestId", "requestedAt"},
		ReadOnly:     true, OutputSchema: core.ObjectCallSchema("PagerDutyResponderRequestState", map[string]any{
			"incidentId": stringSchema, "observation": map[string]any{"type": "string", "enum": []string{"matched", "unmatched", "unavailable"}},
			"responder_request": responderRequestSchema, "incidents_responders": arraySchema(responderSchema),
		}, "incidentId", "observation", "incidents_responders"),
	}, func(ctx core.ActionCallContext) (any, error) { return callWithClient(ctx, getResponderRequest) }}
}

func getResponderRequest(c *Client, i callInput) (any, error) {
	id, ref, timestamp := i.text("incidentId"), i.text("responderRequestId"), i.text("requestedAt")
	requestedAt, err := time.Parse(time.RFC3339Nano, timestamp)
	if timestamp != "" && err != nil {
		return nil, inputError("enter requestedAt in RFC 3339 format")
	}
	var response struct {
		Incident *struct {
			ID         string           `json:"id"`
			Requests   []map[string]any `json:"responder_requests"`
			Responders []map[string]any `json:"incidents_responders"`
		} `json:"incident"`
	}
	if err := c.requestJSON(http.MethodGet, incidentPath(id), "", nil, &response); err != nil {
		return nil, err
	}
	if response.Incident == nil || response.Incident.ID != id {
		return nil, fmt.Errorf("PagerDuty did not return the requested incident")
	}
	incident := response.Incident
	result := map[string]any{"incidentId": id, "observation": "unavailable", "incidents_responders": []any{}}
	if incident.Requests == nil {
		return result, nil
	}
	result["observation"] = "unmatched"
	var match map[string]any
	for _, request := range incident.Requests {
		if !matchesResponderRequest(request, ref, requestedAt) {
			continue
		}
		if match != nil {
			return result, nil
		}
		match = request
	}
	if match == nil {
		return result, nil
	}
	result["observation"], result["responder_request"] = "matched", match
	// Incident-wide responders may come from unrelated requests. Only associate
	// one if PagerDuty gives it a matching request reference.
	matchID, _ := match["id"].(string)
	responders := make([]map[string]any, 0)
	for _, responder := range incident.Responders {
		request, _ := responder["responder_request"].(map[string]any)
		if matchID != "" && (responder["responder_request_id"] == matchID || request["id"] == matchID) {
			responders = append(responders, responder)
		}
	}
	result["incidents_responders"] = responders
	return result, nil
}

func matchesResponderRequest(request map[string]any, ref string, requestedAt time.Time) bool {
	if ref != "" {
		return request["id"] == ref
	}
	timestamp, _ := request["requested_at"].(string)
	observed, err := time.Parse(time.RFC3339Nano, timestamp)
	return err == nil && observed.Equal(requestedAt)
}

func cancelResponderRequestAction() runnerAction {
	targetResult := core.ObjectCallSchema("PagerDutyResponderCancellationTarget", map[string]any{"id": stringSchema, "type": stringSchema, "result": stringSchema}, "id", "type", "result")
	return runnerAction{"cancelResponderRequest", core.ActionCallDefinition{
		Description: "Cancel pending responder requests for the specified targets on this incident. Returns the provider outcome for each target.",
		InputFields: []configuration.Field{incidentIDField, requesterField, responderTargetsField()},
		OutputSchema: core.ObjectCallSchema("PagerDutyResponderCancellation", map[string]any{
			"incidentId": stringSchema, "responder_request_targets": arraySchema(targetResult),
		}, "incidentId", "responder_request_targets"),
	}, func(ctx core.ActionCallContext) (any, error) { return callWithClient(ctx, cancelResponderRequest) }}
}

func cancelResponderRequest(c *Client, i callInput) (any, error) {
	targets, err := i.responderTargets()
	if err != nil {
		return nil, err
	}
	id := i.text("incidentId")
	payload := map[string]any{"requester_id": i.text("requesterId"), "responder_request_targets": targets}
	var response struct {
		Targets []struct {
			responderTarget
			Result string `json:"result"`
		} `json:"responder_request_targets"`
	}
	if err := c.requestJSON(http.MethodPut, incidentPath(id)+"/responder_requests/cancel", "", payload, &response); err != nil {
		return nil, err
	}
	results := make([]map[string]string, 0, len(targets))
	for _, target := range targets {
		outcome := "unavailable"
		for _, observed := range response.Targets {
			if target == observed.responderTarget && observed.Result != "" {
				outcome = observed.Result
				break
			}
		}
		results = append(results, map[string]string{"id": target.ID, "type": target.Type, "result": outcome})
	}
	return map[string]any{"incidentId": id, "responder_request_targets": results}, nil
}

package datadog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type object = map[string]any
type fields = []configuration.Field

type runnerAction struct {
	method, description string
	fields              fields
	definition          core.ActionCallDefinition
	run                 func(*Client, object) (any, error)
}

func (a runnerAction) Name() string                              { return "datadog." + a.method }
func (a runnerAction) Description() string                       { return a.description }
func (a runnerAction) Configuration() []configuration.Field      { return a.fields }
func (a runnerAction) CallDefinition() core.ActionCallDefinition { return a.definition }

func (a runnerAction) Call(ctx core.ActionCallContext) (any, error) {
	input, ok := ctx.Configuration.(map[string]any)
	if !ok {
		return nil, invalidInput("Pass an object with the action inputs.")
	}
	if err := validateJSONFields(a.fields, input); err != nil {
		return nil, err
	}
	client, err := newRunnerClient(ctx)
	if err != nil {
		return nil, err
	}
	return a.run(client, input)
}

// Canvas configuration accepts JSON and expression strings for object and list fields.
// Runner inputs must use actual JSON objects and arrays.
func validateJSONFields(schema fields, input object) error {
	for _, field := range schema {
		value, present := input[field.Name]
		if !present {
			continue
		}
		switch field.Type {
		case configuration.FieldTypeObject:
			nested, ok := value.(map[string]any)
			if !ok {
				return invalidInput(field.Name + " must be an object.")
			}
			if err := validateJSONFields(field.TypeOptions.Object.Schema, nested); err != nil {
				return err
			}
		case configuration.FieldTypeList:
			if _, ok := value.([]any); !ok {
				return invalidInput(field.Name + " must be an array.")
			}
		}
	}
	return nil
}

func newRunnerClient(ctx core.ActionCallContext) (*Client, error) {
	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	client.requestContext = ctx.Context
	client.withResourceLock = ctx.WithResourceLock
	return client, nil
}

type actionGroup struct {
	label   string
	actions []runnerAction
}

func datadogActionGroups() []actionGroup {
	return []actionGroup{
		{"Events", []runnerAction{searchAction("searchEvents", "Search events in a time range.", "/api/v2/events", "events", eventSchema), getEventAction()}},
		{"Metrics", []runnerAction{metricsAction()}},
		{"Logs", []runnerAction{searchAction("searchLogs", "Search logs in a time range.", "/api/v2/logs/events", "logs", logSchema)}},
		{"Monitors", monitorActions()},
		{"Downtime", downtimeActions()},
		{"Incidents", incidentActions()},
		{"Discovery", discoveryActions()},
	}
}

func (*Datadog) RunnerActions() []core.CallableIntegrationAction {
	var actions []core.CallableIntegrationAction
	for _, group := range datadogActionGroups() {
		for _, action := range group.actions {
			actions = append(actions, action)
		}
	}
	return actions
}

func (*Datadog) CapabilityGroups() []core.CapabilityGroup {
	groups := []core.CapabilityGroup{{Label: "Error Tracking", Capabilities: []core.Capability{{Name: (&OnErrorTrackingAlert{}).Name()}}}}
	for _, group := range datadogActionGroups() {
		capabilities := []core.Capability{}
		if group.label == "Events" {
			capabilities = append(capabilities, core.Capability{Name: (&CreateEvent{}).Name()})
		}
		for _, action := range group.actions {
			// Runner-only capabilities have no canvas component type.
			capabilities = append(capabilities, core.Capability{Name: action.Name(), Label: action.method, Description: action.Description()})
		}
		groups = append(groups, core.CapabilityGroup{Label: group.label, Capabilities: capabilities})
	}
	return groups
}

var (
	stringSchema = object{"type": "string"}
	numberSchema = object{"type": "number"}
	boolSchema   = object{"type": "boolean"}
)

func arraySchema(items object) object { return object{"type": "array", "items": items} }

func resourceSchema(name string, attributes object) object {
	return core.ObjectCallSchema(name, object{"id": stringSchema, "type": stringSchema, "attributes": attributes}, "id")
}

func field(name string, kind string, required bool) configuration.Field {
	return configuration.Field{Name: name, Label: name, Type: kind, Required: required}
}

func text(name string, required bool) configuration.Field {
	return field(name, configuration.FieldTypeString, required)
}

func boundedInt(name string, min, max int) configuration.Field {
	f := field(name, configuration.FieldTypeNumber, false)
	f.TypeOptions = &configuration.TypeOptions{Number: &configuration.NumberTypeOptions{Min: &min, Max: &max}}
	return f
}

func stringsField(name string) configuration.Field {
	f := field(name, configuration.FieldTypeList, false)
	maxItems := 200
	f.TypeOptions = &configuration.TypeOptions{List: &configuration.ListTypeOptions{
		MaxItems: &maxItems, ItemDefinition: &configuration.ListItemDefinition{Type: configuration.FieldTypeString},
	}}
	return f
}

func objectField(name string, schema fields) configuration.Field {
	f := field(name, configuration.FieldTypeObject, false)
	f.TypeOptions = &configuration.TypeOptions{Object: &configuration.ObjectTypeOptions{Schema: schema}}
	return f
}

func choice(name string, values ...string) configuration.Field {
	f := field(name, configuration.FieldTypeSelect, false)
	f.TypeOptions = &configuration.TypeOptions{Select: &configuration.SelectTypeOptions{}}
	for _, value := range values {
		f.TypeOptions.Select.Options = append(f.TypeOptions.Select.Options, configuration.FieldOption{Label: value, Value: value})
	}
	return f
}

func invalidInput(message string) error { return &core.ActionInputError{Err: errors.New(message)} }

func (c *Client) runnerRequest(method, path string, query url.Values, payload any, output any) error {
	return c.runnerRequestURL(method, c.BaseURL+path, query, payload, output)
}

func (c *Client) runnerRequestURL(method, requestURL string, query url.Values, payload any, output any) error {
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(encoded)
	}
	if len(query) > 0 {
		requestURL += "?" + query.Encode()
	}
	response, err := c.execRequest(method, requestURL, body)
	if err != nil || output == nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(response))
	decoder.UseNumber()
	if err := decoder.Decode(output); err != nil {
		return errors.New("Datadog returned an invalid response")
	}
	return nil
}

var eventUIDPattern = regexp.MustCompile(`^[A-Za-z0-9_+=-]{1,256}$`)

func getEventAction() runnerAction {
	schema := resourceSchema("DatadogEventDetails", core.ObjectCallSchema("", object{
		"message": stringSchema, "timestamp": stringSchema, "tags": arraySchema(stringSchema),
	}))
	return runnerAction{"getEvent", "Read an ingested event by its UID. Datadog can return not found before ingestion finishes.",
		fields{text("id", true)}, core.ActionCallDefinition{ReadOnly: true, OutputSchema: schema}, func(c *Client, input object) (any, error) {
			id := input["id"].(string)
			if !eventUIDPattern.MatchString(id) {
				return nil, invalidInput("Enter a valid Datadog event UID.")
			}
			return c.jsonAPIResource(http.MethodGet, "/api/v2/events/"+url.PathEscape(id), nil)
		}}
}

func integerInput(input object, key string, fallback int) (int, error) {
	value, ok := input[key]
	if !ok {
		return fallback, nil
	}
	encoded := fmt.Sprint(value)
	if number, ok := value.(float64); ok {
		encoded = strconv.FormatFloat(number, 'f', -1, 64)
	}
	number, err := strconv.Atoi(encoded)
	if err != nil {
		return 0, invalidInput(key + " must be an integer.")
	}
	return number, nil
}

func numericID(input object, key string) (string, error) {
	id, _ := input[key].(string)
	parsed, err := strconv.ParseInt(id, 10, 64)
	if err != nil || parsed <= 0 || strconv.FormatInt(parsed, 10) != id {
		return "", invalidInput(key + " must be a positive decimal ID.")
	}
	return id, nil
}

func resourceID(input object) (string, error) {
	id, _ := input["id"].(string)
	parsed, err := uuid.Parse(id)
	if err != nil || parsed == uuid.Nil || !strings.EqualFold(id, parsed.String()) {
		return "", invalidInput("Enter a valid resource ID.")
	}
	return parsed.String(), nil
}

func checkedResource(resource object) (object, error) {
	if id, ok := resource["id"].(string); !ok || id == "" {
		return nil, errors.New("Datadog returned no resource ID")
	}
	return resource, nil
}

func (c *Client) jsonAPIResource(method, path string, payload any) (object, error) {
	var response struct{ Data object }
	if err := c.runnerRequest(method, path, nil, payload, &response); err != nil {
		return nil, err
	}
	return checkedResource(response.Data)
}

func deleteAction(name, description, path, resultKey string, validateID func(object) (string, error)) runnerAction {
	return runnerAction{name, description, fields{text("id", true)}, core.ActionCallDefinition{
		OutputSchema: core.ObjectCallSchema("", object{"id": stringSchema, resultKey: boolSchema}, "id", resultKey),
	}, func(c *Client, input object) (any, error) {
		id, err := validateID(input)
		if err != nil {
			return nil, err
		}
		if err := c.runnerRequest(http.MethodDelete, path+"/"+id, nil, nil, nil); err != nil {
			return nil, err
		}
		return object{"id": id, resultKey: true}, nil
	}}
}

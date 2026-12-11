package pagerduty

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

type runnerAction struct {
	method     string
	definition core.ActionCallDefinition
	call       func(core.ActionCallContext) (any, error)
}

func (a runnerAction) Name() string                                 { return "pagerduty." + a.method }
func (a runnerAction) Description() string                          { return a.definition.Description }
func (a runnerAction) Configuration() []configuration.Field         { return a.definition.InputFields }
func (a runnerAction) CallDefinition() core.ActionCallDefinition    { return a.definition }
func (a runnerAction) Call(ctx core.ActionCallContext) (any, error) { return a.call(ctx) }

var (
	stringSchema   = map[string]any{"type": "string"}
	boolSchema     = map[string]any{"type": "boolean"}
	intSchema      = map[string]any{"type": "integer"}
	refSchema      = core.ObjectCallSchema("PagerDutyReference", map[string]any{"id": stringSchema, "type": stringSchema, "summary": stringSchema, "html_url": stringSchema}, "id")
	incidentSchema = core.ObjectCallSchema("PagerDutyIncident", map[string]any{
		"id": stringSchema, "title": stringSchema, "status": stringSchema, "urgency": stringSchema,
		"incident_number": intSchema, "html_url": stringSchema, "created_at": stringSchema, "service": refSchema,
	}, "id")
	incidentResult  = wrappedSchema("PagerDutyIncidentResult", "incident", incidentSchema)
	noteSchema      = core.ObjectCallSchema("PagerDutyNote", map[string]any{"id": stringSchema, "content": stringSchema, "created_at": stringSchema, "user": refSchema}, "id")
	logSchema       = core.ObjectCallSchema("PagerDutyLogEntry", map[string]any{"id": stringSchema, "type": stringSchema, "summary": stringSchema, "created_at": stringSchema, "agent": nullable(refSchema)}, "id")
	incidentIDField = textField("incidentId", "Incident ID", true)
	actorField      = textField("fromEmail", "Email address of a PagerDuty user. Required for App OAuth and account API tokens.", false)
)

func textField(name, description string, required bool) configuration.Field {
	return configuration.Field{Name: name, Label: description, Description: description, Type: configuration.FieldTypeString, Required: required}
}

func numberField(name, description string, min, max int) configuration.Field {
	field := textField(name, description, false)
	field.Type = configuration.FieldTypeNumber
	field.TypeOptions = &configuration.TypeOptions{Number: &configuration.NumberTypeOptions{Min: &min, Max: &max}}
	return field
}

func selectField(name, description string, required bool, choices ...string) configuration.Field {
	field := textField(name, description, required)
	field.Type = configuration.FieldTypeSelect
	field.TypeOptions = &configuration.TypeOptions{Select: &configuration.SelectTypeOptions{}}
	for _, value := range choices {
		field.TypeOptions.Select.Options = append(field.TypeOptions.Select.Options, configuration.FieldOption{Label: value, Value: value})
	}
	return field
}

func listField(name, description string, required bool) configuration.Field {
	field := textField(name, description, required)
	field.Type = configuration.FieldTypeList
	field.TypeOptions = &configuration.TypeOptions{List: &configuration.ListTypeOptions{ItemDefinition: &configuration.ListItemDefinition{Type: configuration.FieldTypeString}}}
	return field
}

func arraySchema(items map[string]any) map[string]any {
	return map[string]any{"type": "array", "items": items}
}

func wrappedSchema(title, key string, value map[string]any) map[string]any {
	return core.ObjectCallSchema(title, map[string]any{key: value}, key)
}

func pageSchema(title, key string, item map[string]any) map[string]any {
	return core.ObjectCallSchema(title, map[string]any{
		key: arraySchema(item), "limit": intSchema, "offset": intSchema, "total": intSchema, "more": boolSchema, "nextOffset": intSchema,
	}, key, "limit", "offset", "more")
}

func pageFields() []configuration.Field {
	return []configuration.Field{
		numberField("limit", "Page size", 1, 100), numberField("offset", "Page offset", 0, 10000),
		{Name: "total", Label: "Include total", Description: "Ask PagerDuty to count matching results.", Type: configuration.FieldTypeBool},
	}
}

type callInput map[string]any

func (i callInput) text(key string) string { value, _ := i[key].(string); return value }

func (i callInput) strings(key string) ([]string, error) {
	var values []string
	switch list := i[key].(type) {
	case nil:
		return nil, nil
	case []any:
		values = make([]string, 0, len(list))
		for _, entry := range list {
			value, ok := entry.(string)
			if !ok {
				return nil, inputError("%s must contain strings", key)
			}
			values = append(values, value)
		}
	case []string:
		values = list
	default:
		return nil, inputError("%s must be a list", key)
	}
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return nil, inputError("%s cannot contain empty values", key)
		}
	}
	return values, nil
}

func inputError(format string, args ...any) error {
	return &core.ActionInputError{Err: fmt.Errorf(format, args...)}
}

func optionalText(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func validResourceID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\% \t\r\n")
}

func callWithClient(ctx core.ActionCallContext, fn func(*Client, callInput) (any, error)) (any, error) {
	input, ok := ctx.Configuration.(map[string]any)
	if !ok {
		return nil, inputError("pass an object with the action inputs")
	}
	for _, key := range []string{"incidentId", "maintenanceWindowId", "scheduleId", "escalationPolicyId", "requesterId", "responderRequestId"} {
		if _, present := input[key]; present && !validResourceID(callInput(input).text(key)) {
			return nil, inputError("enter a valid %s", key)
		}
	}
	client, err := NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, fmt.Errorf("PagerDuty connection credentials are unavailable")
	}
	return fn(client, input)
}

func (i callInput) actor(client *Client) (string, error) {
	actor := i.text("fromEmail")
	if actor == "" && client.AuthType != AuthTypeAppOAuth {
		return "", nil
	}
	address, err := mail.ParseAddress(actor)
	if err != nil || address.Address != actor || address.Name != "" {
		return "", inputError("fromEmail must be the email address of a PagerDuty user")
	}
	return actor, nil
}

func incidentResponse(result map[string]any, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return resourceResponse(result, "incident")
}

func resourceResponse(result map[string]any, key string) (any, error) {
	resource, _ := result[key].(map[string]any)
	if id, _ := resource["id"].(string); id == "" {
		return nil, fmt.Errorf("PagerDuty returned no %s reference", key)
	}
	return map[string]any{key: resource}, nil
}

func (i callInput) pageQuery() (url.Values, error) {
	query := url.Values{}
	for _, key := range []string{"limit", "offset"} {
		if value, ok := i[key]; ok {
			number, err := strconv.Atoi(fmt.Sprint(value))
			if err != nil {
				return nil, inputError("%s must be an integer", key)
			}
			query.Set(key, strconv.Itoa(number))
		}
	}
	if value, ok := i["total"]; ok {
		query.Set("total", fmt.Sprint(value))
	}
	return query, nil
}

func (c *Client) readPage(path, key string, query url.Values) (any, error) {
	var raw json.RawMessage
	if err := c.requestJSON(http.MethodGet, withQuery(path, query), "", nil, &raw); err != nil {
		return nil, err
	}
	var page struct {
		Limit, Offset, Total *int
		More                 *bool
	}
	if err := json.Unmarshal(raw, &page); err != nil || page.Limit == nil || page.Offset == nil || page.More == nil || *page.Limit <= 0 || *page.Offset < 0 {
		return nil, fmt.Errorf("PagerDuty did not return valid page information")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("PagerDuty returned invalid page information")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(fields[key], &items); err != nil || items == nil {
		return nil, fmt.Errorf("PagerDuty returned no %s list", key)
	}
	result := map[string]any{key: items, "limit": *page.Limit, "offset": *page.Offset, "more": *page.More}
	if page.Total != nil {
		result["total"] = *page.Total
	}
	if *page.More {
		result["nextOffset"] = *page.Offset + *page.Limit
	}
	return result, nil
}

func withQuery(path string, query url.Values) string {
	if len(query) == 0 {
		return path
	}
	return path + "?" + query.Encode()
}

func copyQuery(query url.Values, input callInput, keys ...string) {
	for _, key := range keys {
		if value, ok := input[key]; ok {
			query.Set(key, fmt.Sprint(value))
		}
	}
}

func listQuery(query url.Values, input callInput, field, parameter string) error {
	values, err := input.strings(field)
	if err != nil {
		return err
	}
	for _, value := range values {
		query.Add(parameter, value)
	}
	return nil
}

func getResource(method, description, path, idField, key string, schema map[string]any, queryFields ...string) runnerAction {
	fields := []configuration.Field{textField(idField, "Resource ID", true)}
	for _, field := range queryFields {
		fields = append(fields, textField(field, field, false))
	}
	return runnerAction{method, core.ActionCallDefinition{Description: description, InputFields: fields, OutputSchema: wrappedSchema("", key, schema), ReadOnly: true},
		func(ctx core.ActionCallContext) (any, error) {
			return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
				query := url.Values{}
				copyQuery(query, i, queryFields...)
				var response map[string]any
				if err := c.requestJSON(http.MethodGet, withQuery(path+url.PathEscape(i.text(idField)), query), "", nil, &response); err != nil {
					return nil, err
				}
				return resourceResponse(response, key)
			})
		}}
}

func listResources(method, description, key string, schema map[string]any, fields []configuration.Field, filters func(url.Values, callInput) error) runnerAction {
	return runnerAction{method, core.ActionCallDefinition{Description: description, InputFields: append(pageFields(), fields...), OutputSchema: pageSchema("", key, schema), ReadOnly: true},
		func(ctx core.ActionCallContext) (any, error) {
			return callWithClient(ctx, func(c *Client, i callInput) (any, error) {
				query, err := i.pageQuery()
				if err != nil {
					return nil, err
				}
				if err := filters(query, i); err != nil {
					return nil, err
				}
				return c.readPage("/"+key, key, query)
			})
		}}
}

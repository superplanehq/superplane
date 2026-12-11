package core

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/superplanehq/superplane/pkg/configuration"
)

// ActionCallDefinition describes the standalone result and input semantics.
// Names and input fields remain owned by Action. A call can describe a result
// that differs from the canvas behavior.
type ActionCallDefinition struct {
	Description               string
	OutputSchema              map[string]any
	ReadOnly                  bool
	PartialUpdate             bool
	RequiresExecutionDeadline bool
}

// Prepare applies defaults before validation, without changing the caller's map.
// Optional patch fields stay absent so a body update cannot reopen an issue.
func (c ActionCallContext) Prepare(action Configurable, definition ActionCallDefinition) (ActionCallContext, error) {
	values, ok := c.Configuration.(map[string]any)
	if !ok || values == nil {
		return c, fmt.Errorf("pass an object with the action inputs")
	}
	normalized, err := prepareCallFields(action.Configuration(), values, definition.PartialUpdate)
	if err != nil {
		return c, err
	}
	c.Configuration = normalized
	return c, c.Validate(action)
}

func prepareCallFields(fields []configuration.Field, values map[string]any, partial bool) (map[string]any, error) {
	result := maps.Clone(values)
	for name := range values {
		if !slices.ContainsFunc(fields, func(field configuration.Field) bool { return field.Name == name }) {
			return nil, fmt.Errorf("unknown input field %q", name)
		}
	}
	for _, field := range fields {
		value, exists := values[field.Name]
		if !exists && field.Default != nil && (!partial || field.Required) {
			var err error
			value, err = callFieldDefault(field)
			if err != nil {
				return nil, err
			}
			exists = true
			result[field.Name] = value
		}
		if !exists {
			continue
		}
		if value == nil {
			return nil, fmt.Errorf("field %s cannot be null", field.Name)
		}
		if field.Type == configuration.FieldTypeObject && field.TypeOptions != nil && field.TypeOptions.Object != nil {
			if object, ok := value.(map[string]any); ok {
				prepared, err := prepareCallFields(field.TypeOptions.Object.Schema, object, partial)
				if err != nil {
					return nil, fmt.Errorf("field %s: %w", field.Name, err)
				}
				result[field.Name] = prepared
			}
		}
		if field.Type == configuration.FieldTypeList && field.TypeOptions != nil && field.TypeOptions.List != nil && field.TypeOptions.List.ItemDefinition != nil {
			item := field.TypeOptions.List.ItemDefinition
			if list, ok := value.([]any); ok && item.Type == configuration.FieldTypeObject {
				prepared := make([]any, len(list))
				for i, entry := range list {
					object, ok := entry.(map[string]any)
					if !ok {
						return nil, fmt.Errorf("field %s: item %d must be an object", field.Name, i)
					}
					normalized, err := prepareCallFields(item.Schema, object, partial)
					if err != nil {
						return nil, fmt.Errorf("field %s: item %d: %w", field.Name, i, err)
					}
					prepared[i] = normalized
				}
				result[field.Name] = prepared
			}
		}
	}
	return result, nil
}

// CallInputSchema uses the same field definitions and defaults as Prepare.
func CallInputSchema(fields []configuration.Field, partial bool) (map[string]any, error) {
	properties := map[string]any{}
	required := []string{}
	conditions := []any{}
	for _, field := range fields {
		schema, err := callFieldSchema(field, partial)
		if err != nil {
			return nil, fmt.Errorf("field %s: %w", field.Name, err)
		}
		properties[field.Name] = schema
		hasDefault := field.Default != nil && (!partial || field.Required)
		if field.Required && !hasDefault {
			required = append(required, field.Name)
		}
		if len(field.RequiredConditions) > 0 && !hasDefault {
			alternatives := []any{}
			for _, condition := range field.RequiredConditions {
				defaultValue := ""
				values := make([]any, 0, len(condition.Values))
				dependency := slices.IndexFunc(fields, func(f configuration.Field) bool { return f.Name == condition.Field })
				if dependency >= 0 {
					selector := fields[dependency]
					if selector.Default != nil && (!partial || selector.Required) {
						defaultValue = fmt.Sprint(selector.Default)
					}
					for _, value := range condition.Values {
						if selector.Type != configuration.FieldTypeBool {
							values = append(values, value)
							continue
						}
						if value == "true" || value == "false" {
							values = append(values, value == "true")
						}
					}
				}
				if len(values) > 0 {
					alternatives = append(alternatives, map[string]any{"properties": map[string]any{condition.Field: map[string]any{"enum": values}}, "required": []string{condition.Field}})
				}
				if slices.Contains(condition.Values, defaultValue) {
					alternatives = append(alternatives, map[string]any{"not": map[string]any{"required": []string{condition.Field}}})
				}
			}
			if len(alternatives) > 0 {
				conditions = append(conditions, map[string]any{"if": map[string]any{"anyOf": alternatives}, "then": map[string]any{"required": []string{field.Name}}})
			}
		}
	}
	schema := map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
	if len(conditions) > 0 {
		schema["allOf"] = conditions
	}
	return schema, nil
}

func callFieldSchema(field configuration.Field, partial bool) (map[string]any, error) {
	schema := map[string]any{"description": field.Description}
	switch field.Type {
	case configuration.FieldTypeString, configuration.FieldTypeText, configuration.FieldTypeExpression, configuration.FieldTypeDateTime, configuration.FieldTypeXML, configuration.FieldTypeTimezone, configuration.FieldTypeGitRef:
		schema["type"] = "string"
	case configuration.FieldTypeIntegrationResource:
		schema["type"] = "string"
		if field.TypeOptions != nil && field.TypeOptions.Resource != nil && field.TypeOptions.Resource.Multi {
			schema["type"] = "array"
			schema["items"] = map[string]any{"type": "string"}
		}
	case configuration.FieldTypeBool:
		schema["type"] = "boolean"
	case configuration.FieldTypeNumber:
		schema["type"] = "number"
	case configuration.FieldTypeSelect:
		schema["type"] = "string"
		if field.TypeOptions != nil && field.TypeOptions.Select != nil && len(field.TypeOptions.Select.Options) > 0 {
			values := []string{}
			for _, option := range field.TypeOptions.Select.Options {
				if !option.Disabled {
					values = append(values, option.Value)
				}
			}
			schema["enum"] = values
		}
	case configuration.FieldTypeMultiSelect:
		schema["type"] = "array"
		schema["items"] = map[string]any{"type": "string"}
	case configuration.FieldTypeList:
		schema["type"] = "array"
		if field.TypeOptions == nil || field.TypeOptions.List == nil || field.TypeOptions.List.ItemDefinition == nil {
			return nil, fmt.Errorf("list item definition is required")
		}
		item := field.TypeOptions.List.ItemDefinition
		items, err := callFieldSchema(configuration.Field{Type: item.Type, TypeOptions: &configuration.TypeOptions{Object: &configuration.ObjectTypeOptions{Schema: item.Schema}}}, partial)
		if err != nil {
			return nil, err
		}
		schema["items"] = items
		if maximum := field.TypeOptions.List.MaxItems; maximum != nil {
			schema["maxItems"] = *maximum
		}
	case configuration.FieldTypeObject:
		if field.TypeOptions == nil || field.TypeOptions.Object == nil {
			schema["type"] = "object"
			break
		}
		object, err := CallInputSchema(field.TypeOptions.Object.Schema, partial)
		if err != nil {
			return nil, err
		}
		schema = object
	default:
		return nil, fmt.Errorf("unsupported call field type %q", field.Type)
	}
	if field.Default != nil && (!partial || field.Required) {
		value, err := callFieldDefault(field)
		if err != nil {
			return nil, err
		}
		schema["default"] = value
	}
	if field.TypeOptions != nil {
		if limits := field.TypeOptions.String; limits != nil {
			if limits.MinLength != nil {
				schema["minLength"] = *limits.MinLength
			}
			if limits.MaxLength != nil {
				schema["maxLength"] = *limits.MaxLength
			}
		}
		if limits := field.TypeOptions.Number; limits != nil {
			if limits.Min != nil {
				schema["minimum"] = *limits.Min
			}
			if limits.Max != nil {
				schema["maximum"] = *limits.Max
			}
		}
	}
	return schema, nil
}

// Canvas editors also store defaults as text. Runner callers send typed JSON.
func callFieldDefault(field configuration.Field) (any, error) {
	text, ok := field.Default.(string)
	if !ok {
		return field.Default, nil
	}
	switch field.Type {
	case configuration.FieldTypeNumber:
		return strconv.ParseFloat(text, 64)
	case configuration.FieldTypeBool:
		return strconv.ParseBool(text)
	case configuration.FieldTypeObject, configuration.FieldTypeList, configuration.FieldTypeMultiSelect:
		var value any
		err := json.Unmarshal([]byte(text), &value)
		return value, err
	default:
		return text, nil
	}
}

// ObjectCallSchema describes stable provider fields while allowing other response fields.
func ObjectCallSchema(name string, properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{"title": name, "type": "object", "properties": properties, "additionalProperties": true}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

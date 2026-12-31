package core

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
)

// ActionCallDefinition describes the standalone result and input semantics.
// A call uses the action's configuration by default. Standalone inputs and
// results can differ from the canvas contract.
type ActionCallDefinition struct {
	Description               string
	InputFields               []configuration.Field // nil uses the canvas configuration fields.
	ExactlyOneOf              []string              // Input fields of which exactly one must be present.
	OutputSchema              map[string]any
	ReadOnly                  bool
	PartialUpdate             bool
	RequiresExecutionDeadline bool
}

func (d ActionCallDefinition) Fields(action Configurable) []configuration.Field {
	if d.InputFields != nil {
		return d.InputFields
	}
	return action.Configuration()
}

// Prepare applies defaults before validation, without changing the caller's map.
// Optional patch fields stay absent so a body update cannot reopen an issue.
func (c ActionCallContext) Prepare(action Configurable, definition ActionCallDefinition) (ActionCallContext, error) {
	values, ok := c.Configuration.(map[string]any)
	if !ok || values == nil {
		return c, fmt.Errorf("pass an object with the action inputs")
	}
	fields := definition.Fields(action)
	normalized, err := prepareCallFields(fields, values, definition.PartialUpdate)
	if err != nil {
		return c, err
	}
	c.Configuration = normalized
	if err := validateCallFields(fields, normalized); err != nil {
		return c, err
	}
	if len(definition.ExactlyOneOf) > 0 {
		present := 0
		for _, name := range definition.ExactlyOneOf {
			if _, ok := normalized[name]; ok {
				present++
			}
		}
		if present != 1 {
			return c, fmt.Errorf("supply exactly one of: %s", strings.Join(definition.ExactlyOneOf, ", "))
		}
	}
	return c, nil
}

// InputSchema describes the inputs accepted by Prepare.
func (d ActionCallDefinition) InputSchema(action Configurable) (map[string]any, error) {
	schema, err := CallInputSchema(d.Fields(action), d.PartialUpdate)
	if err != nil {
		return nil, err
	}
	if len(d.ExactlyOneOf) > 0 {
		alternatives := make([]any, 0, len(d.ExactlyOneOf))
		for _, name := range d.ExactlyOneOf {
			alternatives = append(alternatives, map[string]any{"required": []string{name}})
		}
		schema["oneOf"] = alternatives
	}
	return schema, nil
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
			value, exists = field.Default, true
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
				alternatives = append(alternatives, map[string]any{"properties": map[string]any{condition.Field: map[string]any{"enum": condition.Values}}, "required": []string{condition.Field}})
				defaultValue := ""
				for _, dependency := range fields {
					if dependency.Name == condition.Field && dependency.Default != nil && (!partial || dependency.Required) {
						defaultValue = fmt.Sprint(dependency.Default)
					}
				}
				if slices.Contains(condition.Values, defaultValue) {
					alternatives = append(alternatives, map[string]any{"not": map[string]any{"required": []string{condition.Field}}})
				}
			}
			conditions = append(conditions, map[string]any{"if": map[string]any{"anyOf": alternatives}, "then": map[string]any{"required": []string{field.Name}}})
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
	case configuration.FieldTypeString, configuration.FieldTypeText, configuration.FieldTypeExpression, configuration.FieldTypeGitRef, configuration.FieldTypeDate, configuration.FieldTypeDateTime:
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
			return nil, fmt.Errorf("object schema is required")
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
		schema["default"] = field.Default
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

// ObjectCallSchema describes stable provider fields while allowing other response fields.
func ObjectCallSchema(name string, properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{"title": name, "type": "object", "properties": properties, "additionalProperties": true}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

package canvasconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/expr-lang/expr/parser"
	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	yamlv3 "gopkg.in/yaml.v3"
)

type Scope struct {
	CanvasID  uuid.UUID
	VersionID uuid.UUID
}

func Schema(reg *registry.Registry, kind, name string) ([]configuration.Field, bool) {
	if reg == nil {
		return nil, false
	}
	if name == models.CursorRunnerComponent {
		reg = contexts.FactoryActionRegistry(reg)
	}
	var component core.Configurable
	var err error
	switch kind {
	case models.NodeTypeComponent:
		component, err = reg.GetAction(name)
	case models.NodeTypeTrigger:
		component, err = reg.GetTrigger(name)
	case models.NodeTypeWidget:
		component, err = reg.GetWidget(name)
	default:
		return nil, false
	}
	if err != nil || component == nil {
		return nil, false
	}
	fields := component.Configuration()
	if kind == models.NodeTypeComponent && isGrafanaSyntheticCheck(name) {
		fields = grafanaCredentialAliases(fields, name == "grafana.createHttpSyntheticCheck")
	}
	return fields, true
}

func isGrafanaSyntheticCheck(name string) bool {
	return name == "grafana.createHttpSyntheticCheck" || name == "grafana.updateHttpSyntheticCheck"
}

func grafanaCredentialAliases(fields []configuration.Field, create bool) []configuration.Field {
	var credentials []configuration.Field
	for _, field := range fields {
		if field.Name == "request" {
			for _, child := range objectFields(field) {
				if child.Name == "basicAuth" || child.Name == "bearerToken" {
					credentials = append(credentials, child)
				}
			}
		}
	}
	fields = slices.Clone(fields)
	if create {
		// Create flattens all three sections before decoding the provider settings.
		for i, field := range fields {
			if field.Name == "schedule" || field.Name == "validation" {
				fields[i].TypeOptions = &configuration.TypeOptions{Object: &configuration.ObjectTypeOptions{
					Schema: append(slices.Clone(objectFields(field)), credentials...),
				}}
			}
		}
	}
	return append(fields, credentials...)
}

func ProtectNode(reg *registry.Registry, scope Scope, node models.Node) models.Node {
	fields, known := Schema(reg, node.Type, node.ComponentName())
	if node.ErrorMessage != nil {
		message := SafeDiagnostic(*node.ErrorMessage, fields, known)
		node.ErrorMessage = &message
	}
	if node.WarningMessage != nil {
		message := SafeDiagnostic(*node.WarningMessage, fields, known)
		node.WarningMessage = &message
	}
	if len(node.Configuration) == 0 {
		return node
	}
	if !known || configuration.RejectKeepMarkers(node.ID, node.Configuration) != nil {
		node.Configuration = marker(scope, node, "configuration", "node")
		return node
	}
	node.Configuration, _ = transformObject("configuration", node.Configuration, nil, fields, func(path string, _ configuration.Field, value, _ any) (any, error) {
		kind := "field"
		if isWholeCredentialExpression(value) {
			kind = "expression"
		}
		return marker(scope, node, path, kind), nil
	})
	return node
}

func RedactSnapshot(fields []configuration.Field, known bool, values map[string]any) map[string]any {
	if !known || configuration.RejectKeepMarkers("", values) != nil {
		return nil
	}
	redacted, _ := transformObject("configuration", values, nil, fields, func(_ string, _ configuration.Field, _, _ any) (any, error) {
		return nil, nil
	})
	return redacted
}

func HasSensitiveFields(fields []configuration.Field) bool {
	return slices.ContainsFunc(fields, func(field configuration.Field) bool {
		return field.Sensitive || HasSensitiveFields(objectFields(field)) || HasSensitiveFields(listFields(field))
	})
}

// SafeDiagnostic suppresses provider and validation details that can echo settings.
func SafeDiagnostic(message string, fields []configuration.Field, known bool) string {
	if message != "" && (!known || HasSensitiveFields(fields)) {
		return "Check the node configuration."
	}
	return message
}

func RestoreNode(reg *registry.Registry, scope Scope, incoming, stored models.Node) (map[string]any, error) {
	values := incoming.Configuration
	if configuration.RejectKeepMarkers(incoming.ID, values) == nil {
		return values, nil
	}
	if !sameNodeScope(incoming, stored) || configuration.RejectKeepMarkers(stored.ID, stored.Configuration) != nil {
		return nil, configuration.RejectKeepMarkers(incoming.ID, values)
	}
	fields, known := Schema(reg, incoming.Type, incoming.ComponentName())
	if !known && len(stored.Configuration) > 0 && reflect.DeepEqual(values, marker(scope, incoming, "configuration", "node")) {
		return stored.Configuration, nil
	}
	if !known {
		return nil, configuration.RejectKeepMarkers(incoming.ID, values)
	}
	restored, err := transformObject("configuration", values, stored.Configuration, fields, func(path string, field configuration.Field, value, saved any) (any, error) {
		if configuration.RejectKeepMarkers(incoming.ID, value) == nil {
			return value, nil
		}
		matches := reflect.DeepEqual(value, marker(scope, incoming, path, "field")) ||
			(isWholeCredentialExpression(saved) && reflect.DeepEqual(value, marker(scope, incoming, path, "expression")))
		if saved == nil || safeReference(field, saved) || !matches {
			return nil, configuration.UnresolvedKeepMarker(incoming.ID, path)
		}
		return saved, nil
	})
	if err != nil {
		return nil, err
	}
	return restored, configuration.RejectKeepMarkers(incoming.ID, restored)
}

// ValidateCredentials admits new references and whole expressions. Only the
// same field of an installed node or authorized draft can retain a legacy value.
func ValidateCredentials(reg *registry.Registry, incoming, baseline []models.Node) error {
	if reg == nil {
		reg = registry.RegisteredComponents()
	}
	seen := make(map[string]bool, len(incoming))
	byID := make(map[string]models.Node, len(baseline))
	for _, node := range baseline {
		if _, exists := byID[node.ID]; exists {
			byID[node.ID] = models.Node{}
			continue
		}
		byID[node.ID] = node
	}
	for _, node := range incoming {
		if node.ID != "" && seen[node.ID] {
			return fmt.Errorf("ambiguous node %q", node.ID)
		}
		seen[node.ID] = true
		if err := configuration.RejectKeepMarkers(node.ID, node.Configuration); err != nil {
			return err
		}
		stored := byID[node.ID]
		if !sameNodeScope(node, stored) {
			stored = models.Node{}
		}
		fields, known := Schema(reg, node.Type, node.ComponentName())
		if !known && node.Ref.Component != nil {
			// The direct-create patcher infers the node type from the component ref.
			fields, _ = Schema(reg, models.NodeTypeComponent, node.Ref.Component.Name)
		}
		_, err := transformObject("configuration", node.Configuration, stored.Configuration, fields, func(path string, field configuration.Field, value, saved any) (any, error) {
			if reflect.DeepEqual(value, saved) || isWholeCredentialExpression(value) || (field.Sensitive && !field.Required && value == "") {
				return value, nil
			}
			//revive:disable-next-line:error-strings The second sentence is a user-facing instruction.
			return nil, fmt.Errorf("node %q, field %s: Select an organization secret.", node.ID, path)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func sameNodeScope(incoming, stored models.Node) bool {
	return incoming.ID == stored.ID && incoming.Type == stored.Type && incoming.ComponentName() == stored.ComponentName() &&
		reflect.DeepEqual(incoming.IntegrationID, stored.IntegrationID)
}

func isWholeCredentialExpression(value any) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "{{") || configuration.ExpressionPlaceholderRegex.FindString(text) != text {
		return false
	}
	_, err := parser.Parse(strings.TrimSpace(text[2 : len(text)-2]))
	return err == nil
}

func marker(scope Scope, node models.Node, path, kind string) map[string]any {
	// The binding contains only identity data. It is not a credential digest.
	binding, _ := json.Marshal([]any{scope.CanvasID, scope.VersionID, node.ID, node.Type, node.ComponentName(), node.IntegrationID, path, kind})
	sum := sha256.Sum256(binding)
	return map[string]any{configuration.KeepMarkerKey: kind + ":" + hex.EncodeToString(sum[:])}
}

type transformSensitive func(path string, field configuration.Field, value, stored any) (any, error)

func transformObject(path string, values, stored map[string]any, fields []configuration.Field, transform transformSensitive) (map[string]any, error) {
	result := maps.Clone(values)
	for _, field := range fields {
		if !field.Sensitive && !HasSensitiveFields(objectFields(field)) && !HasSensitiveFields(listFields(field)) {
			continue
		}
		// Component decoders can match configuration keys without regard to case.
		for key, value := range values {
			if value == nil || !strings.EqualFold(key, field.Name) {
				continue
			}
			fieldPath := configuration.ConfigFieldPath(path, key)
			next, err := transformField(fieldPath, field, value, stored[key], transform)
			if err != nil {
				return nil, err
			}
			result[key] = next
		}
	}
	return result, nil
}

func transformField(path string, field configuration.Field, value, stored any, transform transformSensitive) (any, error) {
	if field.Sensitive {
		if safeReference(field, value) {
			return value, nil
		}
		return transform(path, field, value, stored)
	}
	if fields := objectFields(field); len(fields) != 0 {
		if object, ok := asObject(value); ok {
			if _, isMarker := object[configuration.KeepMarkerKey]; !isMarker {
				saved, _ := asObject(stored)
				return transformObject(path, object, saved, fields, transform)
			}
		}
	}
	if fields := listFields(field); len(fields) != 0 {
		if list, ok := asList(value); ok {
			saved, _ := asList(stored)
			return transformList(path, list, saved, fields, transform)
		}
	}
	// Opaque encodings can hide a nested credential. Protect the entire value.
	return transform(path, field, value, stored)
}

func transformList(path string, list, stored []any, fields []configuration.Field, transform transformSensitive) ([]any, error) {
	result := slices.Clone(list)
	for i, item := range list {
		object, ok := asObject(item)
		if !ok {
			continue
		}
		var saved map[string]any
		if i < len(stored) && sameListItem(object, list, stored, i, fields) {
			saved, _ = asObject(stored[i])
		}
		var err error
		result[i], err = transformObject(fmt.Sprintf("%s[%d]", path, i), object, saved, fields, transform)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func sameListItem(object map[string]any, incoming, stored []any, index int, fields []configuration.Field) bool {
	visible := func(value any) map[string]any {
		obj, _ := asObject(value)
		masked, _ := transformObject("configuration", obj, nil, fields, func(_ string, _ configuration.Field, _, _ any) (any, error) {
			return nil, nil
		})
		return masked
	}
	identity := visible(object)
	if !reflect.DeepEqual(identity, visible(stored[index])) {
		return false
	}
	for j, other := range stored {
		if j != index && reflect.DeepEqual(identity, visible(other)) {
			return false
		}
	}
	for j, other := range incoming {
		if j != index && reflect.DeepEqual(identity, visible(other)) {
			return false
		}
	}
	return true
}

func objectFields(field configuration.Field) []configuration.Field {
	if field.Type == configuration.FieldTypeObject && field.TypeOptions != nil && field.TypeOptions.Object != nil {
		return field.TypeOptions.Object.Schema
	}
	return nil
}

func listFields(field configuration.Field) []configuration.Field {
	if field.Type == configuration.FieldTypeList && field.TypeOptions != nil && field.TypeOptions.List != nil {
		if item := field.TypeOptions.List.ItemDefinition; item != nil && item.Type == configuration.FieldTypeObject {
			return item.Schema
		}
	}
	return nil
}

func asObject(value any) (map[string]any, bool) {
	switch v := value.(type) {
	case map[string]any:
		return v, true
	case map[string]string:
		out := make(map[string]any, len(v))
		for key, val := range v {
			out[key] = val
		}
		return out, true
	case string:
		var out map[string]any
		if json.Unmarshal([]byte(v), &out) != nil || out == nil || hasExpressionKeys(out) {
			return nil, false
		}
		// Do not admit a raw object with duplicate keys hidden by the JSON decoder.
		var strict map[string]any
		return out, yamlv3.Unmarshal([]byte(v), &strict) == nil
	default:
		return nil, false
	}
}

func hasExpressionKeys(value any) bool {
	switch item := value.(type) {
	case map[string]any:
		for key, child := range item {
			if configuration.ExpressionPlaceholderRegex.MatchString(key) || hasExpressionKeys(child) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(item, hasExpressionKeys)
	}
	return false
}

func asList(value any) ([]any, bool) {
	if list, ok := value.([]any); ok {
		return list, true
	}
	v := reflect.ValueOf(value)
	if v.Kind() != reflect.Slice && v.Kind() != reflect.Array {
		return nil, false
	}
	list := make([]any, v.Len())
	for i := range list {
		list[i] = v.Index(i).Interface()
	}
	return list, true
}

func safeReference(field configuration.Field, value any) bool {
	if field.Type != configuration.FieldTypeSecret && field.Type != configuration.FieldTypeSecretKey {
		return false
	}
	if field.Type == configuration.FieldTypeSecretKey {
		_, err := configuration.DecodeSecretKeyRef(value)
		return err == nil
	}
	if _, text := value.(string); text {
		return false
	}
	object, _ := asObject(value)
	secret, _ := object["secret"].(string)
	return len(object) == 1 && configuration.IsReferenceIdentifier(secret)
}

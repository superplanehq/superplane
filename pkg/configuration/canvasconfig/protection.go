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

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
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
	if kind == models.NodeTypeComponent && name == "grafana.updateHttpSyntheticCheck" {
		// Older updates accept these credentials outside the request section.
		fields = append(slices.Clone(fields),
			configuration.Field{Name: "bearerToken", Sensitive: true},
			configuration.Field{Name: "basicAuth", Sensitive: true},
		)
	}
	return fields, true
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
	node.Configuration, _ = transformObject("configuration", node.Configuration, nil, fields, func(path string, _ configuration.Field, _, _ any) (any, error) {
		return marker(scope, node, path, "field"), nil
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
	if incoming.ID != stored.ID || incoming.Type != stored.Type || incoming.ComponentName() != stored.ComponentName() ||
		!reflect.DeepEqual(incoming.IntegrationID, stored.IntegrationID) || configuration.RejectKeepMarkers(stored.ID, stored.Configuration) != nil {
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
		if saved == nil || safeReference(field, saved) || !reflect.DeepEqual(value, marker(scope, incoming, path, "field")) {
			return nil, configuration.UnresolvedKeepMarker(incoming.ID, path)
		}
		return saved, nil
	})
	if err != nil {
		return nil, err
	}
	return restored, configuration.RejectKeepMarkers(incoming.ID, restored)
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
		value, exists := values[field.Name]
		if !exists || value == nil {
			continue
		}
		fieldPath := configuration.ConfigFieldPath(path, field.Name)
		var err error
		switch {
		case field.Sensitive && !safeReference(field, value):
			result[field.Name], err = transform(fieldPath, field, value, stored[field.Name])
		case len(objectFields(field)) != 0:
			object, ok := asObject(value)
			if ok {
				saved, _ := asObject(stored[field.Name])
				result[field.Name], err = transformObject(fieldPath, object, saved, objectFields(field), transform)
			}
		case len(listFields(field)) != 0:
			if list, ok := asList(value); ok {
				saved, _ := asList(stored[field.Name])
				result[field.Name], err = transformList(fieldPath, list, saved, listFields(field), transform)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	return result, nil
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
	default:
		return nil, false
	}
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
	object, ok := asObject(value)
	if !ok || !identifier(object["secret"]) {
		return false
	}
	if field.Type == configuration.FieldTypeSecretKey {
		return len(object) == 2 && identifier(object["key"])
	}
	return len(object) == 1
}

func identifier(value any) bool {
	s, ok := value.(string)
	return ok && strings.TrimSpace(s) != "" && !strings.ContainsAny(s, "{}\r\n")
}

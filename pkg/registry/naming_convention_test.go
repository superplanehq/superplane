package registry_test

import (
	"strings"
	"testing"
	"unicode"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/registry"

	// Import server package which imports all components, triggers, and applications
	_ "github.com/superplanehq/superplane/pkg/server"
)

func TestSensitiveNodeFieldsRequireSecretReferences(t *testing.T) {
	reg := registry.RegisteredComponents()
	var check func(string, []configuration.Field)
	check = func(path string, fields []configuration.Field) {
		for _, field := range fields {
			name := path + "." + field.Name
			if field.Sensitive {
				assert.Contains(t, []string{configuration.FieldTypeSecret, configuration.FieldTypeSecretKey}, field.Type, name)
			}
			if field.TypeOptions == nil {
				continue
			}
			if object := field.TypeOptions.Object; object != nil {
				check(name, object.Schema)
			}
			if list := field.TypeOptions.List; list != nil && list.ItemDefinition != nil {
				check(name+"[]", list.ItemDefinition.Schema)
			}
		}
	}
	for _, action := range reg.ListActions() {
		check(action.Name(), action.Configuration())
	}
	for _, trigger := range reg.ListTriggers() {
		check(trigger.Name(), trigger.Configuration())
	}
	for _, widget := range reg.ListWidgets() {
		check(widget.Name(), widget.Configuration())
	}
	for _, integration := range reg.ListIntegrations() {
		for _, action := range integration.Actions() {
			check(action.Name(), action.Configuration())
		}
		for _, trigger := range integration.Triggers() {
			check(trigger.Name(), trigger.Configuration())
		}
	}
}

// isCamelCase checks if a string follows camelCase naming convention
func isCamelCase(s string) bool {
	if len(s) == 0 || !unicode.IsLower(rune(s[0])) {
		return false
	}
	return !strings.ContainsAny(s, "_-")
}

// isValidName validates component/trigger names (simple or dotted like "app.name" or "app.sub.name")
func isValidName(name string) bool {
	parts := strings.Split(name, ".")
	if len(parts) > 3 {
		return false
	}
	for _, part := range parts {
		if !isCamelCase(part) {
			return false
		}
	}
	return true
}

func TestComponentsAndTriggersUseCamelCaseNames(t *testing.T) {
	reg, err := registry.NewRegistry(&crypto.NoOpEncryptor{}, registry.HTTPOptions{})
	require.NoError(t, err)

	for _, a := range reg.ListActions() {
		assert.True(t, isValidName(a.Name()), "Action %q is not camelCase", a.Name())
	}

	for _, tr := range reg.ListTriggers() {
		assert.True(t, isValidName(tr.Name()), "Trigger %q is not camelCase", tr.Name())
	}

	for _, integration := range reg.ListIntegrations() {
		assert.True(t, isCamelCase(integration.Name()), "Integration %q is not camelCase", integration.Name())

		for _, a := range integration.Actions() {
			assert.True(t, isValidName(a.Name()), "Action %q is not camelCase", a.Name())
		}
		for _, tr := range integration.Triggers() {
			assert.True(t, isValidName(tr.Name()), "Trigger %q is not camelCase", tr.Name())
		}
	}
}

package core

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/configuration"
)

type callConfigurationAction struct {
	Action
	fields []configuration.Field
}

func (a callConfigurationAction) Configuration() []configuration.Field { return a.fields }

func TestActionCallInputs(t *testing.T) {
	action := callConfigurationAction{fields: []configuration.Field{
		{Name: "repository", Type: configuration.FieldTypeString, Required: true},
		{Name: "strategy", Type: configuration.FieldTypeString, Required: true, Default: "specific"},
		{Name: "notify", Type: configuration.FieldTypeBool, Default: true},
		{Name: "state", Type: configuration.FieldTypeString, Default: "open"},
		{Name: "tag", Type: configuration.FieldTypeString, RequiredConditions: []configuration.RequiredCondition{{Field: "strategy", Values: []string{"tag"}}}},
	}}
	t.Run("defaults preserve explicit false and the caller's input", func(t *testing.T) {
		input := map[string]any{"repository": "acme/api", "notify": false}
		call, err := (ActionCallContext{Context: context.Background(), Configuration: input}).Prepare(action, ActionCallDefinition{})
		require.NoError(t, err)
		require.Equal(t, map[string]any{"repository": "acme/api", "strategy": "specific", "notify": false, "state": "open"}, call.Configuration)
		require.Equal(t, map[string]any{"repository": "acme/api", "notify": false}, input)
	})
	t.Run("partial updates do not reopen issues or set optional fields", func(t *testing.T) {
		call, err := (ActionCallContext{Configuration: map[string]any{"repository": "acme/api"}}).Prepare(action, ActionCallDefinition{PartialUpdate: true})
		require.NoError(t, err)
		require.Equal(t, map[string]any{"repository": "acme/api", "strategy": "specific"}, call.Configuration)
	})
	for _, input := range []map[string]any{
		{"repository": " "},
		{"repository": "acme/api", "notify": "false"},
		{"repository": "acme/api", "token": "unexpected credential"},
		{"repository": "acme/api", "notify": nil},
		{"repository": "acme/api", "strategy": "tag", "tag": " "},
	} {
		_, err := (ActionCallContext{Configuration: input}).Prepare(action, ActionCallDefinition{})
		require.Error(t, err)
	}
}

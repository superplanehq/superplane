package registry_test

import (
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	supportcontexts "github.com/superplanehq/superplane/test/support/contexts"
	"github.com/superplanehq/superplane/test/support/impl"
)

func TestRegistry_FindActionHook(t *testing.T) {
	t.Run("finds hook on registered action", func(t *testing.T) {
		called := false
		action := impl.NewDummyAction(impl.DummyActionOptions{
			Name:  "unit_action",
			Hooks: []core.Hook{{Name: "unit-hook", Type: core.HookTypeUser}},
			HandleHookFunc: func(ctx core.ActionHookContext) error {
				called = true
				assert.Equal(t, "unit-hook", ctx.Name)
				return nil
			},
		})

		r := &registry.Registry{
			Actions:      map[string]core.Action{"unit_action": registry.NewPanicableAction(action)},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{},
		}

		gotAction, hook, err := r.FindActionHook("unit_action", "unit-hook")
		require.NoError(t, err)
		require.NotNil(t, hook)
		assert.Equal(t, "unit-hook", hook.Name)
		assert.Equal(t, "unit_action", gotAction.Name())

		err = gotAction.HandleHook(core.ActionHookContext{
			Name:           "unit-hook",
			Logger:         log.NewEntry(log.StandardLogger()),
			HTTP:           &supportcontexts.HTTPContext{},
			Metadata:       &supportcontexts.MetadataContext{},
			ExecutionState: &supportcontexts.ExecutionStateContext{KVs: map[string]string{}},
			Auth:           &supportcontexts.AuthContext{},
			Requests:       &supportcontexts.RequestContext{},
			Integration:    &supportcontexts.IntegrationContext{},
			Secrets:        &supportcontexts.SecretsContext{Values: map[string][]byte{}},
		})
		require.NoError(t, err)
		assert.True(t, called)
	})

	t.Run("finds hook on integration component", func(t *testing.T) {
		called := false
		component := impl.NewDummyAction(impl.DummyActionOptions{
			Name:  "unitapp.action",
			Hooks: []core.Hook{{Name: "integration-action", Type: core.HookTypeUser}},
			HandleHookFunc: func(ctx core.ActionHookContext) error {
				called = true
				assert.Equal(t, "integration-action", ctx.Name)
				return nil
			},
		})

		integration := impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			Actions: []core.Action{component},
		})

		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{"unitapp": registry.NewPanicableIntegration(integration)},
		}

		gotAction, hook, err := r.FindActionHook("unitapp.action", "integration-action")
		require.NoError(t, err)
		require.NotNil(t, hook)
		assert.Equal(t, "integration-action", hook.Name)
		assert.Equal(t, "unitapp.action", gotAction.Name())

		err = gotAction.HandleHook(core.ActionHookContext{
			Name:           "integration-action",
			Logger:         log.NewEntry(log.StandardLogger()),
			HTTP:           &supportcontexts.HTTPContext{},
			Metadata:       &supportcontexts.MetadataContext{},
			ExecutionState: &supportcontexts.ExecutionStateContext{KVs: map[string]string{}},
			Auth:           &supportcontexts.AuthContext{},
			Requests:       &supportcontexts.RequestContext{},
			Integration:    &supportcontexts.IntegrationContext{},
			Secrets:        &supportcontexts.SecretsContext{Values: map[string][]byte{}},
		})
		require.NoError(t, err)
		assert.True(t, called)
	})

	t.Run("returns error when component is missing", func(t *testing.T) {
		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{},
		}

		_, _, err := r.FindActionHook("missing_action", "any-hook")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "action missing_action not registered")
	})

	t.Run("returns error when hook is missing", func(t *testing.T) {
		action := impl.NewDummyAction(impl.DummyActionOptions{
			Name:  "unit_action",
			Hooks: []core.Hook{},
		})

		r := &registry.Registry{
			Actions:      map[string]core.Action{"unit_action": registry.NewPanicableAction(action)},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{},
		}

		_, _, err := r.FindActionHook("unit_action", "missing-hook")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "hook missing-hook not found for action unit_action")
	})
}

func TestRegistry_FindTriggerHook(t *testing.T) {
	t.Run("finds hook on registered trigger", func(t *testing.T) {
		called := false
		trigger := impl.NewDummyTrigger(impl.DummyTriggerOptions{
			Name:  "unit_trigger",
			Hooks: []core.Hook{{Name: "emit", Type: core.HookTypeInternal}},
			HandleHookFunc: func(ctx core.TriggerHookContext) (map[string]any, error) {
				called = true
				assert.Equal(t, "emit", ctx.Name)
				return map[string]any{"ok": true}, nil
			},
		})

		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{"unit_trigger": registry.NewPanicableTrigger(trigger)},
			Integrations: map[string]core.Integration{},
		}

		gotTrigger, hook, err := r.FindTriggerHook("unit_trigger", "emit")
		require.NoError(t, err)
		require.NotNil(t, hook)
		assert.Equal(t, "emit", hook.Name)
		assert.Equal(t, "unit_trigger", gotTrigger.Name())

		_, err = gotTrigger.HandleHook(core.TriggerHookContext{
			Name:        "emit",
			Logger:      log.NewEntry(log.StandardLogger()),
			HTTP:        &supportcontexts.HTTPContext{},
			Metadata:    &supportcontexts.MetadataContext{},
			Requests:    &supportcontexts.RequestContext{},
			Events:      &supportcontexts.EventContext{},
			Webhook:     &supportcontexts.NodeWebhookContext{},
			Integration: &supportcontexts.IntegrationContext{},
		})
		require.NoError(t, err)
		assert.True(t, called)
	})

	t.Run("returns error when trigger is missing", func(t *testing.T) {
		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{},
		}

		_, _, err := r.FindTriggerHook("missing_trigger", "emit")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "trigger missing_trigger not registered")
	})

	t.Run("returns error when hook is missing", func(t *testing.T) {
		trigger := impl.NewDummyTrigger(impl.DummyTriggerOptions{
			Name:  "unit_trigger",
			Hooks: []core.Hook{},
		})

		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{"unit_trigger": registry.NewPanicableTrigger(trigger)},
			Integrations: map[string]core.Integration{},
		}

		_, _, err := r.FindTriggerHook("unit_trigger", "missing-hook")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "hook missing-hook not found for trigger unit_trigger")
	})
}

func TestRegistry_FindIntegrationHook(t *testing.T) {
	t.Run("finds hook on registered integration", func(t *testing.T) {
		called := false
		integration := impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			Hooks: []core.Hook{{Name: "provision", Type: core.HookTypeUser}},
			HandleHook: func(ctx core.IntegrationHookContext) error {
				called = true
				assert.Equal(t, "provision", ctx.Name)
				return nil
			},
		})

		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{"unit_integration": registry.NewPanicableIntegration(integration)},
		}

		gotIntegration, hook, err := r.FindIntegrationHook("unit_integration", "provision")
		require.NoError(t, err)
		require.NotNil(t, hook)
		assert.Equal(t, "provision", hook.Name)
		assert.Equal(t, "dummy", gotIntegration.Name())

		err = gotIntegration.HandleHook(core.IntegrationHookContext{
			Name:        "provision",
			Parameters:  map[string]any{},
			Logger:      log.NewEntry(log.StandardLogger()),
			Requests:    &supportcontexts.RequestContext{},
			Integration: &supportcontexts.IntegrationContext{},
			HTTP:        &supportcontexts.HTTPContext{},
		})
		require.NoError(t, err)
		assert.True(t, called)
	})

	t.Run("returns error when integration is missing", func(t *testing.T) {
		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{},
		}

		_, _, err := r.FindIntegrationHook("missing_integration", "provision")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "integration missing_integration not registered")
	})

	t.Run("returns error when hook is missing", func(t *testing.T) {
		integration := impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			Hooks: []core.Hook{},
		})

		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{"unit_integration": registry.NewPanicableIntegration(integration)},
		}

		_, _, err := r.FindIntegrationHook("unit_integration", "missing-hook")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "hook missing-hook not found for integration unit_integration")
	})
}

func TestRegistry_FindConfigurableComponent(t *testing.T) {
	t.Run("finds action", func(t *testing.T) {
		action := impl.NewDummyAction(impl.DummyActionOptions{Name: "unit_action"})

		r := &registry.Registry{
			Actions:      map[string]core.Action{"unit_action": registry.NewPanicableAction(action)},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{},
			Widgets:      map[string]core.Widget{},
		}

		component, err := r.FindConfigurableComponent("unit_action")
		require.NoError(t, err)

		foundAction, ok := component.(core.Action)
		require.True(t, ok)
		assert.Equal(t, "unit_action", foundAction.Name())
	})

	t.Run("finds integration action", func(t *testing.T) {
		action := impl.NewDummyAction(impl.DummyActionOptions{Name: "unitapp.action"})
		integration := impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			Actions: []core.Action{action},
		})

		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{"unitapp": registry.NewPanicableIntegration(integration)},
			Widgets:      map[string]core.Widget{},
		}

		component, err := r.FindConfigurableComponent("unitapp.action")
		require.NoError(t, err)

		foundAction, ok := component.(core.Action)
		require.True(t, ok)
		assert.Equal(t, "unitapp.action", foundAction.Name())
	})

	t.Run("finds trigger", func(t *testing.T) {
		trigger := impl.NewDummyTrigger(impl.DummyTriggerOptions{Name: "unit_trigger"})

		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{"unit_trigger": registry.NewPanicableTrigger(trigger)},
			Integrations: map[string]core.Integration{},
			Widgets:      map[string]core.Widget{},
		}

		component, err := r.FindConfigurableComponent("unit_trigger")
		require.NoError(t, err)

		foundTrigger, ok := component.(core.Trigger)
		require.True(t, ok)
		assert.Equal(t, "unit_trigger", foundTrigger.Name())
	})

	t.Run("finds widget", func(t *testing.T) {
		widget := impl.NewDummyWidget(impl.DummyWidgetOptions{Name: "unit_widget"})

		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{},
			Widgets:      map[string]core.Widget{"unit_widget": widget},
		}

		component, err := r.FindConfigurableComponent("unit_widget")
		require.NoError(t, err)

		foundWidget, ok := component.(core.Widget)
		require.True(t, ok)
		assert.Equal(t, "unit_widget", foundWidget.Name())
	})

	t.Run("prefers action when action and trigger share the same name", func(t *testing.T) {
		action := impl.NewDummyAction(impl.DummyActionOptions{Name: "shared_name"})
		trigger := impl.NewDummyTrigger(impl.DummyTriggerOptions{Name: "shared_name"})

		r := &registry.Registry{
			Actions:      map[string]core.Action{"shared_name": registry.NewPanicableAction(action)},
			Triggers:     map[string]core.Trigger{"shared_name": registry.NewPanicableTrigger(trigger)},
			Integrations: map[string]core.Integration{},
			Widgets:      map[string]core.Widget{"shared_name": impl.NewDummyWidget(impl.DummyWidgetOptions{Name: "shared_name"})},
		}

		component, err := r.FindConfigurableComponent("shared_name")
		require.NoError(t, err)

		foundAction, ok := component.(core.Action)
		require.True(t, ok)
		assert.Equal(t, "shared_name", foundAction.Name())
	})

	t.Run("returns error when component is missing", func(t *testing.T) {
		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{},
			Widgets:      map[string]core.Widget{},
		}

		_, err := r.FindConfigurableComponent("missing_component")
		require.Error(t, err)
		assert.EqualError(t, err, "component missing_component not found")
	})
}

func TestRegistry_ComponentType(t *testing.T) {
	t.Run("returns component for action", func(t *testing.T) {
		action := impl.NewDummyAction(impl.DummyActionOptions{Name: "unit_action"})

		r := &registry.Registry{
			Actions:      map[string]core.Action{"unit_action": registry.NewPanicableAction(action)},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{},
			Widgets:      map[string]core.Widget{},
		}

		componentType, err := r.ComponentType("unit_action")
		require.NoError(t, err)
		assert.Equal(t, models.NodeTypeComponent, componentType)
	})

	t.Run("returns component for integration action", func(t *testing.T) {
		action := impl.NewDummyAction(impl.DummyActionOptions{Name: "unitapp.action"})
		integration := impl.NewDummyIntegration(impl.DummyIntegrationOptions{
			Actions: []core.Action{action},
		})

		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{"unitapp": registry.NewPanicableIntegration(integration)},
			Widgets:      map[string]core.Widget{},
		}

		componentType, err := r.ComponentType("unitapp.action")
		require.NoError(t, err)
		assert.Equal(t, models.NodeTypeComponent, componentType)
	})

	t.Run("returns trigger for trigger", func(t *testing.T) {
		trigger := impl.NewDummyTrigger(impl.DummyTriggerOptions{Name: "unit_trigger"})

		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{"unit_trigger": registry.NewPanicableTrigger(trigger)},
			Integrations: map[string]core.Integration{},
			Widgets:      map[string]core.Widget{},
		}

		componentType, err := r.ComponentType("unit_trigger")
		require.NoError(t, err)
		assert.Equal(t, models.NodeTypeTrigger, componentType)
	})

	t.Run("returns widget for widget", func(t *testing.T) {
		widget := impl.NewDummyWidget(impl.DummyWidgetOptions{Name: "unit_widget"})

		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{},
			Widgets:      map[string]core.Widget{"unit_widget": widget},
		}

		componentType, err := r.ComponentType("unit_widget")
		require.NoError(t, err)
		assert.Equal(t, models.NodeTypeWidget, componentType)
	})

	t.Run("prefers component when action and trigger share the same name", func(t *testing.T) {
		action := impl.NewDummyAction(impl.DummyActionOptions{Name: "shared_name"})
		trigger := impl.NewDummyTrigger(impl.DummyTriggerOptions{Name: "shared_name"})

		r := &registry.Registry{
			Actions:      map[string]core.Action{"shared_name": registry.NewPanicableAction(action)},
			Triggers:     map[string]core.Trigger{"shared_name": registry.NewPanicableTrigger(trigger)},
			Integrations: map[string]core.Integration{},
			Widgets:      map[string]core.Widget{"shared_name": impl.NewDummyWidget(impl.DummyWidgetOptions{Name: "shared_name"})},
		}

		componentType, err := r.ComponentType("shared_name")
		require.NoError(t, err)
		assert.Equal(t, models.NodeTypeComponent, componentType)
	})

	t.Run("returns error when component is missing", func(t *testing.T) {
		r := &registry.Registry{
			Actions:      map[string]core.Action{},
			Triggers:     map[string]core.Trigger{},
			Integrations: map[string]core.Integration{},
			Widgets:      map[string]core.Widget{},
		}

		componentType, err := r.ComponentType("missing_component")
		require.Error(t, err)
		assert.Empty(t, componentType)
		assert.EqualError(t, err, "component missing_component not found")
	})
}

func TestRegistry_SupportsNewSetupFlow(t *testing.T) {
	stub := impl.NewDummyIntegrationSetupProvider(impl.DummyIntegrationSetupProviderOptions{})

	t.Run("true when provider exists", func(t *testing.T) {
		r := &registry.Registry{
			SetupProviders: map[string]core.IntegrationSetupProvider{"acme": stub},
		}
		assert.True(t, r.SupportsNewSetupFlow("acme"))
	})

	t.Run("false when setup provider is missing", func(t *testing.T) {
		r := &registry.Registry{
			SetupProviders: map[string]core.IntegrationSetupProvider{},
		}
		assert.False(t, r.SupportsNewSetupFlow("missing"))
	})
}

func TestRegistry_GetSetupProvider(t *testing.T) {
	stub := impl.NewDummyIntegrationSetupProvider(impl.DummyIntegrationSetupProviderOptions{})
	r := &registry.Registry{
		SetupProviders: map[string]core.IntegrationSetupProvider{"acme": stub},
	}

	got, err := r.GetSetupProvider("acme")
	require.NoError(t, err)
	assert.Equal(t, stub, got)

	_, err = r.GetSetupProvider("nope")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "setup provider not registered for integration nope")
}

func TestRegistry_GetIntegrationTrigger(t *testing.T) {
	tr := impl.NewDummyTrigger(impl.DummyTriggerOptions{Name: "app.on_event"})
	integration := impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		Triggers: []core.Trigger{tr},
	})

	r := &registry.Registry{
		Integrations: map[string]core.Integration{"app": registry.NewPanicableIntegration(integration)},
	}

	got, err := r.GetTrigger("app.on_event")
	require.NoError(t, err)
	assert.Equal(t, "app.on_event", got.Name())

	_, err = r.GetIntegrationTrigger("missing", "app.on_event")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "integration missing not registered")

	_, err = r.GetIntegrationTrigger("app", "other.trigger")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "trigger other.trigger not found for integration app")
}

func TestRegistry_GetIntegrationAction(t *testing.T) {
	act := impl.NewDummyAction(impl.DummyActionOptions{Name: "app.do_thing"})
	integration := impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		Actions: []core.Action{act},
	})

	r := &registry.Registry{
		Integrations: map[string]core.Integration{"app": registry.NewPanicableIntegration(integration)},
	}

	got, err := r.GetAction("app.do_thing")
	require.NoError(t, err)
	assert.Equal(t, "app.do_thing", got.Name())

	_, err = r.GetIntegrationAction("missing", "app.do_thing")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "integration missing not registered")

	_, err = r.GetIntegrationAction("app", "app.other")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "action app.other not found for integration app")
}

func TestRegistry_ListActionsKeepsRetiredActionsForSavedNodes(t *testing.T) {
	r := &registry.Registry{
		Actions: map[string]core.Action{
			"noop": impl.NewDummyAction(impl.DummyActionOptions{Name: "noop"}),
			"updatePullRequestBodySection": impl.NewDummyAction(
				impl.DummyActionOptions{Name: "updatePullRequestBodySection"},
			),
		},
	}

	names := func(actions []core.Action) []string {
		result := make([]string, 0, len(actions))
		for _, action := range actions {
			result = append(result, action.Name())
		}
		return result
	}

	assert.Equal(t, []string{"noop", "updatePullRequestBodySection"}, names(r.ListActions()))
	assert.Equal(t, []string{"noop"}, names(r.ListSelectableActions()))
}

func TestRegistry_ListFunctionsSortByName(t *testing.T) {
	a := impl.NewDummyAction(impl.DummyActionOptions{Name: "zebra"})
	b := impl.NewDummyAction(impl.DummyActionOptions{Name: "alpha"})
	r := &registry.Registry{
		Actions: map[string]core.Action{
			"zebra": registry.NewPanicableAction(a),
			"alpha": registry.NewPanicableAction(b),
		},
		Triggers: map[string]core.Trigger{
			"b_trigger": registry.NewPanicableTrigger(impl.NewDummyTrigger(impl.DummyTriggerOptions{Name: "b_trigger"})),
			"a_trigger": registry.NewPanicableTrigger(impl.NewDummyTrigger(impl.DummyTriggerOptions{Name: "a_trigger"})),
		},
		Integrations: map[string]core.Integration{
			"only": registry.NewPanicableIntegration(impl.NewDummyIntegration(impl.DummyIntegrationOptions{})),
		},
		Widgets: map[string]core.Widget{
			"w2": impl.NewDummyWidget(impl.DummyWidgetOptions{Name: "w2"}),
			"w1": impl.NewDummyWidget(impl.DummyWidgetOptions{Name: "w1"}),
		},
	}

	actions := r.ListActions()
	require.Len(t, actions, 2)
	assert.Equal(t, "alpha", actions[0].Name())
	assert.Equal(t, "zebra", actions[1].Name())

	triggers := r.ListTriggers()
	require.Len(t, triggers, 2)
	assert.Equal(t, "a_trigger", triggers[0].Name())
	assert.Equal(t, "b_trigger", triggers[1].Name())

	integrations := r.ListIntegrations()
	require.Len(t, integrations, 1)

	widgets := r.ListWidgets()
	require.Len(t, widgets, 2)
	assert.Equal(t, "w1", widgets[0].Name())
	assert.Equal(t, "w2", widgets[1].Name())
}

func TestRegistry__AllCapability(t *testing.T) {
	trigger1 := impl.NewDummyTrigger(impl.DummyTriggerOptions{Name: "app.trigger1"})
	trigger2 := impl.NewDummyTrigger(impl.DummyTriggerOptions{Name: "app.trigger2"})
	action1 := impl.NewDummyAction(impl.DummyActionOptions{Name: "app.action1"})
	action2 := impl.NewDummyAction(impl.DummyActionOptions{Name: "app.action2"})
	integration := impl.NewDummyIntegration(impl.DummyIntegrationOptions{
		Triggers: []core.Trigger{trigger1, trigger2},
		Actions:  []core.Action{action1, action2},
	})

	r := &registry.Registry{
		Integrations: map[string]core.Integration{"app": registry.NewPanicableIntegration(integration)},
		SetupProviders: map[string]core.IntegrationSetupProvider{
			"app": impl.NewDummyIntegrationSetupProvider(
				impl.DummyIntegrationSetupProviderOptions{
					CapabilityGroups: []core.CapabilityGroup{
						{Capabilities: []core.Capability{
							{Name: "app.trigger1"},
							{Name: "app.trigger2"},
							{Name: "app.action1"},
							{Name: "app.action2"},
						}},
					},
				},
			),
		},
	}

	capabilities := r.AllCapabilities("app")
	require.Len(t, capabilities, 4)
	assert.Contains(t, capabilities, core.Capability{Name: "app.trigger1"})
	assert.Contains(t, capabilities, core.Capability{Name: "app.trigger2"})
	assert.Contains(t, capabilities, core.Capability{Name: "app.action1"})
	assert.Contains(t, capabilities, core.Capability{Name: "app.action2"})
}

func TestRegistry_DatadogLegacyCapabilityStates(t *testing.T) {
	r, err := registry.NewRegistry(nil, registry.HTTPOptions{})
	require.NoError(t, err)
	const (
		canvasAction  = "datadog.createEvent"
		canvasTrigger = "datadog.onErrorTrackingAlert"
		runnerAction  = "datadog.searchLogs"
		enabled       = core.IntegrationCapabilityStateEnabled
		disabled      = core.IntegrationCapabilityStateDisabled
	)

	for _, tc := range []struct {
		name   string
		stored []models.CapabilityState
		want   map[string]core.IntegrationCapabilityState
	}{
		{
			name: "keep canvas capabilities enabled and require runner opt-in",
			want: map[string]core.IntegrationCapabilityState{
				canvasAction: enabled, canvasTrigger: enabled, runnerAction: disabled,
			},
		},
		{
			name: "honor saved overrides and keep other defaults",
			stored: []models.CapabilityState{
				{Name: canvasAction, State: disabled},
				{Name: runnerAction, State: enabled},
			},
			want: map[string]core.IntegrationCapabilityState{
				canvasAction: disabled, canvasTrigger: enabled, runnerAction: enabled,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installation := &models.Integration{AppName: "datadog", Capabilities: tc.stored}
			states := r.LegacyCapabilityStates(installation)
			for name, state := range tc.want {
				assert.Contains(t, states, models.CapabilityState{Name: name, State: state})
				assert.Equal(t, state == enabled, r.CapabilityEnabled(installation, name), name)
			}
		})
	}
}

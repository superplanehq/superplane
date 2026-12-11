package registry

import (
	"fmt"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
)

func (r *Registry) GetCallableAction(name string) (core.CallableIntegrationAction, error) {
	provider, _, found := strings.Cut(name, ".")
	if !found {
		return nil, fmt.Errorf("action %s does not support synchronous calls", name)
	}
	integration, err := r.GetIntegration(provider)
	if err != nil {
		return nil, err
	}
	for _, action := range callableIntegrationActions(integration) {
		if action.Name() == name {
			return &panicableCallableAction{CallableIntegrationAction: action}, nil
		}
	}
	return nil, fmt.Errorf("action %s does not support synchronous calls", name)
}

func callableIntegrationActions(integration core.Integration) []core.CallableIntegrationAction {
	integration = UnwrapIntegration(integration)
	var calls []core.CallableIntegrationAction
	for _, action := range integration.Actions() {
		if callable, ok := action.(core.CallableIntegrationAction); ok {
			if config, ok := action.(core.RunnerActionConfiguration); ok {
				callable = configuredCallableAction{callable, config.RunnerConfiguration()}
			}
			calls = append(calls, callable)
		}
	}
	if provider, ok := integration.(core.RunnerActionProvider); ok {
		calls = append(calls, provider.RunnerActions()...)
	}
	return calls
}

type configuredCallableAction struct {
	core.CallableIntegrationAction
	fields []configuration.Field
}

func (a configuredCallableAction) Configuration() []configuration.Field { return a.fields }

type panicableCallableAction struct{ core.CallableIntegrationAction }

func (a *panicableCallableAction) Call(ctx core.ActionCallContext) (result any, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("action panicked in Call(): %v", recovered)
		}
	}()
	return a.CallableIntegrationAction.Call(ctx)
}

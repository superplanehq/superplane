package registry

import (
	"fmt"

	"github.com/superplanehq/superplane/pkg/core"
)

func (r *Registry) GetCallableAction(name string) (core.CallableAction, error) {
	action, err := r.GetAction(name)
	if err != nil {
		return nil, err
	}
	if guarded, ok := action.(*PanicableAction); ok {
		action = guarded.underlying
	}
	callable, ok := action.(core.CallableAction)
	if !ok {
		return nil, fmt.Errorf("action %s does not support synchronous calls", name)
	}
	return &panicableCallableAction{underlying: callable}, nil
}

type panicableCallableAction struct{ underlying core.CallableAction }

func (a *panicableCallableAction) CallDefinition() core.ActionCallDefinition {
	return a.underlying.CallDefinition()
}

func (a *panicableCallableAction) Call(ctx core.ActionCallContext) (result any, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("action panicked in Call(): %v", recovered)
		}
	}()
	return a.underlying.Call(ctx)
}

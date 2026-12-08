package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
)

// CallableAction opts an action into synchronous SDK execution without canvas state.
type CallableAction interface {
	Call(ActionCallContext) (any, error)
}

type ActionCallContext struct {
	Context       context.Context
	Configuration any
	HTTP          HTTPContext
	Integration   IntegrationContext
}

func (c ActionCallContext) Validate(action Action) error {
	values, ok := c.Configuration.(map[string]any)
	if !ok {
		return fmt.Errorf("pass an object with the action inputs")
	}
	if err := configuration.ValidateConfiguration(action.Configuration(), values); err != nil {
		return err
	}
	for _, field := range action.Configuration() {
		if text, ok := values[field.Name].(string); field.Required && ok && strings.TrimSpace(text) == "" {
			return fmt.Errorf("field '%s' is required", field.Name)
		}
	}
	return nil
}

type ActionInputError struct{ Err error }

func (e *ActionInputError) Error() string { return e.Err.Error() }
func (e *ActionInputError) Unwrap() error { return e.Err }

// ActionCallFromExecution keeps the canvas execution contract unchanged.
func ActionCallFromExecution(c ExecutionContext) ActionCallContext {
	return ActionCallContext{Context: context.Background(), Configuration: c.Configuration, HTTP: c.HTTP, Integration: c.Integration}
}

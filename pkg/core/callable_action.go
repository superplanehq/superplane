package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"

	"github.com/superplanehq/superplane/pkg/configuration"
)

// CallableAction opts an action into bounded runner calls without canvas state.
type CallableAction interface {
	Call(ActionCallContext) (any, error)
	CallDefinition() ActionCallDefinition
}

// CallableIntegrationAction supplies the metadata and inputs for a runner call.
type CallableIntegrationAction interface {
	CallableAction
	Configurable
	Name() string
	Description() string
}

// RunnerActionProvider declares actions that are only available to runners.
type RunnerActionProvider interface {
	RunnerActions() []CallableIntegrationAction
}

type ActionCallContext struct {
	Context       context.Context
	Configuration any
	HTTP          HTTPContext
	Integration   IntegrationContext
	Logger        *log.Entry
	Execution     *ActionCallExecution
	// WithResourceLock runs an operation exclusively across API instances.
	// Use the supplied HTTP context for requests made while holding the lock.
	WithResourceLock func(key string, run func(HTTPContext) (any, error)) (any, error)
}

// ActionCallExecution is set by the server after authenticating a runner.
type ActionCallExecution struct {
	ID           uuid.UUID
	RunID        uuid.UUID
	RunnerTaskID uuid.UUID
	Deadline     time.Time
}

func (c ActionCallContext) Validate(action Configurable) error {
	values, ok := c.Configuration.(map[string]any)
	if !ok {
		return fmt.Errorf("pass an object with the action inputs")
	}
	return validateCallFields(action.Configuration(), values)
}

func validateCallFields(fields []configuration.Field, values map[string]any) error {
	if err := configuration.ValidateConfiguration(fields, values); err != nil {
		return err
	}
	for _, field := range fields {
		if text, ok := values[field.Name].(string); configuration.IsFieldRequired(field, values) && ok && strings.TrimSpace(text) == "" {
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
	return ActionCallContext{Context: context.Background(), Configuration: c.Configuration, HTTP: c.HTTP, Integration: c.Integration, Logger: c.Logger}
}

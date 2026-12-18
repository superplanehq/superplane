package contexts

import (
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/factories/mergeconfidence"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/internal/cursor"
	"gorm.io/gorm"
	"maps"
)

// FactoryActionRegistry makes the internal runner available to factory template
// compilation only. The shared registry and public action catalog stay unchanged.
func FactoryActionRegistry(reg *registry.Registry) *registry.Registry {
	if reg == nil || reg.Actions[models.CursorRunnerComponent] != nil {
		return reg
	}
	scoped := *reg
	scoped.Actions = maps.Clone(reg.Actions)
	if scoped.Actions == nil {
		scoped.Actions = map[string]core.Action{}
	}
	scoped.Actions[models.CursorRunnerComponent] = registry.NewPanicableAction(&cursor.RunCursor{})
	return &scoped
}

// NewFactoryExecutionStateContext composes owner-prepared data with ordinary persistence.
func NewFactoryExecutionStateContext(tx *gorm.DB, execution *models.CanvasNodeExecution, onNewEvents func([]models.CanvasEvent)) *ExecutionStateContext {
	state := NewExecutionStateContext(tx, execution, onNewEvents)
	state.outputType, state.outputs, state.outputError = mergeconfidence.PrepareOutputs(tx, execution)
	return state
}

func PrepareFactoryAgentContext(tx *gorm.DB, ctx *core.ExecutionContext, component string) error {
	if component == models.CursorRunnerComponent {
		return mergeconfidence.PrepareCursorRunner(tx, ctx)
	}
	if !models.IsAgentRunnerComponent(component) {
		return nil
	}
	return mergeconfidence.PrepareRunner(tx, ctx)
}

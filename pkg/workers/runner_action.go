package workers

import (
	"fmt"

	"github.com/superplanehq/superplane/pkg/components/runner"
	"github.com/superplanehq/superplane/pkg/components/runner/cursor"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
)

// Cursor canvases are seeded by an operator. Public registry lookups (including
// canvas create and publish) must never resolve this action.
func workerAction(reg *registry.Registry, name string) (core.Action, error) {
	if name == models.CursorRunnerComponent {
		return registry.NewPanicableAction(&cursor.RunCursor{}), nil
	}
	return reg.GetAction(name)
}

func executionActionHook(reg *registry.Registry, component, hook string) (core.Action, error) {
	if component == models.CursorRunnerComponent {
		if hook != runner.HookPoll {
			return nil, fmt.Errorf("unknown Cursor hook: %s", hook)
		}
		return workerAction(reg, component)
	}
	action, _, err := reg.FindActionHook(component, hook)
	return action, err
}

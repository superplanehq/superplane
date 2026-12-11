// Package registryimports loads all built-in components, integrations,
// triggers, and widgets so they register themselves via init().
package registryimports

import (
	// These blank imports intentionally trigger init-time registration.
	_ "github.com/superplanehq/superplane/pkg/components/addmemory"
	_ "github.com/superplanehq/superplane/pkg/components/approval"
	_ "github.com/superplanehq/superplane/pkg/components/deletememory"
	_ "github.com/superplanehq/superplane/pkg/components/display"
	_ "github.com/superplanehq/superplane/pkg/components/factory"
	_ "github.com/superplanehq/superplane/pkg/components/filter"
	_ "github.com/superplanehq/superplane/pkg/components/foreach"
	_ "github.com/superplanehq/superplane/pkg/components/graphql"
	_ "github.com/superplanehq/superplane/pkg/components/http"
	_ "github.com/superplanehq/superplane/pkg/components/if"
	_ "github.com/superplanehq/superplane/pkg/components/loop"
	_ "github.com/superplanehq/superplane/pkg/components/merge"
	_ "github.com/superplanehq/superplane/pkg/components/messages"
	_ "github.com/superplanehq/superplane/pkg/components/noop"
	_ "github.com/superplanehq/superplane/pkg/components/readmemory"
	_ "github.com/superplanehq/superplane/pkg/components/runner"
	_ "github.com/superplanehq/superplane/pkg/components/runner/claude"
	_ "github.com/superplanehq/superplane/pkg/components/runner/codex"
	_ "github.com/superplanehq/superplane/pkg/components/runner/openrouter"
	_ "github.com/superplanehq/superplane/pkg/components/runner/superplane"
	_ "github.com/superplanehq/superplane/pkg/components/runs"
	_ "github.com/superplanehq/superplane/pkg/components/ssh"
	_ "github.com/superplanehq/superplane/pkg/components/timegate"
	_ "github.com/superplanehq/superplane/pkg/components/updatememory"
	_ "github.com/superplanehq/superplane/pkg/components/upsertmemory"
	_ "github.com/superplanehq/superplane/pkg/components/wait"
	_ "github.com/superplanehq/superplane/pkg/registryimports/integrations"
	_ "github.com/superplanehq/superplane/pkg/triggers/messages"
	_ "github.com/superplanehq/superplane/pkg/triggers/onerror"
	_ "github.com/superplanehq/superplane/pkg/triggers/schedule"
	_ "github.com/superplanehq/superplane/pkg/triggers/start"
	_ "github.com/superplanehq/superplane/pkg/triggers/webhook"
	_ "github.com/superplanehq/superplane/pkg/widgets/annotation"
)

var Loaded = struct{}{}

// Command runner-integrations generates the runner action catalog and editor types.
package main

import (
	"fmt"
	"os"

	"github.com/superplanehq/superplane/pkg/registry"
	_ "github.com/superplanehq/superplane/pkg/registryimports"
	"github.com/superplanehq/superplane/pkg/runnerintegrations"
)

func main() {
	if err := generate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate() error {
	r, err := registry.NewRegistry(nil, registry.HTTPOptions{})
	if err != nil {
		return err
	}
	calls, err := r.CallableActions()
	if err != nil {
		return err
	}
	return runnerintegrations.Generate("pkg/components/runner/superplane_mcp/generated", calls)
}

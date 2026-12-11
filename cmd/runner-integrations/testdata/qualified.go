// This fixture generates temporary editor assets for automationSdkTypes.spec.ts.
package main

import (
	"log"
	"os"

	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/runnerintegrations"
)

func main() {
	err := runnerintegrations.Generate(os.Args[1], []registry.ActionCall{{
		Name: "sample.compute.instances.getInstance", Provider: "sample", Method: "compute.instances.getInstance",
		ToolName: "sample_compute_instances_get_instance", Description: "Get an instance", ReadOnly: true,
		InputSchema: map[string]any{
			"type": "object", "required": []string{"id"}, "additionalProperties": false,
			"properties": map[string]any{"id": map[string]any{"type": "string"}},
		},
		OutputSchema: map[string]any{
			"type": "object", "required": []string{"running"}, "additionalProperties": false,
			"properties": map[string]any{"running": map[string]any{"type": "boolean"}},
		},
	}})
	if err != nil {
		log.Fatal(err)
	}
}

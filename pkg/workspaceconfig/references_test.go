package workspaceconfig

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestManifestReferencesExplainsUnknownFields(t *testing.T) {
	for _, tc := range []struct {
		name, content, message string
	}{
		{
			name:    "unknown manifest field",
			content: "apiVersion: v2\nkind: Factory\nname: Example\nunknown: true\nstages: []\n",
			message: "Invalid workspace YAML:\nline 4: Unknown field \"unknown\".",
		},
		{
			name:    "stage keys",
			content: "apiVersion: v2\nkind: Factory\nname: Example\nstages:\n- key: backlog\n  name: Backlog\n  automations: []\n- key: build\n  name: Build\n  automations: []\n",
			message: "Invalid workspace YAML:\nline 5: Unknown field \"key\". Replace stage \"key\" with \"id\".\nline 8: Unknown field \"key\". Replace stage \"key\" with \"id\".",
		},
		{
			name:    "stage concurrency",
			content: "apiVersion: v2\nkind: Factory\nname: Example\nstages:\n- id: backlog\n  name: Backlog\n  max_parallelism: 2\n  automations: []\n",
			message: "Invalid workspace YAML:\nline 7: Unknown field \"max_parallelism\". Set stage concurrency in workspace settings.",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			references, err := ManifestReferences(tc.content, ManifestPath)
			require.Nil(t, references)
			require.EqualError(t, err, tc.message)
		})
	}
}

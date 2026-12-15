package cursor

import (
	"os/exec"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCursorAdapter(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for the Cursor adapter")
	}
	output, err := exec.CommandContext(t.Context(), node, "--test", "run_test.js").CombinedOutput()
	require.NoError(t, err, "%s", output)
}

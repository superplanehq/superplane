package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorkspaceValidateOffline(t *testing.T) {
	version := Version
	Version = "cli/v1.0.0"
	t.Cleanup(func() { Version = version })
	t.Setenv("SUPERPLANE_URL", "http://127.0.0.1:1")
	t.Setenv("SUPERPLANE_TOKEN", "")
	for _, parent := range []string{"workspace", "workspaces"} {
		args := []string{"-ojson", parent, "validate", "-f", "-"}
		require.False(t, ShouldStartUpdateCheck(args))
	}
	cmd, _, err := RootCmd.Find([]string{"workspaces", "validate"})
	require.NoError(t, err)
	oldOut, oldIn := RootCmd.OutOrStdout(), RootCmd.InOrStdin()
	t.Cleanup(func() { RootCmd.SetArgs(nil); RootCmd.SetOut(oldOut); RootCmd.SetIn(oldIn) })
	for _, input := range []struct {
		yaml  string
		valid bool
	}{
		{"apiVersion: v2\nkind: Factory\nname: Offline\nstages: [{id: backlog, name: Backlog, automations: []}]", true},
		{"stages: [broken", false},
	} {
		var stdout bytes.Buffer
		RootCmd.SetArgs([]string{"workspaces", "validate", "-f", "-", "--output", "json"})
		RootCmd.SetIn(strings.NewReader(input.yaml))
		RootCmd.SetOut(&stdout)
		err := RootCmd.Execute()
		require.Equal(t, input.valid, err == nil)
		var result struct {
			Valid       bool
			Diagnostics []map[string]any
		}
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &result))
		require.Equal(t, input.valid, result.Valid)
		if !input.valid {
			require.NotEmpty(t, result.Diagnostics[0]["file"])
		}
	}
	cmd.Flags().Lookup("file").Changed = false
	require.NoError(t, cmd.Flags().Set("file", ".superplane/main.yml"))
	require.NoError(t, RootCmd.PersistentFlags().Set("output", ""))
}

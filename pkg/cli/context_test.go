package cli

import (
	"bytes"
	"testing"

	"github.com/creack/pty"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

func TestContextSelectsExactInteractiveCredential(t *testing.T) {
	setupViper(t)

	const instance = "https://app.superplane.com"
	first := ConfigContext{URL: instance, Organization: "Shared", OrganizationID: "org-id", CredentialID: "first", Email: "first@example.com", CredentialKind: deviceCredential}
	second := ConfigContext{URL: instance, Organization: "Shared", OrganizationID: "org-id", CredentialID: "second", Email: "second@example.com", CredentialKind: apiTokenCredential}
	require.NoError(t, SaveContexts([]ConfigContext{first, second}))

	master, terminal, err := pty.Open()
	require.NoError(t, err)
	defer master.Close()
	defer terminal.Close()
	_, err = master.Write([]byte("1\n"))
	require.NoError(t, err)

	var output bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetIn(terminal)
	renderer, err := core.NewRenderer("text", &output)
	require.NoError(t, err)
	require.NoError(t, (&ContextCommand{}).Execute(core.CommandContext{
		Cmd: cmd, Context: t.Context(), Renderer: renderer,
	}))

	selected, ok := GetCurrentContext()
	require.True(t, ok)
	require.Equal(t, first.CredentialID, selected.CredentialID)
	require.Contains(t, output.String(), "first@example.com | Browser sign-in")
	require.Contains(t, output.String(), "second@example.com | API token")
}

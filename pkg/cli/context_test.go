package cli

import (
	"bytes"
	"testing"

	"github.com/creack/pty"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

func TestContextRejectsIgnoredHostnameSelector(t *testing.T) {
	setupOrganizationCLI(t)
	prod := ConfigContext{URL: "https://prod.example.test", Organization: "Team", OrganizationID: "prod-org", APIToken: "test-token"}
	stage := ConfigContext{URL: "https://stage.example.test", Organization: "Other Team", OrganizationID: "stage-org", APIToken: "test-token"}
	for _, account := range []ConfigContext{prod, stage} {
		_, err := UpsertContext(account)
		require.NoError(t, err)
	}

	_, err := executeOrganizationCLI(t, "context", "Team", "--hostname", stage.URL)
	require.ErrorContains(t, err, "--url")
	current, _ := GetCurrentContext()
	require.Equal(t, stage.URL, current.URL)

	_, err = executeOrganizationCLI(t, "context", "Team")
	require.NoError(t, err)
	current, _ = GetCurrentContext()
	require.Equal(t, prod.URL, current.URL)
}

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

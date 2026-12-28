package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/creack/pty"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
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

func TestContextSelectsExactSavedLoginWithoutInput(t *testing.T) {
	setupViper(t)
	first := ConfigContext{URL: "https://app.superplane.com", OrganizationID: "shared", CredentialID: "first", APIToken: "first-token"}
	second := first
	second.CredentialID, second.APIToken = "second", "second-token"
	require.NoError(t, SaveContexts([]ConfigContext{first, second}))

	var output bytes.Buffer
	renderer, err := core.NewRenderer("json", &output)
	require.NoError(t, err)
	cmd := &cobra.Command{}
	cmd.SetIn(strings.NewReader(""))
	cmd.Flags().String("selector", "", "")
	ctx := core.CommandContext{Cmd: cmd, Context: t.Context(), Renderer: renderer}
	list := func() []struct {
		Selector string
		Current  bool
	} {
		t.Helper()
		output.Reset()
		require.NoError(t, (&ContextsCommand{}).Execute(ctx))
		require.NotContains(t, output.String(), "first-token")
		require.NotContains(t, output.String(), "second-token")
		var result struct {
			Contexts []struct {
				Selector string
				Current  bool
			}
		}
		require.NoError(t, json.Unmarshal(output.Bytes(), &result))
		require.Len(t, result.Contexts, 2)
		return result.Contexts
	}
	entries := list()
	require.NotEqual(t, entries[0].Selector, entries[1].Selector)
	for i, entry := range entries {
		output.Reset()
		require.NoError(t, cmd.Flags().Set("selector", entry.Selector))
		require.NoError(t, (&ContextCommand{}).Execute(ctx))
		require.NotContains(t, output.String(), first.APIToken)
		require.NotContains(t, output.String(), second.APIToken)
		saved := viper.New()
		saved.SetConfigFile(viper.ConfigFileUsed())
		require.NoError(t, saved.ReadInConfig())
		require.Equal(t, entry.Selector, saved.GetString(ConfigKeyCurrentContext))
		current := list()
		require.True(t, current[i].Current)
		require.False(t, current[1-i].Current)
	}
	require.NoError(t, cmd.Flags().Set("selector", "unknown"))
	require.Error(t, (&ContextCommand{}).Execute(ctx))
	require.True(t, list()[1].Current)

	require.NoError(t, SaveContexts([]ConfigContext{first, first, second}))
	require.NoError(t, cmd.Flags().Set("selector", entries[0].Selector))
	require.ErrorContains(t, (&ContextCommand{}).Execute(ctx), "ambiguous context selector")
	current, ok := GetCurrentContext()
	require.True(t, ok)
	require.Equal(t, second.CredentialID, current.CredentialID)
}

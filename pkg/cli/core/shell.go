package core

import (
	"strings"

	"github.com/spf13/cobra"
)

// QuoteShellArgument quotes one argument for a POSIX shell.
func QuoteShellArgument(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

// ConfigFlagArgs preserves an explicit config file in a printed command.
func ConfigFlagArgs(cmd *cobra.Command) string {
	if path, _ := cmd.Flags().GetString("config"); cmd.Flags().Changed("config") && path != "" {
		return " --config " + QuoteShellArgument(path)
	}
	return ""
}

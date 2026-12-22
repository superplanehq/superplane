package spending

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

func NewCommand(options core.BindOptions) *cobra.Command {
	root := &cobra.Command{Use: "spending", Short: "Read installation spending records"}
	root.PersistentFlags().Bool("installation", false, "use installation administration")
	root.AddCommand(newListUsageCommand(options))
	return root
}

func requireInstallation(cmd *cobra.Command, args []string) error {
	if err := cobra.NoArgs(cmd, args); err != nil {
		return err
	}
	installation, _ := cmd.Flags().GetBool("installation")
	if !installation {
		return fmt.Errorf("--installation is required")
	}
	return nil
}

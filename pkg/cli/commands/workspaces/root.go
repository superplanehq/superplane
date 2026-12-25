package workspaces

import (
	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

func NewCommand(options core.BindOptions, setup InitOptions, listWorkspaces func(*core.CommandContext) ([]ListedWorkspace, bool, error)) *cobra.Command {
	root := &cobra.Command{
		Use:     "workspace",
		Short:   "Manage workspaces",
		Aliases: []string{"workspaces"},
	}

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List workspaces",
		Long: `List workspaces in the selected organization or all organizations on the current host.

The KEY column is the workspace key used by --workspace and other commands.

Example:
  superplane workspaces list`,
		Args: cobra.NoArgs,
	}
	list := &listCommand{list: listWorkspaces}
	listOptions := options
	if listWorkspaces != nil {
		listOptions.Configure = nil
	}
	listCmd.Flags().BoolVar(&list.full, "full", false, "show workspace IDs in text output")
	core.Bind(listCmd, list, listOptions)

	var describeWorkspace string
	describeCmd := &cobra.Command{
		Use:   "describe [workspace]",
		Short: "Show workspace details",
		Long: `Show the workspace key, name, repository, and link. Pass --full to show IDs and lines.

Pass a workspace key or UUID as an argument or with --workspace.
When both are omitted, the active workspace from
"superplane workspace active" is used.

Examples:
  superplane workspaces describe super
  superplane workspaces describe --workspace super`,
		Args: cobra.MaximumNArgs(1),
	}
	core.BindWorkspaceFlag(describeCmd, &describeWorkspace)
	describe := &describeCommand{
		workspace: &describeWorkspace,
	}
	describeCmd.Flags().BoolVar(&describe.full, "full", false, "show workspace ID and lines in text output")
	core.Bind(describeCmd, describe, options)

	activeCmd := &cobra.Command{
		Use:   "active [workspace]",
		Short: "Set or show the active workspace",
		Long: `Set the active workspace used when --workspace is omitted.

Pass a workspace key or UUID, or run with no args in an interactive terminal
to pick from a list. Non-interactive with no args prints the active workspace id.`,
		Args: cobra.MaximumNArgs(1),
	}
	active := &activeCommand{}
	core.BindWorkspaceFlag(activeCmd, &active.workspace)
	core.Bind(activeCmd, active, options)

	root.AddCommand(newTemplatesCommand(options), newRepositoriesCommand(options), newModelSourcesCommand(options))
	root.AddCommand(newInitCommand(setup))
	root.AddCommand(listCmd)
	root.AddCommand(describeCmd)
	root.AddCommand(activeCmd)
	root.AddCommand(newConfigurationExportCommand(options))
	root.AddCommand(newConfigurationPlanCommand(options))
	root.AddCommand(newConfigurationValidateCommand(options))
	root.AddCommand(newConfigurationApplyCommand(options))

	return root
}

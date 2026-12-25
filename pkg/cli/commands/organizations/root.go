package organizations

import (
	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

func NewCommand(options core.BindOptions, listOrganizations func(core.CommandContext) ([]ListItem, error), setOrganization func(core.CommandContext) error) *cobra.Command {
	root := &cobra.Command{
		Use:     "organizations",
		Short:   "Manage organizations",
		Aliases: []string{"org", "orgs"},
	}

	getCmd := &cobra.Command{
		Use:   "get",
		Short: "Get details for the current organization",
		Args:  cobra.NoArgs,
	}
	core.Bind(getCmd, &getCommand{}, options)

	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List organizations available to the current credential",
		Args:  cobra.NoArgs,
	}
	listOptions := core.BindOptions{DefaultOutputFormat: options.DefaultOutputFormat}
	core.Bind(listCmd, &listCommand{list: listOrganizations}, listOptions)
	setCmd := &cobra.Command{Use: "set ORGANIZATION", Short: "Set the default organization for the active account", Args: cobra.ExactArgs(1)}
	core.Bind(setCmd, setCommand{setOrganization}, listOptions)

	var updateName string
	var updateDescription string
	updateCmd := &cobra.Command{
		Use:   "update",
		Short: "Update the current organization",
		Args:  cobra.NoArgs,
	}
	updateCmd.Flags().StringVar(&updateName, "name", "", "organization name")
	updateCmd.Flags().StringVar(&updateDescription, "description", "", "organization description")
	core.Bind(updateCmd, &updateCommand{
		name:        &updateName,
		description: &updateDescription,
	}, options)

	root.AddCommand(getCmd, listCmd, setCmd, updateCmd)

	return root
}

type setCommand struct {
	set func(core.CommandContext) error
}

func (c setCommand) Execute(ctx core.CommandContext) error { return c.set(ctx) }

package organizations

import (
	"context"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

func NewCommand(options core.BindOptions, listOrganizations func(context.Context) ([]ListItem, error)) *cobra.Command {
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
	listOptions := options
	listOptions.NewAPIClient = nil
	core.Bind(listCmd, &listCommand{list: listOrganizations}, listOptions)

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

	root.AddCommand(getCmd, listCmd, updateCmd)

	return root
}

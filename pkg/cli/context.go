package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

type ContextCommand struct{}

func (c *ContextCommand) Execute(ctx core.CommandContext) error {
	if ctx.Cmd.Flags().Changed("selector") {
		if len(ctx.Args) != 0 || ctx.Cmd.Flags().Changed("url") {
			return fmt.Errorf("--selector cannot be combined with an organization or --url")
		}
		selector, err := ctx.Cmd.Flags().GetString("selector")
		if err != nil {
			return err
		}
		selected, err := saveContextSelector(selector, true)
		if err != nil {
			return err
		}
		return renderContextOutput(ctx, *selected)
	}

	contexts := GetContexts()
	if len(contexts) == 0 {
		return fmt.Errorf("no contexts configured; run superplane connect [BASE_URL] [API_TOKEN]")
	}

	if len(ctx.Args) == 0 {
		if !ctx.Renderer.IsText() || !ctx.IsInteractive() {
			return renderContextsOutput(ctx, contexts)
		}

		selected, err := promptContextSelection(ctx, contexts)
		if err != nil {
			return err
		}

		switched, err := saveCurrent(*selected)
		if err != nil {
			return err
		}
		return renderContextOutput(ctx, *switched)
	}

	urlFlag, err := ctx.Cmd.Flags().GetString("url")
	if err != nil {
		return err
	}

	// A fresh browser sign-in has no organization. Resolve saved matches first,
	// so display names and other installations keep working. When the match is
	// on the current installation, prefer the fresh credential so that signing in
	// again replaces an expired credential saved earlier for the same organization.
	if current, ok := GetCurrentContext(); ok && current.credentialType() == deviceCredential && current.OrganizationID == "" {
		if orgID, baseURL, matched := savedOrganizationMatch(ctx.Args[0], urlFlag); matched && baseURL == current.URL {
			if joined, handled, joinErr := selectDeviceOrganization(ctx.Context, orgID, baseURL); handled {
				if joinErr != nil {
					return joinErr
				}
				return renderContextOutput(ctx, *joined)
			}
		}
	}

	selected, err := SwitchContextByOrganization(ctx.Args[0], urlFlag)
	if err != nil {
		// Ambiguous saved matches must be resolved by the user, not guessed.
		if !errors.Is(err, errNoSavedContext) {
			return err
		}
		// A newly joined organization has no saved context yet. A browser
		// sign-in can target it with the same credential.
		joined, handled, joinErr := selectDeviceOrganization(ctx.Context, ctx.Args[0], urlFlag)
		if !handled {
			return err
		}
		if joinErr != nil {
			return joinErr
		}
		selected = joined
	}
	return renderContextOutput(ctx, *selected)
}

var contextCmd = &cobra.Command{
	Use:   "context [ORG_OR_ID]",
	Short: "Switch CLI context",
	Long: "With ORG_OR_ID, switches to the organization by ID or slug, or by name for a saved context. " +
		core.OrganizationSelectionHint + " " +
		"If the organization matches multiple installations, pass --url with the installation base URL. " +
		"Pass --selector with a value from \"superplane contexts -o json\" to select an exact saved login. " +
		"Without arguments, lists contexts and prompts for a selection (same as \"superplane contexts\"). " +
		"To switch using an explicit base URL and organization, use \"superplane contexts BASE_URL ORGANIZATION\".",
	Args: cobra.MaximumNArgs(1),
}

func init() {
	contextCmd.Flags().String("url", "", "installation base URL when multiple contexts match")
	contextCmd.Flags().String("selector", "", "exact saved login selector from contexts -o json")
	core.Bind(contextCmd, &ContextCommand{}, localBindOptions())
	RootCmd.AddCommand(contextCmd)
}

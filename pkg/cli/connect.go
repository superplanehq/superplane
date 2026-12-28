package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

type ConnectCommand struct{}

func (c *ConnectCommand) Execute(ctx core.CommandContext) error {
	baseURL := normalizeBaseURL(ctx.Args[0])
	apiToken := strings.TrimSpace(ctx.Args[1])
	if baseURL == "" {
		return fmt.Errorf("base URL is required")
	}
	if apiToken == "" {
		return fmt.Errorf("API token is required")
	}
	if cliauth.IsCredential(apiToken) || strings.HasPrefix(apiToken, cliauth.RefreshPrefix) {
		return fmt.Errorf("use an API token, or run superplane auth login for browser sign-in")
	}

	config := clientConfigForURL(baseURL, true)
	config.APIToken = apiToken
	api := NewAPIClient(config)

	me, _, err := api.MeAPI.MeMe(ctx.Context).Execute()
	if err != nil {
		return fmt.Errorf("failed to authenticate with the provided token: %w", err)
	}

	orgID := me.User.GetOrganizationId()
	organizationResponse, _, err := api.OrganizationAPI.
		OrganizationsDescribeOrganization(ctx.Context, orgID).
		Execute()

	if err != nil {
		return fmt.Errorf("failed to describe organization %s: %w", orgID, err)
	}

	metadata := organizationResponse.Organization.GetMetadata()
	orgName := metadata.GetName()
	saved, err := UpsertContext(ConfigContext{
		URL:              baseURL,
		Organization:     orgName,
		OrganizationID:   orgID,
		OrganizationSlug: metadata.GetSlug(),
		Email:            me.User.GetEmail(),
		APIToken:         apiToken,
	})
	if err != nil {
		return err
	}

	if ctx.Renderer.IsText() {
		return ctx.Renderer.RenderText(func(stdout io.Writer) error {
			_, err := fmt.Fprintf(stdout, "Connected to %q (%s)\n", orgName, saved.URL)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(stdout, "%s\n", core.AgentSkillsHint())
			return err
		})
	}

	return ctx.Renderer.Render(map[string]any{
		"organization":   orgName,
		"organizationId": orgID,
		"url":            baseURL,
	})
}

var connectCmd = &cobra.Command{
	Use:   "connect [BASE_URL] [API_TOKEN]",
	Short: "Connect to a SuperPlane organization",
	Long:  "Validates the provided API token and saves the organization as the current CLI context.",
	Args:  cobra.ExactArgs(2),
}

func init() {
	core.Bind(connectCmd, &ConnectCommand{}, localBindOptions())
	RootCmd.AddCommand(connectCmd)
}

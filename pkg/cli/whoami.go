package cli

import (
	"fmt"
	"io"
	"net/http"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

type whoamiCommand struct{}

func (w *whoamiCommand) Execute(ctx core.CommandContext) error {
	_, environment := GetEnvironmentContext()
	if selected, ok := GetCurrentContext(); ok && !environment && selected.CredentialKind == deviceCredential {
		client, err := newCLIAuthClient(selected.URL)
		if err != nil {
			return err
		}
		token, err := selected.loadCredential()
		if err != nil {
			return fmt.Errorf("could not read the local CLI credential: %w", err)
		}
		var session cliauth.Session
		if err := client.request(ctx.Context, http.MethodGet, cliauth.SessionPath, token, nil, &session); err != nil {
			return err
		}
		var orgID string
		if session.OrganizationID != nil {
			orgID = session.OrganizationID.String()
			if selected.OrganizationID != orgID || selected.Organization != session.Organization {
				if err := saveCLIOrganization(ctx.Context, selected, orgID, session.Organization); err != nil {
					return err
				}
			}
		}
		return renderCLIIdentity(ctx, session.AccountID.String(), session.Email, orgID, session.Organization)
	}

	response, _, err := ctx.API.MeAPI.MeMe(ctx.Context).Execute()
	if err != nil {
		return err
	}

	orgID := response.User.GetOrganizationId()
	organizationLabel := orgID
	if orgID != "" {
		orgResponse, _, err := ctx.API.OrganizationAPI.OrganizationsDescribeOrganization(ctx.Context, orgID).Execute()
		if err == nil && orgResponse != nil && orgResponse.Organization != nil && orgResponse.Organization.Metadata != nil {
			if name := orgResponse.Organization.Metadata.GetName(); name != "" {
				organizationLabel = name
			}
		}
	}
	return renderCLIIdentity(ctx, response.User.GetId(), response.User.GetEmail(), orgID, organizationLabel)
}

func renderCLIIdentity(ctx core.CommandContext, id, email, orgID, orgName string) error {
	if ctx.Renderer.IsText() {
		return ctx.Renderer.RenderText(func(stdout io.Writer) error {
			_, _ = fmt.Fprintf(stdout, "ID: %s\n", id)
			_, _ = fmt.Fprintf(stdout, "Email: %s\n", email)
			if orgID != "" {
				_, _ = fmt.Fprintf(stdout, "Organization ID: %s\n", orgID)
				_, _ = fmt.Fprintf(stdout, "Organization: %s\n", orgName)
			}
			_, _ = fmt.Fprintf(stdout, "\n%s\n", core.AgentSkillsHint())
			return nil
		})
	}

	identity := map[string]any{"id": id, "email": email}
	if orgID != "" {
		identity["organizationId"] = orgID
		identity["organizationName"] = orgName
	}
	return ctx.Renderer.Render(identity)
}

var whoamiCmd = &cobra.Command{
	Use:   "whoami",
	Short: "Get information about the currently authenticated user",
	Args:  cobra.NoArgs,
}

func init() {
	core.Bind(whoamiCmd, &whoamiCommand{}, defaultBindOptions())
	RootCmd.AddCommand(whoamiCmd)
}

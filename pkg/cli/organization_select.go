package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

// selectDeviceOrganization points the current browser sign-in at an
// organization. The server checks the account's current membership. The
// returned bool reports whether the current context could handle the request.
func selectDeviceOrganization(ctx context.Context, organization, urlFilter string) (*ConfigContext, bool, error) {
	if _, environment := GetEnvironmentContext(); environment {
		return nil, false, nil
	}
	current, ok := GetCurrentContext()
	if !ok || current.credentialType() != deviceCredential {
		return nil, false, nil
	}
	if urlFilter != "" && normalizeBaseURL(urlFilter) != current.URL {
		return nil, false, nil
	}

	current, err := describeDeviceOrganization(ctx, current, organization)
	if err != nil {
		return nil, true, err
	}
	if err := updateCLIIdentity(ctx, current); err != nil {
		return nil, true, err
	}
	selected, err := saveCurrent(current)
	return selected, true, err
}

func describeDeviceOrganization(ctx context.Context, current ConfigContext, organization string) (ConfigContext, error) {
	client, err := newDeviceAuthClient(current)
	if err != nil {
		return ConfigContext{}, err
	}
	session, err := client.describeSession(ctx, organization)
	if err != nil {
		var rejection *cliAuthError
		if errors.As(err, &rejection) && rejection.code == "organization_unavailable" {
			return ConfigContext{}, fmt.Errorf("%q is not an organization that %s can access. %s", organization, current.Email, core.OrganizationSelectionHint)
		}
		return ConfigContext{}, err
	}
	if session.OrganizationID == nil || *session.OrganizationID == uuid.Nil || session.Email == "" {
		return ConfigContext{}, fmt.Errorf("SuperPlane returned an invalid CLI session")
	}

	current.OrganizationID = session.OrganizationID.String()
	current.Organization = session.Organization
	current.OrganizationSlug = session.OrganizationSlug
	current.Email = session.Email
	return current, nil
}

func setOrganization(ctx core.CommandContext) error {
	if flagTarget(ctx, "org") != "" {
		return errors.New("pass the organization as an argument, without --org")
	}
	credential, environment, err := credentialForHost(commandHost(ctx))
	if err != nil {
		return err
	}
	if environment || credential.credentialType() != deviceCredential {
		return errors.New("sign in with superplane auth login to set a default organization; API tokens belong to one organization")
	}
	selected, err := describeDeviceOrganization(ctx.Context, credential, ctx.Args[0])
	if err != nil {
		return err
	}
	if err := updateCLIIdentity(ctx.Context, selected); err != nil {
		return err
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(contextToMap(selected))
	}
	return ctx.Renderer.RenderText(func(out io.Writer) error {
		_, err := fmt.Fprintf(out, "Default organization: %s (%s)\n", firstTarget(selected.OrganizationSlug, selected.OrganizationID), hostKey(selected.URL))
		return err
	})
}

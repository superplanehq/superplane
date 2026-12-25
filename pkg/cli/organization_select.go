package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

// deviceOrganizationID returns the organization that the current browser
// sign-in targets. API tokens are bound to their organization on the server.
func deviceOrganizationID() string {
	if _, environment := GetEnvironmentContext(); environment {
		return ""
	}
	if selected, ok := GetCurrentContext(); ok && selected.credentialType() == deviceCredential {
		return selected.OrganizationID
	}
	return ""
}

// requireOrganizationTarget explains how to choose an organization when a
// browser sign-in has none. The user stays signed in.
func requireOrganizationTarget() error {
	if _, environment := GetEnvironmentContext(); environment {
		return nil
	}
	selected, ok := GetCurrentContext()
	if !ok || selected.credentialType() != deviceCredential || selected.OrganizationID != "" {
		return nil
	}
	return errors.New("no organization selected. " + core.OrganizationSelectionHint)
}

// resolveOrganizationTarget applies per-command overrides without changing the saved sign-in or defaults.
func resolveOrganizationTarget(ctx context.Context, explicit string) (*openapi_client.APIClient, core.ConfigContext, error) {
	org := strings.TrimSpace(explicit)
	if org == "" {
		org = strings.TrimSpace(os.Getenv("SUPERPLANE_ORG"))
	}
	if org == "" {
		if err := requireOrganizationTarget(); err != nil {
			return nil, nil, err
		}
		return DefaultClient(), currentCLIConfig(), nil
	}

	config := NewClientConfig()
	if config.credential == nil {
		api := NewAPIClient(config)
		if err := checkTokenOrganization(ctx, api, org); err != nil {
			return nil, nil, err
		}
		return api, NewEnvironmentContext(ConfigContext{URL: config.BaseURL}), nil
	}

	selected := *config.credential
	session, err := describeDeviceOrganization(ctx, selected, org)
	if err != nil {
		return nil, nil, err
	}
	config.OrganizationID = session.OrganizationID.String()
	return NewAPIClient(config), NewEnvironmentContext(ConfigContext{
		URL: selected.URL, OrganizationID: config.OrganizationID,
	}), nil
}

func checkTokenOrganization(ctx context.Context, api *openapi_client.APIClient, org string) error {
	id, err := core.ResolveOrganizationID(core.CommandContext{Context: ctx, API: api})
	if err != nil || strings.EqualFold(id, org) {
		return err
	}
	if _, err := uuid.Parse(org); err != nil {
		response, _, err := api.OrganizationAPI.OrganizationsDescribeOrganization(ctx, id).Execute()
		if err != nil {
			return err
		}
		organization := response.GetOrganization()
		metadata := organization.GetMetadata()
		if strings.EqualFold(metadata.GetSlug(), org) {
			return nil
		}
	}
	return fmt.Errorf("organization %q conflicts with the organization of the API token", org)
}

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

	session, err := describeDeviceOrganization(ctx, current, organization)
	if err != nil {
		return nil, true, err
	}
	current.OrganizationID = session.OrganizationID.String()
	current.Organization = session.Organization
	current.OrganizationSlug = session.OrganizationSlug
	current.Email = session.Email
	if err := updateCLIIdentity(ctx, current); err != nil {
		return nil, true, err
	}
	selected, err := saveCurrent(current)
	return selected, true, err
}

func describeDeviceOrganization(ctx context.Context, current ConfigContext, organization string) (cliauth.Session, error) {
	client, err := newDeviceAuthClient(current)
	if err != nil {
		return cliauth.Session{}, err
	}
	session, err := client.describeSession(ctx, organization)
	if err != nil {
		var rejection *cliAuthError
		if errors.As(err, &rejection) && rejection.code == "organization_unavailable" {
			return session, fmt.Errorf("%q is not an organization that %s can access. %s", organization, current.Email, core.OrganizationSelectionHint)
		}
		return session, err
	}
	if session.OrganizationID == nil || *session.OrganizationID == uuid.Nil || session.Email == "" {
		return session, fmt.Errorf("SuperPlane returned an invalid CLI session")
	}

	return session, nil
}

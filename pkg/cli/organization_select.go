package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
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
	return fmt.Errorf("no organization is selected for %s. Run superplane context ORGANIZATION to select one. "+
		"If you have not joined an organization yet, join one in your browser, then run the command again. "+
		"You are still signed in", selected.Email)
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

	client, err := newCLIAuthClient(current.URL)
	if err != nil {
		return nil, true, err
	}
	token, err := current.loadCredential()
	if err != nil {
		return nil, true, fmt.Errorf("could not read the local CLI credential: %w", err)
	}
	session, err := describeCLISession(ctx, client, token, organization)
	if err != nil {
		var rejection *cliAuthError
		if errors.As(err, &rejection) && rejection.code == "organization_unavailable" {
			return nil, true, fmt.Errorf("%q is not an organization that %s can access. "+
				"Use its ID or slug, or join it in your browser and try again", organization, current.Email)
		}
		return nil, true, err
	}
	if session.OrganizationID == nil || *session.OrganizationID == uuid.Nil || session.Email == "" {
		return nil, true, fmt.Errorf("SuperPlane returned an invalid CLI session")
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


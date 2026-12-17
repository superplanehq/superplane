package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

func resolveWorkspaceSession(ctx *core.CommandContext, unattended bool) (*workspaces.SetupSession, error) {
	if _, environment := GetEnvironmentContext(); environment {
		return nil, nil
	}
	current, ok := GetCurrentContext()
	if !ok || current.credentialType() != deviceCredential {
		return nil, nil
	}
	client, err := newCLIAuthClient(current.URL)
	if err != nil {
		return nil, err
	}
	token, err := current.loadCredential()
	if err != nil {
		return nil, err
	}
	session, err := client.workspaceOrganization(ctx, token, current, unattended)
	if err != nil {
		return nil, err
	}
	session.Select = func(command *core.CommandContext, org string) error {
		return useWorkspaceOrganization(command, current, org)
	}
	session.Create = func(ctx context.Context, selection cliauth.Onboarding) (string, error) {
		_, link, err := client.createWorkspaceSetup(ctx, token, selection)
		return link, err
	}
	session.Open = func(ctx context.Context, selection cliauth.Onboarding, show func(string)) (cliauth.Onboarding, error) {
		return client.awaitWorkspaceSetup(ctx, token, selection, show)
	}
	return session, nil
}

func (client *cliAuthClient) workspaceOrganization(ctx *core.CommandContext, token string, current ConfigContext, unattended bool) (*workspaces.SetupSession, error) {
	selected := current.OrganizationID
	if selected != "" {
		session, err := describeCLISession(ctx.Context, client, token, selected)
		if err == nil {
			if session.OrganizationID == nil || session.OrganizationID.String() != selected {
				return nil, fmt.Errorf("SuperPlane returned an invalid organization")
			}
			return &workspaces.SetupSession{OrganizationID: selected}, nil
		}
		var failure *cliAuthError
		if !errors.As(err, &failure) || failure.code != "organization_unavailable" {
			return nil, err
		}
	}
	if unattended {
		if selected == "" {
			if _, err := describeCLISession(ctx.Context, client, token, ""); err != nil {
				return nil, err
			}
		}
		return nil, workspaces.ErrInteractiveSetupRequired
	}
	var organizations []cliauth.Organization
	if err := client.request(ctx.Context, http.MethodGet, cliauth.OrganizationsPath, token, nil, &organizations); err != nil {
		return nil, err
	}
	return &workspaces.SetupSession{Organizations: organizations}, nil
}

func useWorkspaceOrganization(ctx *core.CommandContext, current ConfigContext, org string) error {
	active, ok := GetCurrentContext()
	if !ok || ContextSelector(active) != ContextSelector(current) {
		return fmt.Errorf("the current CLI context changed. Run superplane workspace init again")
	}
	selected, handled, err := selectDeviceOrganization(ctx.Context, org, current.URL)
	if err != nil {
		return err
	}
	if !handled || selected.OrganizationID != org {
		return fmt.Errorf("SuperPlane could not select the organization")
	}
	ctx.Config = NewCurrentContext(*selected)
	ctx.API = DefaultClient()
	return nil
}

func (client *cliAuthClient) createWorkspaceSetup(ctx context.Context, token string, input cliauth.Onboarding) (cliauth.Onboarding, string, error) {
	var grant cliauth.Onboarding
	if err := client.request(ctx, http.MethodPost, cliauth.OnboardingPath, token, input, &grant); err != nil {
		return grant, "", err
	}
	if grant.RequestID == uuid.Nil || grant.Interval < 1 || grant.Interval > 60 || grant.ExpiresIn < 1 || grant.ExpiresIn > 1800 {
		return grant, "", errors.New("SuperPlane returned an invalid setup request")
	}
	return grant, client.baseURL + cliauth.OnboardingPage + grant.RequestID.String(), nil
}

func (client *cliAuthClient) awaitWorkspaceSetup(ctx context.Context, token string, selection cliauth.Onboarding, show func(string)) (cliauth.Onboarding, error) {
	var result cliauth.Onboarding
	grant, link, err := client.createWorkspaceSetup(ctx, token, selection)
	if err != nil {
		return result, err
	}
	path := cliauth.OnboardingPath + "/" + grant.RequestID.String()
	completed := false
	defer func() {
		if !completed {
			client.cancelRequest(ctx, http.MethodDelete, path, token, nil)
		}
	}()

	wait, cancel := context.WithTimeout(ctx, time.Duration(grant.ExpiresIn)*time.Second)
	defer cancel()
	show(link)
	err = pollBrowser(wait, time.Duration(grant.Interval)*time.Second, func() error {
		if err := client.request(wait, http.MethodGet, path, token, nil, &result); err != nil {
			return err
		}
		switch result.Status {
		case "pending":
			return &cliAuthError{code: cliauth.Pending}
		case "ready":
			return nil
		case "cancelled":
			return context.Canceled
		case "expired":
			return context.DeadlineExceeded
		default:
			return errors.New("SuperPlane returned an invalid setup status")
		}
	})
	if errors.Is(err, context.Canceled) {
		return result, errors.New("workspace setup cancelled")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return result, errors.New("workspace setup expired. Run superplane workspace init again")
	}
	if err != nil {
		return result, err
	}
	requestedHost, _ := workspaceconfig.WorkspaceRepositoryHost(selection.RepositoryHost)
	actualHost, validHost := workspaceconfig.WorkspaceRepositoryHost(result.RepositoryHost)
	if result.RequestID != grant.RequestID || result.OrganizationID == "" || !validHost ||
		(selection.OrganizationID != "" && selection.OrganizationID != result.OrganizationID) ||
		(selection.Repository != "" && (!strings.EqualFold(selection.Repository, result.Repository) || requestedHost != actualHost)) {
		return result, errors.New("SuperPlane returned a different workspace selection")
	}
	completed = true
	return result, nil
}

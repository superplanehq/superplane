package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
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
	org, err := client.workspaceOrganization(ctx, token, current, unattended)
	if err != nil {
		return nil, err
	}
	session := &workspaces.SetupSession{OrganizationID: org}
	session.Open = func(repository string) (string, error) {
		result, err := client.awaitWorkspaceSetup(ctx, token, session.OrganizationID, repository)
		if err != nil {
			return "", err
		}
		if err := useWorkspaceOrganization(ctx, current, result.OrganizationID); err != nil {
			return "", err
		}
		session.OrganizationID = result.OrganizationID
		return result.Repository, nil
	}
	return session, nil
}

func (client *cliAuthClient) workspaceOrganization(ctx *core.CommandContext, token string, current ConfigContext, unattended bool) (string, error) {
	selected := current.OrganizationID
	if selected != "" {
		session, err := describeCLISession(ctx.Context, client, token, selected)
		if err == nil {
			if session.OrganizationID == nil || session.OrganizationID.String() != selected {
				return "", fmt.Errorf("SuperPlane returned an invalid organization")
			}
			return selected, nil
		}
		var failure *cliAuthError
		if !errors.As(err, &failure) || failure.code != "organization_unavailable" {
			return "", err
		}
	}
	if unattended {
		if selected == "" {
			if _, err := describeCLISession(ctx.Context, client, token, ""); err != nil {
				return "", err
			}
		}
		return "", workspaces.ErrInteractiveSetupRequired
	}
	var organizations []cliauth.Organization
	if err := client.request(ctx.Context, http.MethodGet, cliauth.OrganizationsPath, token, nil, &organizations); err != nil {
		return "", err
	}
	if len(organizations) == 0 {
		return "", nil
	}
	out := ctx.Cmd.ErrOrStderr()
	for i, org := range organizations {
		label := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return ' '
			}
			return r
		}, org.Name)
		fmt.Fprintf(out, "  %d. %s (%s)\n", i+1, label, org.Slug)
	}
	fmt.Fprint(out, "Select an organization number: ")
	line, err := bufio.NewReader(ctx.Cmd.InOrStdin()).ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("read organization selection: %w", err)
	}
	index, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || index < 1 || index > len(organizations) {
		return "", fmt.Errorf("select an organization number between 1 and %d", len(organizations))
	}
	org := organizations[index-1].ID
	return org, useWorkspaceOrganization(ctx, current, org)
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

func (client *cliAuthClient) awaitWorkspaceSetup(command *core.CommandContext, token, organization, repository string) (cliauth.Onboarding, error) {
	ctx, stop := signal.NotifyContext(command.Context, os.Interrupt)
	defer stop()
	var result cliauth.Onboarding
	input := cliauth.Onboarding{OrganizationID: organization, Repository: repository}
	var grant cliauth.Onboarding
	if err := client.request(ctx, http.MethodPost, cliauth.OnboardingPath, token, input, &grant); err != nil {
		return result, err
	}
	if grant.RequestID == uuid.Nil || grant.Interval < 1 || grant.Interval > 60 || grant.ExpiresIn < 1 || grant.ExpiresIn > 1800 {
		return result, errors.New("SuperPlane returned an invalid setup request")
	}
	path := cliauth.OnboardingPath + "/" + grant.RequestID.String()
	completed := false
	defer func() {
		if !completed {
			client.cancelRequest(ctx, http.MethodDelete, path, token, nil)
		}
	}()
	link := client.baseURL + cliauth.OnboardingPage + grant.RequestID.String()
	fmt.Fprintf(command.Cmd.ErrOrStderr(), "Open this link to complete workspace setup in SuperPlane.\n%s\nWaiting for setup…\n", link)
	openBrowser(command.Cmd, link)
	wait, cancel := context.WithTimeout(ctx, time.Duration(grant.ExpiresIn)*time.Second)
	defer cancel()
	err := pollBrowser(wait, time.Duration(grant.Interval)*time.Second, func() error {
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
	if result.RequestID != grant.RequestID || result.OrganizationID == "" || result.Repository == "" ||
		(organization != "" && organization != result.OrganizationID) || (repository != "" && !strings.EqualFold(repository, result.Repository)) {
		return result, errors.New("SuperPlane returned a different workspace selection")
	}
	completed = true
	return result, nil
}

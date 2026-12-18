package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/viper"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

type pendingWorkspaceSetup struct {
	ID             string `json:"id" yaml:"id"`
	Repository     string `json:"repository,omitempty" yaml:"repository,omitempty"`
	RepositoryHost string `json:"repositoryHost,omitempty" yaml:"repositoryHost,omitempty"`
}

func (p *pendingWorkspaceSetup) requestID() string {
	if p == nil {
		return ""
	}
	return p.ID
}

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
	selectOrganization := func(command *core.CommandContext, org string) error {
		identity, err := describeCLISession(command.Context, client, token, org)
		if err != nil {
			return err
		}
		if identity.OrganizationID == nil || identity.OrganizationID.String() != org || identity.Email == "" {
			return errors.New("SuperPlane returned an invalid organization")
		}
		err = saveWorkspaceContext(command.Context, &current, func(saved *ConfigContext) {
			if saved.OrganizationID != org {
				saved.App, saved.Canvas = nil, nil
				saved.Workspace, saved.Factory = nil, nil
			}
			saved.OrganizationID, saved.Organization, saved.OrganizationSlug = org, identity.Organization, identity.OrganizationSlug
			saved.Email, saved.PendingWorkspaceSetup = identity.Email, nil
		})
		if err != nil {
			return err
		}
		command.Config = NewCurrentContext(current)
		command.API = DefaultClient()
		session.OrganizationID = org
		return nil
	}
	start := func(ctx context.Context, selection cliauth.Onboarding) (cliauth.Onboarding, string, error) {
		grant, link, err := client.createWorkspaceSetup(ctx, token, selection)
		if err != nil {
			return grant, "", err
		}
		err = saveWorkspaceContext(ctx, &current, func(saved *ConfigContext) {
			saved.PendingWorkspaceSetup = &pendingWorkspaceSetup{
				ID: grant.RequestID.String(), Repository: selection.Repository, RepositoryHost: selection.RepositoryHost,
			}
		})
		if err != nil {
			client.cancelRequest(ctx, http.MethodDelete, cliauth.OnboardingPath+"/"+grant.RequestID.String(), token, nil)
		}
		return grant, link, err
	}
	clearPending := func(ctx context.Context) error {
		return saveWorkspaceContext(ctx, &current, func(saved *ConfigContext) {
			saved.PendingWorkspaceSetup = nil
		})
	}
	session.Select = selectOrganization
	session.Create = func(ctx context.Context, selection cliauth.Onboarding) (string, error) {
		_, link, err := start(ctx, selection)
		return link, err
	}
	session.Open = func(ctx context.Context, selection cliauth.Onboarding, show func(string)) (cliauth.Onboarding, error) {
		grant, link, err := start(ctx, selection)
		if err != nil {
			return grant, err
		}
		result, err := client.awaitWorkspaceSetup(ctx, token, selection, grant, link, show)
		if err != nil {
			// Polling is finished and the server cancellation was attempted.
			// Discard the link locally so an immediate retry can start setup.
			return result, errors.Join(err, clearPending(context.WithoutCancel(ctx)))
		}
		return result, nil
	}
	session.Resume = func(command *core.CommandContext, selection cliauth.Onboarding) (*cliauth.Onboarding, string, error) {
		pending := current.PendingWorkspaceSetup
		id, err := uuid.Parse(pending.requestID())
		if err != nil {
			return nil, "", nil
		}
		if selection.RepositoryHost != "" {
			requestedHost, _ := workspaceconfig.WorkspaceRepositoryHost(selection.RepositoryHost)
			storedHost, valid := workspaceconfig.WorkspaceRepositoryHost(pending.RepositoryHost)
			if !valid || storedHost != requestedHost {
				return nil, "", nil
			}
		}
		if !matchesWorkspaceSelection(selection, cliauth.Onboarding{Repository: pending.Repository, RepositoryHost: pending.RepositoryHost}) {
			return nil, "", nil
		}
		link := client.baseURL + cliauth.OnboardingPage + id.String()
		selection.OrganizationID = session.OrganizationID
		var result cliauth.Onboarding
		err = client.request(command.Context, http.MethodGet, cliauth.OnboardingPath+"/"+id.String(), token, nil, &result)
		var failure *cliAuthError
		if errors.As(err, &failure) {
			switch failure.code {
			case "request_unavailable":
				result.Status, err = "expired", nil
			case cliauth.SlowDown:
				return nil, link, nil
			}
		}
		if err != nil {
			return nil, "", err
		}
		switch result.Status {
		case "expired", "cancelled":
			return nil, "", clearPending(command.Context)
		case "pending", "ready":
			if result.RequestID != id {
				return nil, "", errors.New("SuperPlane returned an invalid setup request")
			}
			if !matchesWorkspaceSelection(selection, result) {
				return nil, "", nil
			}
			if result.Status == "pending" {
				return nil, link, nil
			}
			if result.OrganizationID == "" {
				return nil, "", errors.New("SuperPlane returned an invalid organization")
			}
			if err := selectOrganization(command, result.OrganizationID); err != nil {
				return nil, "", err
			}
			return &result, "", nil
		default:
			return nil, "", errors.New("SuperPlane returned an invalid setup status")
		}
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
		if unattended {
			return nil, workspaces.ErrInteractiveSetupRequired
		}
	}
	var organizations []cliauth.Organization
	if err := client.request(ctx.Context, http.MethodGet, cliauth.OrganizationsPath, token, nil, &organizations); err != nil {
		return nil, err
	}
	return &workspaces.SetupSession{Organizations: organizations}, nil
}

// Compare the saved selection under the same file lock as the update. A device
// credential keeps the same context selector when its organization changes.
func saveWorkspaceContext(ctx context.Context, current *ConfigContext, update func(*ConfigContext)) error {
	selector := ContextSelector(*current)
	var saved ConfigContext
	err := updateAuthConfig(ctx, func(config *viper.Viper) error {
		if normalizeContextSelector(config.GetString(ConfigKeyCurrentContext)) == selector {
			contexts := readContexts(config)
			for i := range contexts {
				item := &contexts[i]
				if ContextSelector(*item) == selector && item.OrganizationID == current.OrganizationID && item.PendingWorkspaceSetup.requestID() == current.PendingWorkspaceSetup.requestID() {
					update(item)
					saved = *item
					config.Set(ConfigKeyContexts, contexts)
					return nil
				}
			}
		}
		return errors.New("the CLI organization selection changed. Run superplane workspace init again")
	})
	if err == nil {
		*current = saved
	}
	return err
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

func (client *cliAuthClient) awaitWorkspaceSetup(ctx context.Context, token string, selection, grant cliauth.Onboarding, link string, show func(string)) (cliauth.Onboarding, error) {
	var result cliauth.Onboarding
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
	if result.RequestID != grant.RequestID || result.OrganizationID == "" || !matchesWorkspaceSelection(selection, result) {
		return result, errors.New("SuperPlane returned a different workspace selection")
	}
	completed = true
	return result, nil
}

func matchesWorkspaceSelection(selection, result cliauth.Onboarding) bool {
	requestedHost, _ := workspaceconfig.WorkspaceRepositoryHost(selection.RepositoryHost)
	actualHost, validHost := workspaceconfig.WorkspaceRepositoryHost(result.RepositoryHost)
	return validHost &&
		(selection.OrganizationID == "" || selection.OrganizationID == result.OrganizationID) &&
		(selection.Repository == "" || (strings.EqualFold(selection.Repository, result.Repository) && requestedHost == actualHost))
}

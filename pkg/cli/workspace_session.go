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

func (c ConfigContext) pendingSetup(org string) *pendingWorkspaceSetup {
	if org == "" {
		return c.PendingWorkspaceSetup
	}
	return c.PendingWorkspaceSetups[org]
}

func (c *ConfigContext) setPendingSetup(org string, pending *pendingWorkspaceSetup) {
	if org == "" {
		c.PendingWorkspaceSetup = pending
		return
	}
	if pending == nil {
		delete(c.PendingWorkspaceSetups, org)
		return
	}
	if c.PendingWorkspaceSetups == nil {
		c.PendingWorkspaceSetups = make(map[string]*pendingWorkspaceSetup)
	}
	c.PendingWorkspaceSetups[org] = pending
}

func resolveWorkspaceSession(ctx *core.CommandContext, unattended bool) (*workspaces.SetupSession, error) {
	config, ok := ctx.Config.(*CurrentContext)
	if !ok || config.saved == nil || config.context.credentialType() != deviceCredential {
		return nil, nil
	}
	current := *config.saved
	selected := config.context
	commandOrganization := config.organizationSelected
	explicitTarget := commandOrganization || flagTarget(*ctx, "hostname") != "" || flagTarget(*ctx, "credential-id") != ""
	hostSelected := commandHost(*ctx) != ""
	client, err := newDeviceAuthClient(current)
	if err != nil {
		return nil, err
	}
	session, err := client.workspaceOrganization(ctx.Context, selected.OrganizationID, workspaceSessionOptions{
		unattended: unattended, organizationSelected: commandOrganization,
	})
	if err != nil {
		return nil, err
	}
	setupCompleted := false
	selectOrganization := func(command *core.CommandContext, org string) error {
		identity, err := client.describeSession(command.Context, org)
		if err != nil {
			return err
		}
		if identity.OrganizationID == nil || identity.OrganizationID.String() != org || identity.Email == "" {
			return errors.New("SuperPlane returned an invalid organization")
		}
		if commandOrganization && org != selected.OrganizationID {
			return errors.New("workspace setup does not match the selected organization")
		}
		pendingOrg := session.OrganizationID
		setOrganization := func(target *ConfigContext) {
			if target.OrganizationID != org {
				target.App, target.Canvas = nil, nil
				target.Workspace, target.Factory = nil, nil
			}
			target.OrganizationID, target.Organization, target.OrganizationSlug = org, identity.Organization, identity.OrganizationSlug
			target.Email = identity.Email
		}
		// SUPERPLANE_HOST can fill an empty organization after setup without replacing a saved one.
		saveOrganization := !explicitTarget && (!hostSelected || (setupCompleted && current.OrganizationID == ""))
		if setupCompleted || saveOrganization {
			err = saveWorkspaceContext(command.Context, &current, func(saved *ConfigContext) {
				if setupCompleted {
					saved.setPendingSetup(pendingOrg, nil)
				}
				if saveOrganization {
					setOrganization(saved)
				}
			}, pendingOrg)
			if err != nil {
				return err
			}
		}
		setOrganization(&selected)
		if err := (commandTarget{credential: current, selected: selected, organizationSelected: commandOrganization}).configure(command); err != nil {
			return err
		}
		session.OrganizationID = org
		setupCompleted = false
		return nil
	}
	start := func(ctx context.Context, selection cliauth.Onboarding) (cliauth.Onboarding, string, error) {
		grant, link, err := client.createWorkspaceSetup(ctx, selection)
		if err != nil {
			return grant, "", err
		}
		err = saveWorkspaceContext(ctx, &current, func(saved *ConfigContext) {
			saved.setPendingSetup(selection.OrganizationID, &pendingWorkspaceSetup{
				ID: grant.RequestID.String(), Repository: selection.Repository, RepositoryHost: selection.RepositoryHost,
			})
		}, selection.OrganizationID)
		if err != nil {
			client.cancelRequest(ctx, http.MethodDelete, cliauth.OnboardingPath+"/"+grant.RequestID.String(), "", nil)
		}
		return grant, link, err
	}
	clearPending := func(ctx context.Context, org string) error {
		return saveWorkspaceContext(ctx, &current, func(saved *ConfigContext) {
			saved.setPendingSetup(org, nil)
		}, org)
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
		result, err := client.awaitWorkspaceSetup(ctx, selection, grant, link, show)
		if err != nil {
			// Polling is finished and the server cancellation was attempted.
			// Discard the link locally so an immediate retry can start setup.
			return result, errors.Join(err, clearPending(context.WithoutCancel(ctx), selection.OrganizationID))
		}
		setupCompleted = true
		return result, nil
	}
	session.Resume = func(command *core.CommandContext, selection cliauth.Onboarding) (*cliauth.Onboarding, string, error) {
		org := session.OrganizationID
		pending := current.pendingSetup(org)
		legacy := org != "" && pending == nil
		if legacy {
			pending = current.PendingWorkspaceSetup
		}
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
		selection.OrganizationID = org
		var result cliauth.Onboarding
		err = client.request(command.Context, http.MethodGet, cliauth.OnboardingPath+"/"+id.String(), "", nil, &result)
		var failure *cliAuthError
		if errors.As(err, &failure) {
			switch failure.code {
			case "request_unavailable":
				result.Status, err = "expired", nil
			case cliauth.SlowDown:
				if legacy {
					return nil, "", errors.New("wait a moment for SuperPlane to verify the setup request, then retry")
				}
				return nil, link, nil
			}
		}
		if err != nil {
			return nil, "", err
		}
		switch result.Status {
		case "expired", "cancelled":
			if legacy {
				return nil, "", nil
			}
			return nil, "", clearPending(command.Context, org)
		case "pending", "ready":
			if result.RequestID != id {
				return nil, "", errors.New("SuperPlane returned an invalid setup request")
			}
			if !matchesWorkspaceSelection(selection, result) {
				return nil, "", nil
			}
			if legacy {
				// The legacy slot does not record its organization. Move it only after the server confirms the scope.
				if err := saveWorkspaceContext(command.Context, &current, func(saved *ConfigContext) {
					saved.setPendingSetup(org, pending)
					saved.setPendingSetup("", nil)
				}, org, ""); err != nil {
					return nil, "", err
				}
			}
			if result.Status == "pending" {
				return nil, link, nil
			}
			if result.OrganizationID == "" {
				return nil, "", errors.New("SuperPlane returned an invalid organization")
			}
			setupCompleted = true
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

type workspaceSessionOptions struct {
	unattended           bool
	organizationSelected bool
}

func (client *cliAuthClient) workspaceOrganization(ctx context.Context, selected string, options workspaceSessionOptions) (*workspaces.SetupSession, error) {
	if selected != "" {
		session, err := client.describeSession(ctx, selected)
		if err == nil {
			if session.OrganizationID == nil || session.OrganizationID.String() != selected {
				return nil, fmt.Errorf("SuperPlane returned an invalid organization")
			}
			return &workspaces.SetupSession{OrganizationID: selected}, nil
		}
		var failure *cliAuthError
		if options.organizationSelected || !errors.As(err, &failure) || failure.code != "organization_unavailable" {
			return nil, err
		}
		if options.unattended {
			return nil, workspaces.ErrInteractiveSetupRequired
		}
	}
	organizations, err := client.listOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	return &workspaces.SetupSession{Organizations: organizations}, nil
}

// Compare the saved selection under the same file lock as the update. A device
// credential keeps the same context selector when its organization changes.
func saveWorkspaceContext(ctx context.Context, current *ConfigContext, update func(*ConfigContext), pendingOrgs ...string) error {
	selector := ContextSelector(*current)
	var saved ConfigContext
	selectionChanged := errors.New("the CLI organization selection changed. Run superplane workspace init again")
	err := updateAuthConfig(ctx, func(config *viper.Viper) error {
		contexts := readContexts(config)
		for i := range contexts {
			item := &contexts[i]
			if ContextSelector(*item) != selector || item.OrganizationID != current.OrganizationID {
				continue
			}
			for _, org := range pendingOrgs {
				if item.pendingSetup(org).requestID() != current.pendingSetup(org).requestID() {
					return selectionChanged
				}
			}
			update(item)
			saved = *item
			config.Set(ConfigKeyContexts, contexts)
			return nil
		}
		return selectionChanged
	})
	if err == nil {
		*current = saved
	}
	return err
}

func (client *cliAuthClient) createWorkspaceSetup(ctx context.Context, input cliauth.Onboarding) (cliauth.Onboarding, string, error) {
	var grant cliauth.Onboarding
	if err := client.request(ctx, http.MethodPost, cliauth.OnboardingPath, "", input, &grant); err != nil {
		return grant, "", err
	}
	if grant.RequestID == uuid.Nil || grant.Interval < 1 || grant.Interval > 60 || grant.ExpiresIn < 1 || grant.ExpiresIn > 1800 {
		return grant, "", errors.New("SuperPlane returned an invalid setup request")
	}
	return grant, client.baseURL + cliauth.OnboardingPage + grant.RequestID.String(), nil
}

func (client *cliAuthClient) awaitWorkspaceSetup(ctx context.Context, selection, grant cliauth.Onboarding, link string, show func(string)) (cliauth.Onboarding, error) {
	var result cliauth.Onboarding
	path := cliauth.OnboardingPath + "/" + grant.RequestID.String()
	completed := false
	defer func() {
		if !completed {
			client.cancelRequest(ctx, http.MethodDelete, path, "", nil)
		}
	}()

	wait, cancel := context.WithTimeout(ctx, time.Duration(grant.ExpiresIn)*time.Second)
	defer cancel()
	show(link)
	err := pollBrowser(wait, time.Duration(grant.Interval)*time.Second, func() error {
		if err := client.request(wait, http.MethodGet, path, "", nil, &result); err != nil {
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

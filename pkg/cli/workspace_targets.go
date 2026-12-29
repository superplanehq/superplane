package cli

import (
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/superplanehq/superplane/pkg/cli/commands/organizations"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

const accountWorkspaceReadLimit = 4

func listWorkspaces(ctx *core.CommandContext) ([]workspaces.ListedWorkspace, bool, error) {
	target, err := resolveCommandTarget(*ctx)
	if err != nil {
		return nil, false, err
	}
	if err := target.configure(ctx); err != nil {
		return nil, false, err
	}
	if target.selected.credentialType() == deviceCredential && target.selected.OrganizationID == "" {
		items, err := listAccountWorkspaces(*ctx, target.credential, true)
		return items, true, err
	}
	response, _, err := ctx.API.FactoryAPI.FactoriesListFactories(ctx.Context).Execute()
	if err != nil {
		return nil, false, err
	}
	org := organizations.ListItem{ID: response.GetOrganizationId(), Slug: response.GetOrganizationSlug()}
	if target.organizationLookupError != nil {
		// A token can only list its own organization's workspaces.
		if org.ID == "" {
			return nil, false, target.organizationLookupError
		}
		if !strings.EqualFold(org.ID, target.organizationRef) && !strings.EqualFold(org.Slug, target.organizationRef) {
			return nil, false, fmt.Errorf("the API token does not belong to organization %q", target.organizationRef)
		}
	}
	if org.ID == "" && len(response.GetFactories()) > 0 {
		// Older installations omit organization metadata from the workspace response.
		org = target.workspaceOrganization(*ctx)
	}
	return workspaceListRows(response, org), false, nil
}

func (target commandTarget) workspaceOrganization(ctx core.CommandContext) organizations.ListItem {
	id, err := target.workspaceOrganizationID(ctx)
	if err != nil {
		// The token scopes the list even when its organization label is unavailable.
		return organizations.ListItem{}
	}
	if target.selected.credentialType() == deviceCredential {
		if target.organizationResolved {
			return organizations.ListItem{ID: id, Slug: target.selected.OrganizationSlug}
		}
		if org, err := describeDeviceOrganization(ctx.Context, target.selected, id); err == nil && org.OrganizationID == id {
			return organizations.ListItem{ID: id, Slug: org.OrganizationSlug}
		}
		return organizations.ListItem{ID: id}
	}
	// A token can list workspaces without permission to describe its organization.
	if described, err := describeOrganization(ctx.Context, ctx.API, id); err == nil {
		return described
	}
	return organizations.ListItem{ID: id}
}

func (target commandTarget) workspaceOrganizationID(ctx core.CommandContext) (string, error) {
	if target.selected.OrganizationID != "" {
		return target.selected.OrganizationID, nil
	}
	return core.ResolveOrganizationID(ctx)
}

func listAccountWorkspaces(ctx core.CommandContext, credential ConfigContext, allowPartial bool) ([]workspaces.ListedWorkspace, error) {
	orgs, err := listDeviceOrganizations(ctx.Context, credential)
	if err != nil {
		return nil, err
	}
	type organizationResult struct {
		rows        []workspaces.ListedWorkspace
		unavailable bool
		err         error
	}
	results := make([]organizationResult, len(orgs))
	slots := make(chan struct{}, accountWorkspaceReadLimit)
	var requests sync.WaitGroup
	for i, org := range orgs {
		slots <- struct{}{}
		requests.Go(func() {
			defer func() { <-slots }()
			orgContext := ctx
			selected := credential
			selected.OrganizationID = org.ID
			api, err := clientForContext(selected)
			if err != nil {
				results[i].err = err
				return
			}
			orgContext.API = api
			rows, response, err := fetchWorkspaces(orgContext, org)
			results[i] = organizationResult{rows: rows, unavailable: orgUnavailableForWorkspaceList(response), err: err}
		})
	}
	requests.Wait()

	// Keep rows, warnings, and errors in membership order.
	items := make([]workspaces.ListedWorkspace, 0)
	for i, result := range results {
		org := orgs[i]
		if result.err != nil && allowPartial && result.unavailable {
			fmt.Fprintf(ctx.Cmd.ErrOrStderr(), "Could not list workspaces in %s. Check your organization access.\n", firstTarget(org.Slug, org.ID))
			continue
		}
		if result.err != nil {
			return nil, fmt.Errorf("list workspaces in %s: %w", firstTarget(org.Slug, org.ID), result.err)
		}
		items = append(items, result.rows...)
	}
	return items, nil
}

func orgUnavailableForWorkspaceList(response *http.Response) bool {
	return response != nil && (response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusForbidden ||
		(response.StatusCode == http.StatusUnauthorized && response.Header.Get("X-SuperPlane-SSO-Start") != ""))
}

func fetchWorkspaces(ctx core.CommandContext, org organizations.ListItem) ([]workspaces.ListedWorkspace, *http.Response, error) {
	response, httpResponse, err := ctx.API.FactoryAPI.FactoriesListFactories(ctx.Context).Execute()
	if err != nil {
		return nil, httpResponse, err
	}
	if response.GetOrganizationId() != "" {
		org.ID, org.Slug = response.GetOrganizationId(), response.GetOrganizationSlug()
	}
	return workspaceListRows(response, org), httpResponse, nil
}

func workspaceListRows(response *openapi_client.FactoriesListFactoriesResponse, org organizations.ListItem) []workspaces.ListedWorkspace {
	items := make([]workspaces.ListedWorkspace, 0, len(response.GetFactories()))
	for _, workspace := range response.GetFactories() {
		items = append(items, workspaces.ListedWorkspace{FactoriesFactory: workspace, Organization: firstTarget(org.Slug, org.ID), OrganizationID: org.ID})
	}
	return items
}

func (target *commandTarget) inferWorkspace(ctx core.CommandContext) error {
	repository, host := workspaces.LocalRepository(ctx.Context)
	if repository == "" {
		return nil
	}
	var items []workspaces.ListedWorkspace
	var err error
	if target.selected.credentialType() == deviceCredential && target.selected.OrganizationID == "" {
		items, err = listAccountWorkspaces(ctx, target.credential, false)
	} else {
		id, orgErr := target.workspaceOrganizationID(ctx)
		if orgErr != nil {
			return orgErr
		}
		items, _, err = fetchWorkspaces(ctx, organizations.ListItem{ID: id, Slug: target.selected.OrganizationSlug})
	}
	if err != nil {
		return err
	}
	var match *workspaces.ListedWorkspace
	for _, item := range items {
		onboarding := item.GetOnboarding()
		if !strings.EqualFold(repository, onboarding.GetAppRepository()) {
			continue
		}
		rawHost := onboarding.GetRepositoryHost()
		workspaceHost, valid := workspaceconfig.WorkspaceRepositoryHost(rawHost)
		if strings.TrimSpace(rawHost) == "" {
			return fmt.Errorf("cannot determine the repository host for a workspace with the same repository name; pass --workspace ORG/WORKSPACE")
		}
		if !valid || host != workspaceHost {
			continue
		}
		if match != nil {
			return fmt.Errorf("the Git remote matches multiple workspaces; pass --workspace ORG/WORKSPACE")
		}
		match = &item
	}
	if match != nil {
		target.workspace = match.GetId()
		if target.selected.OrganizationID != match.OrganizationID {
			target.selected.App, target.selected.Canvas = nil, nil
		}
		target.selected.OrganizationID = match.OrganizationID
		target.selected.OrganizationSlug = match.Organization
	}
	return nil
}

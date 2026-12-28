package cli

import (
	"context"
	"net/http"

	"github.com/superplanehq/superplane/pkg/cli/commands/organizations"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

func listOrganizations(ctx context.Context) ([]organizations.ListItem, error) {
	_, environment := GetEnvironmentContext()
	if selected, ok := GetCurrentContext(); ok && !environment && selected.credentialType() == deviceCredential {
		return listDeviceOrganizations(ctx, selected)
	}

	api := DefaultClient()
	id, err := core.ResolveOrganizationID(core.CommandContext{Context: ctx, API: api})
	if err != nil {
		return nil, err
	}
	response, _, err := api.OrganizationAPI.OrganizationsDescribeOrganization(ctx, id).Execute()
	if err != nil {
		return nil, err
	}
	org := response.GetOrganization()
	metadata := org.GetMetadata()
	return []organizations.ListItem{{ID: id, Name: metadata.GetName(), Slug: metadata.GetSlug(), Current: true}}, nil
}

func listDeviceOrganizations(ctx context.Context, selected ConfigContext) ([]organizations.ListItem, error) {
	client, err := newDeviceAuthClient(selected)
	if err != nil {
		return nil, err
	}
	memberships, err := client.listOrganizations(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]organizations.ListItem, 0, len(memberships))
	for _, org := range memberships {
		items = append(items, organizations.ListItem{
			ID: org.ID, Name: org.Name, Slug: org.Slug,
			Current: selected.OrganizationID != "" && org.ID == selected.OrganizationID,
		})
	}
	return items, nil
}

func (client *cliAuthClient) listOrganizations(ctx context.Context) ([]cliauth.Organization, error) {
	var memberships []cliauth.Organization
	err := client.request(ctx, http.MethodGet, cliauth.OrganizationsPath, "", nil, &memberships)
	return memberships, err
}

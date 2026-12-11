package datadog

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/superplanehq/superplane/pkg/core"
)

func discoveryActions() []runnerAction {
	host := core.ObjectCallSchema("DatadogHost", object{
		"host_name": stringSchema, "name": stringSchema, "aliases": arraySchema(stringSchema),
		"last_reported_time": numberSchema, "is_muted": boolSchema, "sources": arraySchema(stringSchema),
	})
	services := core.ObjectCallSchema("DatadogServicesResult", object{
		"services": arraySchema(stringSchema), "warnings": arraySchema(stringSchema),
	}, "services", "warnings")
	return []runnerAction{
		{"listServices", "List services seen in recent telemetry or open Error Tracking issues.", nil, core.ActionCallDefinition{ReadOnly: true, OutputSchema: services}, listRunnerServices},
		listAction("listHosts", "List a page of hosts.", "hosts", host, fields{text("filter", false)}, hostPage),
	}
}

func listRunnerServices(client *Client, _ object) (any, error) {
	resources, err := client.listServiceResources()
	if err != nil {
		return nil, err
	}
	names, warnings := []string{}, []string{}
	for _, resource := range resources {
		switch resource.Type {
		case ResourceTypeService:
			names = append(names, resource.ID)
		case ResourceTypeListNotice:
			warnings = append(warnings, resource.Name)
		}
	}
	return object{"services": names, "warnings": warnings}, nil
}

func hostPage(c *Client, input object, offset, limit int) ([]object, bool, error) {
	query := url.Values{"start": {strconv.Itoa(offset)}, "count": {strconv.Itoa(limit)}, "sort_field": {"name"}}
	if filter, _ := input["filter"].(string); filter != "" {
		query.Set("filter", filter)
	}
	var response struct {
		Hosts []object `json:"host_list"`
		Total int      `json:"total_matching"`
	}
	if err := c.runnerRequest(http.MethodGet, "/api/v1/hosts", query, nil, &response); err != nil {
		return nil, false, err
	}
	return response.Hosts, len(response.Hosts) > 0 && offset+len(response.Hosts) < response.Total, nil
}

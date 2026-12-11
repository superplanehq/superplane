package gcp

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/cloudbuild"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/cloudfunctions"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/cloudsql"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/compute"
)

type runnerRead struct {
	name, description string
	fields            []configuration.Field
	schema            map[string]any
	read              func(core.ActionCallContext, *common.Client, map[string]any) (map[string]any, error)
}

func (a runnerRead) Name() string                         { return "gcp." + a.name }
func (a runnerRead) Description() string                  { return a.description }
func (a runnerRead) Configuration() []configuration.Field { return a.fields }
func (a runnerRead) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{ReadOnly: true, OutputSchema: a.schema}
}
func (a runnerRead) Call(ctx core.ActionCallContext) (any, error) {
	client, err := common.NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	return a.read(ctx, client, ctx.Configuration.(map[string]any))
}

const (
	computeProjects = "https://compute.googleapis.com/compute/v1/projects/{projectId}"
	buildProjects   = "https://cloudbuild.googleapis.com/v1/projects/{projectId}"
	functionRegions = "https://cloudfunctions.googleapis.com/v2/projects/{projectId}/locations/{location}"
	registryRegions = "https://artifactregistry.googleapis.com/v1/projects/{projectId}/locations/{location}"
	pubsubProjects  = "https://pubsub.googleapis.com/v1/projects/{projectId}"
	dnsProjects     = "https://dns.googleapis.com/dns/v1/projects/{projectId}"
	monitorProjects = "https://monitoring.googleapis.com/v3/projects/{projectId}"
	sqlProjects     = "https://sqladmin.googleapis.com/v1/projects/{projectId}"
)

func (*GCP) RunnerActions() []core.CallableIntegrationAction {
	return []core.CallableIntegrationAction{
		&cloudbuild.CancelBuild{},
		&cloudfunctions.DeployFunction{},
		&cloudsql.CancelOperation{},
		&compute.GetWorkflow{},
		&compute.AdvanceWorkflow{},
		listCloudResources("compute.listVMInstances", computeProjects+"/zones/{zone}/instances", "items", "maxResults", "name", "id", "status", "selfLink", "machineType"),
		listCloudResources("compute.listImages", computeProjects+"/global/images", "items", "maxResults", "name", "id", "status", "selfLink"),
		getCloudResource("compute.getImage", computeProjects+"/global/images/{image}", "name", "id", "status", "selfLink", "family"),
		listCloudResources("compute.listStaticIPs", computeProjects+"/regions/{region}/addresses", "items", "maxResults", "name", "address", "status", "selfLink"),
		getCloudResource("compute.getStaticIP", computeProjects+"/regions/{region}/addresses/{address}", "name", "address", "status", "selfLink"),
		listCloudResources("compute.listLoadBalancers", computeProjects+"/regions/{region}/forwardingRules", "items", "maxResults", "name", "IPAddress", "IPProtocol", "backendService"),
		getCloudResource("compute.getLoadBalancer", computeProjects+"/regions/{region}/forwardingRules/{forwardingRule}", "name", "IPAddress", "IPProtocol", "backendService"),
		listCloudResources("compute.listFirewallRules", computeProjects+"/global/firewalls", "items", "maxResults", "name", "direction", "network"),
		getCloudResource("compute.getFirewallRule", computeProjects+"/global/firewalls/{firewall}", "name", "direction", "network"),
		getOperation("compute.getZoneOperation", computeProjects+"/zones/{zone}/operations/{operation}"),
		getOperation("compute.getRegionOperation", computeProjects+"/regions/{region}/operations/{operation}"),
		getOperation("compute.getGlobalOperation", computeProjects+"/global/operations/{operation}"),
		listCloudResources("cloudbuild.listBuilds", buildProjects+"/locations/{location}/builds", "builds", "pageSize", "name", "id", "status", "logUrl"),
		listCloudResources("cloudbuild.listTriggers", buildProjects+"/locations/{location}/triggers", "triggers", "pageSize", "name", "id", "description"),
		getCloudResource("cloudbuild.getTrigger", buildProjects+"/locations/{location}/triggers/{trigger}", "name", "id", "description"),
		listCloudResources("cloudfunctions.listFunctions", functionRegions+"/functions", "functions", "pageSize", "name", "environment", "state"),
		getCloudResource("cloudfunctions.getFunction", functionRegions+"/functions/{function}", "name", "environment", "state"),
		cloudRead("cloudfunctions.getOperation", "Read deployment status and the provider result or error.", functionRegions+"/operations/{operation}", "", "", core.ObjectCallSchema("", map[string]any{
			"name": map[string]any{"type": "string"}, "done": map[string]any{"type": "boolean"}, "response": common.StringFieldsSchema("", "name", "state"),
			"error": core.ObjectCallSchema("", map[string]any{"code": map[string]any{"type": "number"}, "message": map[string]any{"type": "string"}}),
		})),
		listCloudResources("artifactregistry.listRepositories", registryRegions+"/repositories", "repositories", "pageSize", "name", "format", "description"),
		listCloudResources("artifactregistry.listPackages", registryRegions+"/repositories/{repository}/packages", "packages", "pageSize", "name", "createTime", "updateTime"),
		listCloudResources("artifactregistry.listVersions", registryRegions+"/repositories/{repository}/packages/{package}/versions", "versions", "pageSize", "name", "createTime", "updateTime"),
		listCloudResources("pubsub.listTopics", pubsubProjects+"/topics", "topics", "pageSize", "name"),
		getCloudResource("pubsub.getTopic", pubsubProjects+"/topics/{topic}", "name"),
		listCloudResources("pubsub.listSubscriptions", pubsubProjects+"/subscriptions", "subscriptions", "pageSize", "name", "topic", "state"),
		getCloudResource("pubsub.getSubscription", pubsubProjects+"/subscriptions/{subscription}", "name", "topic", "state"),
		listCloudResources("clouddns.listManagedZones", dnsProjects+"/managedZones", "managedZones", "maxResults", "name", "dnsName", "description"),
		listCloudResources("clouddns.listRecords", dnsProjects+"/managedZones/{managedZone}/rrsets", "rrsets", "maxResults", "name", "type"),
		getCloudResource("clouddns.getRecord", dnsProjects+"/managedZones/{managedZone}/rrsets/{record}/{recordType}", "name", "type"),
		getCloudResource("clouddns.getChange", dnsProjects+"/managedZones/{managedZone}/changes/{change}", "id", "status", "startTime"),
		listCloudResources("monitoring.listAlertingPolicies", monitorProjects+"/alertPolicies", "alertPolicies", "pageSize", "name", "displayName", "combiner"),
		listCloudResources("monitoring.listSnoozes", monitorProjects+"/snoozes", "snoozes", "pageSize", "name", "displayName"),
		listCloudResources("cloudsql.listInstances", sqlProjects+"/instances", "items", "maxResults", "name", "state", "region", "databaseVersion"),
		listCloudResources("cloudsql.listDatabases", sqlProjects+"/instances/{instance}/databases", "items", "", "name", "instance", "project", "charset", "collation"),
		getOperation("cloudsql.getOperation", sqlProjects+"/operations/{operation}"),
		listCloudResources("storage.listBuckets", "https://storage.googleapis.com/storage/v1/b?project={projectId}", "items", "maxResults", "name", "location", "storageClass"),
	}
}

func getCloudResource(name, endpoint string, properties ...string) runnerRead {
	return cloudRead(name, "Read a Google Cloud resource.", endpoint, "", "", common.StringFieldsSchema("", properties...))
}

func getOperation(name, endpoint string) runnerRead {
	return cloudRead(name, "Read provider operation status and errors. A DONE status can include a failure.", endpoint, "", "", core.ObjectCallSchema("", map[string]any{
		"name": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"},
		"error": core.ObjectCallSchema("", map[string]any{"errors": map[string]any{"type": "array", "items": common.StringFieldsSchema("", "code", "message")}}),
	}))
}

func listCloudResources(name, endpoint, collection, pageSizeParameter string, properties ...string) runnerRead {
	schema := core.ObjectCallSchema("", map[string]any{
		collection:      map[string]any{"type": "array", "items": common.StringFieldsSchema("", properties...)},
		"nextPageToken": map[string]any{"type": "string"},
	}, collection)
	return cloudRead(name, "List Google Cloud resources. Pass nextPageToken as pageToken to read the next page when available.", endpoint, collection, pageSizeParameter, schema)
}

func cloudRead(name, description, template, collection, pageSizeParameter string, schema map[string]any) runnerRead {
	var fields []configuration.Field
	for _, suffix := range strings.Split(template, "{")[1:] {
		field, _, _ := strings.Cut(suffix, "}")
		fields = append(fields, configuration.Field{Name: field, Type: configuration.FieldTypeString, Required: field != "projectId"})
	}
	if pageSizeParameter != "" {
		min, max := 1, 100
		fields = append(fields, configuration.Field{Name: "pageToken", Type: configuration.FieldTypeString}, configuration.Field{
			Name: "pageSize", Type: configuration.FieldTypeNumber, TypeOptions: &configuration.TypeOptions{Number: &configuration.NumberTypeOptions{Min: &min, Max: &max}},
		})
	}
	return runnerRead{name, description, fields, schema, func(ctx core.ActionCallContext, client *common.Client, input map[string]any) (map[string]any, error) {
		endpoint := template
		for _, field := range fields {
			if !strings.Contains(template, "{"+field.Name+"}") {
				continue
			}
			value, _ := input[field.Name].(string)
			if field.Name == "projectId" && value == "" {
				value = client.ProjectID()
			}
			escaped, err := escapeCloudReadPathValue(field.Name, value)
			if err != nil {
				return nil, err
			}
			endpoint = strings.ReplaceAll(endpoint, "{"+field.Name+"}", escaped)
		}
		destination, err := url.Parse(endpoint)
		if err != nil {
			return nil, err
		}
		query := destination.Query()
		if token, ok := input["pageToken"].(string); ok && token != "" {
			if len(token) > 4096 {
				return nil, &core.ActionInputError{Err: fmt.Errorf("pageToken is too long")}
			}
			query.Set("pageToken", token)
		}
		if size, ok := input["pageSize"]; ok {
			number, err := strconv.Atoi(fmt.Sprint(size))
			if err != nil || number < 1 || number > 100 {
				return nil, &core.ActionInputError{Err: fmt.Errorf("enter an integer pageSize from 1 to 100")}
			}
			query.Set(pageSizeParameter, strconv.Itoa(number))
		}
		destination.RawQuery = query.Encode()
		body, err := client.ExecRequest(ctx.Context, http.MethodGet, destination.String(), nil)
		if err != nil {
			return nil, err
		}
		result, err := common.DecodeObject(body)
		if err == nil && collection != "" && result[collection] == nil {
			result[collection] = []any{}
		}
		return result, err
	}}
}

func escapeCloudReadPathValue(field, value string) (string, error) {
	segments := []string{value}
	switch field {
	case "package": // Artifact Registry package IDs can contain nested image paths.
		segments = strings.Split(value, "/")
	case "record": // Cloud DNS accepts a wildcard in the first label.
		segments = []string{strings.TrimPrefix(value, "*.")}
	}
	if err := common.ValidateResourceSegments(segments...); err != nil {
		return "", err
	}
	if field != "package" {
		return url.PathEscape(value), nil
	}
	for i, segment := range segments {
		segments[i] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/"), nil
}

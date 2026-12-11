package compute

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
	googlecompute "google.golang.org/api/compute/v1"
)

func computeOperationDefinition(description string) core.ActionCallDefinition {
	return core.ActionCallDefinition{Description: description, OutputSchema: core.ObjectCallSchema("GCPComputeOperationReference", map[string]any{
		"operation": map[string]any{"type": "string"}, "projectId": map[string]any{"type": "string"}, "zone": map[string]any{"type": "string"},
		"region": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"}, "target": map[string]any{"type": "string"},
	}, "operation", "projectId", "status", "target")}
}

func computeReference(body []byte, err error, project, scope, location, target string) (any, error) {
	if err != nil {
		return nil, err
	}
	operation, err := common.DecodeObject(body)
	if err != nil {
		return nil, err
	}
	name, _ := operation["name"].(string)
	status, _ := operation["status"].(string)
	if common.ValidateResourceSegments(name) != nil || status == "" {
		return nil, fmt.Errorf("Compute Engine did not return an operation reference")
	}
	result := map[string]any{"operation": name, "projectId": project, "status": status, "target": target}
	if scope != "" {
		result[scope] = location
	}
	return result, nil
}

func (*CreateVM) CallDefinition() core.ActionCallDefinition {
	operation := computeOperationDefinition("")
	workflow := workflowDefinition("Start creating a VM. Use getWorkflow if firewall rules are included; otherwise use getZoneOperation.", false)
	workflow.OutputSchema = map[string]any{"anyOf": []any{operation.OutputSchema, workflow.OutputSchema}}
	return workflow
}
func (*DeleteVMInstance) CallDefinition() core.ActionCallDefinition {
	return computeOperationDefinition("Start deleting a VM. Use getZoneOperation to check completion.")
}
func (*ManageVMInstancePower) CallDefinition() core.ActionCallDefinition {
	return computeOperationDefinition("Start a VM power operation. Use getZoneOperation to check completion.")
}
func (*CreateImage) CallDefinition() core.ActionCallDefinition {
	return computeOperationDefinition("Start creating a Compute Engine image. Use getGlobalOperation to check completion.")
}
func (*DeleteImage) CallDefinition() core.ActionCallDefinition {
	return computeOperationDefinition("Start deleting a Compute Engine image. Use getGlobalOperation to check completion.")
}
func (*CreateStaticIP) CallDefinition() core.ActionCallDefinition {
	return computeOperationDefinition("Start reserving a static IP. Use getRegionOperation to check completion.")
}
func (*DeleteStaticIP) CallDefinition() core.ActionCallDefinition {
	return computeOperationDefinition("Start releasing a static IP. Use getRegionOperation to check completion.")
}
func (*DeleteFirewall) CallDefinition() core.ActionCallDefinition {
	return computeOperationDefinition("Start deleting a firewall rule. Use getGlobalOperation to check completion.")
}

func (*CreateFirewall) CallDefinition() core.ActionCallDefinition {
	return computeOperationDefinition("Start creating a firewall rule. Use getGlobalOperation to check completion.")
}

func (*UpdateFirewall) CallDefinition() core.ActionCallDefinition {
	definition := computeOperationDefinition("Start updating only the specified firewall settings. Use getGlobalOperation to check completion.")
	definition.PartialUpdate = true
	return definition
}

func (*CreateFirewall) Call(ctx core.ActionCallContext) (any, error) {
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	project := client.ProjectID()
	payload, name, err := firewallRequest(project, ctx.Configuration)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if err := common.ValidateResourceSegments(name); err != nil {
		return nil, err
	}
	body, err := client.Post(ctx.Context, "projects/"+project+"/global/firewalls", payload)
	return computeReference(body, err, project, "", "", name)
}

func (*UpdateFirewall) Call(ctx core.ActionCallContext) (any, error) {
	var spec UpdateFirewallSpec
	if err := mapstructure.WeakDecode(ctx.Configuration, &spec); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if err := validateFirewallEnabledState(spec.EnabledState); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if err := validateFirewallEnabledState(spec.Logging); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	specified, name, err := parseFirewallPath(spec.Firewall)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	project := client.ProjectID()
	if err := boundComputeResource(project, specified, name); err != nil {
		return nil, err
	}
	body, err := GetFirewall(ctx.Context, client, project, name)
	if err != nil {
		return nil, err
	}
	var current firewallGetResp
	if err := json.Unmarshal(body, &current); err != nil {
		return nil, err
	}
	patch, err := firewallPatch(spec, current, name)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	body, err = client.Patch(ctx.Context, "projects/"+project+"/global/firewalls/"+name, patch)
	return computeReference(body, err, project, "", "", name)
}

func (*GetVMInstanceMetrics) CallDefinition() core.ActionCallDefinition {
	schema := common.StringFieldsSchema("GCPVMInstanceMetrics", "instanceId", "name", "zone", "start", "end", "lookbackPeriod")
	for _, field := range []string{"avgCpuUsagePercent", "avgNetworkInboundBytesPerSec", "avgNetworkOutboundBytesPerSec"} {
		schema["properties"].(map[string]any)[field] = map[string]any{"type": "number"}
	}
	return core.ActionCallDefinition{ReadOnly: true, OutputSchema: schema}
}

func (*GetVMInstanceMetrics) Call(ctx core.ActionCallContext) (any, error) {
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	return instanceMetrics(ctx.Context, client, ctx.Configuration)
}

func computeClient(ctx core.ActionCallContext) (*common.Client, error) {
	client, err := common.NewClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	return client, common.ValidateResourceSegments(client.ProjectID())
}

func (a *CreateVM) Call(ctx core.ActionCallContext) (any, error) {
	var config CreateVMConfig
	if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if message, ok := validateCreateVMConfig(config); !ok {
		return nil, &core.ActionInputError{Err: fmt.Errorf("%s", message)}
	}
	if err := common.ValidateResourceSegments(lastSegment(config.Zone)); err != nil {
		return nil, err
	}
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	if len(config.CreateFirewallRules) > 0 {
		return startVMWorkflow(ctx, client, a.Name(), config)
	}
	body, zone, err := startVM(ctx.Context, client, config)
	return computeReference(body, err, client.ProjectID(), "zone", zone, config.InstanceName)
}

func startVMWorkflow(ctx core.ActionCallContext, client *common.Client, action string, config CreateVMConfig) (any, error) {
	instance, zone, err := prepareVM(ctx.Context, client, config)
	if err != nil {
		return nil, err
	}
	parent := "projects/" + client.ProjectID()
	steps := make([]operationStep, 0, len(config.CreateFirewallRules)+1)
	tags := make([]string, 0, len(config.CreateFirewallRules))
	for _, rule := range config.CreateFirewallRules {
		request, err := vmFirewallRequest(client.ProjectID(), config.Network, rule)
		if err != nil {
			return nil, &core.ActionInputError{Err: err}
		}
		tags = append(tags, request.TargetTags...)
		steps = append(steps, operationStep{Method: http.MethodPost, Path: parent + "/global/firewalls", Operations: parent + "/global/operations", Body: request})
	}
	instance.Tags = &googlecompute.Tags{Items: BuildInstanceTags(config.NetworkTags, tags)}
	zoneParent := parent + "/zones/" + zone
	steps = append(steps, operationStep{Method: http.MethodPost, Path: zoneParent + "/instances", Operations: zoneParent + "/operations", Body: instance})
	return startComputeWorkflow(ctx, client, action, steps)
}

func (*DeleteVMInstance) Call(ctx core.ActionCallContext) (any, error) {
	return callVMOperation(ctx, http.MethodDelete, "")
}

func (*ManageVMInstancePower) Call(ctx core.ActionCallContext) (any, error) {
	operation, _ := ctx.Configuration.(map[string]any)["operation"].(string)
	verb, ok := powerOperationEndpoints[operation]
	if !ok {
		return nil, &core.ActionInputError{Err: fmt.Errorf("enter a supported VM power operation")}
	}
	return callVMOperation(ctx, http.MethodPost, "/"+verb)
}

func callVMOperation(ctx core.ActionCallContext, method, suffix string) (any, error) {
	value, _ := ctx.Configuration.(map[string]any)["instance"].(string)
	project, zone, name, err := parseInstancePath(value)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	return computeMutation(ctx, method, project, "zone", zone, "instances/"+name+suffix, name, nil)
}

func (*CreateImage) Call(ctx core.ActionCallContext) (any, error) {
	var spec CreateImageSpec
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if err := validateImageSource(spec); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	project := client.ProjectID()
	image, err := buildImageFromSpec(project, spec)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	body, err := client.Post(ctx.Context, fmt.Sprintf("projects/%s/global/images", project), image)
	return computeReference(body, err, project, "", "", spec.Name)
}

func (*DeleteImage) Call(ctx core.ActionCallContext) (any, error) {
	value, _ := ctx.Configuration.(map[string]any)["image"].(string)
	project, name, err := parseImagePath(value)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	return computeMutation(ctx, http.MethodDelete, project, "", "", "images/"+name, name, nil)
}

func (*DeleteFirewall) Call(ctx core.ActionCallContext) (any, error) {
	value, _ := ctx.Configuration.(map[string]any)["firewall"].(string)
	project, name, err := parseFirewallPath(value)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	return computeMutation(ctx, http.MethodDelete, project, "", "", "firewalls/"+name, name, nil)
}

func (*CreateStaticIP) Call(ctx core.ActionCallContext) (any, error) {
	var spec CreateStaticIPSpec
	if err := mapstructure.Decode(ctx.Configuration, &spec); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	body := map[string]any{"name": spec.Name, "addressType": AddressTypeExternal}
	if spec.NetworkTier != "" {
		body["networkTier"] = spec.NetworkTier
	}
	if spec.Description != "" {
		body["description"] = spec.Description
	}
	return computeMutation(ctx, http.MethodPost, "", "region", lastSegment(spec.Region), "addresses", spec.Name, body)
}

func (*DeleteStaticIP) Call(ctx core.ActionCallContext) (any, error) {
	value, _ := ctx.Configuration.(map[string]any)["address"].(string)
	project, region, name, err := parseAddressPath(value)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	return computeMutation(ctx, http.MethodDelete, project, "region", region, "addresses/"+name, name, nil)
}

func computeMutation(ctx core.ActionCallContext, method, specifiedProject, scope, location, resource, target string, payload any) (any, error) {
	segments := append(strings.Split(resource, "/"), target)
	if scope != "" {
		segments = append(segments, location)
	}
	if err := common.ValidateResourceSegments(segments...); err != nil {
		return nil, err
	}
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	project := client.ProjectID()
	if specifiedProject != "" && specifiedProject != project {
		return nil, &core.ActionInputError{Err: fmt.Errorf("resource must belong to the connected project")}
	}
	parent := "global"
	if scope != "" {
		parent = scope + "s/" + location
	}
	path := fmt.Sprintf("projects/%s/%s/%s", project, parent, resource)
	var body []byte
	switch method {
	case http.MethodDelete:
		body, err = client.Delete(ctx.Context, path)
	case http.MethodPatch:
		body, err = client.Patch(ctx.Context, path, payload)
	default:
		body, err = client.Post(ctx.Context, path, payload)
	}
	return computeReference(body, err, project, scope, location, target)
}

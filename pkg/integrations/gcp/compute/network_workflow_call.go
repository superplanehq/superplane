package compute

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
)

func (*CreateLoadBalancer) CallDefinition() core.ActionCallDefinition {
	return workflowDefinition("Start creating a regional load balancer. Use getWorkflow and advanceWorkflow to complete each step.", false)
}
func (*DeleteLoadBalancer) CallDefinition() core.ActionCallDefinition {
	return workflowDefinition("Start deleting a regional load balancer. Use getWorkflow and advanceWorkflow to complete each step.", false)
}
func (*ManageStaticIP) CallDefinition() core.ActionCallDefinition {
	return workflowDefinition("Start attaching or detaching a static IP. Use getWorkflow and advanceWorkflow to complete each step.", false)
}

func (a *CreateLoadBalancer) Call(ctx core.ActionCallContext) (any, error) {
	var spec CreateLoadBalancerSpec
	if err := jsonDecodeCall(ctx, &spec); err != nil {
		return nil, err
	}
	ports, err := validatePorts(spec.Ports)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	region, name := lastSegment(spec.Region), strings.TrimSpace(spec.Name)
	if len(name+"-backend") > 63 || !gcpInstanceNameRegex.MatchString(name) || spec.InstanceGroup == "" {
		return nil, &core.ActionInputError{Err: fmt.Errorf("enter a valid load balancer name and instance group")}
	}
	if err := common.ValidateResourceSegments(region); err != nil {
		return nil, err
	}
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	project := client.ProjectID()
	ip := ""
	if spec.IPAddress != "" {
		ip, err = readReservedIP(ctx, client, region, spec.IPAddress)
		if err != nil {
			return nil, err
		}
	}
	protocol := strings.ToUpper(strings.TrimSpace(spec.Protocol))
	if protocol == "" {
		protocol = "TCP"
	}
	port := spec.HealthCheckPort
	if port == 0 {
		port, _ = strconv.Atoi(ports[0])
	}
	parent := fmt.Sprintf("projects/%s/regions/%s", project, region)
	base := client.BaseURL() + "/" + parent
	hc, backend, forwarding := name+"-hc", name+"-backend", name+"-fr"
	forwardingRule := map[string]any{"name": forwarding, "loadBalancingScheme": loadBalancingSchemeExternal, "IPProtocol": protocol, "ports": ports, "backendService": base + "/backendServices/" + backend}
	if ip != "" {
		forwardingRule["IPAddress"] = ip
	}
	return startComputeWorkflow(ctx, client, a.Name(), []operationStep{
		{Method: http.MethodPost, Path: parent + "/healthChecks", Operations: parent + "/operations", Body: healthCheckBody(hc, spec.HealthCheckProtocol, port)},
		{Method: http.MethodPost, Path: parent + "/backendServices", Operations: parent + "/operations", Body: map[string]any{"name": backend, "loadBalancingScheme": loadBalancingSchemeExternal, "protocol": protocol, "healthChecks": []string{base + "/healthChecks/" + hc}, "backends": []any{map[string]any{"group": spec.InstanceGroup}}}},
		{Method: http.MethodPost, Path: parent + "/forwardingRules", Operations: parent + "/operations", Body: forwardingRule},
	})
}

func (a *DeleteLoadBalancer) Call(ctx core.ActionCallContext) (any, error) {
	var spec DeleteLoadBalancerSpec
	if err := jsonDecodeCall(ctx, &spec); err != nil {
		return nil, err
	}
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	project := client.ProjectID()
	forwarding, err := regionalDeleteStep(project, "forwardingRules", spec.LoadBalancer)
	if err != nil {
		return nil, err
	}
	data, err := client.Get(ctx.Context, forwarding.Path)
	if err != nil {
		return nil, err
	}
	var rule forwardingRuleGetResp
	if err := json.Unmarshal(data, &rule); err != nil {
		return nil, err
	}
	backend, err := regionalDeleteStep(project, "backendServices", rule.BackendService)
	if err != nil {
		return nil, err
	}
	data, err = client.Get(ctx.Context, backend.Path)
	if err != nil {
		return nil, err
	}
	var service backendServiceGetResp
	if err := json.Unmarshal(data, &service); err != nil {
		return nil, err
	}
	steps := []operationStep{forwarding, backend}
	if len(service.HealthChecks) > 0 {
		health, err := regionalDeleteStep(project, "healthChecks", service.HealthChecks[0])
		if err != nil {
			return nil, err
		}
		steps = append(steps, health)
	}
	return startComputeWorkflow(ctx, client, a.Name(), steps)
}

func regionalDeleteStep(project, collection, reference string) (operationStep, error) {
	specified, region, name, err := parseRegionalResource(reference, collection)
	if err != nil {
		return operationStep{}, &core.ActionInputError{Err: err}
	}
	if err := boundComputeResource(project, specified, region, name); err != nil {
		return operationStep{}, err
	}
	return operationStep{Method: http.MethodDelete, Path: regionalPath(project, region, collection, name), Operations: fmt.Sprintf("projects/%s/regions/%s/operations", project, region), IgnoreMissing: true}, nil
}

func (a *ManageStaticIP) Call(ctx core.ActionCallContext) (any, error) {
	var spec ManageStaticIPSpec
	if err := jsonDecodeCall(ctx, &spec); err != nil {
		return nil, err
	}
	if spec.Action != staticIPActionAttach && spec.Action != staticIPActionDetach {
		return nil, &core.ActionInputError{Err: fmt.Errorf("enter attach or detach")}
	}
	client, err := computeClient(ctx)
	if err != nil {
		return nil, err
	}
	project, zone, name, err := instanceCallTarget(client, spec.Instance)
	if err != nil {
		return nil, err
	}
	network := strings.TrimSpace(spec.NetworkInterface)
	if network == "" {
		network = defaultNetworkInterface
	}
	nics, err := getInstanceNetworkInterfaces(ctx.Context, client, project, zone, name)
	if err != nil {
		return nil, err
	}
	nic, ok := findNetworkInterface(nics, network)
	if !ok {
		return nil, &core.ActionInputError{Err: fmt.Errorf("network interface not found")}
	}
	path, operations := zoneOperationSteps(project, zone, name)
	accessConfig := defaultAccessConfigName
	var steps []operationStep
	if len(nic.AccessConfigs) > 0 {
		if nic.AccessConfigs[0].Name != "" {
			accessConfig = nic.AccessConfigs[0].Name
		}
		query := url.Values{"networkInterface": {network}, "accessConfig": {accessConfig}}
		steps = append(steps, operationStep{Method: http.MethodPost, Path: path + "/deleteAccessConfig?" + query.Encode(), Operations: operations})
	}
	if spec.Action == staticIPActionAttach {
		ip, err := readReservedIP(ctx, client, deriveRegionFromZone(zone), spec.Address)
		if err != nil {
			return nil, err
		}
		if len(nic.AccessConfigs) > 0 && nic.AccessConfigs[0].NatIP == ip {
			steps = nil
		} else {
			query := url.Values{"networkInterface": {network}}
			steps = append(steps, operationStep{Method: http.MethodPost, Path: path + "/addAccessConfig?" + query.Encode(), Operations: operations, Body: map[string]any{"type": accessConfigOneToOneNAT, "name": accessConfig, "natIP": ip}})
		}
	}
	return startComputeWorkflow(ctx, client, a.Name(), steps)
}

func readReservedIP(ctx core.ActionCallContext, client *common.Client, region, reference string) (string, error) {
	specified, addressRegion, name, err := parseAddressPath(reference)
	if err != nil {
		return "", &core.ActionInputError{Err: err}
	}
	if err := boundComputeResource(client.ProjectID(), specified, addressRegion, name); err != nil {
		return "", err
	}
	if addressRegion != region {
		return "", &core.ActionInputError{Err: fmt.Errorf("static IP must be in the same region")}
	}
	body, err := GetAddress(ctx.Context, client, client.ProjectID(), region, name)
	if err != nil {
		return "", err
	}
	var address addressGetResp
	if json.Unmarshal(body, &address) != nil || address.Address == "" {
		return "", fmt.Errorf("Compute Engine did not return a reserved IP address")
	}
	return address.Address, nil
}

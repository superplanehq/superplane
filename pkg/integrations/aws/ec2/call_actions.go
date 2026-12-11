package ec2

import (
	"fmt"
	"strings"

	"github.com/mitchellh/mapstructure"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/aws/common"
)

func (c *CreateLoadBalancer) RunnerAction() core.CallableIntegrationAction {
	return common.RunnerAction{ID: c.Name(), Summary: "Create a load balancer and its optional listener. Use describeLoadBalancer to check status.", Fields: c.Configuration(),
		Definition: core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("AWSLoadBalancerStart", map[string]any{
			"loadBalancerArn": map[string]any{"type": "string"}, "state": map[string]any{"type": "string"}, "dnsName": map[string]any{"type": "string"},
			"listenerError": map[string]any{"type": "boolean"},
		}, "loadBalancerArn", "state")},
		Invoke: func(ctx core.ActionCallContext) (any, error) {
			var config CreateLoadBalancerConfiguration
			if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
				return nil, &core.ActionInputError{Err: err}
			}
			if err := validateListenerConfig(config); err != nil {
				return nil, &core.ActionInputError{Err: err}
			}
			client, output, err := startLoadBalancer(ctx, config)
			if err != nil {
				return nil, err
			}
			result := map[string]any{"loadBalancerArn": output.LoadBalancerARN, "state": output.State, "dnsName": output.DNSName}
			if err := c.maybeCreateListener(client, output.LoadBalancerARN, config, ctx.Logger); err != nil {
				// The load balancer already exists. Return its reference so the caller
				// can recover without repeating the creation request.
				result["listenerError"] = true
			}
			return result, nil
		},
	}
}

func (c *UpdateInstance) RunnerAction() core.CallableIntegrationAction {
	return common.RunnerAction{ID: c.Name(), Summary: "Update security groups or resize a stopped EC2 instance. Use manageInstancePower to stop it first or start it afterward.",
		Fields: []configuration.Field{common.CallRegionField(), common.CallStringField("instance", "Instance ID", true),
			common.CallStringField("instanceType", "New instance type", false),
			{Name: "securityGroups", Type: configuration.FieldTypeMultiSelect, Description: "Replacement security group IDs"}},
		Definition: core.ActionCallDefinition{PartialUpdate: true, OutputSchema: core.ObjectCallSchema("AWSInstanceUpdate", map[string]any{
			"instanceId": map[string]any{"type": "string"}, "updated": map[string]any{"type": "boolean"},
		}, "instanceId", "updated")},
		Invoke: func(ctx core.ActionCallContext) (any, error) {
			input := ctx.Configuration.(map[string]any)
			instanceID := strings.TrimSpace(input["instance"].(string))
			instanceType, _ := input["instanceType"].(string)
			groups, hasGroups := input["securityGroups"].([]any)
			if strings.TrimSpace(instanceType) == "" && !hasGroups {
				return nil, &core.ActionInputError{Err: fmt.Errorf("supply instanceType or securityGroups")}
			}
			if hasGroups && len(groups) == 0 {
				return nil, &core.ActionInputError{Err: fmt.Errorf("EC2 requires at least one security group")}
			}
			groupIDs := make([]string, 0, len(groups))
			for _, group := range groups {
				id := strings.TrimSpace(group.(string))
				if id == "" {
					return nil, &core.ActionInputError{Err: fmt.Errorf("security group IDs cannot be empty")}
				}
				groupIDs = append(groupIDs, id)
			}
			creds, err := common.CredentialsFromInstallation(ctx.Integration)
			if err != nil {
				return nil, err
			}
			client := NewClient(ctx.HTTP, creds, input["region"].(string))
			if err := resizeStoppedInstance(client, instanceID, strings.TrimSpace(instanceType)); err != nil {
				return nil, err
			}
			if hasGroups {
				if err := client.ModifySecurityGroups(instanceID, groupIDs); err != nil {
					return nil, err
				}
			}
			return map[string]any{"instanceId": instanceID, "updated": true}, nil
		},
	}
}

func resizeStoppedInstance(client *Client, instanceID, instanceType string) error {
	if instanceType == "" {
		return nil
	}
	instance, err := client.DescribeInstance(instanceID)
	if err != nil {
		return err
	}
	if instance.InstanceType == instanceType {
		return nil
	}
	if instance.State != InstanceStateStopped {
		return &core.ActionInputError{Err: fmt.Errorf("stop the instance before resizing it")}
	}
	return client.ModifyInstanceType(instanceID, instanceType)
}

func (c *ManageInstancePower) RunnerAction() core.CallableIntegrationAction {
	return common.RunnerAction{ID: c.Name(), Summary: "Request an EC2 power change. Use getInstance to check instance state.", Fields: c.Configuration(),
		Definition: core.ActionCallDefinition{OutputSchema: core.ObjectCallSchema("AWSInstancePowerRequest", map[string]any{
			"instanceId": map[string]any{"type": "string"}, "operation": map[string]any{"type": "string"}, "requestAccepted": map[string]any{"type": "boolean"},
		}, "instanceId", "operation", "requestAccepted")},
		Invoke: func(ctx core.ActionCallContext) (any, error) {
			var config ManageInstancePowerConfiguration
			if err := mapstructure.Decode(ctx.Configuration, &config); err != nil {
				return nil, &core.ActionInputError{Err: err}
			}
			creds, err := common.CredentialsFromInstallation(ctx.Integration)
			if err != nil {
				return nil, err
			}
			id := strings.TrimSpace(config.InstanceID)
			if err := requestPowerChange(NewClient(ctx.HTTP, creds, config.Region), id, config.Operation); err != nil {
				return nil, err
			}
			return map[string]any{"instanceId": id, "operation": config.Operation, "requestAccepted": true}, nil
		},
	}
}

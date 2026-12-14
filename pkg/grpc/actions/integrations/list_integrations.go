package integrations

import (
	"context"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/githubapp"
	"github.com/superplanehq/superplane/pkg/grpc/actions"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/github"
	"github.com/superplanehq/superplane/pkg/integrations/jira"
	"github.com/superplanehq/superplane/pkg/integrations/linear"
	"github.com/superplanehq/superplane/pkg/models"
	actionpb "github.com/superplanehq/superplane/pkg/protos/actions"
	configpb "github.com/superplanehq/superplane/pkg/protos/configuration"
	pb "github.com/superplanehq/superplane/pkg/protos/integrations"
	"github.com/superplanehq/superplane/pkg/registry"
	"google.golang.org/protobuf/types/known/structpb"
)

func ListIntegrations(ctx context.Context, registry *registry.Registry) (*pb.ListIntegrationsResponse, error) {
	orgID, err := organizationIDFromContext(ctx)
	if err != nil {
		return nil, err
	}

	return &pb.ListIntegrationsResponse{
		Integrations:        serializeIntegrations(registry, orgID, registry.ListIntegrations()),
		GithubAppConfigured: githubapp.ProcessEnabled(ctx),
	}, nil
}

func organizationIDFromContext(ctx context.Context) (uuid.UUID, error) {
	raw, ok := authentication.GetOrganizationIdFromMetadata(ctx)
	if !ok {
		return uuid.Nil, grpcerrors.Unauthenticated(nil, "user not authenticated")
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, grpcerrors.InvalidArgument(err, "invalid organization ID")
	}
	return id, nil
}

func serializeIntegrations(registry *registry.Registry, orgID uuid.UUID, in []core.Integration) []*pb.IntegrationDefinition {
	visible := make([]core.Integration, 0, len(in))
	for _, integration := range in {
		if integration.Name() == models.CustomLLMAppName {
			continue
		}
		visible = append(visible, integration)
	}
	out := make([]*pb.IntegrationDefinition, len(visible))
	for i, integration := range visible {
		configFields := integration.Configuration()
		configuration := make([]*configpb.Field, len(configFields))
		for j, field := range configFields {
			configuration[j] = actions.ConfigurationFieldToProto(field)
		}

		// Hosted GitHub install and the setup wizard are independent.
		// Connect uses HostedAppInstall. The wizard needs new_integration_setup_flow.
		useNewFlow := registry.UseNewSetupFlow(orgID, integration.Name())
		hostedAppInstall := github.UseHostedInstall(orgID.String(), integration.Name()) ||
			jira.UseHostedInstall(integration.Name()) ||
			linear.UseHostedInstall(integration.Name())
		out[i] = &pb.IntegrationDefinition{
			Name:             integration.Name(),
			Label:            integration.Label(),
			Icon:             integration.Icon(),
			Description:      integration.Description(),
			Instructions:     integration.Instructions(),
			Configuration:    configuration,
			Capabilities:     serializeCapabilities(registry, integration),
			CapabilityGroups: serializeCapabilityGroups(registry, integration),
			LegacySetupOnly:  !useNewFlow,
			HostedAppInstall: hostedAppInstall,
		}
	}
	return out
}

func serializeCapabilityGroups(registry *registry.Registry, integration core.Integration) []*pb.CapabilityGroup {
	groups := []*pb.CapabilityGroup{}
	for _, group := range registry.CapabilityGroups(integration.Name()) {
		g := &pb.CapabilityGroup{
			Label:        group.Label,
			Capabilities: []string{},
		}

		for _, capability := range group.Capabilities {
			g.Capabilities = append(g.Capabilities, capability.Name)
		}

		groups = append(groups, g)
	}

	return groups
}

func serializeCapabilities(registry *registry.Registry, integration core.Integration) []*pb.CapabilityDefinition {
	setupProvider, err := registry.GetSetupProvider(integration.Name())
	if err != nil {
		out := serializeLegacyCapabilities(integration)
		for _, capability := range registry.AllCapabilities(integration.Name()) {
			if capability.Type == "" && capability.Description != "" {
				out = append(out, &pb.CapabilityDefinition{
					Name: capability.Name, Label: capability.Label, Description: capability.Description,
				})
			}
		}
		return out
	}

	out := []*pb.CapabilityDefinition{}
	for _, group := range setupProvider.CapabilityGroups() {
		for _, capability := range group.Capabilities {
			capabilityDef := &pb.CapabilityDefinition{
				Type:           actions.CapabilityTypeToProto(string(capability.Type)),
				Name:           capability.Name,
				Label:          capability.Label,
				Description:    capability.Description,
				Configuration:  []*configpb.Field{},
				OutputChannels: []*actionpb.OutputChannel{},
			}

			capabilityDef.ExampleOutput = toStruct(capability.ExampleOutput)
			capabilityDef.ExampleData = toStruct(capability.ExampleData)

			for _, field := range capabilityConfigurationFields(capability) {
				capabilityDef.Configuration = append(capabilityDef.Configuration, actions.ConfigurationFieldToProto(field))
			}

			for _, channel := range capability.OutputChannels {
				capabilityDef.OutputChannels = append(capabilityDef.OutputChannels, &actionpb.OutputChannel{
					Name:        channel.Name,
					Label:       channel.Label,
					Description: channel.Description,
				})
			}

			out = append(out, capabilityDef)
		}
	}

	return out
}

func capabilityConfigurationFields(capability core.Capability) []configuration.Field {
	if capability.Type == core.IntegrationCapabilityTypeTrigger {
		return actions.AppendGlobalTriggerFields(capability.Name, capability.Configuration)
	}

	return capability.Configuration
}

func serializeLegacyCapabilities(integration core.Integration) []*pb.CapabilityDefinition {
	capabilities := []*pb.CapabilityDefinition{}

	for _, action := range integration.Actions() {
		configFields := action.Configuration()
		configuration := make([]*configpb.Field, len(configFields))
		for j, field := range configFields {
			configuration[j] = actions.ConfigurationFieldToProto(field)
		}

		outputChannels := []*actionpb.OutputChannel{}
		for _, channel := range action.OutputChannels(nil) {
			outputChannels = append(outputChannels, &actionpb.OutputChannel{
				Name:        channel.Name,
				Label:       channel.Label,
				Description: channel.Description,
			})
		}
		capabilities = append(capabilities, &pb.CapabilityDefinition{
			Type:           actions.CapabilityTypeToProto(string(core.IntegrationCapabilityTypeAction)),
			Name:           action.Name(),
			Label:          action.Label(),
			Description:    action.Description(),
			Configuration:  configuration,
			OutputChannels: outputChannels,
			ExampleOutput:  toStruct(action.ExampleOutput()),
		})
	}

	for _, trigger := range integration.Triggers() {
		configFields := actions.AppendGlobalTriggerFields(trigger.Name(), trigger.Configuration())
		configuration := make([]*configpb.Field, len(configFields))
		for j, field := range configFields {
			configuration[j] = actions.ConfigurationFieldToProto(field)
		}
		capabilities = append(capabilities, &pb.CapabilityDefinition{
			Type:           actions.CapabilityTypeToProto(string(core.IntegrationCapabilityTypeTrigger)),
			Name:           trigger.Name(),
			Label:          trigger.Label(),
			Description:    trigger.Description(),
			Configuration:  configuration,
			OutputChannels: []*actionpb.OutputChannel{},
			ExampleData:    toStruct(trigger.ExampleData()),
		})
	}

	return capabilities
}

func toStruct(value map[string]any) *structpb.Struct {
	if value == nil {
		return nil
	}

	out, _ := structpb.NewStruct(value)
	return out
}

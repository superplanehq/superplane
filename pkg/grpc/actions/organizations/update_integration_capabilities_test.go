package organizations

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/datadog"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
)

type datadogCredentialEditIntegration struct {
	datadog.Datadog
	check func(core.SyncContext) error
}

func (d datadogCredentialEditIntegration) Sync(ctx core.SyncContext) error { return d.check(ctx) }

func TestDatadogLegacyCredentialsRemainEditableAfterCapabilityUpdate(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	const connectionName = "datadog-before-rename"
	connection := models.NewIntegration(uuid.New(), r.Organization.ID, "datadog", connectionName, map[string]any{"site": "datadoghq.com"})
	connection.State = models.IntegrationStateReady
	require.NoError(t, database.DB(ctx).Create(connection).Error)
	org, id := r.Organization.ID.String(), connection.ID.String()
	before, err := serializeIntegration(r.Registry, connection, nil)
	require.NoError(t, err)
	require.Contains(t, capabilityStatesByName(before), "datadog.searchLogs")
	require.Equal(t, pb.Integration_CapabilityState_STATE_DISABLED, capabilityStatesByName(before)["datadog.searchLogs"])
	updated, err := UpdateIntegrationCapabilities(ctx, r.Registry, org, id, []*pb.Integration_CapabilityState{
		{Name: "datadog.searchLogs", State: pb.Integration_CapabilityState_STATE_ENABLED},
	})
	require.NoError(t, err)
	require.True(t, updated.Integration.Status.LegacySetup)
	states := capabilityStatesByName(updated.Integration)
	for _, name := range []string{"datadog.searchLogs", "datadog.createEvent", "datadog.onErrorTrackingAlert"} {
		require.Equal(t, pb.Integration_CapabilityState_STATE_ENABLED, states[name])
	}
	_, err = UpdateIntegrationCapabilities(ctx, r.Registry, org, id, []*pb.Integration_CapabilityState{
		{Name: "datadog.unknown", State: pb.Integration_CapabilityState_STATE_ENABLED},
	})
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	const newKey = "replacement-app-key"
	r.Registry.Integrations["datadog"] = &datadogCredentialEditIntegration{check: func(ctx core.SyncContext) error {
		key, err := ctx.Integration.GetConfig("appKey")
		require.NoError(t, err)
		require.Equal(t, newKey, string(key))
		return nil
	}}
	edited, err := UpdateIntegration(ctx, r.Registry, nil, "", "", org, id, map[string]any{"appKey": newKey}, "datadog-renamed")
	require.NoError(t, err)
	require.Equal(t, "datadog-renamed", edited.Integration.Metadata.Name)
	require.True(t, edited.Integration.Status.LegacySetup)
	require.Equal(t, states, capabilityStatesByName(edited.Integration))
	require.NotEqual(t, newKey, edited.Integration.Spec.Configuration.AsMap()["appKey"])
	stored, err := models.FindIntegration(r.Organization.ID, connection.ID)
	require.NoError(t, err)
	require.True(t, stored.HasCapabilityEnabled("datadog.createEvent"))
	require.True(t, stored.HasCapabilityEnabled("datadog.onErrorTrackingAlert"))
	require.True(t, r.Registry.CapabilityEnabled(stored, "datadog.searchLogs"))
}

func capabilityStatesByName(integration *pb.Integration) map[string]pb.Integration_CapabilityState_State {
	states := map[string]pb.Integration_CapabilityState_State{}
	for _, capability := range integration.Status.Capabilities {
		states[capability.Name] = capability.State
	}
	return states
}

func Test__UpdateIntegrationCapabilities(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureNewIntegrationSetupFlow))

	//
	// Register dummy integration and setup provider
	//
	r.Registry.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{})
	r.Registry.SetupProviders["dummy"] = impl.NewDummyIntegrationSetupProvider(impl.DummyIntegrationSetupProviderOptions{
		CapabilityGroups: []core.CapabilityGroup{{Capabilities: []core.Capability{{Name: "feat"}}}},
		FirstStep: func(_ core.SetupStepContext) core.SetupStep {
			return core.SetupStep{Type: core.SetupStepTypeInputs, Name: "step_one"}
		},
		OnStepSubmit: func(ctx core.SetupStepContext) (*core.SetupStep, error) {
			switch ctx.Step.Name {
			case "step_one":
				return &core.SetupStep{Type: core.SetupStepTypeInputs, Name: "step_two"}, nil

			case "step_two":
				return nil, nil

			default:
				return nil, nil
			}
		},
	})

	t.Run("invalid organization ID -> invalid argument", func(t *testing.T) {
		_, err := UpdateIntegrationCapabilities(ctx, r.Registry, "not-a-uuid", uuid.NewString(), []*pb.Integration_CapabilityState{
			{Name: "feat", State: pb.Integration_CapabilityState_STATE_ENABLED},
		})
		require.Error(t, err)
		code, msg, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
		assert.Contains(t, msg, "invalid organization id")
	})

	t.Run("invalid integration ID -> invalid argument", func(t *testing.T) {
		_, err := UpdateIntegrationCapabilities(ctx, r.Registry, r.Organization.ID.String(), "bad-id", []*pb.Integration_CapabilityState{
			{Name: "feat", State: pb.Integration_CapabilityState_STATE_ENABLED},
		})
		require.Error(t, err)
		code, msg, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
		assert.Contains(t, msg, "invalid integration ID")
	})

	t.Run("integration not found -> record not found", func(t *testing.T) {
		_, err := UpdateIntegrationCapabilities(ctx, r.Registry, r.Organization.ID.String(), uuid.NewString(), []*pb.Integration_CapabilityState{
			{Name: "feat", State: pb.Integration_CapabilityState_STATE_ENABLED},
		})
		require.Error(t, err)
		code, msg, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok)
		assert.Equal(t, codes.NotFound, code)
		assert.Contains(t, msg, "integration not found")
	})

	t.Run("no capability changes -> invalid argument", func(t *testing.T) {
		resp, err := CreateIntegration(
			ctx,
			r.Registry,
			nil,
			"http://localhost",
			"http://localhost",
			r.Organization.ID.String(),
			"dummy",
			support.RandomName("installation"),
			nil,
		)
		require.NoError(t, err)
		require.NotNil(t, resp.Integration)

		//
		// Capability must have been exposed by the integration setup provider.
		// Here, we mock that, by setting the capability state to unavailable directly.
		//
		stored, err := models.FindIntegration(r.Organization.ID, uuid.MustParse(resp.Integration.Metadata.Id))
		require.NoError(t, err)
		newStates := []models.CapabilityState{{Name: "feat", State: core.IntegrationCapabilityStateUnavailable}}
		stored.Capabilities = datatypes.NewJSONSlice(newStates)
		require.NoError(t, database.Conn().Save(stored).Error)

		pbState := CapabilityStateToProto(core.IntegrationCapabilityStateUnavailable)
		_, err = UpdateIntegrationCapabilities(
			ctx,
			r.Registry,
			r.Organization.ID.String(),
			resp.Integration.Metadata.Id,
			[]*pb.Integration_CapabilityState{
				{Name: "feat", State: pbState},
			},
		)
		require.Error(t, err)

		code, msg, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
		assert.Contains(t, msg, "no changes")
	})

	t.Run("enable unavailable capability -> success", func(t *testing.T) {
		resp, err := CreateIntegration(
			ctx,
			r.Registry,
			nil,
			"http://localhost",
			"http://localhost",
			r.Organization.ID.String(),
			"dummy",
			support.RandomName("installation"),
			nil,
		)
		require.NoError(t, err)
		require.NotNil(t, resp.Integration)

		//
		// Capability must have been exposed by the integration setup provider.
		// Here, we mock that, by setting the capability state to unavailable directly.
		//
		stored, err := models.FindIntegration(r.Organization.ID, uuid.MustParse(resp.Integration.Metadata.Id))
		require.NoError(t, err)
		newStates := []models.CapabilityState{{Name: "feat", State: core.IntegrationCapabilityStateUnavailable}}
		stored.Capabilities = datatypes.NewJSONSlice(newStates)
		require.NoError(t, database.Conn().Save(stored).Error)

		updateResponse, err := UpdateIntegrationCapabilities(
			ctx,
			r.Registry,
			r.Organization.ID.String(),
			resp.Integration.Metadata.Id,
			[]*pb.Integration_CapabilityState{
				{Name: "feat", State: pb.Integration_CapabilityState_STATE_ENABLED},
			},
		)
		require.NoError(t, err)
		require.NotNil(t, updateResponse.Integration)

		stored, err = models.FindIntegration(r.Organization.ID, uuid.MustParse(resp.Integration.Metadata.Id))
		require.NoError(t, err)
		require.Len(t, stored.Capabilities, 1)
		assert.Equal(t, core.IntegrationCapabilityStateEnabled, stored.Capabilities[0].State)
		assert.Equal(t, "feat", stored.Capabilities[0].Name)
	})
}

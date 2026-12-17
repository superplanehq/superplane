package organizations

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func Test__NextIntegrationSetupStep(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureNewIntegrationSetupFlow))

	r.Registry.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{})
	var pauseValidation func()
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
				if err := ctx.Secrets.Create(core.IntegrationSecretDefinition{Name: "api_token", Value: "test-token"}); err != nil {
					return nil, err
				}
				if value, err := ctx.Secrets.Get("api_token"); err != nil || value != "test-token" {
					return nil, fmt.Errorf("cannot read the staged token")
				}
				if pauseValidation != nil {
					pauseValidation()
				}
				return &core.SetupStep{Type: core.SetupStepTypeDone, Name: "finish"}, nil

			default:
				return nil, nil
			}
		},
	})

	baseURL := "http://localhost"

	t.Run("invalid organization ID -> invalid argument", func(t *testing.T) {
		_, err := NextIntegrationSetupStep(ctx, r.Registry, baseURL, baseURL, "not-a-uuid", uuid.NewString(), "revision", nil, nil)
		require.Error(t, err)
		code, _, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
	})

	t.Run("integration not found -> not found", func(t *testing.T) {
		_, err := NextIntegrationSetupStep(ctx, r.Registry, baseURL, baseURL, r.Organization.ID.String(), uuid.NewString(), "revision", nil, nil)
		require.Error(t, err)
		code, _, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok)
		assert.Equal(t, codes.NotFound, code)
	})

	t.Run("submit advances step and completes flow", func(t *testing.T) {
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

		orgID, id := r.Organization.ID.String(), resp.Integration.Metadata.Id
		afterOne, err := NextIntegrationSetupStep(ctx, r.Registry, baseURL, baseURL, orgID, id, resp.Integration.Status.SetupState.Revision, nil, nil)
		require.NoError(t, err)
		require.NotNil(t, afterOne.Integration)
		require.NotNil(t, afterOne.Integration.Status.SetupState)
		require.NotNil(t, afterOne.Integration.Status.SetupState.CurrentStep)
		assert.Equal(t, "step_two", afterOne.Integration.Status.SetupState.CurrentStep.Name)

		submittedRevision := afterOne.Integration.Status.SetupState.Revision
		afterTwo, err := NextIntegrationSetupStep(ctx, r.Registry, baseURL, baseURL, orgID, id, submittedRevision, nil, nil)
		require.NoError(t, err)
		require.Equal(t, pb.Integration_SetupStepDefinition_DONE, afterTwo.Integration.GetStatus().GetSetupState().GetCurrentStep().GetType())
		_, err = NextIntegrationSetupStep(ctx, r.Registry, baseURL, baseURL, orgID, id, submittedRevision, nil, nil)
		require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err), "retry must not confirm the Done step")
		_, err = NextIntegrationSetupStep(ctx, r.Registry, baseURL, baseURL, orgID, id, "", nil, nil)
		missingRevision := status.Convert(err)
		require.Equal(t, codes.FailedPrecondition, missingRevision.Code(), "a retry without a revision must not confirm the Done step")
		require.Contains(t, missingRevision.Message(), "Reload the app or upgrade your API client")
		require.Len(t, missingRevision.Details(), 1)
		require.IsType(t, &errdetails.ErrorInfo{}, missingRevision.Details()[0])
		require.Equal(t, "SETUP_STEP_REVISION_REQUIRED", missingRevision.Details()[0].(*errdetails.ErrorInfo).GetReason())
		_, err = NextIntegrationSetupStep(ctx, r.Registry, baseURL, baseURL, orgID, id, afterTwo.Integration.Status.SetupState.Revision, nil, nil)
		require.NoError(t, err)
		_, err = NextIntegrationSetupStep(ctx, r.Registry, baseURL, baseURL, orgID, id, afterTwo.Integration.Status.SetupState.Revision, nil, nil)
		require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err), "there is no step left to submit")
		stored, err := models.FindIntegration(r.Organization.ID, uuid.MustParse(id))
		require.NoError(t, err)
		assert.Nil(t, stored.SetupState)
		assert.Equal(t, models.IntegrationStateReady, stored.State)
		secrets, err := models.ListIntegrationSecrets(stored.ID)
		require.NoError(t, err)
		require.Len(t, secrets, 1)
		assert.Equal(t, "api_token", secrets[0].Name)
	})

	t.Run("Back does not wait for validation or persist the stale submission", func(t *testing.T) {
		orgID := r.Organization.ID.String()
		resp, err := CreateIntegration(ctx, r.Registry, nil, baseURL, baseURL, orgID, "dummy", support.RandomName("installation"), nil)
		require.NoError(t, err)
		id := resp.Integration.Metadata.Id
		firstRevision := resp.Integration.Status.SetupState.Revision
		advanced, err := NextIntegrationSetupStep(ctx, r.Registry, baseURL, baseURL, orgID, id, firstRevision, nil, nil)
		require.NoError(t, err)

		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		validating := make(chan struct{})
		finishValidation := make(chan struct{})
		pauseValidation = func() {
			close(validating)
			select {
			case <-finishValidation:
			case <-ctx.Done():
			}
		}

		submitted := make(chan struct{})
		var submitErr error
		go func() {
			defer close(submitted)
			_, submitErr = NextIntegrationSetupStep(ctx, r.Registry, baseURL, baseURL, orgID, id, advanced.Integration.Status.SetupState.Revision, nil, nil)
		}()
		defer func() {
			cancel()
			<-submitted
			pauseValidation = nil
		}()
		select {
		case <-validating:
		case <-ctx.Done():
			t.Fatal("provider validation did not start")
		}
		back, err := PreviousIntegrationSetupStep(ctx, r.Registry, orgID, id)
		require.NoError(t, err, "Back must finish while validation is paused")
		assert.NotEqual(t, firstRevision, back.Integration.Status.SetupState.Revision)
		close(finishValidation)
		<-submitted
		require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(submitErr))

		stored, err := models.FindIntegration(r.Organization.ID, uuid.MustParse(id))
		require.NoError(t, err)
		require.NotNil(t, stored.SetupState)
		assert.Equal(t, "step_one", stored.SetupState.Data().CurrentStep.Name)
		secrets, err := models.ListIntegrationSecrets(stored.ID)
		require.NoError(t, err)
		assert.Empty(t, secrets)
	})

	t.Run("capability selection with invalid capability -> invalid argument", func(t *testing.T) {
		r4 := support.Setup(t)
		ctx4 := authentication.SetUserIdInMetadata(context.Background(), r4.User.String())
		onStepSubmitCalled := false

		require.NoError(t, models.EnableExperimentalFeature(r4.Organization.ID, features.FeatureNewIntegrationSetupFlow))
		r4.Registry.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{})
		r4.Registry.SetupProviders["dummy"] = impl.NewDummyIntegrationSetupProvider(impl.DummyIntegrationSetupProviderOptions{
			CapabilityGroups: []core.CapabilityGroup{{Capabilities: []core.Capability{{Name: "feat"}}}},
			FirstStep: func(ctx core.SetupStepContext) core.SetupStep {
				return core.SetupStep{Type: core.SetupStepTypeCapabilitySelection, Name: "select_capabilities", Capabilities: []string{"feat"}}
			},
			OnStepSubmit: func(ctx core.SetupStepContext) (*core.SetupStep, error) {
				onStepSubmitCalled = true
				return nil, nil
			},
		})

		resp, err := CreateIntegration(
			ctx4,
			r4.Registry,
			nil,
			"http://localhost",
			"http://localhost",
			r4.Organization.ID.String(),
			"dummy",
			support.RandomName("installation"),
			nil,
		)

		require.NoError(t, err)
		require.NotNil(t, resp.Integration)
		require.NotNil(t, resp.Integration.Status.SetupState)
		require.NotNil(t, resp.Integration.Status.SetupState.CurrentStep)
		assert.Equal(t, "select_capabilities", resp.Integration.Status.SetupState.CurrentStep.Name)
		assert.Equal(t, pb.Integration_SetupStepDefinition_CAPABILITY_SELECTION, resp.Integration.Status.SetupState.CurrentStep.Type)

		_, err = NextIntegrationSetupStep(ctx4, r4.Registry, baseURL, baseURL, r4.Organization.ID.String(), resp.Integration.Metadata.Id, resp.Integration.Status.SetupState.Revision, nil, []string{"invalid-capability"})
		require.Error(t, err)
		code, msg, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
		assert.Equal(t, "invalid capability: invalid-capability", msg)
		assert.False(t, onStepSubmitCalled)
	})

	t.Run("done step clears setup and marks ready", func(t *testing.T) {
		r3 := support.Setup(t)
		ctx3 := authentication.SetUserIdInMetadata(context.Background(), r3.User.String())

		require.NoError(t, models.EnableExperimentalFeature(r3.Organization.ID, features.FeatureNewIntegrationSetupFlow))
		r3.Registry.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{})
		r3.Registry.SetupProviders["dummy"] = impl.NewDummyIntegrationSetupProvider(impl.DummyIntegrationSetupProviderOptions{
			FirstStep: func(ctx core.SetupStepContext) core.SetupStep {
				return core.SetupStep{Type: core.SetupStepTypeDone, Name: "finish"}
			},
		})

		resp, err := CreateIntegration(
			ctx3,
			r3.Registry,
			nil,
			"http://localhost",
			"http://localhost",
			r3.Organization.ID.String(),
			"dummy",
			support.RandomName("installation"),
			nil,
		)

		require.NoError(t, err)
		require.NotNil(t, resp.Integration)

		nextResponse, err := NextIntegrationSetupStep(ctx3, r3.Registry, baseURL, baseURL, r3.Organization.ID.String(), resp.Integration.Metadata.Id, resp.Integration.Status.SetupState.Revision, nil, nil)
		require.NoError(t, err)
		require.NotNil(t, nextResponse.Integration)

		stored, err := models.FindIntegration(r3.Organization.ID, uuid.MustParse(resp.Integration.Metadata.Id))
		require.NoError(t, err)
		assert.Nil(t, stored.SetupState)
		assert.Equal(t, models.IntegrationStateReady, stored.State)
	})
}

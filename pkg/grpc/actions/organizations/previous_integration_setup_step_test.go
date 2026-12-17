package organizations

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm/clause"
)

func Test__PreviousIntegrationSetupStep(t *testing.T) {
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
		OnStepRevert: func(step core.SetupStepContext) error {
			db := database.DB(ctx).Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"})
			_, err := models.FindIntegrationInTransaction(db, r.Organization.ID, step.IntegrationID)
			var lockErr *pgconn.PgError
			if assert.ErrorAs(t, err, &lockErr) {
				assert.Equal(t, "55P03", lockErr.Code)
			}
			return step.Secrets.Delete("api_token")
		},
	})

	baseURL := "http://localhost"

	t.Run("no previous steps -> invalid argument", func(t *testing.T) {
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

		_, err = PreviousIntegrationSetupStep(ctx, r.Registry, r.Organization.ID.String(), resp.Integration.Metadata.Id)
		require.Error(t, err)

		code, msg, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
		assert.Contains(t, msg, "no previous steps")
	})

	t.Run("after advancing once -> previous restores first step", func(t *testing.T) {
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

		_, err = NextIntegrationSetupStep(ctx, r.Registry, baseURL, baseURL, r.Organization.ID.String(), resp.Integration.Metadata.Id, resp.Integration.Status.SetupState.Revision, nil, nil)
		require.NoError(t, err)
		seedIntegrationSecret(t, r, uuid.MustParse(resp.Integration.Metadata.Id), "api_token", "secret-value")

		back, err := PreviousIntegrationSetupStep(ctx, r.Registry, r.Organization.ID.String(), resp.Integration.Metadata.Id)
		require.NoError(t, err)
		require.NotNil(t, back.Integration)
		require.NotNil(t, back.Integration.Status.SetupState)
		require.NotNil(t, back.Integration.Status.SetupState.CurrentStep)
		assert.Equal(t, "step_one", back.Integration.Status.SetupState.CurrentStep.Name)

		stored, err := models.FindIntegration(r.Organization.ID, uuid.MustParse(resp.Integration.Metadata.Id))
		require.NoError(t, err)
		require.NotNil(t, stored.SetupState)
		assert.Equal(t, "step_one", stored.SetupState.Data().CurrentStep.Name)
		assert.Empty(t, stored.SetupState.Data().PreviousSteps)
	})
}

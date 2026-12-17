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

func Test__UpdateIntegrationSecret(t *testing.T) {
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
		_, err := UpdateIntegrationSecret(ctx, r.Registry, "not-a-uuid", uuid.NewString(), "token", "x")
		require.Error(t, err)
		code, _, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
	})

	t.Run("secret not found -> not found", func(t *testing.T) {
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

		_, err = UpdateIntegrationSecret(ctx, r.Registry, r.Organization.ID.String(), resp.Integration.Metadata.Id, "missing_secret", "v")
		require.Error(t, err)
		code, _, ok := grpcerrors.HandlerStatus(err)
		require.True(t, ok)
		assert.Equal(t, codes.NotFound, code)
	})

	t.Run("locks the integration before rotating the secret", func(t *testing.T) {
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

		integrationID := uuid.MustParse(resp.Integration.Metadata.Id)
		seedIntegrationSecret(t, r, integrationID, "api_token", "secret-value")
		providerCalled := false
		r.Registry.SetupProviders["dummy"] = impl.NewDummyIntegrationSetupProvider(impl.DummyIntegrationSetupProviderOptions{
			OnSecretUpdate: func(update core.SecretUpdateContext) (*core.SetupStep, error) {
				providerCalled = true
				// A concurrent workspace bind cannot lock the integration once rotation starts.
				db := database.DB(ctx).Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"})
				_, err := models.FindIntegrationInTransaction(db, r.Organization.ID, integrationID)
				var lockErr *pgconn.PgError
				if assert.ErrorAs(t, err, &lockErr) {
					assert.Equal(t, "55P03", lockErr.Code)
				}
				return nil, update.Secrets.Update(update.SecretName, update.Value)
			},
		})

		updated, err := UpdateIntegrationSecret(ctx, r.Registry, r.Organization.ID.String(), resp.Integration.Metadata.Id, "api_token", "new-secret")
		require.NoError(t, err)
		require.NotNil(t, updated.Integration)
		require.True(t, providerCalled)
	})
}

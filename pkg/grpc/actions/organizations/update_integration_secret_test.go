package organizations

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	"github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/impl"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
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

	t.Run("validates without the integration lock and refuses to overwrite a concurrent rotation", func(t *testing.T) {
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
		rotateDuringValidation := false
		r.Registry.SetupProviders["dummy"] = impl.NewDummyIntegrationSetupProvider(impl.DummyIntegrationSetupProviderOptions{
			OnSecretUpdate: func(update core.SecretUpdateContext) (*core.SetupStep, error) {
				// Workspace binding can lock the integration while validation is in flight.
				db := database.DB(ctx).Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"})
				integration, err := models.FindIntegrationInTransaction(db, r.Organization.ID, integrationID)
				if err != nil {
					return nil, err
				}
				if rotateDuringValidation {
					secrets := contexts.NewIntegrationSecretStorage(database.DB(ctx), r.Encryptor, integration)
					if err := secrets.Update(update.SecretName, "concurrent-secret"); err != nil {
						return nil, err
					}
				}
				return nil, update.Secrets.Update(update.SecretName, update.Value)
			},
		})

		updated, err := UpdateIntegrationSecret(ctx, r.Registry, r.Organization.ID.String(), resp.Integration.Metadata.Id, "api_token", "new-secret")
		require.NoError(t, err)
		require.NotNil(t, updated.Integration)
		integration, err := models.FindIntegrationInTransaction(database.DB(ctx), r.Organization.ID, integrationID)
		require.NoError(t, err)
		secret, err := contexts.NewIntegrationSecretStorage(database.DB(ctx), r.Encryptor, integration).Get("api_token")
		require.NoError(t, err)
		require.Equal(t, "new-secret", secret)

		rotateDuringValidation = true
		_, err = UpdateIntegrationSecret(ctx, r.Registry, r.Organization.ID.String(), resp.Integration.Metadata.Id, "api_token", "stale-secret")
		require.Equal(t, codes.Aborted, grpcerrors.Code(err))
		secret, err = contexts.NewIntegrationSecretStorage(database.DB(ctx), r.Encryptor, integration).Get("api_token")
		require.NoError(t, err)
		require.Equal(t, "concurrent-secret", secret)
	})
}

func TestUpdateIntegrationSecretUsesCurrentOutboundPolicy(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	db := database.DB(ctx)
	integration := models.NewIntegration(uuid.New(), r.Organization.ID, "dummy", "Rotation policy", nil)
	require.NoError(t, db.Create(integration).Error)
	seedIntegrationSecret(t, r, integration.ID, "api_token", "original")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	policy := registry.HTTPPolicy{}
	reg, err := registry.NewRegistry(r.Encryptor, registry.HTTPOptions{
		PolicyResolver:              func() (registry.HTTPPolicy, error) { return policy, nil },
		PolicyResolverInTransaction: func(*gorm.DB) (registry.HTTPPolicy, error) { return policy, nil },
		PolicyCacheTTL:              time.Hour,
	})
	require.NoError(t, err)
	reg.Integrations["dummy"] = impl.NewDummyIntegration(impl.DummyIntegrationOptions{})
	reg.SetupProviders["dummy"] = impl.NewDummyIntegrationSetupProvider(impl.DummyIntegrationSetupProviderOptions{
		OnSecretUpdate: func(update core.SecretUpdateContext) (*core.SetupStep, error) {
			response, err := update.HTTP.Do(req.Clone(ctx))
			if err != nil {
				return nil, err
			}
			_ = response.Body.Close()
			return nil, update.Secrets.Update(update.SecretName, update.Value)
		},
	})

	_, err = UpdateIntegrationSecret(ctx, reg, r.Organization.ID.String(), integration.ID.String(), "api_token", "validated")
	require.NoError(t, err)
	policy = registry.HTTPPolicy{BlockedHosts: []string{req.URL.Hostname()}}
	_, err = UpdateIntegrationSecret(ctx, reg, r.Organization.ID.String(), integration.ID.String(), "api_token", "blocked")
	require.ErrorContains(t, errors.Unwrap(err), "is not allowed")
	value, err := contexts.NewIntegrationSecretStorage(db, r.Encryptor, integration).Get("api_token")
	require.NoError(t, err)
	require.Equal(t, "validated", value)
}

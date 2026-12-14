package organizations

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
)

func Test__ListOrganizationRunnerFleets(t *testing.T) {
	t.Setenv(billingmodels.BillingEnabledEnv, "yes")
	r := support.Setup(t)
	db := database.DB(t.Context())

	t.Run("invalid organization id", func(t *testing.T) {
		_, err := ListOrganizationRunnerFleets(context.Background(), "not-a-uuid")
		assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	})

	t.Run("requires feature enablement for organization selection", func(t *testing.T) {
		installationFleet := newOrganizationListTestFleet("aws-large-amd64", models.RunnerFleetScopeInstallation, nil)
		require.NoError(t, installationFleet.Create(db))

		organizationFleet := newOrganizationListTestFleet(
			"private-large-amd64",
			models.RunnerFleetScopeOrganization,
			&r.Organization.ID,
		)
		require.NoError(t, organizationFleet.Create(db))

		otherOrganization, err := models.CreateOrganization("Other Fleet Organization", "")
		require.NoError(t, err)
		foreignFleet := newOrganizationListTestFleet(
			"foreign-large-amd64",
			models.RunnerFleetScopeOrganization,
			&otherOrganization.ID,
		)
		require.NoError(t, foreignFleet.Create(db))

		disabledFleet := newOrganizationListTestFleet(
			"disabled-large-amd64",
			models.RunnerFleetScopeOrganization,
			&r.Organization.ID,
		)
		disabledFleet.Enabled = false
		require.NoError(t, disabledFleet.Create(db))

		response, err := ListOrganizationRunnerFleets(t.Context(), r.Organization.ID.String())
		require.NoError(t, err)
		require.Len(t, response.Fleets, 1)
		assert.Equal(t, installationFleet.Slug, response.Fleets[0].Id)
		orgID := r.Organization.ID.String()
		ctx := context.WithValue(t.Context(), authorization.DomainIdContextKey, orgID)
		request := &pb.ListManagedRunnerFleetsRequest{Id: orgID}
		service := NewRunnerService(nil)
		managed, err := service.ListManagedRunnerFleets(ctx, request)
		require.NoError(t, err)
		require.Equal(t, new(false), managed.RunnerAccessEnabled)
		require.Len(t, managed.Fleets, 2, "access loss must not hide managed fleets")

		t.Setenv(billingmodels.BillingEnabledEnv, "no")
		response, err = ListOrganizationRunnerFleets(t.Context(), r.Organization.ID.String())
		require.NoError(t, err)
		require.Len(t, response.Fleets, 2)

		t.Setenv(billingmodels.BillingEnabledEnv, "yes")
		plan := &billingmodels.BillingPlan{
			Key: "runner_" + uuid.NewString()[:8], Name: "Runner access",
			Category: "paid", Visibility: "private", CreditFrequency: "none", CreditExpiration: "never",
			Features: []string{"organization_runners"},
		}
		require.NoError(t, billingmodels.SaveBillingPlan(db, plan))
		_, err = billingmodels.SetAdminOrganizationPlan(db, r.Organization.ID, plan.Key, nil)
		require.NoError(t, err)
		response, err = ListOrganizationRunnerFleets(t.Context(), r.Organization.ID.String())
		require.NoError(t, err)
		require.Len(t, response.Fleets, 2)
		assert.Equal(t, installationFleet.Slug, response.Fleets[0].Id)
		assert.Equal(t, models.RunnerFleetScopeInstallation, response.Fleets[0].Scope)
		assert.Equal(t, int32(8000), response.Fleets[0].Spec.CpuMillicores)
		assert.Equal(t, organizationFleet.Slug, response.Fleets[1].Id)
		assert.Equal(t, models.RunnerFleetScopeOrganization, response.Fleets[1].Scope)
		managed, err = service.ListManagedRunnerFleets(ctx, request)
		require.NoError(t, err)
		require.Equal(t, new(true), managed.RunnerAccessEnabled)
	})
}

func newOrganizationListTestFleet(slug, scope string, scopeID *uuid.UUID) *models.RunnerFleet {
	return &models.RunnerFleet{
		ID:        uuid.New(),
		Slug:      slug,
		ScopeType: scope,
		ScopeID:   scopeID,
		Enabled:   true,
		Spec: datatypes.NewJSONType(models.RunnerFleetSpec{
			OperatingSystem: "linux",
			Architecture:    "amd64",
			CPUMillicores:   8000,
			MemoryMB:        32768,
			DiskGB:          30,
			Capabilities:    []string{"docker"},
		}),
		RunnerVersion: "v0.0.1",
	}
}

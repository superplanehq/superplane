package runners_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/fleets/adminclient"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/test/support"
)

// Exercise Fleet Manager's transport against the real gateway and authorization.
func TestOrganizationFleetManagerClientLifecycle(t *testing.T) {
	s := newLifecycleSteps(t)
	client, err := adminclient.NewOrganization(t.Context(), s.api.URL, s.token, s.resource.Organization.Slug, s.api.Client())
	require.NoError(t, err)
	require.Equal(t, s.resource.Organization.ID.String(), client.OrganizationID())
	byID, err := adminclient.NewOrganization(t.Context(), s.api.URL, s.token, s.resource.Organization.ID.String(), s.api.Client())
	require.NoError(t, err)
	require.Equal(t, client.OrganizationID(), byID.OrganizationID())
	spec := adminclient.FleetSpec{OperatingSystem: "linux", Architecture: "amd64", CPUMillicores: 1000, MemoryMB: 1024, DiskGB: 10}
	for _, slug := range []string{"builds", "deployments"} {
		fleet, err := client.CreateFleet(t.Context(), adminclient.CreateFleetRequest{FleetID: slug, RunnerVersion: "dev", Spec: spec})
		require.NoError(t, err)
		require.Equal(t, slug, fleet.ID)
	}
	fleets, err := client.ListFleets(t.Context())
	require.NoError(t, err)
	require.Len(t, fleets, 2)
	_, err = client.UpdateFleet(t.Context(), "builds", adminclient.UpdateFleetRequest{RunnerVersion: "dev", Spec: spec})
	require.NoError(t, err)
	fleet, err := client.DescribeFleet(t.Context(), "builds")
	require.NoError(t, err)
	require.True(t, fleet.Enabled)
	created, err := client.CreateRunner(t.Context(), "builds", adminclient.CreateRunnerRequest{Ephemeral: true, IdempotencyKey: "managed-runner", FleetManagerID: "manager", Provider: "docker"})
	require.NoError(t, err)
	require.NotEmpty(t, created.RegistrationToken)
	require.NotEmpty(t, created.RunnerAPIURL)
	require.Equal(t, "builds", created.Runner.FleetID)
	require.Equal(t, "manager", created.Runner.Tags["fleet_manager_id"])
	capacity, err := client.GetFleetCapacity(t.Context(), "builds", "", 0)
	require.NoError(t, err)
	require.Equal(t, int64(1), capacity.PendingRunners)
	page, err := client.ListRunnersPage(t.Context(), "builds", adminclient.ListRunnersRequest{States: []string{adminclient.RunnerStatePending}, Limit: 10})
	require.NoError(t, err)
	require.Len(t, page.Runners, 1)
	empty, err := client.ListRunners(t.Context(), "deployments", nil, 10)
	require.NoError(t, err)
	require.Empty(t, empty)
	runner, err := client.DescribeRunner(t.Context(), "builds", created.Runner.ID)
	require.NoError(t, err)
	require.Equal(t, created.Runner.ID, runner.ID)
	_, err = client.DescribeRunner(t.Context(), "deployments", created.Runner.ID)
	require.True(t, adminclient.IsStatus(err, http.StatusNotFound), "%v", err)
	otherOrganization, err := models.CreateOrganization("Other Fleet Manager organization", "")
	require.NoError(t, err)
	for _, ref := range []string{otherOrganization.ID.String(), otherOrganization.Slug, "missing-organization"} {
		foreign, err := adminclient.NewOrganization(t.Context(), s.api.URL, s.token, ref, s.api.Client())
		require.Nil(t, foreign)
		require.ErrorContains(t, err, "does not match")
	}
	require.NoError(t, support.SetRunnerAccess(database.DB(t.Context()), s.resource.Organization.ID, false))
	_, err = client.CreateRunner(t.Context(), "builds", adminclient.CreateRunnerRequest{Ephemeral: true})
	require.True(t, adminclient.IsStatus(err, http.StatusBadRequest), "%v", err)
	runner, err = client.DeleteRunner(t.Context(), "builds", created.Runner.ID, []string{adminclient.RunnerStatePending})
	require.NoError(t, err)
	require.Equal(t, adminclient.RunnerStateTerminated, runner.State)
	runner, err = client.MarkRunnerProviderDeleted(t.Context(), "builds", created.Runner.ID, adminclient.ProviderDeletionRequest{FleetManagerID: "manager", Provider: "docker"})
	require.NoError(t, err)
	require.NotNil(t, runner.ProviderDeletedAt)
}

package runners

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	billingmodels "github.com/superplanehq/superplane/ee/billing/models"
	"github.com/superplanehq/superplane/pkg/billing"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	runneractions "github.com/superplanehq/superplane/pkg/grpc/actions/runners"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/admin/runners"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
)

func TestCreateRunnerForPendingTaskRollsBackAndCanRetryAfterScheduling(t *testing.T) {
	resource := support.Setup(t)
	t.Setenv(billingmodels.BillingEnabledEnv, "true")
	db := database.DB(t.Context())
	plan := &billingmodels.BillingPlan{
		Key: "runner_" + uuid.NewString()[:8], Name: "Runner capacity", Category: "paid",
		Visibility: "private", CreditFrequency: "none", CreditExpiration: "never", ParallelTaskLimit: new(1),
	}
	require.NoError(t, billingmodels.SaveBillingPlan(db, plan))
	_, err := billingmodels.SetAdminOrganizationPlan(db, resource.Organization.ID, plan.Key, nil)
	require.NoError(t, err)
	fleet := createTestFleet(t, models.RunnerFleetScopeInstallation, nil)
	otherFleet := createTestFleetWithSlug(t, "other-capacity-fleet")
	firstTask := createTestTask(t, resource.Organization.ID, fleet.ID, []byte("encrypted"))
	secondTask := createTestTask(t, resource.Organization.ID, otherFleet.ID, []byte("encrypted"))
	require.NoError(t, db.Model(secondTask).Update("state", models.RunnerTaskStatePending).Error)
	service := newTestRunnerService()
	firstRequest := &pb.CreateRunnerRequest{
		FleetId: fleet.Slug, TaskId: stringPointer(firstTask.ID.String()),
		IdempotencyKey: "first-slot", Ephemeral: true,
	}
	first, err := service.CreateRunner(t.Context(), firstRequest)
	require.NoError(t, err)
	secondRequest := &pb.CreateRunnerRequest{
		FleetId: otherFleet.Slug, TaskId: stringPointer(secondTask.ID.String()),
		IdempotencyKey: "denied-slot", Ephemeral: true,
	}
	_, err = service.CreateRunner(t.Context(), secondRequest)
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))

	var runners, registrations int64
	require.NoError(t, db.Model(&models.Runner{}).Count(&runners).Error)
	require.NoError(t, db.Model(&models.RunnerRegistration{}).Count(&registrations).Error)
	assert.Equal(t, int64(1), runners)
	assert.Equal(t, int64(1), registrations)
	queued, err := models.FindRunnerTask(db, secondTask.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerTaskStatePending, queued.State)
	assert.Nil(t, queued.RunnerID)

	// Retries reuse an existing slot, and generic provisioning uses no slot.
	retried, err := service.CreateRunner(t.Context(), firstRequest)
	require.NoError(t, err)
	assert.Equal(t, first.Runner.Id, retried.Runner.Id)
	_, err = service.CreateRunner(t.Context(), &pb.CreateRunnerRequest{FleetId: fleet.Slug, Ephemeral: true})
	require.NoError(t, err)

	runner, err := models.FindRunner(db, uuid.MustParse(first.Runner.Id))
	require.NoError(t, err)
	require.NoError(t, runner.Terminate(db, models.RunnerTerminationProvisioningFailed))
	// Returning a reservation to queued retains its slot. Cancel it before scheduling another task.
	storedFirst, err := models.FindRunnerTask(db, firstTask.ID)
	require.NoError(t, err)
	require.NoError(t, storedFirst.RequestCancel(db, time.Now()))
	_, err = models.ScheduleOrganizationRunnerTasks(db, resource.Organization.ID, 100)
	require.NoError(t, err)
	admitted, err := service.CreateRunner(t.Context(), secondRequest)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerStatePending, admitted.Runner.State)
}

func TestFleetCapacityCountsOnlyTasksWithOrganizationSlots(t *testing.T) {
	resource := support.Setup(t)
	db := database.DB(t.Context())
	fleet := createTestFleet(t, models.RunnerFleetScopeInstallation, nil)
	for range 3 {
		task := createTestTask(t, resource.Organization.ID, fleet.ID, []byte("encrypted"))
		require.NoError(t, db.Model(task).Update("state", models.RunnerTaskStatePending).Error)
	}
	ready := createTestTask(t, resource.Organization.ID, fleet.ID, []byte("encrypted"))
	capacity, err := newTestRunnerService().manager.GetFleetCapacity(t.Context(), fleet, runneractions.CapacityOptions{})
	require.NoError(t, err)
	assert.Equal(t, int64(1), capacity.RunnableTasks)
	require.NoError(t, ready.RequestCancel(db, time.Now()))
	capacity, err = newTestRunnerService().manager.GetFleetCapacity(t.Context(), fleet, runneractions.CapacityOptions{})
	require.NoError(t, err)
	assert.Zero(t, capacity.RunnableTasks)
}

func TestCreateRunnerForPaidTaskWithoutCreditFailsTask(t *testing.T) {
	t.Setenv(billingmodels.BillingEnabledEnv, "true")
	resource := support.Setup(t)
	db := database.DB(t.Context())
	support.AssignOpenSystemTrial(t, resource.Organization.ID)
	require.NoError(t, db.Model(&billingmodels.OrganizationLLMCreditGrant{}).
		Where("organization_id = ?", resource.Organization.ID).
		Update("expires_at", time.Now().Add(-time.Minute)).Error)
	fleet := createTestFleetWithSlug(t, models.RunnerFleetE1LargeAMD64)
	task := createTestTask(t, resource.Organization.ID, fleet.ID, []byte("encrypted"))

	_, err := newTestRunnerService().CreateRunner(t.Context(), &pb.CreateRunnerRequest{
		FleetId: fleet.Slug, TaskId: stringPointer(task.ID.String()),
		IdempotencyKey: "no-credit", Ephemeral: true,
	})
	require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))

	var runners int64
	require.NoError(t, db.Model(&models.Runner{}).Count(&runners).Error)
	assert.Zero(t, runners)
	stored, err := models.FindRunnerTask(db, task.ID)
	require.NoError(t, err)
	assert.Equal(t, models.RunnerTaskStateFailed, stored.State)
	require.NotNil(t, stored.ErrorMessage)
	assert.Contains(t, *stored.ErrorMessage, billing.ErrHostedCreditEmpty.Error())
}

func TestCreateRunnerRejectsUnavailableClaudeLogin(t *testing.T) {
	for _, reason := range []error{models.ErrClaudeCodeBYOSDisabled, models.ErrClaudeConnectionStale} {
		t.Run(reason.Error(), func(t *testing.T) {
			r := support.Setup(t)
			db := database.DB(t.Context())
			require.NoError(t, models.EnableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
			fleet := createTestFleet(t, models.RunnerFleetScopeInstallation, nil)
			task := createTestTask(t, r.Organization.ID, fleet.ID, []byte("encrypted"))
			connection, err := models.FindOrCreateClaudeConnection(db, r.Organization.ID, r.User, time.Now())
			require.NoError(t, err)
			_, err = connection.BeginLogin(db, task.ID, time.Now())
			require.NoError(t, err)
			if reason == models.ErrClaudeCodeBYOSDisabled {
				support.SetHostedDefaultModel(t, "sonnet")
				require.NoError(t, models.DisableExperimentalFeature(r.Organization.ID, features.FeatureClaudeCodeBYOS))
			} else {
				member := models.User{ID: r.User, OrganizationID: r.Organization.ID}
				require.NoError(t, member.RevokeClaudeConnections(db, time.Now()))
			}

			_, err = newTestRunnerService().CreateRunner(t.Context(), &pb.CreateRunnerRequest{
				FleetId: fleet.Slug, TaskId: stringPointer(task.ID.String()), IdempotencyKey: "claude-login", Ephemeral: true,
			})
			require.Equal(t, codes.FailedPrecondition, grpcerrors.Code(err))
			stored, err := models.FindRunnerTask(db, task.ID)
			require.NoError(t, err)
			require.Equal(t, models.RunnerTaskStateFailed, stored.State)
			require.NotNil(t, stored.ErrorMessage)
			assert.Equal(t, reason.Error(), *stored.ErrorMessage)
			assert.Nil(t, stored.RunnerID)
		})
	}
}

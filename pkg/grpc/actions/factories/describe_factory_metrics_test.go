package factories

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
)

func TestDescribeFactorySpend(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	org := r.Organization.ID
	factory, err := models.CreateFactory(database.DB(ctx), org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	req := &pb.DescribeFactorySpendRequest{FactoryId: factory.ID.String()}
	other, err := models.CreateOrganization(support.RandomName("org"), "")
	require.NoError(t, err)
	_, err = DescribeFactorySpend(ctx, other.ID.String(), req)
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))

	for _, label := range []string{"Security", "Tests"} {
		_, err := CreateWorkOrder(ctx, org.String(), &pb.CreateWorkOrderRequest{
			FactoryId: req.FactoryId, Title: label, Labels: []string{label},
		})
		require.NoError(t, err)
	}
	req.Labels = []string{"Security"}
	report, err := DescribeFactorySpend(ctx, org.String(), req)
	require.NoError(t, err)
	require.Len(t, report.Current.Days, 30)
	require.Len(t, report.Previous.Days, 30)
	require.EqualValues(t, 1, report.Current.TaskCount)
	require.Len(t, report.Labels, 2)

	req.Labels = nil
	report, err = DescribeFactorySpend(ctx, org.String(), req)
	require.NoError(t, err)
	require.EqualValues(t, 2, report.Current.TaskCount)
	require.Len(t, report.Current.Labels, 2)
}

func TestDescribeFactorySpendFiltersByAnyAssignee(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	factory, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	secondary := support.CreateUser(t, r, org)
	task, err := factory.CreateWorkOrder(db, "Shared task", "", &r.User, []uuid.UUID{r.User, secondary.ID}, nil)
	require.NoError(t, err)
	require.NoError(t, db.Create(&models.WorkspaceUsageEvent{
		ID: uuid.New(), OrganizationID: org, FactoryID: &factory.ID, WorkOrderID: &task.ID,
		CanvasRunID: uuid.New(), NodeExecutionID: uuid.New(), IdempotencyKey: uuid.NewString(),
		UsageKind: models.UsageKindModel, CostMicros: 100, OccurredAt: time.Now(), Model: "gpt-5",
	}).Error)

	req := &pb.DescribeFactorySpendRequest{FactoryId: factory.ID.String(), OwnerIds: []string{secondary.ID.String()}}
	for _, owners := range [][]string{req.OwnerIds, {r.User.String(), secondary.ID.String()}} {
		req.OwnerIds = owners
		report, err := DescribeFactorySpend(t.Context(), org.String(), req)
		require.NoError(t, err)
		require.Len(t, report.Owners, 3) // Both assignees and No Owner.
		require.EqualValues(t, 1, report.Current.TaskCount)
		require.EqualValues(t, 100, report.Current.ModelMicros)
		require.Len(t, report.Current.People, 1)
		require.Equal(t, r.User.String(), report.Current.People[0].Id)
	}
}

func TestDescribeFactoryHealth(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	factory, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	req := &pb.DescribeFactoryHealthRequest{FactoryId: factory.ID.String()}
	canvas, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Check", "start")
	for _, label := range []string{"Security", "Tests"} {
		task, err := factory.CreateWorkOrder(db, label+" issue", "", &r.User, nil, nil)
		require.NoError(t, err)
		_, err = task.UpdateLabels(db, []string{label}, nil, models.TaskLabelActor{UserID: r.User})
		require.NoError(t, err)
		_, err = task.UpdateStatus(db, models.FactoryWorkOrderStatusUpdate{ToState: models.FactoryWorkOrderStateOpen, Actor: &r.User})
		require.NoError(t, err)
		run := seedAutomationRun(t, canvas, entrypoint, models.CanvasRunResultPassed, time.Now().UTC().Add(-time.Minute), time.Minute)
		require.NoError(t, task.RecordRefinementRun(db, run.ID))
		if label == "Security" {
			// Set the current result independently of the historical status events.
			require.NoError(t, db.Model(task).Updates(map[string]any{
				"state": models.FactoryWorkOrderStateClosed, "result": models.FactoryWorkOrderResultRejected,
			}).Error)
		}
	}

	req.Labels = []string{"Security"}
	report, err := DescribeFactoryHealth(t.Context(), org.String(), req)
	require.NoError(t, err)
	require.Len(t, report.Labels, 2)
	require.Len(t, report.Current.Tasks, 1)
	require.Equal(t, "Security issue", report.Current.Tasks[0].Title)
	require.Equal(t, pb.WorkOrder_STATE_OPEN, report.Current.Tasks[0].State)
	require.True(t, report.Current.Tasks[0].Archived)
	require.False(t, report.Previous.HasTaskActivity)

	req.Labels = nil
	report, err = DescribeFactoryHealth(t.Context(), org.String(), req)
	require.NoError(t, err)
	require.Len(t, report.Current.Tasks, 2)
}

func TestListFactoryHealthFailures(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	org := r.Organization.ID
	db := database.DB(ctx)
	factory, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	req := &pb.ListFactoryHealthFailuresRequest{FactoryId: factory.ID.String(), Limit: 1}
	canvas, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Check", "start")
	now := time.Now().UTC()
	first := seedAutomationRun(t, canvas, entrypoint, models.CanvasRunResultFailed, now.Add(-time.Hour), time.Minute)
	last := seedAutomationRun(t, canvas, entrypoint, models.CanvasRunResultFailed, now.Add(-2*time.Hour), time.Minute)
	task, err := factory.CreateWorkOrder(db, "Patch dependency", "", &r.User, nil, nil)
	require.NoError(t, err)
	_, err = task.UpdateLabels(db, []string{"Security"}, nil, models.TaskLabelActor{UserID: r.User})
	require.NoError(t, err)
	require.NoError(t, task.RecordRefinementRun(db, last.ID))

	page, err := ListFactoryHealthFailures(ctx, org.String(), req)
	require.NoError(t, err)
	require.Len(t, page.Failures, 1)
	require.Equal(t, first.ID.String(), page.Failures[0].Id)
	require.NotEmpty(t, page.NextCursor)
	req.Cursor = page.NextCursor
	page, err = ListFactoryHealthFailures(ctx, org.String(), req)
	require.NoError(t, err)
	require.Len(t, page.Failures, 1)
	require.Equal(t, last.ID.String(), page.Failures[0].Id)
	require.Empty(t, page.NextCursor)

	req.Cursor = "invalid"
	_, err = ListFactoryHealthFailures(ctx, org.String(), req)
	require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	req.Cursor = ""
	req.Labels = []string{"Security"}
	page, err = ListFactoryHealthFailures(ctx, org.String(), req)
	require.NoError(t, err)
	require.Len(t, page.Failures, 1)
	require.Equal(t, last.ID.String(), page.Failures[0].Id)
	require.Empty(t, page.NextCursor)
}

func TestListFactoryHealthFailuresByFinishDay(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	db := database.DB(ctx)
	org := r.Organization.ID
	factory, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	task, err := factory.CreateWorkOrder(db, "Check dependencies", "", &r.User, []uuid.UUID{r.User}, nil)
	require.NoError(t, err)
	start := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -4)
	require.NoError(t, db.Model(task).UpdateColumn("created_at", start).Error)
	canvas, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Check", "start")

	// Only the usage event on the first day links each run to the assigned task.
	failAfter := func(duration time.Duration) uuid.UUID {
		t.Helper()
		run := seedAutomationRun(t, canvas, entrypoint, models.CanvasRunResultFailed, start, duration)
		require.NoError(t, db.Create(&models.WorkspaceUsageEvent{
			ID: uuid.New(), OrganizationID: org, FactoryID: &factory.ID, WorkOrderID: &task.ID,
			CanvasRunID: run.ID, NodeExecutionID: uuid.New(), IdempotencyKey: uuid.NewString(),
			UsageKind: models.UsageKindModel, CostMicros: 100, OccurredAt: start.Add(time.Hour), Model: "gpt-5",
		}).Error)
		return run.ID
	}
	failAfter(48*time.Hour - time.Second)
	selected := failAfter(48 * time.Hour)
	failAfter(72 * time.Hour)

	day := func(offset int) string { return start.AddDate(0, 0, offset).Format(time.DateOnly) }
	req := &pb.DescribeFactoryHealthRequest{
		FactoryId: factory.ID.String(), From: day(0), To: day(3), OwnerIds: []string{r.User.String()},
	}
	report, err := DescribeFactoryHealth(ctx, org.String(), req)
	require.NoError(t, err)
	require.Len(t, report.Current.Automations, 1)
	require.Equal(t, []int32{0, 1, 1, 1}, report.Current.Automations[0].DailyFailed)

	filter := &pb.ListFactoryHealthFailuresRequest{
		FactoryId: req.FactoryId, From: req.From, To: req.To, OwnerIds: req.OwnerIds,
		AutomationIds: []string{canvas.ID.String()}, FinishedOn: day(2),
	}
	page, err := ListFactoryHealthFailures(ctx, org.String(), filter)
	require.NoError(t, err)
	require.Len(t, page.Failures, 1)
	require.Equal(t, selected.String(), page.Failures[0].Id)
	require.Equal(t, factory.WorkOrderKey(task.Number), page.Failures[0].TaskKey)

	for _, invalid := range []string{"invalid", day(-1), day(4)} {
		filter.FinishedOn = invalid
		_, err = ListFactoryHealthFailures(ctx, org.String(), filter)
		require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
	}
}

func TestDescribeMetricsMarksPeriodsOutsideRunRetention(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	factory, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, db.Model(r.Organization).UpdateColumn("usage_retention_window_days", 30).Error)
	today := time.Now().UTC().Truncate(24 * time.Hour)
	day := func(delta int) string { return today.AddDate(0, 0, delta).Format(time.DateOnly) }
	// The selected period fits retention, but part of its comparison period does not.
	report, err := DescribeFactoryHealth(t.Context(), org.String(), &pb.DescribeFactoryHealthRequest{
		FactoryId: factory.ID.String(), From: day(-20), To: day(-1),
	})
	require.NoError(t, err)
	require.False(t, report.Current.RunHistoryIncomplete)
	require.True(t, report.Previous.RunHistoryIncomplete)
	// A range spanning the boundary still returns its surviving data.
	report, err = DescribeFactoryHealth(t.Context(), org.String(), &pb.DescribeFactoryHealthRequest{
		FactoryId: factory.ID.String(), From: day(-31), To: day(-28),
	})
	require.NoError(t, err)
	require.True(t, report.Current.RunHistoryIncomplete)
	require.Len(t, report.Current.Days, 4)
}

func TestDescribeFactoryMetricVelocity(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	factory, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	req := &pb.DescribeFactoryMetricVelocityRequest{FactoryId: factory.ID.String()}
	for label, result := range map[string]string{
		"Security": models.FactoryWorkOrderResultManualRejected,
		"Tests":    models.FactoryWorkOrderResultArchived,
	} {
		task, err := factory.CreateWorkOrder(db, label, "", &r.User, nil, nil)
		require.NoError(t, err)
		_, err = task.UpdateLabels(db, []string{label}, nil, models.TaskLabelActor{UserID: r.User})
		require.NoError(t, err)
		_, err = task.Close(db, result, &r.User)
		require.NoError(t, err)
	}

	req.Labels = []string{"Security"}
	report, err := DescribeFactoryMetricVelocity(t.Context(), org.String(), req)
	require.NoError(t, err)
	require.Len(t, report.Labels, 2)
	require.Len(t, report.Current.Labels, 1)
	require.Len(t, report.Current.TaskColumns, 1)
	require.Len(t, report.Current.Totals.GetTaskFlow().GetTransitions(), 2)
	require.EqualValues(t, 1, report.Current.Totals.Rejected)
	require.Zero(t, report.Current.Totals.Archived)
	require.Zero(t, report.Current.Totals.Started)
	require.False(t, report.Previous.HasTaskActivity)

	req.Labels = nil
	report, err = DescribeFactoryMetricVelocity(t.Context(), org.String(), req)
	require.NoError(t, err)
	require.EqualValues(t, 1, report.Current.Totals.Archived)
	require.Len(t, report.Current.Labels, 2)
}

func TestFactoryMetricVelocityMergeTrend(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	workspace, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	from := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -2)
	origin := models.OriginFromImportedIntakeItem("https://github.com/acme/app/pull/1", "Review")
	task, err := workspace.CreateWorkOrderWithOrigin(db, "Review", "", &r.User, nil, nil, origin)
	require.NoError(t, err)
	require.NoError(t, db.Model(task).UpdateColumn("created_at", from.AddDate(0, 0, -8)).Error)
	merge := func(url string, at time.Time, duration time.Duration) {
		t.Helper()
		pr, err := task.CreatePullRequest(db, models.FactoryPullRequestParams{
			URL: url, State: models.FactoryPullRequestStateMerged, MergedAt: &at,
		})
		require.NoError(t, err)
		require.NoError(t, db.Model(pr).UpdateColumn("created_at", at.Add(-duration)).Error)
	}
	// A merge six days earlier contributes to the first day only, even for a two-day report.
	merge("https://github.com/acme/app/pull/2", from.AddDate(0, 0, -6), 15*time.Minute)
	merge("https://github.com/acme/app/pull/3", from, 45*time.Minute)
	merge(origin.URL, from, 0)

	report, err := DescribeFactoryMetricVelocity(t.Context(), org.String(), &pb.DescribeFactoryMetricVelocityRequest{
		FactoryId: workspace.ID.String(), From: from.Format(time.DateOnly), To: from.AddDate(0, 0, 1).Format(time.DateOnly),
	})
	require.NoError(t, err)
	days := report.Current.Days
	require.Len(t, days, 2)
	require.Equal(t, new(30.0), days[0].CreatedMedianMergeMinutes)
	require.Equal(t, new(0.0), days[0].ImportedMedianMergeMinutes)
	require.Equal(t, new(15.0), days[0].CombinedMedianMergeMinutes)
	require.Equal(t, new(22.5), days[1].CombinedMedianMergeMinutes)
	require.Zero(t, report.Current.Workspace.Linked)
}

func TestFactoryMetricVelocityRepositoryAccess(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	workspace, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	const provider = models.ProviderGitHub
	require.NoError(t, models.UpsertVCSProviderInstallation(db, &models.VCSProviderInstallation{Provider: provider, InstallationID: 901, AccountLogin: "acme"}))
	require.NoError(t, models.UpsertVCSProviderRepositories(db, provider, 901, []models.VCSProviderRepository{
		{RepositoryID: 902, FullName: "acme/app"}, {RepositoryID: 903, FullName: "acme/docs"},
	}))
	connection, err := models.FindOrCreateVCSProviderBinding(db, org, provider, 901, "acme")
	require.NoError(t, err)
	id, repo, repoID := connection.ID.String(), "acme/app", int64(902)
	require.NoError(t, workspace.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &id, AppRepository: &repo, AppRepositoryID: &repoID}))
	require.NoError(t, models.GrantVCSProviderBindingRepository(db, connection.ID, provider, repoID))
	_, err = workspace.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true,
		models.FactoryAgentResourceConfig{Repository: "acme/docs", Access: models.FactoryContextRepoAccessWrite})
	require.NoError(t, err)
	now := time.Now().UTC()
	merged := now.Truncate(24 * time.Hour).Add(-time.Hour)
	for _, name := range []string{repo, "acme/docs"} {
		sync, err := models.ClaimFactoryVelocitySync(db, workspace.ID, now, name)
		require.NoError(t, err)
		require.NotNil(t, sync)
		require.NoError(t, sync.RecordSuccess(db, name, now, now.AddDate(0, 0, -60)))
		row := models.NewFactoryVelocityRepositoryMerge(org, workspace.ID, name, 1, models.FactoryVelocityMergeSourcePeople, merged)
		require.NoError(t, db.Create(&row).Error)
	}

	req := &pb.DescribeFactoryMetricVelocityRequest{FactoryId: workspace.ID.String(), From: merged.Format(time.DateOnly), To: now.Format(time.DateOnly)}
	read := func() *pb.FactoryMetricVelocityPeriod {
		t.Helper()
		report, err := DescribeFactoryMetricVelocity(t.Context(), org.String(), req)
		require.NoError(t, err)
		return report.Current
	}
	empty := read()
	require.False(t, empty.HasTaskActivity)
	require.ElementsMatch(t, []string{repo, "acme/docs"}, empty.Repositories)
	require.EqualValues(t, 2, empty.Days[0].OtherMerges)
	require.Zero(t, empty.Days[1].OtherMerges)
	require.False(t, empty.RepositoryMergesIncomplete)
	req.From = now.AddDate(0, 0, -75).Format(time.DateOnly)
	require.True(t, read().RepositoryMergesIncomplete)
	req.From = merged.Format(time.DateOnly)

	req.OwnerIds = []string{uuid.NewString()}
	filtered := read()
	require.Empty(t, filtered.Repositories)
	require.Zero(t, filtered.Days[0].OtherMerges)
	req.OwnerIds = nil

	// A task can start tracking a PR after the last repository sync.
	task, err := workspace.CreateWorkOrder(db, "Review", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, attachVerifyHandOffPullRequest(db, workspace, task, &handOffPullRequest{
		Provider: provider, Repository: "Acme/App", Number: 1, URL: "https://github.com/acme/app/pull/1",
		State: models.FactoryPullRequestStateOpen, HeadBranch: "docs",
	}))
	require.NoError(t, db.Model(&models.FactoryPullRequest{}).Where("work_order_id = ?", task.ID).Update("merged_at", merged).Error)
	linked := read()
	require.EqualValues(t, 1, linked.Days[0].OtherMerges)
	require.EqualValues(t, 1, linked.Days[0].CreatedMerges)

	// The same PR was still GitHub-only at yesterday's cutoff, even after
	// the worker removes its duplicate from repository history.
	req.To = req.From
	require.EqualValues(t, 2, read().Days[0].OtherMerges)
	require.NoError(t, models.ReplaceFactoryVelocityRepositoryMerges(db, workspace.ID, provider, merged, now, nil, repo))
	require.EqualValues(t, 2, read().Days[0].OtherMerges)
	req.To = now.Format(time.DateOnly)

	require.NoError(t, models.DeleteVCSProviderRepositories(db, provider, 901, []int64{903}))
	remaining := read()
	require.Equal(t, []string{repo}, remaining.Repositories)
	require.Zero(t, remaining.Days[0].OtherMerges)
	require.NoError(t, db.Where("integration_id = ? AND repository_id = ?", connection.ID, repoID).Delete(&models.VCSProviderIntegrationRepository{}).Error)
	require.Empty(t, read().Repositories)
}

func TestFactoryMetricVelocityBitbucketMerges(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	workspace := bitbucketFactory(t, r)
	repo := "acme/app"
	connect := func(id string) {
		t.Helper()
		require.NoError(t, workspace.UpdateOnboarding(db, models.FactoryOnboardingPatch{
			VCSIntegrationID: &id, AppRepository: &repo,
		}))
	}
	connect(createReadyOnboardingIntegration(t, org, models.ProviderBitbucket))

	now := time.Now().UTC()
	yesterday := now.Truncate(24 * time.Hour).Add(-time.Hour)
	sync, err := models.ClaimFactoryVelocitySync(db, workspace.ID, now, repo)
	require.NoError(t, err)
	require.NotNil(t, sync)
	require.NoError(t, sync.RecordSuccess(db, repo, now, now.AddDate(0, 0, -7)))
	// The same repository name and PR number can exist on both hosts.
	merge := models.NewFactoryVelocityRepositoryMerge(org, workspace.ID, repo, 42, models.FactoryVelocityMergeSourcePeople, yesterday)
	merge.Provider = models.ProviderBitbucket
	require.NoError(t, db.Create(&merge).Error)
	github := models.NewFactoryVelocityRepositoryMerge(org, workspace.ID, repo, 42, models.FactoryVelocityMergeSourcePeople, now)
	require.NoError(t, db.Create(&github).Error)

	read := func() *pb.FactoryMetricVelocityPeriod {
		t.Helper()
		report, err := DescribeFactoryMetricVelocity(t.Context(), org.String(), &pb.DescribeFactoryMetricVelocityRequest{
			FactoryId: workspace.ID.String(), From: yesterday.Format(time.DateOnly), To: now.Format(time.DateOnly),
		})
		require.NoError(t, err)
		return report.Current
	}
	current := read()
	require.Equal(t, []string{repo}, current.Repositories)
	require.EqualValues(t, 1, current.Days[0].OtherMerges)
	require.Zero(t, current.Days[1].OtherMerges)

	// Forge can send only the workspace UUID. The integration stores the slug.
	installation := uuid.NewString()
	_, err = models.SaveBitbucketForgeDelivery(db, models.BitbucketForgeDelivery{
		InstallationID: installation, WorkspaceUUID: uuid.NewString(),
		SystemToken: []byte("encrypted"), TokenExpiresAt: now.Add(time.Hour), DeliveredAt: now,
	})
	require.NoError(t, err)
	connection, err := models.FindOrCreateBitbucketForgeIntegration(db, org, installation, "acme")
	require.NoError(t, err)
	connect(connection.ID.String())
	_, err = workspace.CreateAgentResource(db, models.FactoryAgentResourceKindContextRepo, "", true,
		models.FactoryAgentResourceConfig{Repository: "other/docs", VCSProvider: models.ProviderBitbucket, Access: models.FactoryContextRepoAccessWrite})
	require.NoError(t, err)
	hosted := read()
	require.EqualValues(t, 1, hosted.Days[0].OtherMerges)
	require.False(t, hosted.RepositoryMergesPending, "a repository outside the installation must not trigger a sync wait")
	_, err = models.SaveBitbucketForgeDelivery(db, models.BitbucketForgeDelivery{InstallationID: installation, Uninstall: true})
	require.NoError(t, err)
	require.Empty(t, read().Repositories)
}

func TestFactoryMetricVelocityRepositoryCoverage(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	workspace, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	id := createReadyOnboardingIntegration(t, org, models.ProviderGitHub)
	repo := "acme/app"
	require.NoError(t, workspace.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &id, AppRepository: &repo}))

	now := time.Now().UTC()
	until := now.Truncate(24*time.Hour).AddDate(0, 0, -1)
	from := until.AddDate(0, 0, -7)
	read := func(to time.Time) *pb.FactoryMetricVelocityPeriod {
		t.Helper()
		report, err := DescribeFactoryMetricVelocity(t.Context(), org.String(), &pb.DescribeFactoryMetricVelocityRequest{
			FactoryId: workspace.ID.String(), From: from.Format(time.DateOnly), To: to.Format(time.DateOnly),
		})
		require.NoError(t, err)
		return report.Current
	}
	require.True(t, read(now).RepositoryMergesPending)
	sync, err := models.ClaimFactoryVelocitySync(db, workspace.ID, now, repo)
	require.NoError(t, err)
	require.NotNil(t, sync)
	require.True(t, read(now).RepositoryMergesPending)

	// A completed sync can still leave a gap at the end of a past range.
	lastDay := until.AddDate(0, 0, -1)
	require.NoError(t, sync.RecordSuccess(db, repo, until.Add(-time.Hour), from))
	partial := read(lastDay)
	require.True(t, partial.RepositoryMergesIncomplete)
	require.False(t, partial.RepositoryMergesPending)
	require.NoError(t, sync.RecordSuccess(db, repo, until, from))
	require.False(t, read(lastDay).RepositoryMergesIncomplete)
	require.True(t, read(now).RepositoryMergesIncomplete)

	// Today's report does not need to wait for tomorrow's midnight.
	require.NoError(t, sync.RecordSuccess(db, repo, now, from))
	current := read(now)
	require.False(t, current.RepositoryMergesIncomplete)
	require.False(t, current.RepositoryMergesPending)

	require.NoError(t, sync.RecordError(db, "refresh failed"))
	failed := read(now)
	require.True(t, failed.RepositoryMergesIncomplete)
	require.False(t, failed.RepositoryMergesPending)
}

func TestFactoryMetricsDates(t *testing.T) {
	today := time.Now().UTC().Truncate(24 * time.Hour)
	day := func(delta int) string { return today.AddDate(0, 0, delta).Format(time.DateOnly) }
	for _, dates := range [][2]string{
		{"", day(0)}, {day(-1), ""}, {"invalid", day(0)}, {day(0), day(-1)}, {day(-90), day(0)}, {day(0), day(1)},
	} {
		_, _, err := factoryMetricsDates(dates[0], dates[1], today)
		require.Equal(t, codes.InvalidArgument, grpcerrors.Code(err), dates)
	}
	from, until, err := factoryMetricsDates(day(-100), day(-11), today)
	require.NoError(t, err)
	require.Equal(t, day(-100), from.Format(time.DateOnly))
	require.Equal(t, day(-10), until.Format(time.DateOnly))
}

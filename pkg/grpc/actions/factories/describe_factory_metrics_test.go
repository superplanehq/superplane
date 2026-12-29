package factories

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"
)

func TestDescribeFactorySpend(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(t.Context(), r.User.String())
	org := r.Organization.ID
	factory, err := models.CreateFactory(database.DB(ctx), org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	req := &pb.DescribeFactorySpendRequest{FactoryId: factory.ID.String()}
	_, err = DescribeFactorySpend(ctx, org.String(), req)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))

	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureFactoryMetrics))
	other, err := models.CreateOrganization(support.RandomName("org"), "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(other.ID, features.FeatureFactoryMetrics))
	_, err = DescribeFactorySpend(ctx, other.ID.String(), req)
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))

	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureFactoryTaskLabels))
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

	require.NoError(t, models.DisableExperimentalFeature(org, features.FeatureFactoryTaskLabels))
	_, err = DescribeFactorySpend(ctx, org.String(), req)
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))
	req.Labels = nil
	report, err = DescribeFactorySpend(ctx, org.String(), req)
	require.NoError(t, err)
	require.EqualValues(t, 2, report.Current.TaskCount)
	require.Empty(t, report.Labels)
	require.Empty(t, report.Current.Labels)
	require.Empty(t, report.Previous.Labels)
}

func TestDescribeFactorySpendFiltersByAnyAssignee(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	factory, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureFactoryMetrics))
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
	_, err = DescribeFactoryHealth(t.Context(), org.String(), req)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))

	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureFactoryMetrics))
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureFactoryTaskLabels))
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

	require.NoError(t, models.DisableExperimentalFeature(org, features.FeatureFactoryTaskLabels))
	_, err = DescribeFactoryHealth(t.Context(), org.String(), req)
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))
	req.Labels = nil
	report, err = DescribeFactoryHealth(t.Context(), org.String(), req)
	require.NoError(t, err)
	require.Empty(t, report.Labels)
	require.Len(t, report.Current.Tasks, 2)
}

func TestListFactoryHealthFailures(t *testing.T) {
	r := support.Setup(t)
	ctx := t.Context()
	org := r.Organization.ID
	factory, err := models.CreateFactory(database.DB(ctx), org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	req := &pb.ListFactoryHealthFailuresRequest{FactoryId: factory.ID.String(), Limit: 1}
	_, err = ListFactoryHealthFailures(ctx, org.String(), req)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureFactoryMetrics))
	canvas, entrypoint := support.CreateFactoryAppWithOnRunTrigger(t, r, factory.ID, "Check", "start")
	now := time.Now().UTC()
	first := seedAutomationRun(t, canvas, entrypoint, models.CanvasRunResultFailed, now.Add(-time.Hour), time.Minute)
	last := seedAutomationRun(t, canvas, entrypoint, models.CanvasRunResultFailed, now.Add(-2*time.Hour), time.Minute)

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
	require.NoError(t, models.DisableExperimentalFeature(org, features.FeatureFactoryTaskLabels))
	_, err = ListFactoryHealthFailures(ctx, org.String(), req)
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))
}

func TestDescribeMetricsMarksPeriodsOutsideRunRetention(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	factory, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureFactoryMetrics))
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
	_, err = DescribeFactoryMetricVelocity(t.Context(), org.String(), req)
	require.Equal(t, codes.PermissionDenied, grpcerrors.Code(err))

	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureFactoryMetrics))
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureFactoryTaskLabels))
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
	require.EqualValues(t, 1, report.Current.Totals.Rejected)
	require.Zero(t, report.Current.Totals.Archived)
	require.Zero(t, report.Current.Totals.Started)
	require.False(t, report.Previous.HasTaskActivity)

	require.NoError(t, models.DisableExperimentalFeature(org, features.FeatureFactoryTaskLabels))
	_, err = DescribeFactoryMetricVelocity(t.Context(), org.String(), req)
	require.Equal(t, codes.NotFound, grpcerrors.Code(err))
	req.Labels = nil
	report, err = DescribeFactoryMetricVelocity(t.Context(), org.String(), req)
	require.NoError(t, err)
	require.EqualValues(t, 1, report.Current.Totals.Archived)
	require.Empty(t, report.Labels)
	require.Empty(t, report.Current.Labels)
}

func TestFactoryMetricVelocityRepositoryWindow(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	org := r.Organization.ID
	require.NoError(t, models.EnableExperimentalFeature(org, features.FeatureFactoryMetrics))
	workspace, err := models.CreateFactory(db, org, support.RandomName("factory"), "", "")
	require.NoError(t, err)
	repo := "example/repo"
	connection := models.NewIntegration(uuid.New(), org, models.ProviderGitHub, "GitHub", nil)
	connection.State = models.IntegrationStateReady
	connection.Properties = datatypes.NewJSONSlice([]core.IntegrationPropertyDefinition{
		{Name: common.PropertyAuthMethod, Value: common.AuthMethodApp},
	})
	require.NoError(t, db.Create(connection).Error)
	id := connection.ID.String()
	require.NoError(t, workspace.UpdateOnboarding(db, models.FactoryOnboardingPatch{VCSIntegrationID: &id, AppRepository: &repo}))

	now := time.Now().UTC().Truncate(time.Microsecond)
	from := now.Truncate(24*time.Hour).AddDate(0, 0, -29)
	previous := from.AddDate(0, 0, -10)
	rollingStart := from.AddDate(0, 0, -6)
	task, err := workspace.CreateWorkOrder(db, "Review", "", &r.User, nil, nil)
	require.NoError(t, err)
	require.NoError(t, attachVerifyHandOffPullRequest(db, workspace, task, &handOffPullRequest{
		Provider: models.ProviderGitHub, Repository: repo, Number: 1, URL: "https://github.com/example/repo/pull/1",
		State: models.FactoryPullRequestStateOpen, HeadBranch: "docs",
	}))
	sync, err := models.ClaimFactoryVelocitySync(db, workspace.ID, now, repo)
	require.NoError(t, err)
	require.NotNil(t, sync)
	sync.PRHost = "github.com"
	rows := []models.FactoryVelocityPR{
		{FactoryID: workspace.ID, Repository: repo, Number: 1, OpenedAt: from, UpdatedAt: now},
		{FactoryID: workspace.ID, Repository: repo, Number: 2, OpenedAt: previous, UpdatedAt: now, MergedAt: &rollingStart},
		{FactoryID: workspace.ID, Repository: repo, Number: 3, OpenedAt: previous, UpdatedAt: now},
	}
	require.NoError(t, sync.StorePullRequests(db, "github.com", rows, now, 0, nil))
	req := &pb.DescribeFactoryMetricVelocityRequest{
		FactoryId: workspace.ID.String(), From: from.Format(time.DateOnly), To: now.Format(time.DateOnly),
	}
	// Keep the first rolling median sample, but omit PRs only in the comparison.
	window, err := loadFactoryMetrics(t.Context(), org.String(), req, (*factoryMetricsScope).loadVelocity)
	require.NoError(t, err)
	require.NotNil(t, window.data.PRActivity)
	require.Len(t, window.data.PRActivity.PRs, 1)
	require.False(t, window.data.PRActivity.GroupLinked)

	// With a personal token GitHub shows the same author for a human and the agent.
	connection.Properties[0].Value = common.AuthMethodPAT
	require.NoError(t, db.Model(connection).Update("properties", connection.Properties).Error)
	report, err := DescribeFactoryMetricVelocity(t.Context(), org.String(), req)
	require.NoError(t, err)
	activity := report.Current.PrActivity
	require.NotNil(t, activity)
	require.NotNil(t, activity.Linked)
	require.Len(t, activity.Linked.Prs, 1)
	require.Empty(t, activity.Created)
	require.Empty(t, activity.Imported)

	// PRs tracked since the last successful GitHub sync must be visible now.
	_, err = task.CreatePullRequest(db, models.FactoryPullRequestParams{URL: "https://github.com/example/repo/pull/4"})
	require.NoError(t, err)
	report, err = DescribeFactoryMetricVelocity(t.Context(), org.String(), req)
	require.NoError(t, err)
	require.Len(t, report.Current.PrActivity.Linked.Prs, 2)
	require.Len(t, report.Current.PrActivity.Github, 1)

	// Moving the workspace does not move the tasks or erase their PRs.
	nextRepo := "example/next"
	require.NoError(t, workspace.UpdateOnboarding(db, models.FactoryOnboardingPatch{AppRepository: &nextRepo}))
	next, err := models.ClaimFactoryVelocitySync(db, workspace.ID, now, nextRepo)
	require.NoError(t, err)
	require.NoError(t, next.StorePullRequests(db, "github.com", nil, now, 0, nil))
	report, err = DescribeFactoryMetricVelocity(t.Context(), org.String(), req)
	require.NoError(t, err)
	require.False(t, report.Current.PrActivity.GithubIncomplete)
	require.Len(t, report.Current.PrActivity.Linked.Prs, 2)
	require.Empty(t, report.Current.PrActivity.Github)

	// After a disconnect, show the linked PR without using cached GitHub rows.
	require.NoError(t, db.Model(connection).Update("state", models.IntegrationStateError).Error)
	report, err = DescribeFactoryMetricVelocity(t.Context(), org.String(), req)
	require.NoError(t, err)
	require.Nil(t, report.Current.PrActivity)
	require.EqualValues(t, 2, report.Current.Workspace.Status.Open)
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

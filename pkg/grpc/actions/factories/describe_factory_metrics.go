package factories

import (
	"context"
	"database/sql"
	"time"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

func DescribeFactoryMetricVelocity(ctx context.Context, organizationID string, req *pb.DescribeFactoryMetricVelocityRequest) (*pb.DescribeFactoryMetricVelocityResponse, error) {
	window, err := loadFactoryMetrics(ctx, organizationID, req, func(s *factoryMetricsScope, tx *gorm.DB) (*models.FactoryMetricVelocityData, error) {
		trendFrom := s.from.AddDate(0, 0, 1-mergeTrendDays)
		data, err := s.factory.LoadMetricVelocity(tx, s.previousFrom(), s.until, trendFrom, s.labelsEnabled)
		if err != nil {
			return nil, err
		}
		current := metricVelocityWindow(s.from, s.until, s.now)
		data.TaskColumns, err = s.factory.LoadMetricTaskFlow(tx, current.createdTasks(data, req))
		if err != nil {
			return nil, err
		}
		// Repository merges outside tasks cannot match a task filter.
		if len(req.Labels) == 0 && len(req.OwnerIds) == 0 && len(req.AutomationIds) == 0 {
			data.RepositoryMerges, err = s.factory.MetricRepositoryMerges(tx, s.from, s.until, s.now)
		}
		return data, err
	})
	if err != nil {
		return nil, err
	}
	report := buildFactoryMetricVelocityReport(window.data, window.from, window.until, window.now, req)
	report.Current.RunHistoryIncomplete, report.Previous.RunHistoryIncomplete = window.incompleteRunHistory()
	if !window.labelsEnabled {
		report.Labels = nil
		report.Current.Labels = nil
		report.Current.OverlappingLabels = false
	}
	return report, nil
}

func DescribeFactoryHealth(ctx context.Context, organizationID string, req *pb.DescribeFactoryHealthRequest) (*pb.DescribeFactoryHealthResponse, error) {
	window, err := loadFactoryMetrics(ctx, organizationID, req, func(s *factoryMetricsScope, tx *gorm.DB) (*models.FactoryHealthData, error) {
		return s.factory.LoadHealth(tx, s.previousFrom(), s.until, s.labelsEnabled)
	})
	if err != nil {
		return nil, err
	}
	report := buildFactoryHealthReport(window.data, window.from, window.until, window.now, req)
	report.Current.RunHistoryIncomplete, report.Previous.RunHistoryIncomplete = window.incompleteRunHistory()
	return report, nil
}

func DescribeFactorySpend(ctx context.Context, organizationID string, req *pb.DescribeFactorySpendRequest) (*pb.DescribeFactorySpendResponse, error) {
	window, err := loadFactoryMetrics(ctx, organizationID, req, func(s *factoryMetricsScope, tx *gorm.DB) (*models.FactorySpendData, error) {
		return s.factory.LoadSpend(tx, s.previousFrom(), s.until, s.labelsEnabled)
	})
	if err != nil {
		return nil, err
	}
	report := buildFactorySpendReport(window.data, window.from, window.until, req)
	report.Current.RunHistoryIncomplete, report.Previous.RunHistoryIncomplete = window.incompleteRunHistory()
	if !window.labelsEnabled {
		report.Labels = nil
		report.Current.Labels = nil
		report.Previous.Labels = nil
	}
	return report, nil
}

type factoryMetricsRequest interface {
	GetFactoryId() string
	GetFrom() string
	GetTo() string
	GetLabels() []string
	GetOwnerIds() []string
	GetAutomationIds() []string
}

type factoryMetricsScope struct {
	factory         *models.Factory
	from, until     time.Time
	now             time.Time
	labelsEnabled   bool
	runHistorySince time.Time
}

func (s *factoryMetricsScope) previousFrom() time.Time {
	return s.from.Add(-s.until.Sub(s.from))
}

func (s *factoryMetricsScope) incompleteRunHistory() (current, previous bool) {
	return s.from.Before(s.runHistorySince), s.previousFrom().Before(s.runHistorySince)
}

func resolveFactoryMetrics(ctx context.Context, organizationID string, req factoryMetricsRequest) (*factoryMetricsScope, error) {
	const message = "failed to describe workspace metrics"
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, message)
	}
	now := time.Now().UTC()
	from, until, err := factoryMetricsDates(req.GetFrom(), req.GetTo(), now)
	if err != nil {
		return nil, err
	}

	db := database.DB(ctx)
	org, err := models.FindOrganizationByIDInTransaction(db, orgID.String())
	if err != nil {
		return nil, factoryErrorToStatus(err, message)
	}
	if !org.HasExperimentalFeature(features.FeatureFactoryMetrics) {
		return nil, grpcerrors.PermissionDenied(nil, "Workspace metrics are disabled.")
	}
	labelsEnabled := org.HasExperimentalFeature(features.FeatureFactoryTaskLabels)
	if !labelsEnabled && len(req.GetLabels()) > 0 {
		return nil, factoryErrorToStatus(models.ErrTaskLabelsDisabled, message)
	}
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, message)
	}
	scope := &factoryMetricsScope{factory: factory, from: from, until: until, now: now, labelsEnabled: labelsEnabled}
	if days := org.UsageRetentionWindowDays; days != nil && *days > 0 {
		scope.runHistorySince = now.AddDate(0, 0, -int(*days))
	}
	return scope, nil
}

type factoryMetricsWindow[T any] struct {
	*factoryMetricsScope
	data *T
}

func loadFactoryMetrics[T any](
	ctx context.Context,
	organizationID string,
	req factoryMetricsRequest,
	load func(*factoryMetricsScope, *gorm.DB) (*T, error),
) (*factoryMetricsWindow[T], error) {
	scope, err := resolveFactoryMetrics(ctx, organizationID, req)
	if err != nil {
		return nil, err
	}

	// Read both periods from one snapshot so a run that finishes during
	// the request cannot change the totals between queries.
	var data *T
	err = database.DB(ctx).Transaction(func(tx *gorm.DB) error {
		var loadErr error
		data, loadErr = load(scope, tx)
		return loadErr
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to describe workspace metrics")
	}
	return &factoryMetricsWindow[T]{factoryMetricsScope: scope, data: data}, nil
}

// Convert inclusive UTC dates to a half-open time window for ledger queries.
func factoryMetricsDates(start, end string, now time.Time) (time.Time, time.Time, error) {
	today := now.UTC().Truncate(24 * time.Hour)
	if start == "" && end == "" {
		return today.AddDate(0, 0, 1-usagePeriodDaysDefault), today.AddDate(0, 0, 1), nil
	}
	from, startErr := time.Parse(time.DateOnly, start)
	to, endErr := time.Parse(time.DateOnly, end)
	if startErr != nil || endErr != nil || from.Year() < 1 {
		return time.Time{}, time.Time{}, grpcerrors.InvalidArgument(nil, "Specify both dates in YYYY-MM-DD format.")
	}
	if to.Before(from) || to.After(today) || to.Sub(from) >= usagePeriodDaysMax*24*time.Hour {
		return time.Time{}, time.Time{}, grpcerrors.InvalidArgument(nil, "Select up to 90 days through today.")
	}
	return from, to.AddDate(0, 0, 1), nil
}

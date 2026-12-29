package factories

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"gorm.io/gorm"
)

func DescribeFactoryMetricVelocity(ctx context.Context, organizationID string, req *pb.DescribeFactoryMetricVelocityRequest) (*pb.DescribeFactoryMetricVelocityResponse, error) {
	window, err := loadFactoryMetrics(ctx, organizationID, req, (*factoryMetricsScope).loadVelocity)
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
	window, err := loadFactoryMetrics(ctx, organizationID, req, (*factoryMetricsScope).loadHealth)
	if err != nil {
		return nil, err
	}
	report := buildFactoryHealthReport(window.data, window.from, window.until, window.now, req)
	report.Current.RunHistoryIncomplete, report.Previous.RunHistoryIncomplete = window.incompleteRunHistory()
	return report, nil
}

func DescribeFactorySpend(ctx context.Context, organizationID string, req *pb.DescribeFactorySpendRequest) (*pb.DescribeFactorySpendResponse, error) {
	window, err := loadFactoryMetrics(ctx, organizationID, req, (*factoryMetricsScope).loadSpend)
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

func hasMetricTaskFilters(req factoryMetricsRequest) bool {
	return len(req.GetLabels()) > 0 || len(req.GetOwnerIds()) > 0 || len(req.GetAutomationIds()) > 0
}

type factoryMetricsScope struct {
	factory         *models.Factory
	from, until     time.Time
	now             time.Time
	labelsEnabled   bool
	runHistorySince time.Time
	taskFilters     bool
}

func (s *factoryMetricsScope) previousFrom() time.Time {
	return s.from.Add(-s.until.Sub(s.from))
}

func (s *factoryMetricsScope) incompleteRunHistory() (current, previous bool) {
	return s.from.Before(s.runHistorySince), s.previousFrom().Before(s.runHistorySince)
}

func (s *factoryMetricsScope) loadVelocity(tx *gorm.DB) (*models.FactoryMetricVelocityData, error) {
	activity, err := s.loadPRActivity(tx)
	if err != nil {
		return nil, fmt.Errorf("read repository pull requests: %w", err)
	}
	// A short date range still needs six preceding days of merges for the median.
	from := s.previousFrom()
	if start := s.from.AddDate(0, 0, -6); activity != nil && start.Before(from) {
		from = start
	}
	data, err := s.factory.LoadMetricVelocity(tx, from, s.until, s.labelsEnabled)
	if err != nil {
		return nil, err
	}
	data.PRActivity = activity
	return data, nil
}

func (s *factoryMetricsScope) loadPRActivity(tx *gorm.DB) (*models.FactoryMetricPRActivity, error) {
	config := s.factory.OnboardingConfigValue()
	if config.EffectiveVCSProvider() != models.ProviderGitHub || strings.TrimSpace(config.AppRepository) == "" {
		return nil, nil
	}
	id, err := uuid.Parse(config.VCSIntegrationID)
	if err != nil {
		return nil, nil
	}
	connection, err := models.FindIntegrationInTransaction(tx, s.factory.OrganizationID, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if connection.AppName != models.ProviderGitHub || connection.State != models.IntegrationStateReady {
		return nil, nil
	}

	// A GitHub-only PR cannot match a task filter. Skip the cache entirely.
	activity := &models.FactoryMetricPRActivity{}
	if !s.taskFilters {
		host := common.HostFromModel(connection).WebHostname()
		activity, err = s.factory.LoadMetricPRActivity(tx, s.from, s.until, host)
		if err != nil || activity == nil {
			return nil, err
		}
	}
	// Personal tokens attribute both human and agent PRs to the token owner.
	for _, property := range connection.Properties {
		if property.Name == common.PropertyAuthMethod {
			activity.GroupLinked = property.Value == common.AuthMethodPAT
			break
		}
	}
	return activity, nil
}

func (s *factoryMetricsScope) loadHealth(tx *gorm.DB) (*models.FactoryHealthData, error) {
	return s.factory.LoadHealth(tx, s.previousFrom(), s.until, s.labelsEnabled)
}

func (s *factoryMetricsScope) loadSpend(tx *gorm.DB) (*models.FactorySpendData, error) {
	return s.factory.LoadSpend(tx, s.previousFrom(), s.until, s.labelsEnabled)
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
	scope.taskFilters = hasMetricTaskFilters(req)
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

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

func DescribeFactorySpend(ctx context.Context, organizationID string, req *pb.DescribeFactorySpendRequest) (*pb.DescribeFactorySpendResponse, error) {
	const message = "failed to describe workspace spend"
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, message)
	}
	from, until, err := factorySpendDates(req.GetFrom(), req.GetTo(), time.Now())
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

	// Read both periods from one snapshot so a run that finishes during
	// the request cannot change the totals between queries.
	previousFrom := from.Add(-until.Sub(from))
	var data *models.FactorySpendData
	err = db.Transaction(func(tx *gorm.DB) error {
		var loadErr error
		data, loadErr = factory.LoadSpend(tx, previousFrom, until, labelsEnabled)
		return loadErr
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, factoryErrorToStatus(err, message)
	}
	report := buildFactorySpendReport(data, from, until, req)
	if !labelsEnabled {
		report.Labels = nil
		report.Current.Labels = nil
		report.Previous.Labels = nil
	}
	return report, nil
}

// Convert inclusive UTC dates to a half-open time window for ledger queries.
func factorySpendDates(start, end string, now time.Time) (time.Time, time.Time, error) {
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

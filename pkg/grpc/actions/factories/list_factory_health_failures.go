package factories

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type healthFailureCursor struct {
	FinishedAt time.Time
	ID         uuid.UUID
}

func ListFactoryHealthFailures(ctx context.Context, organizationID string, req *pb.ListFactoryHealthFailuresRequest) (*pb.ListFactoryHealthFailuresResponse, error) {
	scope, err := resolveFactoryMetrics(ctx, organizationID, req)
	if err != nil {
		return nil, err
	}
	var cursor healthFailureCursor
	if req.Cursor != "" {
		data, err := base64.RawURLEncoding.DecodeString(req.Cursor)
		if err != nil || json.Unmarshal(data, &cursor) != nil || cursor.ID == uuid.Nil || cursor.FinishedAt.IsZero() {
			return nil, grpcerrors.InvalidArgument(nil, "Invalid failed run cursor.")
		}
	}
	limit := min(int(req.Limit), 100)
	if limit <= 0 {
		limit = 50
	}
	filters := models.FactoryHealthFailureFilter{
		Labels: req.Labels, OwnerIDs: req.OwnerIds, AutomationIDs: req.AutomationIds,
		Now: scope.now, BeforeTime: cursor.FinishedAt, BeforeID: cursor.ID, Limit: limit + 1,
	}
	if req.FinishedOn != "" {
		day, err := time.Parse(time.DateOnly, req.FinishedOn)
		if err != nil || day.Before(scope.from) || !day.Before(scope.until) {
			return nil, grpcerrors.InvalidArgument(nil, "Specify a finish date within the report period in YYYY-MM-DD format.")
		}
		filters.FinishedOn = &day
	}
	runs, err := scope.factory.ListHealthFailures(database.DB(ctx), scope.from, scope.until, filters)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to list workspace failures")
	}
	response := &pb.ListFactoryHealthFailuresResponse{}
	if len(runs) > limit {
		runs = runs[:limit]
		last := runs[limit-1]
		data, err := json.Marshal(healthFailureCursor{FinishedAt: last.FinishedAt, ID: last.ID})
		if err != nil {
			return nil, grpcerrors.Internal(err, "failed to encode the failed run cursor")
		}
		response.NextCursor = base64.RawURLEncoding.EncodeToString(data)
	}
	for _, run := range runs {
		response.Failures = append(response.Failures, &pb.FactoryHealthFailure{
			Id: run.ID.String(), AutomationId: run.AutomationID.String(), AutomationName: run.AutomationName,
			FinishedAt: timestamppb.New(run.FinishedAt), CostMicros: run.CostMicros,
			Reason: run.Failure, TaskKey: run.TaskKey,
		})
	}
	return response, nil
}

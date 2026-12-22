package grpc

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/admin/spending"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type AdminSpendingService struct {
	pb.UnimplementedSpendingServer
}

type spendingCursor struct {
	Version  int
	From     time.Time
	To       time.Time
	Filters  [sha256.Size]byte
	Position *models.ModelUsagePosition
}

func (s *AdminSpendingService) ListUsage(ctx context.Context, req *pb.ListUsageRequest) (*pb.ListUsageResponse, error) {
	limit := 50
	if req.Limit != nil {
		limit = int(req.GetLimit())
		if limit < 1 || limit > 100 {
			return nil, grpcerrors.InvalidArgument(nil, "limit must be between 1 and 100")
		}
	}
	filters, err := parseModelUsageFilters(req)
	if err != nil {
		return nil, grpcerrors.InvalidArgument(nil, err.Error())
	}
	filterIdentity, err := json.Marshal(filters)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to encode usage filters")
	}
	page, err := resolveSpendingPage(req.From, req.To, req.Cursor, sha256.Sum256(filterIdentity), time.Now())
	if err != nil {
		return nil, grpcerrors.InvalidArgument(nil, err.Error())
	}

	rows, err := models.ListModelUsageEvents(database.DB(ctx), filters, page.From, page.To, page.Position, limit+1)
	if err != nil {
		return nil, grpcerrors.Internal(err, "failed to list model usage events")
	}
	response := &pb.ListUsageResponse{From: timestamppb.New(page.From), To: timestamppb.New(page.To)}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.Position = &models.ModelUsagePosition{ID: last.ID, OccurredAt: last.OccurredAt.UTC()}
		encoded, err := json.Marshal(page)
		if err != nil {
			return nil, grpcerrors.Internal(err, "failed to encode usage cursor")
		}
		response.NextCursor = proto.String(base64.RawURLEncoding.EncodeToString(encoded))
	}
	for _, row := range rows {
		response.Events = append(response.Events, modelUsageEventToProto(row))
	}
	return response, nil
}

func parseModelUsageFilters(req *pb.ListUsageRequest) (models.ModelUsageFilters, error) {
	filters := models.ModelUsageFilters{Provider: req.Provider, Model: req.Model}
	for _, filter := range []struct {
		name string
		raw  *string
		dest **uuid.UUID
	}{
		{"organization", req.Organization, &filters.OrganizationID},
		{"run ID", req.RunId, &filters.RunID},
		{"node execution ID", req.NodeExecutionId, &filters.NodeExecutionID},
	} {
		if filter.raw == nil {
			continue
		}
		id, err := uuid.Parse(*filter.raw)
		if err != nil {
			return filters, fmt.Errorf("%s must be a UUID", filter.name)
		}
		*filter.dest = &id
	}
	if req.FundingSource != nil {
		source, err := models.ParseUsageFundingSource(*req.FundingSource)
		if err != nil {
			return filters, fmt.Errorf("funding source must be hosted, byok, or subscription")
		}
		filters.FundingSource = &source
	}
	return filters, nil
}

func resolveSpendingPage(rawFrom, rawTo, cursor *string, filters [sha256.Size]byte, now time.Time) (spendingCursor, error) {
	from, err := parseSpendingBound("from", rawFrom)
	if err != nil {
		return spendingCursor{}, err
	}
	to, err := parseSpendingBound("to", rawTo)
	if err != nil {
		return spendingCursor{}, err
	}
	if cursor != nil {
		var page spendingCursor
		if len(*cursor) > 2048 {
			return page, fmt.Errorf("invalid usage cursor")
		}
		data, err := base64.RawURLEncoding.DecodeString(*cursor)
		if err != nil || json.Unmarshal(data, &page) != nil || !page.valid() {
			return page, fmt.Errorf("invalid usage cursor")
		}
		if page.Filters != filters || (rawFrom != nil && !from.Equal(page.From)) || (rawTo != nil && !to.Equal(page.To)) {
			return page, fmt.Errorf("usage cursor does not match the filters or time window")
		}
		page.From, page.To = page.From.UTC(), page.To.UTC()
		return page, nil
	}
	if rawTo == nil {
		to = now.UTC()
	}
	if rawFrom == nil {
		from = to.AddDate(0, 0, -30)
	}
	if !from.Before(to) || !validSpendingTime(from) {
		return spendingCursor{}, fmt.Errorf("from must be before to and within the supported date range")
	}
	return spendingCursor{Version: 1, From: from, To: to, Filters: filters}, nil
}

func (c spendingCursor) valid() bool {
	return c.Version == 1 && validSpendingTime(c.From) && validSpendingTime(c.To) && c.From.Before(c.To) &&
		c.Position != nil && c.Position.ID != uuid.Nil && c.Position.OccurredAt.Nanosecond()%1000 == 0 &&
		!c.Position.OccurredAt.Before(c.From) && c.Position.OccurredAt.Before(c.To)
}

func parseSpendingBound(name string, raw *string) (time.Time, error) {
	if raw == nil {
		return time.Time{}, nil
	}
	bound, err := time.Parse(time.DateOnly, *raw)
	if err != nil {
		bound, err = time.Parse(time.RFC3339Nano, *raw)
	}
	if err != nil || !validSpendingTime(bound) {
		return time.Time{}, fmt.Errorf("%s must be a UTC date (YYYY-MM-DD) or an RFC 3339 timestamp with a time zone", name)
	}
	return bound.UTC(), nil
}

func validSpendingTime(value time.Time) bool {
	return value.UTC().Year() >= 1 && value.UTC().Year() <= 9999
}

func modelUsageEventToProto(row models.WorkspaceUsageEvent) *pb.ModelUsageEvent {
	event := &pb.ModelUsageEvent{
		Id: row.ID.String(), OrganizationId: row.OrganizationID.String(),
		OccurredAt: timestamppb.New(row.OccurredAt), CreatedAt: timestamppb.New(row.CreatedAt),
		Provider: row.Provider, Model: row.Model, FundingSource: row.FundingSource,
		InputTokens: row.InputTokens, OutputTokens: row.OutputTokens, CacheReadTokens: row.CacheReadTokens,
		CacheWriteTokens: row.CacheWriteTokens, ReasoningTokens: row.ReasoningTokens, TotalTokens: row.TotalTokens,
		Currency: row.Currency, ProviderCostMicros: row.ProviderCostMicros, RecordedCostMicros: row.CostMicros,
		CostSource: modelUsageCostSource(row),
	}
	if row.FundingSource == models.UsageFundingSourceHosted {
		event.BilledCostMicros = row.CostMicros
	}
	if row.FactoryID != nil && *row.FactoryID != uuid.Nil {
		event.WorkspaceId = proto.String(row.FactoryID.String())
	}
	if row.CanvasRunID != uuid.Nil {
		event.RunId = proto.String(row.CanvasRunID.String())
	}
	if row.NodeExecutionID != uuid.Nil {
		event.NodeExecutionId = proto.String(row.NodeExecutionID.String())
	}
	if row.PriceBookVersion != "" {
		event.PriceBookVersion = proto.String(row.PriceBookVersion)
	}
	return event
}

var priceBookVersionPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}\.[1-9]\d*$`)

func modelUsageCostSource(row models.WorkspaceUsageEvent) *string {
	book, source, tagged := strings.Cut(row.PriceBookVersion, "+")
	if tagged {
		switch source {
		case "provider", "subscription":
			if book != "" {
				return proto.String(source)
			}
		}
		return nil
	}
	// A bare version with zero costs does not say whether a rate matched.
	if row.ProviderCostMicros == 0 && row.CostMicros == 0 {
		return nil
	}
	if priceBookVersionPattern.MatchString(book) {
		if _, err := time.Parse(time.DateOnly, book[:len(time.DateOnly)]); err == nil {
			return proto.String("price_book")
		}
	}
	return nil
}

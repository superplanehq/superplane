package models

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/ee/billing/pricebook"
	"github.com/superplanehq/superplane/pkg/billing"
	coremodels "github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

type UsageTotals = billing.UsageTotals
type UsageByModel = billing.UsageByModel
type UsageByMachineType = billing.UsageByMachineType
type UsageSplit = billing.UsageSplit

const usageSumSelect = "COALESCE(SUM(total_tokens), 0) AS total_tokens, COALESCE(SUM(duration_seconds), 0) AS duration_seconds, COALESCE(SUM(cost_micros), 0) AS cost_micros"

type UsageReportFilter = billing.UsageReportFilter
type WorkOrderRunUsage = billing.WorkOrderRunUsage

func usageReportQuery(tx *gorm.DB, filter UsageReportFilter) *gorm.DB {
	joinWorkOrders := filter.TaskOwnerID != nil
	return spendingScopedQuery(tx, filter, joinWorkOrders)
}

func spendingScopedQuery(tx *gorm.DB, filter UsageReportFilter, joinWorkOrders bool) *gorm.DB {
	query := tx.Model(&coremodels.WorkspaceUsageEvent{})
	if joinWorkOrders {
		query = query.Joins("LEFT JOIN factory_work_orders ON factory_work_orders.id = workspace_usage_events.work_order_id").Joins(fundingExecutionJoin)
		if filter.TaskOwnerID != nil {
			query = query.Where(spendingUserID+" = ?", *filter.TaskOwnerID)
		}
	}
	if filter.OrganizationID != uuid.Nil {
		query = query.Where("workspace_usage_events.organization_id = ?", filter.OrganizationID)
	}
	if filter.FactoryID != nil {
		query = query.Where("workspace_usage_events.factory_id = ?", *filter.FactoryID)
	}
	if filter.WorkOrderID != nil {
		query = query.Where("workspace_usage_events.work_order_id = ?", *filter.WorkOrderID)
	}
	if filter.UsageKind != "" {
		query = query.Where("workspace_usage_events.usage_kind = ?", filter.UsageKind)
	}
	if filter.Provider != "" {
		query = query.Where("workspace_usage_events.provider = ?", filter.Provider)
	}
	if filter.Model != "" {
		query = query.Where("workspace_usage_events.model = ?", filter.Model)
	}
	if filter.MachineType != "" {
		query = query.Where("workspace_usage_events.machine_type = ?", filter.MachineType)
	}
	if filter.FundingSource == coremodels.UsageFundingSourceBYOK {
		query = query.Where("workspace_usage_events.funding_source IS DISTINCT FROM ? AND workspace_usage_events.funding_source IS DISTINCT FROM ?", coremodels.UsageFundingSourceHosted, coremodels.UsageFundingSourceSubscription)
	} else if filter.FundingSource != "" {
		query = query.Where("workspace_usage_events.funding_source = ?", filter.FundingSource)
	}
	if !filter.Since.IsZero() {
		query = query.Where("workspace_usage_events.occurred_at >= ?", filter.Since)
	}
	if !filter.Until.IsZero() {
		query = query.Where("workspace_usage_events.occurred_at < ?", filter.Until)
	}
	return query
}

// SummarizeUsageByLocalDay returns ledger spend for the filter, grouped into
// the local days between bounds. bounds is the sorted starts of those days
// plus the exclusive end of the last day. An event before the first start, or
// at or after the last end, is ignored.
//
// The database groups by those exact instants. It does not load each event,
// and it does not use a SQL time zone. time.Local has no IANA name, and a
// daylight-saving day is not 24 hours.
//
// A kind other than compute counts as model spend, so the two bands add up to
// the filtered ledger.
func SummarizeUsageByLocalDay(tx *gorm.DB, filter UsageReportFilter, bounds []time.Time) ([]UsageSplit, error) {
	days := len(bounds) - 1
	if days <= 0 {
		return []UsageSplit{}, nil
	}
	if err := validateUsageDayBounds(bounds); err != nil {
		return nil, err
	}

	scoped := filter
	if scoped.Since.IsZero() {
		scoped.Since = bounds[0]
	}
	if scoped.Until.IsZero() {
		scoped.Until = bounds[len(bounds)-1]
	}

	dayIndex := usageLocalDayIndexExpr(bounds)
	var rows []usageDaySumRow
	err := spendingScopedQuery(tx, scoped, false).
		Select(dayIndex + " AS day_index, usage_kind, " + usageSumSelect).
		Group("day_index, usage_kind").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	result := make([]UsageSplit, days)
	for _, row := range rows {
		if row.DayIndex < 0 || row.DayIndex >= days {
			continue
		}
		totals := UsageTotals{
			TotalTokens:     row.TotalTokens,
			DurationSeconds: row.DurationSeconds,
			CostMicros:      row.CostMicros,
		}
		if row.UsageKind == coremodels.UsageKindCompute {
			result[row.DayIndex].Compute = result[row.DayIndex].Compute.Add(totals)
		} else {
			result[row.DayIndex].Model = result[row.DayIndex].Model.Add(totals)
		}
	}
	return result, nil
}

type usageDaySumRow struct {
	DayIndex        int
	UsageKind       string
	TotalTokens     int64
	DurationSeconds int64
	CostMicros      int64
}

// usageLocalDayIndexExpr assigns each event to a bound by instant. The last
// bound is the exclusive end, so an event there is -1 and is not a day.
func usageLocalDayIndexExpr(bounds []time.Time) string {
	var expr strings.Builder
	expr.WriteString("CASE")
	for i := 0; i < len(bounds)-1; i++ {
		fmt.Fprintf(
			&expr,
			" WHEN workspace_usage_events.occurred_at >= %s AND workspace_usage_events.occurred_at < %s THEN %d",
			sqlTimestamptz(bounds[i]),
			sqlTimestamptz(bounds[i+1]),
			i,
		)
	}
	expr.WriteString(" ELSE -1 END")
	return expr.String()
}

func sqlTimestamptz(at time.Time) string {
	return "'" + at.UTC().Format(time.RFC3339Nano) + "'::timestamptz"
}

func validateUsageDayBounds(bounds []time.Time) error {
	for i := 1; i < len(bounds); i++ {
		if !bounds[i].After(bounds[i-1]) {
			return fmt.Errorf("usage day bounds must be strictly increasing")
		}
	}
	return nil
}

func modelUsageReportQuery(tx *gorm.DB, filter UsageReportFilter) *gorm.DB {
	filter.UsageKind = coremodels.UsageKindModel
	return usageReportQuery(tx, filter)
}

func computeUsageReportQuery(tx *gorm.DB, filter UsageReportFilter) *gorm.DB {
	filter.UsageKind = coremodels.UsageKindCompute
	return usageReportQuery(tx, filter)
}

// SummarizeUsage returns org or workspace model totals and a per-model breakdown.
func SummarizeUsage(tx *gorm.DB, filter UsageReportFilter) (UsageTotals, []UsageByModel, error) {
	var totals UsageTotals
	err := modelUsageReportQuery(tx, filter).
		Select(usageSumSelect).
		Scan(&totals).Error
	if err != nil {
		return UsageTotals{}, nil, err
	}

	var byModel []UsageByModel
	err = modelUsageReportQuery(tx, filter).
		Select("provider, model, COALESCE(SUM(total_tokens), 0) AS total_tokens, COALESCE(SUM(cost_micros), 0) AS cost_micros").
		Group("provider, model").
		Order("cost_micros DESC").
		Order("total_tokens DESC").
		Order("provider ASC").
		Order("model ASC").
		Scan(&byModel).Error
	if err != nil {
		return UsageTotals{}, nil, err
	}

	return totals, byModel, nil
}

// SummarizeComputeUsage returns org or workspace VM totals and a per-machine-type breakdown.
func SummarizeComputeUsage(tx *gorm.DB, filter UsageReportFilter) (UsageTotals, []UsageByMachineType, error) {
	var totals UsageTotals
	err := computeUsageReportQuery(tx, filter).
		Select(usageSumSelect).
		Scan(&totals).Error
	if err != nil {
		return UsageTotals{}, nil, err
	}

	var byMachine []UsageByMachineType
	err = computeUsageReportQuery(tx, filter).
		Select("machine_type, COALESCE(SUM(duration_seconds), 0) AS duration_seconds, COALESCE(SUM(cost_micros), 0) AS cost_micros").
		Group("machine_type").
		Order("cost_micros DESC").
		Order("duration_seconds DESC").
		Order("machine_type ASC").
		Scan(&byMachine).Error
	if err != nil {
		return UsageTotals{}, nil, err
	}

	return totals, byMachine, nil
}

const workOrderRunUsageGroupKey = `COALESCE(workspace_usage_events.work_order_execution_id, workspace_usage_events.canvas_run_id)`

const workOrderRunUsageSelect = `
	` + workOrderRunUsageGroupKey + ` AS run_id,
	workspace_usage_events.organization_id,
	workspace_usage_events.work_order_execution_id,
	factory_work_orders.id AS work_order_id,
	factory_work_orders.number AS work_order_number,
	factory_work_orders.title AS title,
	MAX(workspace_usage_events.occurred_at) AS last_occurred_at,
	COALESCE(SUM(workspace_usage_events.total_tokens), 0) AS total_tokens,
	COALESCE(SUM(workspace_usage_events.duration_seconds), 0) AS duration_seconds,
	COALESCE(SUM(workspace_usage_events.cost_micros), 0) AS cost_micros,
	COALESCE(SUM(CASE WHEN workspace_usage_events.funding_source = '` + coremodels.UsageFundingSourceHosted + `' AND workspace_usage_events.usage_kind = '` + coremodels.UsageKindModel + `' THEN workspace_usage_events.cost_micros ELSE 0 END), 0) AS hosted_cost_micros,
	COALESCE(SUM(CASE WHEN workspace_usage_events.funding_source = '` + coremodels.UsageFundingSourceBYOK + `' THEN workspace_usage_events.cost_micros ELSE 0 END), 0) AS byok_cost_micros,
	COALESCE(STRING_AGG(DISTINCT CASE WHEN workspace_usage_events.usage_kind = '` + coremodels.UsageKindModel + `' AND workspace_usage_events.funding_source IN ('` + coremodels.UsageFundingSourceHosted + `', '` + coremodels.UsageFundingSourceSubscription + `') THEN workspace_usage_events.provider || '/' || workspace_usage_events.model END, E'\n'), '') AS models,
	COALESCE(STRING_AGG(DISTINCT CASE WHEN workspace_usage_events.usage_kind = '` + coremodels.UsageKindModel + `' AND workspace_usage_events.funding_source = '` + coremodels.UsageFundingSourceBYOK + `' THEN workspace_usage_events.provider || '/' || workspace_usage_events.model END, E'\n'), '') AS byok_models,
	COALESCE(STRING_AGG(DISTINCT CASE WHEN workspace_usage_events.usage_kind = '` + coremodels.UsageKindCompute + `' AND workspace_usage_events.machine_type <> '' THEN workspace_usage_events.machine_type END, E'\n'), '') AS machine_types`

type workOrderRunUsageScanRow struct {
	WorkOrderExecutionID uuid.UUID
	WorkOrderID          uuid.UUID
	WorkOrderNumber      int64
	Title                string
	LastOccurredAt       time.Time
	UserID               *uuid.UUID
	UserName             string
	UserEmail            string
	TotalTokens          int64
	DurationSeconds      int64
	CostMicros           int64
	HostedCostMicros     int64
	BYOKCostMicros       int64
	Models               string
	BYOKModels           string
	MachineTypes         string
}

// Older Cursor executions lack funding metadata. Their runner compute
// still has a matching model event, even in a compute-only report.
const fundingExecutionJoin = `LEFT JOIN workflow_node_executions funding_execution
 ON funding_execution.id = workspace_usage_events.node_execution_id
 AND funding_execution.run_id = workspace_usage_events.canvas_run_id
 LEFT JOIN LATERAL (
   SELECT funding_execution.metadata->>'` + coremodels.CursorFundingOwnerKey + `' AS owner_id,
     workspace_usage_events.provider = '` + coremodels.UsageProviderCursor + `' OR (
       workspace_usage_events.usage_kind = '` + coremodels.UsageKindCompute + `'
       AND funding_execution.metadata->>'` + coremodels.CursorFundingOwnerKey + `' IS NULL
       AND EXISTS (
         SELECT 1 FROM workspace_usage_events model_event
         WHERE model_event.work_order_id = workspace_usage_events.work_order_id
           AND model_event.organization_id = workspace_usage_events.organization_id
           AND model_event.canvas_run_id = workspace_usage_events.canvas_run_id
           AND model_event.node_execution_id = workspace_usage_events.node_execution_id
           AND model_event.provider = '` + coremodels.UsageProviderCursor + `'
       )
     ) AS is_cursor
 ) funding_event ON TRUE`

const spendingUserID = `CASE
 WHEN funding_event.owner_id IS NOT NULL THEN funding_event.owner_id::uuid
 WHEN funding_event.is_cursor THEN NULL
 ELSE factory_work_orders.created_by_id END`

// A task run can also include non-agent steps. Keep one row per run and
// leave the member unknown if the recorded owners conflict.
const runFundingMember = `CASE
 WHEN COUNT(DISTINCT funding_event.owner_id) = 1 THEN MIN(funding_event.owner_id)::uuid
 WHEN BOOL_OR(funding_event.is_cursor OR funding_event.owner_id IS NOT NULL) THEN NULL
  ELSE (SELECT user_id FROM factory_work_order_assignees WHERE work_order_id = runs.work_order_id
       ORDER BY created_at ASC, user_id ASC LIMIT 1)
 END`

func workOrderRunUsageQuery(tx *gorm.DB, filter UsageReportFilter) *gorm.DB {
	filter.TaskOwnerID = nil
	return spendingScopedQuery(tx, filter, false).
		Joins("JOIN factory_work_orders ON factory_work_orders.id = workspace_usage_events.work_order_id").
		Where("workspace_usage_events.work_order_id IS NOT NULL").
		Group(workOrderRunUsageGroupKey + ", workspace_usage_events.organization_id, workspace_usage_events.work_order_execution_id, factory_work_orders.id")
}

func joinRunFundingMember(tx *gorm.DB, runs *gorm.DB, owner *uuid.UUID) *gorm.DB {
	// Match all selected run keys in one pass over the unfiltered ledger.
	funding := tx.Model(&coremodels.WorkspaceUsageEvent{}).
		Select("runs.organization_id, runs.work_order_id, runs.run_id, runs.work_order_execution_id, " + runFundingMember + " AS user_id").
		Joins(`JOIN runs ON workspace_usage_events.organization_id = runs.organization_id
			AND workspace_usage_events.work_order_id = runs.work_order_id
			AND ` + workOrderRunUsageGroupKey + ` = runs.run_id
			AND (workspace_usage_events.work_order_execution_id IS NULL) = (runs.work_order_execution_id IS NULL)`).
		Joins(fundingExecutionJoin).
		Group("runs.organization_id, runs.work_order_id, runs.run_id, runs.work_order_execution_id")
	query := tx.Table(`(WITH runs AS (?)
		SELECT runs.*, funding.user_id FROM runs
		JOIN (?) AS funding ON funding.organization_id = runs.organization_id
			AND funding.work_order_id = runs.work_order_id AND funding.run_id = runs.run_id
			AND funding.work_order_execution_id IS NOT DISTINCT FROM runs.work_order_execution_id) AS runs`, runs, funding)
	if owner != nil {
		query = query.Where("runs.user_id = ?", *owner)
	}
	return query
}

func workOrderRunUsageRowsQuery(tx *gorm.DB, filter UsageReportFilter) *gorm.DB {
	runs := workOrderRunUsageQuery(tx, filter).Select(workOrderRunUsageSelect)
	return joinRunFundingMember(tx, runs, filter.TaskOwnerID).
		Select("runs.*, COALESCE(users.name, '') AS user_name, COALESCE(users.email, '') AS user_email").
		Joins("LEFT JOIN users ON users.id = runs.user_id AND users.organization_id = runs.organization_id").
		Order("runs.last_occurred_at DESC, runs.run_id DESC")
}

// ListWorkOrderRunUsage returns paginated task-run spend from the ledger.
// It does not write usage or change remaining hosted credit.
func ListWorkOrderRunUsage(tx *gorm.DB, filter UsageReportFilter, limit, offset int) ([]WorkOrderRunUsage, int64, error) {
	var total int64
	runs := workOrderRunUsageQuery(tx, filter)
	count := tx.Table("(?) AS runs", runs.Select("1"))
	if filter.TaskOwnerID != nil {
		count = joinRunFundingMember(tx, runs.Select(workOrderRunUsageSelect), filter.TaskOwnerID)
	}
	if err := count.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var rows []workOrderRunUsageScanRow
	err := workOrderRunUsageRowsQuery(tx, filter).
		Limit(limit).
		Offset(offset).
		Scan(&rows).Error
	if err != nil {
		return nil, 0, err
	}

	return workOrderRunUsageRowsFromScan(rows), total, nil
}

// ListAllWorkOrderRunUsage returns every task-run spend row in the ledger for
// the filter's scope, with no date window and no pagination. It backs the
// full-history CSV export; the paginated ListWorkOrderRunUsage stays bound to
// a reporting period and page size for the table.
func ListAllWorkOrderRunUsage(tx *gorm.DB, filter UsageReportFilter) ([]WorkOrderRunUsage, error) {
	filter.Since = time.Time{}
	filter.Until = time.Time{}

	var rows []workOrderRunUsageScanRow
	err := workOrderRunUsageRowsQuery(tx, filter).Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	return workOrderRunUsageRowsFromScan(rows), nil
}

func workOrderRunUsageRowsFromScan(rows []workOrderRunUsageScanRow) []WorkOrderRunUsage {
	result := make([]WorkOrderRunUsage, 0, len(rows))
	for _, row := range rows {
		result = append(result, WorkOrderRunUsage{
			WorkOrderExecutionID: row.WorkOrderExecutionID,
			WorkOrderID:          row.WorkOrderID,
			WorkOrderNumber:      row.WorkOrderNumber,
			Title:                row.Title,
			LastOccurredAt:       row.LastOccurredAt,
			UserID:               row.UserID,
			UserName:             row.UserName,
			UserEmail:            row.UserEmail,
			TotalTokens:          row.TotalTokens,
			DurationSeconds:      row.DurationSeconds,
			CostMicros:           row.CostMicros,
			HostedCostMicros:     row.HostedCostMicros,
			BYOKCostMicros:       row.BYOKCostMicros,
			Models:               splitUsageModelAgg(row.Models),
			BYOKModels:           splitUsageModelAgg(row.BYOKModels),
			MachineTypes:         splitUsageAgg(row.MachineTypes),
		})
	}
	return result
}

func splitUsageAgg(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, "\n")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func splitUsageModelAgg(value string) []string {
	parts := splitUsageAgg(value)
	if len(parts) == 0 {
		return nil
	}
	out := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, part := range parts {
		provider, model, _ := strings.Cut(part, "/")
		if provider != coremodels.UsageProviderCursor {
			model = pricebook.CatalogModelID(model)
		}
		if model == "" {
			continue
		}
		if _, dup := seen[model]; dup {
			continue
		}
		seen[model] = struct{}{}
		out = append(out, model)
	}
	return out
}

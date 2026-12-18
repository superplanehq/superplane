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
		query = query.Joins("LEFT JOIN factory_work_orders ON factory_work_orders.id = workspace_usage_events.work_order_id").
			Joins(usageFundingJoins)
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
	workspace_usage_events.work_order_execution_id,
	` + workOrderRunUsageGroupKey + ` AS run_key,
	workspace_usage_events.organization_id,
	factory_work_orders.id AS work_order_id,
	factory_work_orders.number AS work_order_number,
	factory_work_orders.title AS title,
	MAX(workspace_usage_events.occurred_at) AS last_occurred_at,
	first_assignee.user_id AS assignee_id,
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

// First assignee by assignment time, then user id. This is the owner for
// runs without Grok Build usage.
const firstWorkOrderAssigneeJoin = `LEFT JOIN LATERAL (
	SELECT user_id
	FROM factory_work_order_assignees
	WHERE work_order_id = factory_work_orders.id
	ORDER BY created_at ASC, user_id ASC
	LIMIT 1
) first_assignee ON TRUE`

func workOrderRunUsageQuery(tx *gorm.DB, filter UsageReportFilter) *gorm.DB {
	filter.TaskOwnerID = nil
	return spendingScopedQuery(tx, filter, false).
		Joins("JOIN factory_work_orders ON factory_work_orders.id = workspace_usage_events.work_order_id").
		Where("workspace_usage_events.work_order_id IS NOT NULL")
}

const workOrderRunUsageGroupBy = workOrderRunUsageGroupKey + `, workspace_usage_events.work_order_execution_id, workspace_usage_events.organization_id, factory_work_orders.id, first_assignee.user_id`

const usageFundingJoins = `LEFT JOIN workflow_node_executions execution
	ON execution.id = workspace_usage_events.node_execution_id AND execution.run_id = workspace_usage_events.canvas_run_id
 LEFT JOIN workflow_runs run ON run.id = workspace_usage_events.canvas_run_id
	AND workspace_usage_events.usage_kind = '` + coremodels.UsageKindCompute + `'
	AND workspace_usage_events.provider = '` + coremodels.UsageProviderRunner + `'
 LEFT JOIN workflow_versions version ON version.id = run.version_id`

const usageIsGrokBuild = `(workspace_usage_events.provider = '` + coremodels.UsageProviderCursor + `'
	OR execution.metadata->'` + coremodels.CursorFundingOwnerKey + `' IS NOT NULL
	OR COALESCE(execution.metadata->>'` + coremodels.CanvasNodeExecutionFrozenComponentKey + `' = '` + coremodels.CursorRunnerComponent + `',
		version.nodes @> jsonb_build_array(jsonb_build_object(
			'id', workspace_usage_events.node_id, 'ref', jsonb_build_object('component', jsonb_build_object('name', '` + coremodels.CursorRunnerComponent + `'))
		)), false))`

const usageFundingOwner = `CASE WHEN execution.metadata->>'` + coremodels.CursorFundingOwnerKey + `'
	~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
	THEN execution.metadata->>'` + coremodels.CursorFundingOwnerKey + `'
 END`

const spendingUserID = `CASE WHEN ` + usageIsGrokBuild + ` THEN (` + usageFundingOwner + `)::uuid
 ELSE factory_work_orders.created_by_id END`

// Look up funding for the whole run, even when filters hide some usage events.
// A Grok Build event without metadata or with conflicting owners has no member.
const runFundingMemberJoin = `LEFT JOIN LATERAL (
	SELECT CASE
		WHEN BOOL_OR(is_grok_build AND owner_id IS NULL) THEN NULL
		WHEN COUNT(DISTINCT owner_id) = 1 THEN MIN(owner_id)::uuid
		WHEN BOOL_OR(is_grok_build) THEN NULL
		ELSE runs.assignee_id
	END AS user_id
	FROM (
		SELECT ` + usageIsGrokBuild + ` AS is_grok_build, ` + usageFundingOwner + ` AS owner_id
		FROM workspace_usage_events
		` + usageFundingJoins + `
		WHERE workspace_usage_events.organization_id = runs.organization_id
			AND workspace_usage_events.work_order_id = runs.work_order_id
			AND ` + workOrderRunUsageGroupKey + ` = runs.run_key
			AND (workspace_usage_events.work_order_execution_id IS NULL) = (runs.work_order_execution_id IS NULL)
	) AS funding
) AS run_member ON TRUE`

func workOrderRunUsageRowsQuery(tx *gorm.DB, filter UsageReportFilter, limit, offset int) *gorm.DB {
	runs := workOrderRunUsageQuery(tx, filter).
		Joins(firstWorkOrderAssigneeJoin).
		Select(workOrderRunUsageSelect).
		Group(workOrderRunUsageGroupBy)
	if filter.TaskOwnerID == nil {
		runs = runs.Order("last_occurred_at DESC, run_key DESC").Limit(limit).Offset(offset)
	}
	rows := tx.Table("(?) AS runs", runs).
		Select("runs.*, users.id AS user_id, COALESCE(users.name, '') AS user_name, COALESCE(users.email, '') AS user_email").
		Joins(runFundingMemberJoin).
		Joins("LEFT JOIN users ON users.id = run_member.user_id AND users.organization_id = runs.organization_id").
		Order("runs.last_occurred_at DESC, runs.run_key DESC")
	if filter.TaskOwnerID != nil {
		rows = rows.Where("users.id = ?", *filter.TaskOwnerID).Limit(limit).Offset(offset)
	}
	return rows
}

// ListWorkOrderRunUsage returns paginated task-run spend from the ledger.
// It does not write usage or change remaining hosted credit.
func ListWorkOrderRunUsage(tx *gorm.DB, filter UsageReportFilter, limit, offset int) ([]WorkOrderRunUsage, int64, error) {
	var total int64
	runs := workOrderRunUsageQuery(tx, filter).
		Select("1").
		Group(workOrderRunUsageGroupKey + ", workspace_usage_events.work_order_execution_id, workspace_usage_events.organization_id, factory_work_orders.id")
	count := tx.Table("(?) AS runs", runs)
	if filter.TaskOwnerID != nil {
		count = tx.Table("(?) AS runs", workOrderRunUsageRowsQuery(tx, filter, -1, 0))
	}
	if err := count.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var rows []workOrderRunUsageScanRow
	err := workOrderRunUsageRowsQuery(tx, filter, limit, offset).Scan(&rows).Error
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
	err := workOrderRunUsageRowsQuery(tx, filter, -1, 0).
		Scan(&rows).Error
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

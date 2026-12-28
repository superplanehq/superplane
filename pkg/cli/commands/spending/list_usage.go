package spending

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
)

type usageFilter struct {
	flag, description string
	apply             func(openapi_client.ApiSpendingListUsageRequest, string) openapi_client.ApiSpendingListUsageRequest
}

var usageFilters = []usageFilter{
	{"from", "inclusive UTC date or RFC 3339 timestamp (default: 30 days before --to)", openapi_client.ApiSpendingListUsageRequest.From},
	{"to", "exclusive UTC date or RFC 3339 timestamp (default: current time)", openapi_client.ApiSpendingListUsageRequest.To},
	{"organization", "organization UUID", openapi_client.ApiSpendingListUsageRequest.Organization},
	{"provider", "stored provider name", openapi_client.ApiSpendingListUsageRequest.Provider},
	{"model", "stored model name", openapi_client.ApiSpendingListUsageRequest.Model},
	{"funding-source", "hosted, byok, or subscription", openapi_client.ApiSpendingListUsageRequest.FundingSource},
	{"run-id", "run UUID", openapi_client.ApiSpendingListUsageRequest.RunId},
	{"node-execution-id", "node execution UUID", openapi_client.ApiSpendingListUsageRequest.NodeExecutionId},
	{"cursor", "next cursor from the previous page", openapi_client.ApiSpendingListUsageRequest.Cursor},
}

type listUsageCommand struct {
	limit int32
}

func newListUsageCommand(options core.BindOptions) *cobra.Command {
	handler := &listUsageCommand{}
	cmd := &cobra.Command{Use: "list-usage", Short: "List recorded model usage events", Args: requireInstallation}
	for _, filter := range usageFilters {
		cmd.Flags().String(filter.flag, "", filter.description)
	}
	cmd.Flags().Int32Var(&handler.limit, "limit", 50, "events per page (1–100)")
	core.Bind(cmd, handler, options)
	return cmd
}

func (c *listUsageCommand) Execute(ctx core.CommandContext) error {
	request := ctx.API.SpendingAPI.SpendingListUsage(ctx.Context)
	for _, filter := range usageFilters {
		if ctx.Cmd.Flags().Changed(filter.flag) {
			value, _ := ctx.Cmd.Flags().GetString(filter.flag)
			request = filter.apply(request, value)
		}
	}
	if ctx.Cmd.Flags().Changed("limit") {
		request = request.Limit(c.limit)
	}
	response, _, err := request.Execute()
	if err != nil {
		return err
	}
	page := usagePage{From: response.From, To: response.To, NextCursor: response.GetNextCursor(), Events: make([]map[string]any, 0, len(response.Events))}
	for _, event := range response.Events {
		row, err := usageEventForOutput(event)
		if err != nil {
			return err
		}
		page.Events = append(page.Events, row)
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(page)
	}
	return ctx.Renderer.RenderText(page.renderText)
}

type usagePage struct {
	Events     []map[string]any `json:"events"`
	From       *time.Time       `json:"from"`
	To         *time.Time       `json:"to"`
	NextCursor string           `json:"nextCursor,omitempty"`
}

func usageEventForOutput(event openapi_client.SpendingModelUsageEvent) (map[string]any, error) {
	row, err := event.ToMap()
	if err != nil {
		return nil, err
	}
	// Protobuf JSON uses decimal strings for int64. Parse without floating point.
	for _, field := range []string{
		"inputTokens", "outputTokens", "cacheReadTokens", "cacheWriteTokens", "reasoningTokens", "totalTokens",
		"providerCostMicros", "recordedCostMicros", "billedCostMicros",
	} {
		raw, ok := row[field].(*string)
		if !ok || raw == nil {
			continue
		}
		count, err := strconv.ParseInt(*raw, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid %s in usage response: %w", field, err)
		}
		row[field] = count
	}
	return row, nil
}

func (p usagePage) renderText(stdout io.Writer) error {
	columns := []struct{ key, label string }{
		{"id", "EVENT"}, {"organizationId", "ORGANIZATION"}, {"workspaceId", "WORKSPACE"},
		{"runId", "RUN"}, {"nodeExecutionId", "NODE EXECUTION"}, {"occurredAt", "OCCURRED (UTC)"}, {"createdAt", "CREATED (UTC)"},
		{"provider", "PROVIDER"}, {"model", "MODEL"}, {"fundingSource", "FUNDING"},
		{"inputTokens", "INPUT"}, {"outputTokens", "OUTPUT"}, {"cacheReadTokens", "CACHE READ"},
		{"cacheWriteTokens", "CACHE WRITE"}, {"reasoningTokens", "REASONING"}, {"totalTokens", "TOTAL"},
		{"currency", "CURRENCY"}, {"providerCostMicros", "PROVIDER MICROS"},
		{"recordedCostMicros", "RECORDED MICROS"}, {"billedCostMicros", "BILLED MICROS"},
		{"priceBookVersion", "PRICE BOOK"}, {"costSource", "COST SOURCE"},
	}
	writer := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	cells := make([]string, len(columns))
	for i, column := range columns {
		cells[i] = column.label
	}
	if _, err := fmt.Fprintln(writer, strings.Join(cells, "\t")); err != nil {
		return err
	}
	for _, event := range p.Events {
		for i, column := range columns {
			cells[i] = usageCell(event[column.key])
		}
		if _, err := fmt.Fprintln(writer, strings.Join(cells, "\t")); err != nil {
			return err
		}
	}
	if err := writer.Flush(); err != nil {
		return err
	}
	if p.NextCursor != "" {
		_, err := fmt.Fprintln(stdout, "Next cursor:", p.NextCursor)
		return err
	}
	return nil
}

func usageCell(value any) string {
	switch v := value.(type) {
	case *string:
		return usageTextCellEscaper.Replace(*v)
	case *time.Time:
		return v.UTC().Format(time.RFC3339Nano)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return "-"
	}
}

var usageTextCellEscaper = strings.NewReplacer("\t", `\t`, "\n", `\n`, "\r", `\r`, "\x1b", `\x1b`)

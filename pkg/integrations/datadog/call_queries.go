package datadog

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/superplanehq/superplane/pkg/core"
)

const maxQueryWindow = 30 * 24 * time.Hour

var (
	eventSchema = resourceSchema("DatadogEvent", core.ObjectCallSchema("", object{
		"title": stringSchema, "timestamp": numberSchema, "tags": arraySchema(stringSchema),
		"message": stringSchema, "service": stringSchema, "host": stringSchema,
	}))
	logSchema = resourceSchema("DatadogLog", core.ObjectCallSchema("", object{
		"timestamp": stringSchema, "message": stringSchema, "service": stringSchema,
		"host": stringSchema, "status": stringSchema, "tags": arraySchema(stringSchema),
	}))
)

func searchAction(name, description, path, resultKey string, itemSchema object) runnerAction {
	fromField, toField := text("from", true), text("to", true)
	fromField.Description, toField.Description = "Start time in RFC 3339 format.", "End time in RFC 3339 format."
	inputFields := fields{fromField, toField, text("query", true), text("cursor", false), boundedInt("limit", 1, 100)}
	output := core.ObjectCallSchema("", object{resultKey: arraySchema(itemSchema), "nextCursor": stringSchema, "partial": boolSchema}, resultKey, "nextCursor", "partial")
	return runnerAction{name, description, inputFields, core.ActionCallDefinition{ReadOnly: true, OutputSchema: output}, func(c *Client, input object) (any, error) {
		from, fromErr := time.Parse(time.RFC3339, input["from"].(string))
		to, toErr := time.Parse(time.RFC3339, input["to"].(string))
		if fromErr != nil || toErr != nil || !to.After(from) || to.Sub(from) > maxQueryWindow {
			return nil, invalidInput("Enter an increasing RFC 3339 time range of at most 30 days.")
		}
		limit, err := integerInput(input, "limit", 50)
		if err != nil {
			return nil, err
		}
		query := url.Values{
			"filter[from]": {from.UTC().Format(time.RFC3339Nano)}, "filter[to]": {to.UTC().Format(time.RFC3339Nano)},
			"filter[query]": {input["query"].(string)}, "page[limit]": {strconv.Itoa(limit)}, "sort": {"timestamp"},
		}
		if resultKey == "events" {
			query.Set("filter[from]", strconv.FormatInt(from.UnixMilli(), 10))
			query.Set("filter[to]", strconv.FormatInt(to.UnixMilli(), 10))
		}
		if cursor, _ := input["cursor"].(string); cursor != "" {
			query.Set("page[cursor]", cursor)
		}
		var response struct {
			Data []object
			Meta struct {
				Page     struct{ After string }
				Status   string
				Warnings []object
			}
		}
		if err := c.runnerRequest(http.MethodGet, path, query, nil, &response); err != nil {
			return nil, err
		}
		if response.Meta.Status == "error" || response.Meta.Status == "failed" {
			return nil, errors.New("Datadog did not finish the search")
		}
		if response.Data == nil {
			response.Data = []object{}
		}
		return object{resultKey: response.Data, "nextCursor": response.Meta.Page.After,
			"partial": response.Meta.Status == "timeout" || len(response.Meta.Warnings) > 0}, nil
	}}
}

func metricsAction() runnerAction {
	from, to := boundedInt("from", 0, 253402300799), boundedInt("to", 0, 253402300799)
	from.Required, to.Required = true, true
	from.Description, to.Description = "Start time in Unix seconds.", "End time in Unix seconds."
	series := core.ObjectCallSchema("DatadogMetricSeries", object{
		"metric": stringSchema, "scope": stringSchema, "display_name": stringSchema,
		"pointlist": arraySchema(arraySchema(object{"anyOf": []object{numberSchema, {"type": "null"}}})),
	})
	output := core.ObjectCallSchema("DatadogMetricsResult", object{"series": arraySchema(series)}, "series")
	return runnerAction{"queryMetrics", "Query metric series for a time range of at most 30 days.", fields{from, to, text("query", true)}, core.ActionCallDefinition{ReadOnly: true, OutputSchema: output}, func(c *Client, input object) (any, error) {
		start, startErr := integerInput(input, "from", 0)
		end, endErr := integerInput(input, "to", 0)
		if startErr != nil || endErr != nil || end <= start || end-start > int(maxQueryWindow/time.Second) {
			return nil, invalidInput("Enter an increasing range in Unix seconds of at most 30 days.")
		}
		query := url.Values{"from": {strconv.Itoa(start)}, "to": {strconv.Itoa(end)}, "query": {input["query"].(string)}}
		var response struct {
			Series []object
			Status string
			Error  string
		}
		if err := c.runnerRequest(http.MethodGet, "/api/v1/query", query, nil, &response); err != nil {
			return nil, err
		}
		if response.Error != "" || (response.Status != "" && response.Status != "ok") {
			return nil, errors.New("Datadog could not complete the metric query")
		}
		if response.Series == nil {
			response.Series = []object{}
		}
		return object{"series": response.Series}, nil
	}}
}

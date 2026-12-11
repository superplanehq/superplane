package datadog

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestRunnerUpdateDowntimePreservesFieldPresence(t *testing.T) {
	id := "7a883cae-76db-4d82-8606-6d8af3520ba8"
	result, requests, err := runDatadogAction(t, "updateDowntime", map[string]any{
		"id": id, "mute_first_recovery_notification": false, "notify_end_states": []any{},
	}, http.StatusOK, `{"data":{"id":"`+id+`","type":"downtime","attributes":{"status":"active"}}}`)
	require.NoError(t, err)
	require.Len(t, requests, 1)
	require.Equal(t, http.MethodPatch, requests[0].Method)
	require.Equal(t, "/api/v2/downtime/"+id, requests[0].URL.Path)
	body, err := io.ReadAll(requests[0].Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"data":{"id":"`+id+`","type":"downtime","attributes":{"mute_first_recovery_notification":false,"notify_end_states":[]}}}`, string(body))
	require.Equal(t, id, result.(map[string]any)["id"])
}

func TestRunnerSearchLogsReturnsCursor(t *testing.T) {
	result, requests, err := runDatadogAction(t, "searchLogs", map[string]any{
		"from": "2026-12-01T10:00:00Z", "to": "2026-12-01T11:00:00Z", "query": "service:api", "cursor": "last+page",
	}, http.StatusOK, `{"data":[{"id":"log-1","type":"log","attributes":{"message":"hello"}}],"meta":{"page":{"after":"next+page"}}}`)
	require.NoError(t, err)
	require.Len(t, requests, 1)
	require.Equal(t, "last+page", requests[0].URL.Query().Get("page[cursor]"))
	require.Equal(t, "service:api", requests[0].URL.Query().Get("filter[query]"))
	require.Equal(t, "next+page", result.(map[string]any)["nextCursor"])
}

func TestRunnerDatadogReadContracts(t *testing.T) {
	for _, tc := range []struct {
		action, path, queryKey, queryValue, response, result string
		input                                                object
	}{
		{"searchEvents", "/api/v2/events", "filter[from]", "1796119200000", `{"data":[{"id":"event-42"}],"meta":{"status":"timeout"}}`, `{"events":[{"id":"event-42"}],"nextCursor":"","partial":true}`, object{"from": "2026-12-01T10:00:00Z", "to": "2026-12-01T11:00:00Z", "query": "service:api"}},
		{"queryMetrics", "/api/v1/query", "from", "1796119200", `{"status":"ok","series":[{"metric":"system.load.1","pointlist":[[1796119200000,null]]}]}`, `{"series":[{"metric":"system.load.1","pointlist":[[1796119200000,null]]}]}`, object{"from": float64(1796119200), "to": float64(1796122800), "query": "avg:system.load.1{*}"}},
		{"listMonitors", "/api/v1/monitor", "page", "3", `[{"id":42}]`, `{"monitors":[{"id":"42"}],"next":4,"hasMore":true}`, object{"page": 3, "limit": 1}},
		{"listDowntimes", "/api/v2/downtime", "current_only", "false", `{"data":[{"id":"downtime"}]}`, `{"downtimes":[{"id":"downtime"}],"next":4,"hasMore":true}`, object{"current_only": false, "offset": 3, "limit": 1}},
		{"listIncidents", "/api/v2/incidents", "page[size]", "5", `{"data":[{"id":"incident"}]}`, `{"incidents":[{"id":"incident"}],"hasMore":false}`, object{"limit": 5}},
		{"listHosts", "/api/v1/hosts", "start", "20", `{"host_list":[{"host_name":"worker"}],"total_matching":21}`, `{"hosts":[{"host_name":"worker"}],"hasMore":false}`, object{"offset": 20, "limit": 1}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			result, requests, err := runDatadogAction(t, tc.action, tc.input, http.StatusOK, tc.response)
			require.NoError(t, err)
			require.Len(t, requests, 1)
			require.Equal(t, http.MethodGet, requests[0].Method)
			require.Equal(t, tc.path, requests[0].URL.Path)
			require.Equal(t, tc.queryValue, requests[0].URL.Query().Get(tc.queryKey))
			encoded, err := json.Marshal(result)
			require.NoError(t, err)
			require.JSONEq(t, tc.result, string(encoded))
		})
	}
}

func TestRunnerCreateEventReturnsAcceptanceAndUsesEventUIDForReads(t *testing.T) {
	const uid = "event-123"
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		{StatusCode: http.StatusAccepted, Body: io.NopCloser(strings.NewReader(`{"data":{"attributes":{"attributes":{"evt":{"uid":"event-123"}}}}}`))},
	}}
	action := &CreateEvent{}
	call := core.ActionCallContext{
		Context: t.Context(), Configuration: object{"title": "Deployment", "text": "Ready", "alertType": "warning", "priority": "low", "tags": "env:test"},
		HTTP: httpContext, Integration: &contexts.IntegrationContext{Configuration: object{"site": "datadoghq.com", "apiKey": "test-api-key", "appKey": "test-app-key"}},
	}
	call, err := call.Prepare(action, action.CallDefinition())
	require.NoError(t, err)
	receipt, err := action.Call(call)
	require.NoError(t, err)
	require.Equal(t, object{"id": uid, "accepted": true}, receipt)
	require.Len(t, httpContext.Requests, 1)
	request := httpContext.Requests[0]
	require.Equal(t, "https://event-management-intake.datadoghq.com/api/v2/events", request.URL.String())
	body, err := io.ReadAll(request.Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"data":{"type":"event","attributes":{"title":"Deployment","message":"Ready","category":"alert","attributes":{"status":"warn","priority":"5"},"tags":["env:test"]}}}`, string(body))
	input := object{"id": receipt.(object)["id"]}
	_, requests, err := runDatadogAction(t, "getEvent", input, http.StatusNotFound, "private response")
	var providerError *APIError
	require.ErrorAs(t, err, &providerError)
	require.Equal(t, http.StatusNotFound, providerError.StatusCode)
	require.Empty(t, providerError.Body)
	require.Equal(t, "/api/v2/events/"+uid, requests[0].URL.Path)
	result, _, err := runDatadogAction(t, "getEvent", input, http.StatusOK, `{"data":{"type":"event","id":"event-123","attributes":{"message":"Ready"}}}`)
	require.NoError(t, err)
	require.Equal(t, "Ready", result.(object)["attributes"].(object)["message"])
}

func TestRunnerDatadogResourceContracts(t *testing.T) {
	const id = "7a883cae-76db-4d82-8606-6d8af3520ba8"
	for _, tc := range []struct {
		action, method, path, payload, reply string
		input                                object
	}{
		{"createMonitor", "POST", "/api/v1/monitor", `{"name":"Load","type":"query alert","query":"avg(last_5m):avg:system.load.1{*} > 2"}`, `{"id":9007199254740993,"overall_state":"OK"}`, object{"name": "Load", "type": "query alert", "query": "avg(last_5m):avg:system.load.1{*} > 2"}},
		{"deleteMonitor", "DELETE", "/api/v1/monitor/42", "", "", object{"id": "42"}},
		{"muteMonitor", "POST", "/api/v2/downtime", `{"data":{"type":"downtime","attributes":{"monitor_identifier":{"monitor_id":42},"scope":"*"}}}`, `{"data":{"id":"` + id + `","attributes":{"status":"scheduled"}}}`, object{"monitorId": "42"}},
		{"getDowntime", "GET", "/api/v2/downtime/" + id, "", `{"data":{"id":"` + id + `","attributes":{"status":"active"}}}`, object{"id": id}},
		{"unmuteMonitor", "DELETE", "/api/v2/downtime/" + id, "", "", object{"id": id}},
		{"createIncident", "POST", "/api/v2/incidents", `{"data":{"type":"incidents","attributes":{"title":"API access","customer_impacted":false,"is_test":true}}}`, `{"data":{"id":"` + id + `","attributes":{"title":"API access"}}}`, object{"title": "API access", "customer_impacted": false, "is_test": true}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			status := http.StatusOK
			if tc.reply == "" {
				status = http.StatusNoContent
			}
			result, requests, err := runDatadogAction(t, tc.action, tc.input, status, tc.reply)
			require.NoError(t, err)
			require.Len(t, requests, 1)
			require.Equal(t, tc.method, requests[0].Method)
			require.Equal(t, tc.path, requests[0].URL.Path)
			if tc.payload != "" {
				body, err := io.ReadAll(requests[0].Body)
				require.NoError(t, err)
				require.JSONEq(t, tc.payload, string(body))
			}
			value := result.(object)
			switch tc.action {
			case "deleteMonitor":
				require.Equal(t, object{"id": "42", "deleted": true}, value)
			case "unmuteMonitor":
				require.Equal(t, object{"id": id, "canceled": true}, value)
			case "createMonitor":
				require.Equal(t, "9007199254740993", value["id"])
			case "muteMonitor":
				require.Equal(t, "scheduled", value["attributes"].(object)["status"])
			case "getDowntime":
				require.Equal(t, "active", value["attributes"].(object)["status"])
			}
		})
	}
}

func TestRunnerDatadogRejectsInvalidInputBeforeProviderRequests(t *testing.T) {
	for _, tc := range []struct {
		action string
		input  object
	}{
		{"getMonitor", object{"id": "42/../43"}},
		{"unmuteMonitor", object{"id": "*"}},
		{"updateMonitor", object{"id": "42"}},
		{"updateMonitor", object{"id": "42", "options": `{"new_group_delay":0}`}},
		{"queryMetrics", object{"query": "avg:system.load.1{*}", "from": 1, "to": 1}},
		{"listMonitors", object{"limit": 2.5}},
	} {
		t.Run(tc.action, func(t *testing.T) {
			_, requests, err := runDatadogAction(t, tc.action, tc.input, http.StatusInternalServerError, "unexpected request")
			require.Error(t, err)
			require.Empty(t, requests)
		})
	}
}

func TestRunnerMonitorOptionUpdateRetainsUnrelatedOptions(t *testing.T) {
	input := object{"id": "42", "options": object{"include_tags": false, "new_group_delay": 0, "renotify_statuses": []any{}, "thresholds": object{"warning": 2}}}
	result, requests, err := runDatadogAction(t, "updateMonitor", input, http.StatusOK,
		`{"id":42,"options":{"include_tags":true,"new_group_delay":60,"notify_audit":true,"thresholds":{"critical":3,"warning":1},"renotify_statuses":["alert"]}}`,
		`{"id":42,"options":{"include_tags":false,"new_group_delay":0,"notify_audit":true,"thresholds":{"critical":3,"warning":2},"renotify_statuses":[]}}`)
	require.NoError(t, err)
	require.Len(t, requests, 2)
	require.Equal(t, http.MethodGet, requests[0].Method)
	require.Equal(t, http.MethodPut, requests[1].Method)
	body, err := io.ReadAll(requests[1].Body)
	require.NoError(t, err)
	require.JSONEq(t, `{"options":{"include_tags":false,"new_group_delay":0,"notify_audit":true,"thresholds":{"critical":3,"warning":2},"renotify_statuses":[]}}`, string(body))
	require.Equal(t, "42", result.(object)["id"])
}

func runDatadogAction(t *testing.T, method string, input map[string]any, status int, bodies ...string) (any, []*http.Request, error) {
	t.Helper()
	for _, action := range (&Datadog{}).RunnerActions() {
		if action.Name() != "datadog."+method {
			continue
		}
		httpContext := &contexts.HTTPContext{}
		for _, body := range bodies {
			httpContext.Responses = append(httpContext.Responses, &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))})
		}
		call := core.ActionCallContext{
			Context: context.Background(), Configuration: input, HTTP: httpContext,
			WithResourceLock: func(_ string, run func(core.HTTPContext) (any, error)) (any, error) {
				return run(httpContext)
			},
			Integration: &contexts.IntegrationContext{Configuration: map[string]any{
				"site": "datadoghq.com", "apiKey": "test-api-key", "appKey": "test-app-key",
			}},
		}
		call, err := call.Prepare(action, action.CallDefinition())
		if err != nil {
			return nil, nil, err
		}
		result, err := action.Call(call)
		return result, httpContext.Requests, err
	}
	t.Fatalf("Datadog action %s is missing", method)
	return nil, nil, nil
}

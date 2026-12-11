package pagerduty

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/test/support/contexts"
)

type callTransport func(*http.Request) (*http.Response, error)

func (fn callTransport) Do(req *http.Request) (*http.Response, error) { return fn(req) }

func TestIncidentCallableUpdates(t *testing.T) {
	for _, tc := range []struct{ name, input, payload string }{
		{"updateIncident", `{"description":"","assignees":[]}`, `{"incident":{"type":"incident_reference","body":{"type":"incident_body","details":""},"assignments":[]}}`},
		{"acknowledgeIncident", `{}`, `{"incident":{"type":"incident_reference","status":"acknowledged"}}`},
		{"resolveIncident", `{"resolution":"Fixed"}`, `{"incident":{"type":"incident_reference","status":"resolved","resolution":"Fixed"}}`},
		{"escalateIncident", `{}`, `{"incident":{"type":"incident_reference","escalation_level":2}}`},
		{"assignIncident", `{"assignees":["PUSER"]}`, `{"incident":{"type":"incident_reference","assignments":[{"assignee":{"id":"PUSER","type":"user_reference"}}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var input map[string]any
			require.NoError(t, json.Unmarshal([]byte(tc.input), &input))
			input["incidentId"], input["fromEmail"] = "PINC", "oncall@example.com"
			result, err := invokePagerDuty(t, tc.name, input, func(req *http.Request) (*http.Response, error) {
				require.Equal(t, http.MethodPut, req.Method)
				require.Equal(t, "/incidents/PINC", req.URL.Path)
				require.Equal(t, "oncall@example.com", req.Header.Get("From"))
				body, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.JSONEq(t, tc.payload, string(body))
				return pagerDutyResponse(200, `{"incident":{"id":"PINC","title":"Database alert"}}`), nil
			})
			require.NoError(t, err)
			assertCallJSON(t, `{"incident":{"id":"PINC","title":"Database alert"}}`, result)
		})
	}
}

func TestPagerDutyCallablePagination(t *testing.T) {
	result, err := invokePagerDuty(t, "listIncidents", map[string]any{"services": []any{"A&B"}, "offset": 0, "limit": 1, "total": false}, func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "api.eu.pagerduty.com", req.URL.Host)
		require.Equal(t, "Token token=test-token", req.Header.Get("Authorization"))
		require.Equal(t, []string{"triggered", "acknowledged"}, req.URL.Query()["statuses[]"])
		require.Equal(t, []string{"A&B"}, req.URL.Query()["service_ids[]"])
		require.Equal(t, "0", req.URL.Query().Get("offset"))
		require.Equal(t, "false", req.URL.Query().Get("total"))
		return pagerDutyResponse(200, `{"incidents":[{"id":"PINC","urgency":"high"}],"limit":1,"offset":0,"more":true,"total":null}`), nil
	})
	require.NoError(t, err)
	assertCallJSON(t, `{"incidents":[{"id":"PINC","urgency":"high"}],"limit":1,"offset":0,"more":true,"nextOffset":1}`, result)
}

func TestPagerDutyMaintenanceWindowWrites(t *testing.T) {
	start := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	end := start.Add(time.Hour)
	for _, tc := range []struct {
		name, verb, path, payload, response, result string
		input                                       map[string]any
		status                                      int
	}{
		{"createMaintenanceWindow", "POST", "/maintenance_windows", `{"maintenance_window":{"type":"maintenance_window","services":[{"id":"PSVC","type":"service_reference"}],"start_time":"` + start.Format(time.RFC3339) + `","end_time":"` + end.Format(time.RFC3339) + `"}}`, `{"maintenance_window":{"id":"PMW"}}`, `{"maintenance_window":{"id":"PMW"}}`,
			map[string]any{"fromEmail": "oncall@example.com", "startTime": start.Format(time.RFC3339), "endTime": end.Format(time.RFC3339), "services": []any{"PSVC"}}, 201},
		{"updateMaintenanceWindow", "PUT", "/maintenance_windows/PMW", `{"maintenance_window":{"type":"maintenance_window","description":""}}`, `{"maintenance_window":{"id":"PMW","description":""}}`, `{"maintenance_window":{"id":"PMW","description":""}}`,
			map[string]any{"maintenanceWindowId": "PMW", "description": ""}, 200},
		{"deleteMaintenanceWindow", "DELETE", "/maintenance_windows/PMW", "", "", `{"maintenanceWindowId":"PMW"}`, map[string]any{"maintenanceWindowId": "PMW"}, 204},
		{"deleteMaintenanceWindow", "DELETE", "/maintenance_windows/PMW", "", `{"error":{"message":"secret provider details"}}`, "", map[string]any{"maintenanceWindowId": "PMW"}, 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			result, err := invokePagerDuty(t, tc.name, tc.input, func(req *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, tc.verb, req.Method)
				require.Equal(t, tc.path, req.URL.Path)
				if tc.verb == "POST" {
					require.Equal(t, "oncall@example.com", req.Header.Get("From"))
				}
				if tc.payload != "" {
					body, err := io.ReadAll(req.Body)
					require.NoError(t, err)
					require.JSONEq(t, tc.payload, string(body))
				} else {
					require.Nil(t, req.Body)
				}
				return pagerDutyResponse(tc.status, tc.response), nil
			})
			require.Equal(t, 1, calls)
			if tc.status == 405 {
				var apiError *APIError
				require.ErrorAs(t, err, &apiError)
				require.Equal(t, 405, apiError.StatusCode)
				require.NotContains(t, err.Error(), "secret provider details")
				return
			}
			require.NoError(t, err)
			assertCallJSON(t, tc.result, result)
		})
	}
}

func TestPagerDutyRejectsInvalidInputBeforeHTTP(t *testing.T) {
	for _, tc := range []struct{ method, input string }{
		{"updateIncident", `{"incidentId":"PINC","fromEmail":"oncall@example.com"}`},
		{"updateIncident", `{"incidentId":"PINC","title":" "}`},
		{"updateIncident", `{"incidentId":"PINC","urgency":"critical"}`},
		{"getIncident", `{"incidentId":"../other"}`},
		{"createIncident", `{"title":"Alert","service":"PSVC","fromEmail":"not an email"}`},
		{"listIncidents", `{"offset":0.5}`},
		{"snoozeIncident", `{"incidentId":"PINC","duration":0}`},
		{"updateMaintenanceWindow", `{"maintenanceWindowId":"PMW","services":[]}`},
		{"updateMaintenanceWindow", `{"maintenanceWindowId":"PMW","endTime":"invalid"}`},
		{"getResponderRequest", `{"incidentId":"PINC"}`},
	} {
		t.Run(tc.method+tc.input, func(t *testing.T) {
			var input map[string]any
			require.NoError(t, json.Unmarshal([]byte(tc.input), &input))
			_, err := invokePagerDuty(t, tc.method, input, func(*http.Request) (*http.Response, error) {
				t.Fatal("invalid input reached PagerDuty")
				return nil, nil
			})
			require.Error(t, err)
		})
	}
}

func TestPagerDutyResponderRequestLifecycle(t *testing.T) {
	const ref = `{"id":"PREQ","responder_request_targets":[{"responder_request_target":{"type":"user","id":"PU1","incidents_responders":[{"state":"pending","user":{"id":"PU1"}}]}}]}`
	targets := []any{map[string]any{"id": "PU1", "type": "user_reference"}, map[string]any{"id": "PU2", "type": "user_reference"}}
	mute := map[string]any{"incidentId": "PINC", "requesterId": "PUSER", "targets": targets}
	start := map[string]any{"incidentId": "PINC", "requesterId": "PUSER", "message": "Please assist", "targets": targets}
	result, err := invokePagerDuty(t, "requestResponders", start, func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodPost, req.Method)
		require.Equal(t, "/incidents/PINC/responder_requests", req.URL.Path)
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.JSONEq(t, `{"requester_id":"PUSER","message":"Please assist","responder_request_targets":[{"responder_request_target":{"id":"PU1","type":"user_reference"}},{"responder_request_target":{"id":"PU2","type":"user_reference"}}]}`, string(body))
		return pagerDutyResponse(200, `{"responder_request":`+ref+`}`), nil
	})
	require.NoError(t, err)
	assertCallJSON(t, `{"incidentId":"PINC","responderRequestId":"PREQ","accepted":true,"responder_request":`+ref+`}`, result)
	for _, tc := range []struct{ providerState, observed string }{
		{``, `{"incidentId":"PINC","observation":"unavailable","incidents_responders":[]}`},
		{`,"responder_requests":[{"id":"OTHER"}]`, `{"incidentId":"PINC","observation":"unmatched","incidents_responders":[]}`},
		{`,"responder_requests":[` + ref + `]`, `{"incidentId":"PINC","observation":"matched","responder_request":` + ref + `,"incidents_responders":[]}`},
		{`,"responder_requests":[{"id":"PREQ"}],"incidents_responders":[{"state":"joined","responder_request_id":"PREQ"},{"state":"declined","responder_request_id":"OTHER"}]`,
			`{"incidentId":"PINC","observation":"matched","responder_request":{"id":"PREQ"},"incidents_responders":[{"state":"joined","responder_request_id":"PREQ"}]}`},
	} {
		result, err := invokePagerDuty(t, "getResponderRequest", map[string]any{"incidentId": "PINC", "responderRequestId": "PREQ"}, func(req *http.Request) (*http.Response, error) {
			require.Equal(t, http.MethodGet, req.Method)
			require.Equal(t, "/incidents/PINC", req.URL.Path)
			return pagerDutyResponse(200, `{"incident":{"id":"PINC"`+tc.providerState+`}}`), nil
		})
		require.NoError(t, err)
		assertCallJSON(t, tc.observed, result)
	}
	result, err = invokePagerDuty(t, "cancelResponderRequest", mute, func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodPut, req.Method)
		require.Equal(t, "/incidents/PINC/responder_requests/cancel", req.URL.Path)
		body, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.JSONEq(t, `{"requester_id":"PUSER","responder_request_targets":[{"id":"PU1","type":"user_reference"},{"id":"PU2","type":"user_reference"}]}`, string(body))
		return pagerDutyResponse(200, `{"responder_request_targets":[{"id":"PU1","type":"user_reference","result":"cancelled"},{"id":"PU2","type":"user_reference","result":"joined"}]}`), nil
	})
	require.NoError(t, err)
	assertCallJSON(t, `{"incidentId":"PINC","responder_request_targets":[{"id":"PU1","type":"user_reference","result":"cancelled"},{"id":"PU2","type":"user_reference","result":"joined"}]}`, result)
	_, err = invokePagerDuty(t, "requestResponders", start, func(*http.Request) (*http.Response, error) {
		return pagerDutyResponse(402, `{"error":{"message":"Feature not enabled"}}`), nil
	})
	var apiError *APIError
	require.ErrorAs(t, err, &apiError)
	require.Equal(t, 402, apiError.StatusCode)
}

func TestPagerDutyResponderStatusWithoutRequestID(t *testing.T) {
	requested := time.Now().UTC().Truncate(time.Second)
	providerTimestamp := requested.In(time.FixedZone("off", -7*60*60)).Format(time.RFC3339)
	request := `{"requested_at":"` + providerTimestamp + `"}`
	for _, tc := range []struct{ name, requests, expected string }{
		{"equivalent timestamp", request, `{"incidentId":"PINC","observation":"matched","responder_request":` + request + `,"incidents_responders":[]}`},
		{"ambiguous timestamp", request + "," + request, `{"incidentId":"PINC","observation":"unmatched","incidents_responders":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := invokePagerDuty(t, "getResponderRequest", map[string]any{"incidentId": "PINC", "requestedAt": requested.Format(time.RFC3339)}, func(*http.Request) (*http.Response, error) {
				return pagerDutyResponse(200, `{"incident":{"id":"PINC","responder_requests":[`+tc.requests+`]}}`), nil
			})
			require.NoError(t, err)
			assertCallJSON(t, tc.expected, result)
		})
	}
}

func invokePagerDuty(t *testing.T, method string, input map[string]any, transport callTransport) (any, error) {
	t.Helper()
	reg := &registry.Registry{Integrations: map[string]core.Integration{"pagerduty": &PagerDuty{}}}
	action, err := reg.GetCallableAction("pagerduty." + method)
	require.NoError(t, err)
	call, err := (core.ActionCallContext{Context: t.Context(), HTTP: transport, Configuration: input,
		Integration: &contexts.IntegrationContext{Configuration: map[string]any{"authType": AuthTypeAPIToken, "apiToken": "test-token", "region": "eu"}},
	}).Prepare(action, action.CallDefinition())
	if err != nil {
		return nil, err
	}
	return action.Call(call)
}

func pagerDutyResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}
}

func assertCallJSON(t *testing.T, expected string, result any) {
	t.Helper()
	encoded, err := json.Marshal(result)
	require.NoError(t, err)
	require.JSONEq(t, expected, string(encoded))
}

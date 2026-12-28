package dash0

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/test/support/contexts"
)

const syntheticCheckURLWithCredentials = "https://dummy-user:dummy-password@example.com/health?key=dummy-url-query#dummy-fragment"

func Test__WriteHTTPSyntheticCheck__Execute(t *testing.T) {
	const checkID = "64617368-3073-796e-7468-abc123def456"
	const checkPath = "/api/synthetic-checks"
	response := `{
		"kind": "Dash0SyntheticCheck",
		"metadata": {"labels": {"dash0.com/id": "` + checkID + `"}},
		"status": {"state": "active"},
		"spec": {
			"enabled": true,
			"schedule": {"interval": "1m"},
			"plugin": {
				"display": {"name": "Test Check"},
				"spec": {
					"request": {
						"headers": [
							{"name": "Authorization", "value": "dummy-authorization"},
							{"name": "X-Check-Key", "value": "dummy-custom-header"}
						],
						"method": "post",
						"queryParameters": [{"name": "key", "value": "dummy-query-parameter"}],
						"body": "dummy-body",
						"redirects": "follow",
						"tls": {"allowInsecure": false, "clientKey": "dummy-client-key"},
						"tracing": {"addTracingHeaders": true, "token": "dummy-tracing-token"},
						"url": "` + syntheticCheckURLWithCredentials + `",
						"futureField": "dummy-future-field"
					},
					"assertions": {"criticalAssertions": [{"kind": "status_code"}]},
					"retries": {"kind": "fixed"}
				}
			}
		}
	}`

	for _, tc := range []struct {
		name, method, path, eventType string
		action                        core.Action
	}{
		{"create", http.MethodPost, checkPath, "dash0.syntheticCheck.created", &CreateHTTPSyntheticCheck{}},
		{"update", http.MethodPut, checkPath + "/" + checkID, "dash0.syntheticCheck.updated", &UpdateHTTPSyntheticCheck{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			httpContext := &contexts.HTTPContext{
				Responses: []*http.Response{{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(response))}},
			}
			execution := &contexts.ExecutionStateContext{}
			err := tc.action.Execute(core.ExecutionContext{
				HTTP: httpContext,
				Integration: &contexts.IntegrationContext{Configuration: map[string]any{
					"apiToken": "token123",
					"baseURL":  "https://api.us-west-2.aws.dash0.com",
				}},
				ExecutionState: execution,
				Configuration: map[string]any{
					"checkId": checkID,
					"name":    "Test Check",
					"request": map[string]any{
						"method": "post",
						"url":    syntheticCheckURLWithCredentials,
						"headers": []map[string]any{
							{"name": "Authorization", "value": "dummy-authorization"},
							{"name": "X-Check-Key", "value": "dummy-custom-header"},
						},
						"body": "dummy-body",
					},
					"schedule": map[string]any{"locations": []string{"de-frankfurt"}},
				},
			})
			require.NoError(t, err)

			require.Len(t, httpContext.Requests, 1)
			outbound := httpContext.Requests[0]
			assert.Equal(t, tc.method, outbound.Method)
			assert.Equal(t, tc.path, outbound.URL.Path)
			var sent map[string]any
			require.NoError(t, json.NewDecoder(outbound.Body).Decode(&sent))
			request := syntheticCheckRequestFields(sent)
			assert.Equal(t, syntheticCheckURLWithCredentials, request["url"])
			assert.Equal(t, "dummy-body", request["body"])
			assert.Equal(t, []any{
				map[string]any{"name": "Authorization", "value": "dummy-authorization"},
				map[string]any{"name": "X-Check-Key", "value": "dummy-custom-header"},
			}, request["headers"])

			assert.Equal(t, core.DefaultOutputChannel.Name, execution.Channel)
			assert.Equal(t, tc.eventType, execution.Type)
			check := emittedSyntheticCheckData(t, execution)
			assertSafeSyntheticCheck(t, check, checkID)
			assert.Equal(t, map[string]any{"state": "active"}, check["status"])
			plugin := check["spec"].(map[string]any)["plugin"].(map[string]any)
			assert.Equal(t, map[string]any{"name": "Test Check"}, plugin["display"])
			assert.Equal(t, map[string]any{"kind": "fixed"}, plugin["spec"].(map[string]any)["retries"])
		})
	}
}

func emittedSyntheticCheckData(t *testing.T, execution *contexts.ExecutionStateContext) map[string]any {
	t.Helper()
	require.Len(t, execution.Payloads, 1)
	encoded, err := json.Marshal(execution.Payloads[0])
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "dummy-", "credential values must not appear in the event")

	var event struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(encoded, &event))
	return event.Data
}

func assertSafeSyntheticCheck(t *testing.T, check map[string]any, checkID string) {
	t.Helper()
	assert.Equal(t, "Dash0SyntheticCheck", check["kind"])
	metadata := check["metadata"].(map[string]any)
	assert.Equal(t, checkID, metadata["labels"].(map[string]any)["dash0.com/id"])
	spec := check["spec"].(map[string]any)
	assert.Equal(t, true, spec["enabled"])
	assert.Equal(t, "1m", spec["schedule"].(map[string]any)["interval"])
	pluginSpec := spec["plugin"].(map[string]any)["spec"].(map[string]any)
	assert.NotEmpty(t, pluginSpec["assertions"].(map[string]any)["criticalAssertions"])
	assert.Equal(t, map[string]any{
		"method":    "post",
		"url":       "https://example.com/health",
		"redirects": "follow",
		"tls":       map[string]any{"allowInsecure": false},
		"tracing":   map[string]any{"addTracingHeaders": true},
	}, pluginSpec["request"])
}

func syntheticCheckRequestFields(check map[string]any) map[string]any {
	spec := check["spec"].(map[string]any)
	plugin := spec["plugin"].(map[string]any)
	return plugin["spec"].(map[string]any)["request"].(map[string]any)
}

package cloudflare_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/integrations/cloudflare"
	"github.com/superplanehq/superplane/pkg/models"
	workercontexts "github.com/superplanehq/superplane/pkg/workers/contexts"
	"github.com/superplanehq/superplane/test/support"
	"github.com/superplanehq/superplane/test/support/contexts"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestMonitorRunOutputsOmitProbeHeaders(t *testing.T) {
	headers := map[string][]string{
		"Authorization": {"Bearer dummy-probe-auth-one", "Bearer dummy-probe-auth-two"},
		"X-Probe-Key":   {"dummy-probe-key-one", "dummy-probe-key-two"},
	}
	headerJSON, err := json.Marshal(headers)
	require.NoError(t, err)
	monitorResponse := func(description string) string {
		return fmt.Sprintf(`{"success":true,"result":{
			"id":"monitor123","type":"https","description":%q,"path":"/health",
			"expected_codes":"2xx","timeout":5,"retries":0,"allow_insecure":false,"header":%s
		}}`, description, headerJSON)
	}

	r := support.Setup(t)
	defer r.Close()
	canvas, _ := support.CreateCanvas(t, r.Organization.ID, r.User, nil, nil)
	root := support.EmitCanvasEventForNode(t, canvas.ID, "trigger", "default", nil)

	for _, tc := range []struct {
		action        core.Action
		configuration map[string]any
		responses     []string
		eventType     string
		poolID        string
	}{
		{
			action:        &cloudflare.GetMonitor{},
			configuration: map[string]any{"monitor": "monitor123"},
			responses:     []string{monitorResponse("API health")},
			eventType:     "cloudflare.monitor.fetched",
		},
		{
			action: &cloudflare.CreateMonitor{},
			configuration: map[string]any{
				"type": "https", "description": "API health", "path": "/health", "port": 443, "pool": "pool123",
			},
			responses: []string{
				monitorResponse("API health"),
				`{"success":true,"result":{"id":"pool123","name":"Origin pool","monitor":"monitor123"}}`,
			},
			eventType: "cloudflare.monitor.created",
			poolID:    "pool123",
		},
		{
			action:        &cloudflare.UpdateMonitor{},
			configuration: map[string]any{"monitor": "monitor123", "description": "API health"},
			responses:     []string{monitorResponse("Old name"), monitorResponse("API health")},
			eventType:     "cloudflare.monitor.updated",
		},
	} {
		t.Run(tc.action.Label(), func(t *testing.T) {
			db := database.DB(t.Context())
			execution := support.CreateCanvasNodeExecution(t, canvas.ID, tc.action.Name(), root.ID, root.ID)
			httpContext := &contexts.HTTPContext{}
			for _, response := range tc.responses {
				httpContext.Responses = append(httpContext.Responses, &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(response)),
				})
			}
			require.NoError(t, tc.action.Execute(core.ExecutionContext{
				Configuration: tc.configuration,
				HTTP:          httpContext,
				Integration: &contexts.IntegrationContext{
					Configuration: map[string]any{"apiToken": "test-api-token", "accountId": "account123"},
				},
				ExecutionState: workercontexts.NewExecutionStateContext(db, execution, nil),
			}))

			if tc.eventType == "cloudflare.monitor.updated" {
				require.Len(t, httpContext.Requests, 2)
				put := httpContext.Requests[1]
				require.Equal(t, http.MethodPut, put.Method)
				var body struct {
					Description string              `json:"description"`
					Header      map[string][]string `json:"header"`
				}
				require.NoError(t, json.NewDecoder(put.Body).Decode(&body))
				assert.Equal(t, "API health", body.Description)
				assert.Equal(t, headers, body.Header)
			}

			var outputs []models.CanvasEvent
			require.NoError(t, db.Where("execution_id = ?", execution.ID).Find(&outputs).Error)
			require.Len(t, outputs, 1)
			stored, err := json.Marshal(outputs[0].Data)
			require.NoError(t, err)
			assertNoProbeHeaderValues(t, stored, headers)
			assertMonitorOutput(t, stored, tc.eventType, tc.poolID)

			event, err := canvases.SerializeCanvasEvent(outputs[0])
			require.NoError(t, err)
			serialized, err := protojson.Marshal(event)
			require.NoError(t, err)
			assertNoProbeHeaderValues(t, serialized, headers)
			var serializedEvent struct {
				Data json.RawMessage `json:"data"`
			}
			require.NoError(t, json.Unmarshal(serialized, &serializedEvent))
			assertMonitorOutput(t, serializedEvent.Data, tc.eventType, tc.poolID)
		})
	}
}

func assertNoProbeHeaderValues(t *testing.T, output []byte, headers map[string][]string) {
	t.Helper()
	for name, values := range headers {
		for _, value := range values {
			assert.False(t, bytes.Contains(output, []byte(value)), "event contains a value for probe header %s", name)
		}
	}
}

func assertMonitorOutput(t *testing.T, output []byte, eventType, poolID string) {
	t.Helper()
	var event struct {
		Type string `json:"type"`
		Data struct {
			AccountID string         `json:"accountId"`
			MonitorID string         `json:"monitorId"`
			Monitor   map[string]any `json:"monitor"`
			PoolID    string         `json:"poolId"`
			Pool      map[string]any `json:"pool"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(output, &event))
	assert.Equal(t, eventType, event.Type)
	assert.Equal(t, "account123", event.Data.AccountID)
	assert.Equal(t, "monitor123", event.Data.MonitorID)
	monitor := event.Data.Monitor
	_, hasHeader := monitor["header"]
	assert.False(t, hasHeader, "monitor output contains the header field")
	assert.Equal(t, "monitor123", monitor["id"])
	assert.Equal(t, "https", monitor["type"])
	assert.Equal(t, "2xx", monitor["expected_codes"])
	assert.Equal(t, float64(5), monitor["timeout"])
	assert.Equal(t, float64(0), monitor["retries"])
	assert.Equal(t, false, monitor["allow_insecure"])
	assert.NotContains(t, monitor, "expected_body")
	if poolID != "" {
		assert.Equal(t, poolID, event.Data.PoolID)
		assert.Equal(t, poolID, event.Data.Pool["id"])
		assert.Equal(t, "monitor123", event.Data.Pool["monitor"])
	}
}

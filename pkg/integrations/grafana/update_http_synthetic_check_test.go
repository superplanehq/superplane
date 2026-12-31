package grafana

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

func Test__UpdateHTTPSyntheticCheck__Setup__AllowsExpression(t *testing.T) {
	component := &UpdateHTTPSyntheticCheck{}
	httpContext := &contexts.HTTPContext{}
	metadata := &contexts.MetadataContext{}
	err := component.Setup(core.SetupContext{
		Configuration: map[string]any{
			"syntheticCheck": "{{ $['Create HTTP Synthetic Check'].data.check.id }}",
			"request": map[string]any{
				"basicAuth":   "{{ root().data.auth }}",
				"bearerToken": map[string]any{"secret": "probe", "key": "token"},
			},
		},
		HTTP:     httpContext,
		Metadata: metadata,
		Integration: &contexts.IntegrationContext{
			Configuration: map[string]any{
				"baseURL":  "https://grafana.example.com",
				"apiToken": "token",
			},
		},
	})
	require.NoError(t, err)
	require.Empty(t, httpContext.Requests)
}

func TestUpdateHTTPSyntheticCheckBearerTokenOverrides(t *testing.T) {
	for _, tc := range []struct {
		name  string
		patch map[string]any
		want  string
	}{
		{"legacy numeric token", map[string]any{"bearerToken": float64(123456)}, "123456"},
		{"explicit clear", map[string]any{"request": map[string]any{"bearerToken": nil}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			httpContext := &contexts.HTTPContext{Responses: []*http.Response{
				grafanaSyntheticDataSourceResponse(),
				grafanaSyntheticCheckGetResponse(syntheticCheckWithCredentials),
				grafanaSyntheticHTTPResponse(syntheticCheckWithCredentials),
				grafanaSyntheticHTTPResponse(`{}`),
			}}
			tc.patch["syntheticCheck"] = "101"
			err := (&UpdateHTTPSyntheticCheck{}).Execute(core.ExecutionContext{
				Configuration:  tc.patch,
				HTTP:           httpContext,
				Integration:    &contexts.IntegrationContext{Configuration: map[string]any{"baseURL": "https://grafana.example.com", "apiToken": "grafana-token"}},
				ExecutionState: &contexts.ExecutionStateContext{},
			})
			require.NoError(t, err)
			require.Len(t, httpContext.Requests, 4)
			var payload SyntheticCheck
			require.NoError(t, json.NewDecoder(httpContext.Requests[2].Body).Decode(&payload))
			require.NotNil(t, payload.Settings.HTTP)
			assert.Equal(t, tc.want, payload.Settings.HTTP.BearerToken)
		})
	}
}

func Test__UpdateHTTPSyntheticCheck__Execute__RejectsUnresolvedExpression(t *testing.T) {
	component := &UpdateHTTPSyntheticCheck{}
	err := component.Execute(core.ExecutionContext{
		Configuration: map[string]any{
			"syntheticCheck": "{{ $['x'].id }}",
		},
		Integration:    &contexts.IntegrationContext{},
		ExecutionState: &contexts.ExecutionStateContext{},
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "resolve")
}

func Test__UpdateHTTPSyntheticCheck__Execute(t *testing.T) {
	component := &UpdateHTTPSyntheticCheck{}
	checkJSON := `{
		"id": 101,
		"tenantId": 1,
		"job": "API health",
		"target": "https://api.example.com/health",
		"frequency": 30000,
		"timeout": 5000,
		"enabled": true,
		"alertSensitivity": "medium",
		"basicMetricsOnly": false,
		"settings": {"http": {
			"method": "GET",
			"ipVersion": "V6",
			"compression": "gzip",
			"tlsConfig": {"serverName": "api.example.com", "insecureSkipVerify": true},
			"failIfHeaderNotMatchesRegexp": [{"header": "content-type", "regexp": "application/json", "allowMissing": true}]
		}},
		"probes": [1,2]
	}`
	httpContext := &contexts.HTTPContext{
		Responses: []*http.Response{
			grafanaSyntheticDataSourceResponse(),
			grafanaSyntheticCheckGetResponse(checkJSON),
			grafanaSyntheticHTTPResponse(checkJSON),
			grafanaSyntheticHTTPResponse(`{}`),
		},
	}

	execCtx := &contexts.ExecutionStateContext{}
	err := component.Execute(core.ExecutionContext{
		Configuration: map[string]any{
			"syntheticCheck": "101",
			"job":            "API health",
			"target":         "https://api.example.com/health",
			"method":         "GET",
			"body":           "  {\"ping\": true}\n",
			"bearerToken":    map[string]any{"secret": "probe", "key": "token"},
			"schedule": map[string]any{
				"probes":    []string{"1", "2"},
				"timeout":   5000,
				"frequency": 30,
			},
			"alerts": []map[string]any{
				{
					"name":      "ProbeFailedExecutionsTooHigh",
					"threshold": 2,
					"period":    "5m",
				},
			},
		},
		HTTP:    httpContext,
		Secrets: &contexts.SecretsContext{Values: map[string][]byte{"probe/token": []byte("dummy-probe-token")}},
		Integration: &contexts.IntegrationContext{
			Configuration: map[string]any{
				"baseURL":  "https://grafana.example.com",
				"apiToken": "grafana-token",
			},
		},
		ExecutionState: execCtx,
	})

	require.NoError(t, err)
	assert.Equal(t, "grafana.syntheticCheck.updated", execCtx.Type)
	require.Len(t, httpContext.Requests, 4)

	body, err := io.ReadAll(httpContext.Requests[2].Body)
	require.NoError(t, err)
	var requestPayload map[string]any
	require.NoError(t, json.Unmarshal(body, &requestPayload))
	assert.Equal(t, "medium", requestPayload["alertSensitivity"])
	assert.Equal(t, false, requestPayload["basicMetricsOnly"])
	settings := requestPayload["settings"].(map[string]any)["http"].(map[string]any)
	assert.Equal(t, "dummy-probe-token", settings["bearerToken"])
	assert.Equal(t, "  {\"ping\": true}\n", settings["body"])
	assert.Equal(t, "V6", settings["ipVersion"])
	assert.Equal(t, "gzip", settings["compression"])
	tlsConfig := settings["tlsConfig"].(map[string]any)
	assert.Equal(t, "api.example.com", tlsConfig["serverName"])
	assert.Equal(t, true, tlsConfig["insecureSkipVerify"])
	headerNotMatches := settings["failIfHeaderNotMatchesRegexp"].([]any)
	require.Len(t, headerNotMatches, 1)
	headerNotMatch := headerNotMatches[0].(map[string]any)
	assert.Equal(t, "content-type", headerNotMatch["header"])
	assert.Equal(t, "application/json", headerNotMatch["regexp"])
	assert.Equal(t, true, headerNotMatch["allowMissing"])
}

func TestUpdateHTTPSyntheticCheckMissingKeyDoesNotMutate(t *testing.T) {
	httpContext := &contexts.HTTPContext{Responses: []*http.Response{
		grafanaSyntheticDataSourceResponse(), grafanaSyntheticCheckGetResponse(syntheticCheckWithCredentials),
	}}
	err := (&UpdateHTTPSyntheticCheck{}).Execute(core.ExecutionContext{
		Configuration: map[string]any{"syntheticCheck": "101", "bearerToken": map[string]any{"secret": "probe", "key": "token"}},
		HTTP:          httpContext, Secrets: &contexts.SecretsContext{},
		Integration: &contexts.IntegrationContext{Configuration: map[string]any{"baseURL": "https://grafana.example.com", "apiToken": "grafana-token"}},
	})
	require.ErrorContains(t, err, "cannot read the selected organization secret key")
	for _, request := range httpContext.Requests {
		assert.Equal(t, http.MethodGet, request.Method)
	}
}

func Test__UpdateHTTPSyntheticCheck__Execute__PreservesOmittedSettings(t *testing.T) {
	component := &UpdateHTTPSyntheticCheck{}
	const updatedJob = "Updated API health"
	updatedCheckJSON := strings.Replace(syntheticCheckWithCredentials, "API health", updatedJob, 1)
	alertsJSON := `{"alerts":[{"name":"ProbeFailedExecutionsTooHigh","threshold":2,"period":"5m","runbookUrl":"` + syntheticCheckRunbookWithCredentials + `"}]}`
	httpContext := &contexts.HTTPContext{
		Responses: []*http.Response{
			grafanaSyntheticDataSourceResponse(),
			grafanaSyntheticCheckGetResponse(syntheticCheckWithCredentials),
			grafanaSyntheticHTTPResponse(updatedCheckJSON),
			grafanaSyntheticHTTPResponse(alertsJSON),
		},
	}

	execCtx := &contexts.ExecutionStateContext{}
	err := component.Execute(core.ExecutionContext{
		Configuration: map[string]any{
			"syntheticCheck": "101",
			"job":            updatedJob,
		},
		HTTP: httpContext,
		Integration: &contexts.IntegrationContext{
			Configuration: map[string]any{
				"baseURL":  "https://grafana.example.com",
				"apiToken": "grafana-token",
			},
		},
		ExecutionState: execCtx,
	})

	require.NoError(t, err)
	require.Len(t, httpContext.Requests, 4)
	body, err := io.ReadAll(httpContext.Requests[2].Body)
	require.NoError(t, err)
	var request map[string]any
	require.NoError(t, json.Unmarshal(body, &request))
	assert.Equal(t, updatedJob, request["job"])
	assert.Equal(t, float64(101), request["id"])
	assert.Equal(t, float64(1), request["tenantId"])
	assert.Equal(t, syntheticCheckTargetWithCredentials, request["target"])
	var existingHTTP map[string]any
	require.NoError(t, json.Unmarshal([]byte(syntheticCheckHTTPWithCredentials), &existingHTTP))
	assert.Equal(t, existingHTTP, request["settings"].(map[string]any)["http"])

	assert.Equal(t, http.MethodGet, httpContext.Requests[3].Method)
	assert.True(t, strings.HasSuffix(httpContext.Requests[3].URL.Path, "/sm/check/101/alerts"))

	assert.Equal(t, "grafana.syntheticCheck.updated", execCtx.Type)
	assert.Equal(t, core.DefaultOutputChannel.Name, execCtx.Channel)
	require.Len(t, execCtx.Payloads, 1)
	check := assertSafeSyntheticCheckEvent(t, execCtx.Payloads[0], "check", "https://api.example.com")
	assert.Equal(t, updatedJob, check["job"])
	assert.Equal(t, []any{map[string]any{
		"name":      "ProbeFailedExecutionsTooHigh",
		"threshold": float64(2),
		"period":    "5m",
	}}, check["alerts"])
}

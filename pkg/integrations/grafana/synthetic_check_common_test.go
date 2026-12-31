package grafana

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const syntheticCheckTargetWithCredentials = "https://dummy-url-user:dummy-url-password@api.example.com/health/dummy-path%2Ftoken?token=dummy-query-token#dummy-fragment"
const syntheticCheckRunbookWithCredentials = "https://runbooks.example.com/private?token=dummy-runbook-token"

const syntheticCheckHTTPWithCredentials = `{
	"method": "GET",
	"ipVersion": "V6",
	"compression": "gzip",
	"noFollowRedirects": true,
	"validStatusCodes": [200],
	"failIfBodyMatchesRegexp": ["dummy-body-match"],
	"failIfBodyNotMatchesRegexp": ["dummy-body-not-match"],
	"failIfHeaderMatchesRegexp": [{"header": "Location", "regexp": "dummy-header-match"}],
	"failIfHeaderNotMatchesRegexp": [{"header": "Location", "regexp": "dummy-header-not-match"}],
	"headers": ["Authorization:dummy-header"],
	"body": "  {\"secret\": \"dummy-body\"}\n",
	"bearerToken": "dummy-bearer-token",
	"basicAuth": {"username": "dummy-basic-user", "password": "dummy-basic-password"},
	"tlsConfig": {
		"caCert": "dummy-ca-cert",
		"clientCert": "dummy-client-cert",
		"clientKey": "dummy-client-key",
		"serverName": "api.example.com",
		"insecureSkipVerify": true
	}
}`

const syntheticCheckWithCredentials = `{
	"id": 101,
	"tenantId": 1,
	"job": "API health",
	"target": "` + syntheticCheckTargetWithCredentials + `",
	"frequency": 60000,
	"timeout": 3000,
	"enabled": true,
	"basicMetricsOnly": true,
	"settings": {"http": ` + syntheticCheckHTTPWithCredentials + `},
	"probes": [1]
}`

func assertSafeSyntheticCheckEvent(t *testing.T, event any, checkKey, wantTarget string) map[string]any {
	t.Helper()
	encoded, err := json.Marshal(event)
	require.NoError(t, err)
	eventJSON := string(encoded)
	for _, key := range []string{"headers", "body", "bearerToken", "basicAuth", "caCert", "clientCert", "clientKey", "runbookUrl"} {
		assert.False(t, strings.Contains(eventJSON, `"`+key+`":`), "event contains %s", key)
	}
	assert.False(t, strings.Contains(eventJSON, "dummy-"), "event contains a dummy credential or raw request value")

	var envelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(encoded, &envelope))
	require.Contains(t, envelope.Data, checkKey)
	var check map[string]any
	require.NoError(t, json.Unmarshal(envelope.Data[checkKey], &check))
	assert.Equal(t, float64(101), check["id"])
	assert.Equal(t, float64(1), check["tenantId"])
	assert.Equal(t, true, check["enabled"])
	assert.Equal(t, wantTarget, check["target"])
	var alerts []any
	require.NoError(t, json.Unmarshal(envelope.Data["alerts"], &alerts))
	require.Len(t, alerts, 1)
	assert.Equal(t, check["alerts"], alerts)
	settings := check["settings"].(map[string]any)["http"].(map[string]any)
	for _, key := range []string{
		"failIfBodyMatchesRegexp", "failIfBodyNotMatchesRegexp",
		"failIfHeaderMatchesRegexp", "failIfHeaderNotMatchesRegexp",
	} {
		assert.NotContains(t, settings, key)
	}
	assert.Equal(t, "GET", settings["method"])
	assert.Equal(t, "V6", settings["ipVersion"])
	assert.Equal(t, "gzip", settings["compression"])
	assert.Equal(t, true, settings["noFollowRedirects"])
	assert.Equal(t, []any{float64(200)}, settings["validStatusCodes"])
	assert.Equal(t, map[string]any{"serverName": "api.example.com", "insecureSkipVerify": true}, settings["tlsConfig"])
	return check
}

func TestNormalizeSyntheticFrequency_treatsInputAsSeconds(t *testing.T) {
	assert.Equal(t, int64(1000000), normalizeSyntheticFrequency(1000))
	assert.Equal(t, int64(2000000), normalizeSyntheticFrequency(2000))
}

func TestSyntheticCheckToSpecBase_preservesExactGrafanaFrequency(t *testing.T) {
	base, err := syntheticCheckToSpecBase(&SyntheticCheck{
		Job:       "API health",
		Target:    "https://api.example.com/health",
		Frequency: 1500,
		Timeout:   3000,
		Enabled:   true,
		Probes:    []int64{1},
		Settings: SyntheticCheckSettings{
			HTTP: &SyntheticCheckHTTPSettings{Method: "GET"},
		},
	})

	require.NoError(t, err)
	require.NotNil(t, base.FrequencyMilliseconds)
	assert.Equal(t, int64(2), base.Frequency)
	assert.Equal(t, int64(1500), *base.FrequencyMilliseconds)

	payload, err := buildSyntheticCheckPayload(base, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(1500), payload.Frequency)

	base.Frequency = 1000
	base.FrequencyMilliseconds = nil
	payload, err = buildSyntheticCheckPayload(base, nil)
	require.NoError(t, err)
	assert.Equal(t, int64(1000000), payload.Frequency)
}

func grafanaSyntheticHTTPResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func grafanaSyntheticDataSourceResponse() *http.Response {
	return grafanaSyntheticHTTPResponse(`[{"uid":"sm-ds","name":"Synthetic Monitoring","type":"synthetic-monitoring-datasource","jsonData":{"metrics":{"uid":"prom-ds"}}}]`)
}

func grafanaSyntheticCheckGetResponse(checkJSON string) *http.Response {
	return grafanaSyntheticHTTPResponse(checkJSON)
}

func grafanaGetCheckResponses(reachability string) []*http.Response {
	return []*http.Response{
		grafanaSyntheticDataSourceResponse(),
		grafanaSyntheticCheckGetResponse(syntheticCheckWithCredentials),
		grafanaSyntheticHTTPResponse(`{"alerts":[{"name":"ProbeFailedExecutionsTooHigh","threshold":1,"period":"5m","runbookUrl":"` + syntheticCheckRunbookWithCredentials + `"}]}`),
		grafanaSyntheticHTTPResponse(`{"results":{"A":{"frames":[{"data":{"values":[[1],[1438]]}}]}}}`),
		grafanaSyntheticHTTPResponse(`{"results":{"A":{"frames":[{"data":{"values":[[1],[1440]]}}]}}}`),
		grafanaSyntheticHTTPResponse(`{"results":{"A":{"frames":[{"data":{"values":[[1],[0.142]]}}]}}}`),
		grafanaSyntheticHTTPResponse(`{"results":{"A":{"frames":[{"data":{"values":[[1],[0.999]]}}]}}}`),
		grafanaSyntheticHTTPResponse(`{"results":{"A":{"frames":[{"data":{"values":[[1],[` + reachability + `]]}}]}}}`),
		grafanaSyntheticHTTPResponse(`{"results":{"A":{"frames":[{"data":{"values":[[1],[1713176700]]}}]}}}`),
		grafanaSyntheticHTTPResponse(`{"results":{"A":{"frames":[{"data":{"values":[[1],[1715768700]]}}]}}}`),
	}
}

func TestSyntheticCheckTargetForOutput(t *testing.T) {
	for target, expected := range map[string]string{
		syntheticCheckTargetWithCredentials:        "https://api.example.com",
		"api.example.com:443":                      "api.example.com:443",
		"api.example.com":                          "api.example.com",
		"192.0.2.10:443":                           "192.0.2.10:443",
		"[2001:db8::1]:443":                        "[2001:db8::1]:443",
		"2001:db8::1":                              "2001:db8::1",
		"dummy-user:dummy-password@db.example:443": "",
		"dummy-user:dummy-password":                "",
		"api.example.com:443/path?token=dummy":     "",
		"api.example.com?token=dummy":              "",
		"tcp://dummy-user:dummy-password@db:5432":  "",
	} {
		assert.Equal(t, expected, syntheticCheckTargetForOutput(target), target)
	}
}

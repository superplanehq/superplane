package registry_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	log "github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	httpaction "github.com/superplanehq/superplane/pkg/components/http"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestHTTPRequestAuthorizationRedirects(t *testing.T) {
	const (
		initial = "https://api.example.test/start"
		local   = "https://API.example.test:443/next"
		header  = "X-API-Key"
		fakeKey = "dummy-key"
	)

	for _, tc := range []struct {
		name          string
		destination   string
		configureAuth bool
		retry         bool
	}{
		{"scheme change", "http://api.example.test:443/end", true, false},
		{"hostname change", "https://other.example.test/end", true, false},
		{"port change", "https://api.example.test:8443/end", true, false},
		{"retry", "https://other.example.test/end", true, true},
		{"no configured authorization", "https://other.example.test/end", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests []string
			var credentials []string
			httpCtx := registry.NewHTTPContextWithTransportForTest(t, func(req *http.Request) (*http.Response, error) {
				requests = append(requests, req.URL.String())
				credentials = append(credentials, req.Header.Get(header))
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(req.URL.Path)),
				}
				switch req.URL.Path {
				case "/start":
					resp.StatusCode = http.StatusTemporaryRedirect
					resp.Header.Set("Location", local)
				case "/next":
					resp.StatusCode = http.StatusTemporaryRedirect
					resp.Header.Set("Location", tc.destination)
				}
				return resp, nil
			})

			state := &contexts.ExecutionStateContext{}
			metadata := &contexts.MetadataContext{}
			scheduled := &contexts.RequestContext{}
			config := map[string]any{"url": initial, "method": http.MethodPost}
			if tc.configureAuth {
				config["authorization"] = map[string]any{
					"type": httpaction.AuthorizationTypeCustomHeader, "headerName": header,
					"value": map[string]any{"secret": "test", "key": "api-key"},
				}
			} else {
				config["headers"] = []map[string]any{{"name": header, "value": "plain-header"}}
			}
			if tc.retry {
				config["retry"] = httpaction.RetrySpec{Enabled: true, Strategy: "fixed", MaxAttempts: 1, IntervalSeconds: 5}
			}
			ctx := core.ExecutionContext{
				Configuration: config, HTTP: httpCtx, ExecutionState: state, Metadata: metadata,
				Logger: log.NewEntry(log.StandardLogger()), Requests: scheduled,
				Secrets: &contexts.SecretsContext{Values: map[string][]byte{"test/api-key": []byte(fakeKey)}},
			}
			action := &httpaction.HTTP{}
			require.NoError(t, action.Execute(ctx))
			if tc.retry {
				require.Equal(t, "retryRequest", scheduled.Action)
				require.NoError(t, action.HandleHook(core.ActionHookContext{
					Name: scheduled.Action, Configuration: config, HTTP: httpCtx, ExecutionState: state,
					Metadata: metadata, Logger: ctx.Logger, Secrets: ctx.Secrets,
				}))
			}

			wantURLs := []string{initial, local}
			wantCredentials := []string{fakeKey, fakeKey}
			wantChannel, wantStatus := httpaction.FailureOutputChannel, http.StatusTemporaryRedirect
			wantBody := "/next"
			if tc.retry {
				wantURLs = append(wantURLs, initial, local)
				wantCredentials = append(wantCredentials, fakeKey, fakeKey)
			}
			if !tc.configureAuth {
				wantURLs = append(wantURLs, tc.destination)
				wantCredentials = []string{"plain-header", "plain-header", "plain-header"}
				wantChannel, wantStatus = httpaction.SuccessOutputChannel, http.StatusOK
				wantBody = "/end"
			}
			assert.Equal(t, wantURLs, requests)
			assert.Equal(t, wantCredentials, credentials)
			assert.Equal(t, wantChannel, state.Channel)
			require.Len(t, state.Payloads, 1)
			response := state.Payloads[0].(map[string]any)["data"].(map[string]any)
			assert.Equal(t, wantStatus, response["status"])
			assert.Equal(t, wantBody, response["body"])
		})
	}
}

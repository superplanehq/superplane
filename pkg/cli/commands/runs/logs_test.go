package runs

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	clitest "github.com/superplanehq/superplane/test/support/cli"
)

func TestWorkspaceRunLogsResetToCredentialFreeArchive(t *testing.T) {
	const workspace = "11111111-1111-1111-1111-111111111111"
	const run = "22222222-2222-2222-2222-222222222222"
	const canvas = "33333333-3333-3333-3333-333333333333"
	const execution = "44444444-4444-4444-4444-444444444444"
	var requests atomic.Int32
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Organization-Id") != "" || r.Header.Get("Cookie") != "" || r.Referer() != "" {
			t.Error("archive received API credentials or referrer")
		}
		archive := gzip.NewWriter(w)
		fmt.Fprintln(archive, `{"type":"line","text":"one archived line"}`)
		_ = archive.Close()
	}))
	defer storage.Close()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing API credential")
		}
		switch r.URL.Path {
		case "/api/v1/factories/" + workspace + "/stage-runs/" + run:
			if r.URL.Query().Get("exactRun") != "true" {
				t.Error("run lookup must request the exact run so child runs do not resolve to their parent")
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"run":{"status":"failed","run":{"id":%q,"canvasId":%q,"executions":[{"id":%q,"nodeId":"check","componentName":"runnerBash"}]}}}`, run, canvas, execution)
		case "/api/v1/canvases/" + canvas + "/node-executions/" + execution + "/runner-logs":
			switch requests.Add(1) {
			case 1:
				w.Header().Set("X-SuperPlane-Error-Code", "live_log_session_not_ready")
				w.WriteHeader(404)
			case 2:
				w.Header().Set("X-SuperPlane-Log-Cursor", "opaque:1")
				fmt.Fprintln(w, `{"type":"line","text":"replace this"}`)
			case 3:
				if r.URL.Query().Get("after") != "opaque:1" {
					t.Error("missing opaque cursor")
				}
				w.Header().Set("X-SuperPlane-Log-Reset", "true")
				w.WriteHeader(409)
			case 4:
				if r.URL.Query().Has("after") {
					t.Error("cursor was not reset")
				}
				w.Header().Set("X-SuperPlane-Log-State", "archived")
				w.Header().Set("X-SuperPlane-Log-URL", storage.URL+"?signature=private")
				w.WriteHeader(204)
			default:
				w.WriteHeader(403)
			}
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	ctx, stdout := clitest.NewCommandContext(t, api, "json")
	ctx.API.GetConfig().DefaultHeader["Authorization"] = "Bearer test-token"
	ctx.API.GetConfig().DefaultHeader["x-organization-id"] = "org"
	root := NewCommand(core.BindOptions{NewAPIClient: func() *openapi_client.APIClient { return ctx.API }, DefaultOutputFormat: func() string { return "json" }})
	root.SetOut(stdout)
	root.SilenceErrors, root.SilenceUsage = true, true
	root.SetArgs([]string{"logs", run, "--workspace", workspace})
	require.NoError(t, root.Execute())
	require.True(t, json.Valid(stdout.Bytes()))
	require.Contains(t, stdout.String(), "one archived line")
	require.NotContains(t, stdout.String(), "replace this")
	require.NotContains(t, stdout.String(), "signature")
	stdout.Reset()
	require.ErrorContains(t, root.Execute(), "access denied")
	require.True(t, json.Valid(stdout.Bytes()))
	require.Contains(t, stdout.String(), run)
}

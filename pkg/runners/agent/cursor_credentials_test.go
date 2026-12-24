package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/runners/models"
	"github.com/superplanehq/superplane/pkg/runners/protocol"
)

func TestCursorExchangeReturnsOnlyRecoveryStatus(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Provider-Detail", "private")
				http.Error(w, "private", status)
			}))
			defer backend.Close()
			a := &Agent{Config: Config{BaseURL: backend.URL}}
			proxy, err := a.startCursorProxy(&api.RunnerAccessToken{CursorSubscriptionToken: "grant", ExpiresAt: time.Now().Add(time.Minute)})
			require.NoError(t, err)
			defer proxy.close()
			var session struct{ URL, Credential string }
			require.NoError(t, json.Unmarshal([]byte(proxy.url), &session))
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, session.URL+cursor.Exchange, bytes.NewBufferString("{}"))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer "+session.Credential)
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, status, resp.StatusCode)
			require.Empty(t, resp.Header.Get("X-Provider-Detail"))
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Empty(t, body)
		})
	}
}

func TestCursorTaskDoesNotExposeProviderCredentialToShell(t *testing.T) {
	for _, executable := range []string{"bash", "node"} {
		if _, err := exec.LookPath(executable); err != nil {
			t.Skipf("%s is unavailable", executable)
		}
	}
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
	const key = "synthetic-cursor-provider-key"
	id := uuid.NewString()
	var requests atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/runner/v1/tasks/"+id+"/access-token" {
			_ = json.NewEncoder(w).Encode(api.RunnerAccessToken{CursorSubscriptionToken: "private-grant", ExpiresAt: time.Now().Add(time.Minute)})
			return
		}
		if r.URL.Path == api.CursorSubscriptionPath+"/auth/exchange_user_api_key" && r.Header.Get("Authorization") == "Bearer private-grant" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		requests.Add(1)
		_, _ = io.WriteString(w, key)
	}))
	defer backend.Close()
	a := &Agent{Config: Config{BaseURL: backend.URL, Registration: protocol.Registration{Ephemeral: true}}}
	task := &api.TaskPayload{
		ID: id, ExecutionMode: "host", CursorSubscription: true,
		Commands: models.CommandList{{Command: `node -e 'const {url,credential}=JSON.parse(process.env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY);
if(process.env.SUPERPLANE_CURSOR_CREDENTIAL_SOCKET)process.exit(2);
console.log(process.env.SUPERPLANE_CURSOR_SUBSCRIPTION_PROXY);
(async()=>{for(const path of ["/credentials","/auth/exchange_user_api_key"]){
 const res=await fetch(url+path,{method:"POST",headers:{Authorization:"Bearer "+credential,"Content-Type":"application/json"},body:"{}"});
 if(res.ok!==path.endsWith("key"))process.exit(3);
 console.log(await res.text())
} console.log("checked")})()'`}},
	}
	var logs bytes.Buffer
	exit, err := a.executeWithCredentials(t.Context(), &HostExecutor{}, task, &logs, "")
	require.NotContains(t, logs.String(), key)
	require.Zero(t, requests.Load(), "the task must not reach a raw credential endpoint")
	require.NoError(t, err)
	require.Zero(t, exit)
	require.Contains(t, logs.String(), "checked")
	require.NotContains(t, logs.String(), "private-grant")
}

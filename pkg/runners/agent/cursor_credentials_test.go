package agent

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/runners/models"
	"github.com/superplanehq/superplane/pkg/runners/protocol"
)

func TestCursorTaskDoesNotExposeProviderCredentialToShell(t *testing.T) {
	for _, executable := range []string{"bash", "node"} {
		if _, err := exec.LookPath(executable); err != nil {
			t.Skipf("%s is unavailable", executable)
		}
	}
	t.Setenv("RUNNER_SHELL_USE_PIPE", "1")
	const key = "synthetic-cursor-provider-key"
	var requests atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(w, key)
	}))
	defer backend.Close()
	a := &Agent{Config: Config{BaseURL: backend.URL, Registration: protocol.Registration{Ephemeral: true}}}
	task := &api.TaskPayload{
		ID: uuid.NewString(), ExecutionMode: "host", CursorSubscription: true,
		Commands: models.CommandList{{Command: `node -e 'const socketPath = process.env.SUPERPLANE_CURSOR_CREDENTIAL_SOCKET; if (socketPath) require("node:http").get({socketPath, path: "/"}, res => res.pipe(process.stdout))'`}},
	}
	var logs bytes.Buffer
	exit, err := a.executeWithCredentials(t.Context(), &HostExecutor{}, task, &logs, "")
	require.NotContains(t, logs.String(), key)
	require.Zero(t, requests.Load(), "the task must not reach a raw credential endpoint")
	require.Equal(t, 1, exit)
	require.ErrorContains(t, err, "Cursor subscription proxy is unavailable")
}

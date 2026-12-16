package agent

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/runners/protocol"
)

func TestCursorCredentialBrokerRetriesBusyAPIAndRechecksEveryRequest(t *testing.T) {
	taskID := uuid.NewString()
	var calls atomic.Int32
	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != api.CursorCredentialPath(taskID) || r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-runner" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		case 2:
			_, _ = io.WriteString(w, "fixture-sdk-key")
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(apiServer.Close)
	a := &Agent{Config: Config{BaseURL: apiServer.URL, Registration: protocol.Registration{AccessToken: "test-runner", Ephemeral: true}}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	socket, cleanup, err := a.startCursorCredentialBroker(ctx, taskID)
	require.NoError(t, err)
	t.Cleanup(cleanup)
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	t.Cleanup(client.CloseIdleConnections)
	response, err := client.Get("http://local/")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode)
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	require.NoError(t, err)
	require.Equal(t, "fixture-sdk-key", string(body))
	response, err = client.Get("http://local/")
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, response.StatusCode)
	_ = response.Body.Close()
	require.EqualValues(t, 3, calls.Load(), "authorization denials must not be retried")
	cancel()
	cleanup()
	_, err = os.Stat(socket)
	require.ErrorIs(t, err, os.ErrNotExist)
}

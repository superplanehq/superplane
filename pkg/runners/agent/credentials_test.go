package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/runners/protocol"
)

func TestRunnerRotatesCredentialsAndStopsAtExpiry(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/runner/v1/tasks/task/access-token", r.URL.Path)
		require.Equal(t, "Bearer runner-process-credential", r.Header.Get("Authorization"))
		number := calls.Add(1)
		if number == 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if number <= 2 || number > 4 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		token := "first"
		if number == 4 {
			token = "second"
		}
		_ = json.NewEncoder(w).Encode(api.RunnerAccessToken{Token: token, ExpiresAt: time.Now().Add(time.Second)})
	}))
	defer server.Close()
	agent := &Agent{HTTP: server.Client(), Config: Config{BaseURL: server.URL, Registration: protocol.Registration{AccessToken: "runner-process-credential"}}}
	task := &api.TaskPayload{ID: "task", Authorization: json.RawMessage(`{}`)}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	execution, cleanup, failures, err := agent.taskCredentials(ctx, task)
	require.NoError(t, err)
	directory := task.CredentialDirectory
	tokenFile := filepath.Join(directory, "token")
	require.Eventually(t, func() bool { bytes, err := os.ReadFile(tokenFile); return err == nil && string(bytes) == "second" }, 3*time.Second, 5*time.Millisecond)
	require.NotContains(t, task.Environment, api.EnvironmentVariable{Name: "SUPERPLANE_RUNNER_TOKEN", Value: "first"})
	select {
	case err := <-failures:
		require.ErrorIs(t, err, errCredentialRenewal)
	case <-ctx.Done():
		t.Fatal("execution continued after the credential expired")
	}
	require.Error(t, execution.Err())
	cleanup()
	require.NoDirExists(t, directory)
}

func TestInitialCredentialIssuanceStopsOnRejection(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()
	agent := &Agent{HTTP: server.Client(), Config: Config{BaseURL: server.URL}}
	_, _, _, err := agent.taskCredentials(t.Context(), &api.TaskPayload{ID: "task", Authorization: json.RawMessage(`{}`)})
	require.ErrorIs(t, err, errCredentialRenewal)
	require.EqualValues(t, 1, calls.Load())
}

func TestRunnerDoesNotFollowCredentialRedirects(t *testing.T) {
	var leaked atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Store(true) }))
	defer target.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	agent := &Agent{HTTP: server.Client(), Config: Config{BaseURL: server.URL, Registration: protocol.Registration{AccessToken: "runner-process-credential"}}}
	_, retry, err := agent.requestTaskAccessToken(t.Context(), "task")
	require.ErrorIs(t, err, errCredentialRenewal)
	require.False(t, retry)
	require.False(t, leaked.Load())
}

func TestCancellationDuringCredentialIssuanceStaysCancelled(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	agent := &Agent{HTTP: server.Client(), Config: Config{BaseURL: server.URL, Registration: protocol.Registration{AccessToken: "runner-process-credential"}}}
	task := &api.TaskPayload{ID: "cancel-issuance", Command: []string{"true"}, Authorization: json.RawMessage(`{}`)}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cancellations := make(chan string, 1)
	completed := make(chan taskExecutionResult, 1)
	go func() { completed <- agent.execute(ctx, task, nil, cancellations) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("credential request did not start")
	}
	cancellations <- task.ID
	select {
	case result := <-completed:
		require.True(t, result.UserCanceled)
	case <-ctx.Done():
		t.Fatal("cancellation did not stop credential issuance")
	}
}

func TestCredentialDeadlineReportsAnExecutionTimeout(t *testing.T) {
	deadline := time.Now().Add(time.Second)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(api.RunnerAccessToken{Token: "current-token", ExpiresAt: deadline, ExecutionDeadline: deadline})
	}))
	defer server.Close()
	agent := &Agent{HTTP: server.Client(), Config: Config{BaseURL: server.URL, Registration: protocol.Registration{AccessToken: "runner-process-credential"}}}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_, cleanup, failures, err := agent.taskCredentials(ctx, &api.TaskPayload{ID: "deadline", Authorization: json.RawMessage(`{}`)})
	require.NoError(t, err)
	defer cleanup()
	select {
	case err := <-failures:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-ctx.Done():
		t.Fatal("runner did not stop at the server execution deadline")
	}
}

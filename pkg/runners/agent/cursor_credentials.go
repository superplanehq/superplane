package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

var errCursorCredential = errors.New("Cursor credential is unavailable")

func cursorSDKInstalled() bool {
	info, err := os.Stat("/opt/cursor-sdk/node_modules/@cursor/sdk/package.json")
	return err == nil && info.Mode().IsRegular()
}

// The broker holds no key between requests. Each prompt uses the runner's
// authenticated endpoint again. The socket is outside the task checkout.
func (a *Agent) startCursorCredentialBroker(ctx context.Context, taskID string) (string, func(), error) {
	if _, err := uuid.Parse(taskID); err != nil {
		return "", nil, errCursorCredential
	}
	directory, err := os.MkdirTemp("/tmp", "sp-cursor-")
	if err != nil {
		return "", nil, errCursorCredential
	}
	socket := filepath.Join(directory, "credential.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		_ = os.RemoveAll(directory)
		return "", nil, errCursorCredential
	}
	brokerContext, cancel := context.WithCancel(ctx)
	server := &http.Server{
		ReadHeaderTimeout: 2 * time.Second,
		WriteTimeout:      12 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return brokerContext },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/" || r.Context().Err() != nil {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			key, err := a.requestCursorCredential(r.Context(), taskID)
			defer clear(key)
			if err != nil || r.Context().Err() != nil {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(key)
		}),
	}
	go func() { _ = server.Serve(listener) }()
	return socket, func() {
		cancel()
		_ = server.Close()
		_ = listener.Close()
		_ = os.RemoveAll(directory)
	}, nil
}

func (a *Agent) requestCursorCredential(ctx context.Context, taskID string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(a.Config.BaseURL, "/")+api.CursorCredentialPath(taskID), nil)
	if err != nil {
		return nil, errCursorCredential
	}
	request.Header.Set("Authorization", "Bearer "+a.Config.Registration.AccessToken)
	client := a.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	bounded := *client
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := bounded.Do(request)
	if err != nil {
		return nil, errCursorCredential
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errCursorCredential
	}
	key, err := io.ReadAll(io.LimitReader(response.Body, 16385))
	if err != nil || len(key) == 0 || len(key) > 16384 {
		clear(key)
		return nil, errCursorCredential
	}
	return key, nil
}

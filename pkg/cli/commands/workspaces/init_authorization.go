package workspaces

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const workspaceInitCallbackPage = `<!doctype html>
<html lang="en"><meta charset="utf-8"><title>SuperPlane CLI authorization</title>
<p id="status" role="status">Connecting to the SuperPlane CLI…</p>
<script src="/callback.js"></script></html>`

const workspaceInitCallbackScript = `const authorization = new URLSearchParams(location.hash.slice(1));
history.replaceState(null, "", location.pathname);
fetch("/callback", {method: "POST", body: authorization}).then((result) => {
  if (!result.ok) throw new Error();
  document.getElementById("status").textContent = "CLI connected. Return to your terminal.";
}).catch(() => {
  document.getElementById("status").textContent = "Could not connect to the CLI. Restart workspace setup in the terminal.";
});`

func authorizeWorkspaceInit(ctx context.Context, baseURL string, notify func(string)) (string, error) {
	var nonce [32]byte
	rand.Read(nonce[:])
	state := base64.RawURLEncoding.EncodeToString(nonce[:])
	var listen net.ListenConfig
	listener, err := listen.Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("start CLI authorization: %w", err)
	}
	defer listener.Close()

	callback := "http://" + listener.Addr().String() + "/callback"
	authorizeURL, err := url.Parse(strings.TrimRight(baseURL, "/") + "/github/workspace-init")
	if err != nil {
		return "", fmt.Errorf("build workspace setup URL: %w", err)
	}
	authorizeURL.RawQuery = url.Values{"callback": {callback}, "state": {state}}.Encode()
	credentials := make(chan string, 1)
	server := &http.Server{
		Handler:           workspaceInitCallbackHandler(state, credentials),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
	}
	defer func() {
		shutdown, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	serveError := make(chan error, 1)
	go func() { serveError <- server.Serve(listener) }()
	notify(authorizeURL.String())

	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case err := <-serveError:
		return "", fmt.Errorf("listen for CLI authorization: %w", err)
	case token := <-credentials:
		return token, nil
	}
}

func workspaceInitCallbackHandler(state string, credentials chan<- string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'")
		_, _ = w.Write([]byte(workspaceInitCallbackPage))
	})
	mux.HandleFunc("GET /callback.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write([]byte(workspaceInitCallbackScript))
	})
	mux.HandleFunc("POST /callback", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := r.ParseForm(); err != nil || subtle.ConstantTimeCompare([]byte(r.PostForm.Get("state")), []byte(state)) != 1 {
			http.Error(w, "Invalid authorization state.", http.StatusBadRequest)
			return
		}
		token := r.PostForm.Get("token")
		if !strings.HasPrefix(token, "workspace-init:") {
			http.Error(w, "Invalid workspace setup token.", http.StatusBadRequest)
			return
		}
		select {
		case credentials <- token:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "CLI authorization already completed.", http.StatusConflict)
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

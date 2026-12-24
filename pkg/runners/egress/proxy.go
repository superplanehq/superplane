package egress

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/time/rate"
)

const ProxyAddress = "127.0.0.1:3128"
const SubscriptionAddress = "127.0.0.1:3129"
const SocketMount = "/superplane-network"

func ServeSocket(ctx context.Context, dir, name string, handler http.Handler) (func(), error) {
	path := filepath.Join(dir, name)
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// The host directory is private. Only this socket is accessible in the task namespace.
	if err := os.Chmod(path, 0o666); err != nil { // #nosec G302 -- the sandbox identity connects through a read-only mount of this private directory.
		_ = listener.Close()
		return nil, err
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() { _ = server.Serve(listener) }()
	return func() { _ = server.Close() }, nil
}

// Each task owns one proxy, shared by all of its commands and tunnels.
type taskProxy struct {
	*Policy
	taskID      string
	attempts    *rate.Limiter
	slots       chan struct{}
	logFailures *rate.Limiter
}

func (policy *Policy) Handler(taskCtx context.Context, taskID string) http.Handler {
	p := &taskProxy{Policy: policy, taskID: taskID, attempts: rate.NewLimiter(50, 100), slots: make(chan struct{}, 128), logFailures: rate.NewLimiter(2, 10)}
	return p.handler(taskCtx)
}

func (p *taskProxy) handler(taskCtx context.Context) http.Handler {
	forward := &httputil.ReverseProxy{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				// net/http can detach pending dials from a canceled request.
				stop := context.AfterFunc(taskCtx, cancel)
				defer stop()
				return p.dial(ctx, network, address, "80")
			},
			DisableKeepAlives:     true,
			ResponseHeaderTimeout: 30 * time.Second,
		},
		ErrorHandler: p.fail,
		Rewrite: func(req *httputil.ProxyRequest) {
			req.Out.Host = req.In.URL.Host
			req.Out.Header.Del("Proxy-Authorization")
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.mode == ModePublic {
			if !p.admit() {
				p.fail(w, r, errLimited)
				return
			}
			defer func() { <-p.slots }()
		}
		if r.Method == http.MethodConnect {
			ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
			upstream, err := p.dial(ctx, "tcp", r.Host, "80", "443")
			cancel()
			if err != nil {
				p.fail(w, r, err)
				return
			}
			connect(w, r, upstream)
			return
		}
		if r.URL.Scheme != "http" || r.URL.Host == "" || r.URL.User != nil {
			http.Error(w, "Expected an absolute HTTP proxy request", http.StatusBadRequest)
			return
		}
		if r.URL.Port() == "" {
			r.URL.Host = net.JoinHostPort(r.URL.Hostname(), "80")
		}
		forward.ServeHTTP(w, r)
	})
}

func (p *taskProxy) admit() bool {
	if !p.attempts.Allow() {
		return false
	}
	select {
	case p.slots <- struct{}{}:
		return true
	default:
		return false
	}
}

func (p *taskProxy) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, reason := failure(err)
	if p.logFailures.Allow() {
		address := r.URL.Host
		if r.Method == http.MethodConnect {
			address = r.Host
		}
		// Never log a malformed authority, raw transport error or request URL.
		normalized, _ := destination(address)
		host, port, _ := net.SplitHostPort(normalized)
		slog.Warn("Task egress request failed", "task_id", p.taskID, "host", host, "port", port, "mode", p.mode, "reason", reason, "status", status)
	}
	http.Error(w, reason, status)
}

var errLimited = errors.New("task connection limit exceeded")

func failure(err error) (int, string) {
	var networkError net.Error
	switch {
	case errors.Is(err, errDenied):
		return http.StatusForbidden, "Destination denied by task policy"
	case errors.Is(err, errLimited):
		return http.StatusTooManyRequests, "Task connection limit exceeded"
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkError) && networkError.Timeout()):
		return http.StatusGatewayTimeout, "Destination timed out"
	case errors.Is(err, errDNS):
		return http.StatusBadGateway, "DNS lookup failed"
	default:
		return http.StatusBadGateway, "Destination unavailable"
	}
}

func connect(w http.ResponseWriter, r *http.Request, upstream net.Conn) {
	defer upstream.Close()
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil || buffered.Flush() != nil {
		return
	}
	stop := context.AfterFunc(r.Context(), func() { _ = client.Close(); _ = upstream.Close() })
	defer stop()
	copyStream(client, upstream, buffered)
}

func copyStream(client, upstream net.Conn, input io.Reader) {
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(upstream, input)
		if stream, ok := upstream.(interface{ CloseWrite() error }); ok {
			_ = stream.CloseWrite()
		}
		close(done)
	}()
	_, _ = io.Copy(client, upstream)
	_ = client.Close()
	_ = upstream.Close()
	<-done
}

// StartRelay runs inside the route-free namespace. Its only upstreams are
// fixed Unix sockets mounted by the runner.
func StartRelay(ctx context.Context, sockets string) (func(), error) {
	var listeners []net.Listener
	stop := func() {
		for _, listener := range listeners {
			_ = listener.Close()
		}
	}
	for _, route := range []struct{ socket, address string }{{"egress", ProxyAddress}, {"subscription", SubscriptionAddress}} {
		path := filepath.Join(sockets, route.socket)
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			stop()
			return nil, err
		}
		listener, err := net.Listen("tcp4", route.address)
		if err != nil {
			stop()
			return nil, err
		}
		listeners = append(listeners, listener)
		go relayConnections(ctx, listener, path)
	}
	return stop, nil
}

func relayConnections(ctx context.Context, listener net.Listener, path string) {
	for {
		client, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer client.Close()
			dialer := net.Dialer{Timeout: 5 * time.Second}
			upstream, err := dialer.DialContext(ctx, "unix", path)
			if err == nil {
				copyStream(client, upstream, client)
			}
		}()
	}
}

package agent

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

const cursorStreamHandoffTimeout = 6 * time.Second

func cursorSDKInstalled() bool {
	b, err := os.ReadFile("/opt/cursor-sdk/node_modules/@cursor/sdk/package.json")
	var pkg struct{ Version string }
	return err == nil && json.Unmarshal(b, &pkg) == nil && pkg.Version == "1.5.3"
}

func (a *Agent) startCursorProxy(credential *api.RunnerAccessToken) (*subscriptionProxy, error) {
	target, err := url.Parse(a.Config.BaseURL)
	if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") {
		return nil, errCredentialRenewal
	}
	target.Path = strings.TrimRight(target.Path, "/") + api.CursorSubscriptionPath
	listener, address, err := a.subscriptionListener()
	if err != nil {
		return nil, errCredentialRenewal
	}
	session := uuid.NewString()
	config, _ := json.Marshal(map[string]string{"url": "http://" + address, "credential": session})
	p := &subscriptionProxy{url: string(config), cursor: true}
	p.grant.Store(credential)
	upstream := &httputil.ReverseProxy{
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(target)
			req.Out.Header.Set("Authorization", "Bearer "+p.grant.Load().CursorSubscriptionToken)
		},
		FlushInterval: -1,
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode >= 300 && resp.StatusCode < 400 {
				return errCredentialRenewal
			}
			if resp.Request.URL.Path == target.Path+cursor.Exchange {
				// Let the SDK distinguish reconnect and quota failures without
				// forwarding the upstream response or any provider credentials.
				if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
					resp.Body.Close()
					resp.Body = http.NoBody
					resp.Header = http.Header{"Cache-Control": {"no-store"}}
					resp.Trailer = nil
					resp.ContentLength = 0
					return nil
				}
				if resp.StatusCode != http.StatusNoContent {
					return errCredentialRenewal
				}
				resp.Body.Close()
				data := `{"accessToken":"` + session + `"}`
				resp.StatusCode = http.StatusOK
				resp.Header = http.Header{"Content-Type": {"application/json"}, "Cache-Control": {"no-store"}}
				resp.Body = io.NopCloser(strings.NewReader(data))
				resp.ContentLength = int64(len(data))
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { w.WriteHeader(http.StatusBadGateway) },
	}
	if a.HTTP != nil {
		upstream.Transport = a.HTTP.Transport
	}
	queue := cursorAppendQueue{stream: newCursorStream()}
	p.server = &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.RawPath != "" || r.Method != cursor.Method(r.URL.Path) || !p.grant.Load().ExpiresAt.After(time.Now()) ||
			subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+session)) != 1 {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == cursor.Stream || r.URL.Path == cursor.Bidi {
			queue.forward(w, r, upstream)
			return
		}
		upstream.ServeHTTP(w, r)
	})}
	if listener != nil {
		go func() { _ = p.server.Serve(listener) }()
	}
	return p, nil
}

// One task grant permits one open stream. Wait for earlier SDK messages here
// so concurrent tool results do not repeatedly run authorization on the API.
type cursorAppendQueue struct {
	mu           sync.Mutex
	stream       *cursorStream
	failedID     uuid.UUID
	failedStatus int
}

type cursorStream struct {
	id      uuid.UUID
	next    int64
	sending bool
	failure int
	cancel  context.CancelFunc
	changed chan struct{}
}

func newCursorStream() *cursorStream {
	return &cursorStream{changed: make(chan struct{})}
}

func (s *cursorStream) notify() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (q *cursorAppendQueue) forward(w http.ResponseWriter, r *http.Request, upstream *httputil.ReverseProxy) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cursor.MaxRequestBytes))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	if r.URL.Path == cursor.Stream {
		id, err := cursor.ParseStream(body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		if status := q.open(ctx, id, cancel); status != 0 {
			w.WriteHeader(status)
			return
		}
		defer q.close()
		upstream.ServeHTTP(w, r.WithContext(ctx))
		return
	}
	msg, err := cursor.ParseAppend(body, r.Header.Get(cursor.OriginalRequestIDHeader))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	stream, status := q.wait(r.Context(), msg)
	if stream == nil {
		w.WriteHeader(status)
		return
	}
	// Match the runner API timeout without applying it to the open stream.
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	status = http.StatusBadGateway
	defer func() {
		// The deadline can also expire while the proxy copies the response body.
		if ctx.Err() == context.DeadlineExceeded {
			status = http.StatusGatewayTimeout
		}
		q.finish(stream, status)
	}()
	proxy := *upstream
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if ctx.Err() == context.DeadlineExceeded {
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		upstream.ErrorHandler(w, r, err)
	}
	proxy.ModifyResponse = func(resp *http.Response) error {
		if err := upstream.ModifyResponse(resp); err != nil {
			return err
		}
		status = resp.StatusCode
		return nil
	}
	proxy.ServeHTTP(w, r.WithContext(ctx))
}

func (q *cursorAppendQueue) open(ctx context.Context, id uuid.UUID, cancel context.CancelFunc) int {
	ctx, stop := context.WithTimeout(ctx, cursorStreamHandoffTimeout)
	defer stop()
	q.mu.Lock()
	defer q.mu.Unlock()
	for q.stream.id != uuid.Nil {
		if q.stream.id == id {
			return http.StatusForbidden
		}
		if ctx.Err() != nil || !q.waitForProgress(ctx, q.stream) {
			return http.StatusServiceUnavailable
		}
	}
	if ctx.Err() != nil {
		return http.StatusServiceUnavailable
	}
	q.stream.id = id
	q.stream.cancel = cancel
	q.stream.notify()
	return 0
}

func (q *cursorAppendQueue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	close(q.stream.changed)
	if q.stream.failure != 0 {
		q.failedID, q.failedStatus = q.stream.id, q.stream.failure
	}
	q.stream = newCursorStream()
}

func (q *cursorAppendQueue) finish(stream *cursorStream, status int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if stream != q.stream {
		return
	}
	stream.sending = false
	if status == http.StatusOK {
		stream.next++
	} else {
		// The SDK needs the old stream to end before it can start a replacement.
		stream.failure = status
		stream.cancel()
	}
	stream.notify()
}

func (q *cursorAppendQueue) wait(ctx context.Context, msg *cursor.Append) (*cursorStream, int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.stream.id != msg.ID {
		// The SDK can send appends for the replacement before it opens the stream.
		handoff, cancel := context.WithTimeout(ctx, cursorStreamHandoffTimeout)
		defer cancel()
		for q.stream.id != msg.ID {
			if q.failedID == msg.ID {
				return nil, q.failedStatus
			}
			if handoff.Err() != nil || !q.waitForProgress(handoff, q.stream) {
				return nil, http.StatusGatewayTimeout
			}
		}
	}
	stream := q.stream
	for {
		if stream.failure != 0 {
			return nil, stream.failure
		}
		if stream != q.stream || msg.Sequence < stream.next {
			return nil, http.StatusForbidden
		}
		if ctx.Err() != nil {
			return nil, http.StatusGatewayTimeout
		}
		if msg.Sequence == stream.next && !stream.sending {
			stream.sending = true
			stream.notify()
			return stream, 0
		}
		if !q.waitForProgress(ctx, stream) {
			return nil, http.StatusGatewayTimeout
		}
	}
}

func (q *cursorAppendQueue) waitForProgress(ctx context.Context, stream *cursorStream) bool {
	changed := stream.changed
	var gapTimeout <-chan time.Time
	// An append already in flight follows its request deadline.
	if !stream.sending {
		timer := time.NewTimer(cursor.RequestTimeout + time.Second)
		defer timer.Stop()
		gapTimeout = timer.C
	}
	q.mu.Unlock()
	defer q.mu.Lock()
	select {
	case <-ctx.Done():
		return false
	case <-gapTimeout:
		// Prefer progress if the next append started as the timer expired.
		select {
		case <-changed:
			return true
		default:
			return false
		}
	case <-changed:
		return true
	}
}

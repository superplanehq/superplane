package agent

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/cursor"
	"github.com/superplanehq/superplane/pkg/runners/api"
)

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
	p.server = &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.RawPath != "" || r.Method != cursor.Method(r.URL.Path) || !p.grant.Load().ExpiresAt.After(time.Now()) ||
			subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+session)) != 1 {
			http.NotFound(w, r)
			return
		}
		upstream.ServeHTTP(w, r)
	})}
	if listener != nil {
		go func() { _ = p.server.Serve(listener) }()
	}
	return p, nil
}

package agent

import (
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/runners/api"
	"github.com/superplanehq/superplane/pkg/runners/egress"
)

type subscriptionProxy struct {
	url    string
	server *http.Server
	cursor bool
	grant  atomic.Pointer[api.RunnerAccessToken]
}

func (a *Agent) subscriptionListener() (net.Listener, string, error) {
	if a.Config.TaskIsolation != nil {
		return nil, egress.SubscriptionAddress, nil
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, "", err
	}
	return listener, listener.Addr().String(), nil
}

func (a *Agent) startClaudeSubscriptionProxy(credential *api.RunnerAccessToken) (*subscriptionProxy, error) {
	target, err := url.Parse(a.Config.BaseURL)
	if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") {
		return nil, errors.New("invalid SuperPlane URL for the Claude subscription proxy")
	}
	target.Path = strings.TrimRight(target.Path, "/") + api.ClaudeSubscriptionPath
	listener, address, err := a.subscriptionListener()
	if err != nil {
		return nil, errors.New("could not start the Claude subscription proxy")
	}
	prefix := "/" + uuid.NewString()
	proxy := &subscriptionProxy{url: "http://" + address + prefix}
	proxy.grant.Store(credential)
	upstream := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(target)
			request.Out.Header.Set("Authorization", "Bearer "+proxy.grant.Load().ClaudeSubscriptionToken)
		},
		ModifyResponse: func(response *http.Response) error {
			if response.StatusCode >= 300 && response.StatusCode < 400 {
				return errors.New("unexpected redirect from Claude subscription endpoint")
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "Claude subscription endpoint unavailable", http.StatusBadGateway)
		},
	}
	if a.HTTP != nil {
		upstream.Transport = a.HTTP.Transport
	}
	proxy.server = &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.StripPrefix(prefix, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/messages", "/v1/messages/count_tokens", "/usage":
				if r.Method == http.MethodPost && proxy.grant.Load().ExpiresAt.After(time.Now()) {
					upstream.ServeHTTP(w, r)
					return
				}
			}
			http.NotFound(w, r)
		})),
	}
	if listener != nil {
		go func() { _ = proxy.server.Serve(listener) }()
	}
	return proxy, nil
}

func (p *subscriptionProxy) close() {
	if p != nil {
		_ = p.server.Close()
	}
}

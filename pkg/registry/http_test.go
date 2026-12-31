package registry

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"gorm.io/gorm"
)

func Test__NewHTTPContext_InvalidCIDR(t *testing.T) {

	t.Run("invalid CIDR", func(t *testing.T) {
		ctx, err := NewHTTPContext(HTTPOptions{
			PrivateIPRanges: []string{"not-a-cidr"},
		})

		require.Error(t, err)
		require.Nil(t, ctx)
	})

	t.Run("no private IP ranges or blocked hosts", func(t *testing.T) {
		ctx, err := NewHTTPContext(HTTPOptions{})
		require.NoError(t, err)
		require.NotNil(t, ctx)
	})
}

func Test__HTTPContext__ValidateURL__DefaultConfiguration(t *testing.T) {
	ctx, err := NewHTTPContext(defaultHTTPOptions())
	require.NoError(t, err)

	tests := []struct {
		name    string
		rawURL  string
		wantErr string
	}{
		{
			name:    "scheme not allowed",
			rawURL:  "ftp://example.com/file",
			wantErr: "only http and https schemes are allowed",
		},
		{
			name:    "missing host",
			rawURL:  "http:///path",
			wantErr: "URL must have a host",
		},
		{
			name:    "blocked host subdomain",
			rawURL:  "http://api.metadata.google.internal",
			wantErr: "access to api.metadata.google.internal is not allowed",
		},
		{
			name:    "external IP",
			rawURL:  "http://8.8.8.8",
			wantErr: "",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			parsed, err := url.Parse(test.rawURL)
			require.NoError(t, err)

			err = ctx.validateURL(parsed)
			if test.wantErr == "" {
				require.NoError(t, err)
				return
			}

			require.Error(t, err)
			assert.Contains(t, err.Error(), test.wantErr)
		})
	}

	t.Run("blocked hosts", func(t *testing.T) {
		for _, host := range defaultHTTPOptions().BlockedHosts {
			t.Run(host, func(t *testing.T) {
				rawURL := "http://" + host
				if strings.Contains(host, ":") {
					rawURL = "http://[" + host + "]"
				}

				parsed, err := url.Parse(rawURL)
				require.NoError(t, err)

				err = ctx.validateURL(parsed)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "access to "+host+" is not allowed")
			})
		}
	})
}

func Test__HTTPContext__ValidateURL_AllowsNonBlockedHost(t *testing.T) {
	ctx, err := NewHTTPContext(HTTPOptions{
		BlockedHosts: []string{"example.com"},
	})
	require.NoError(t, err)

	parsed, err := url.Parse("https://example.org")
	require.NoError(t, err)
	require.NoError(t, ctx.validateURL(parsed))
}

func Test__HTTPContext__ValidateURL__BlockedHostSubdomains(t *testing.T) {
	ctx, err := NewHTTPContext(defaultHTTPOptions())
	require.NoError(t, err)

	for _, host := range defaultHTTPOptions().BlockedHosts {
		if strings.Contains(host, ":") || net.ParseIP(host) != nil {
			continue
		}

		subdomain := "sub." + host
		t.Run(subdomain, func(t *testing.T) {
			parsed, err := url.Parse("http://" + subdomain)
			require.NoError(t, err)

			err = ctx.validateURL(parsed)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "access to "+subdomain+" is not allowed")
		})
	}
}

func Test__HTTPContext__ValidateIP_IPv4MappedIPv6(t *testing.T) {
	ctx, err := NewHTTPContext(HTTPOptions{
		PrivateIPRanges: []string{"127.0.0.0/8"},
	})

	require.NoError(t, err)

	ip := net.ParseIP("::ffff:127.0.0.1")
	require.NotNil(t, ip)

	err = ctx.validateIP(ip)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "access to private IP address 127.0.0.1 is not allowed")
}

func Test__HTTPContext__Do(t *testing.T) {
	ctx, err := NewHTTPContext(HTTPOptions{
		BlockedHosts:    []string{"example.com"},
		PrivateIPRanges: []string{"127.0.0.0/8"},
	})

	require.NoError(t, err)

	t.Run("blocked host", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodPost, "https://example.com/setup/dummy-code?state=dummy-state", nil)
		require.NoError(t, err)

		_, err = ctx.Do(req)
		var denial core.NetworkDenial
		require.ErrorAs(t, err, &denial)
		assert.Contains(t, err.Error(), "access to example.com is not allowed")
		assert.NotContains(t, err.Error(), "dummy-code")
		assert.NotContains(t, err.Error(), "dummy-state")
	})

	t.Run("private IP", func(t *testing.T) {
		var hits atomic.Int32

		testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))

		t.Cleanup(testServer.Close)

		ctx, err := NewHTTPContext(defaultHTTPOptions())
		require.NoError(t, err)

		req, err := http.NewRequest(http.MethodGet, testServer.URL, nil)
		require.NoError(t, err)

		_, err = ctx.Do(req)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "access to 127.0.0.1 is not allowed")
		assert.Zero(t, hits.Load())
	})
}

func Test__HTTPContext__Do__RedirectLimit(t *testing.T) {
	var hits atomic.Int32

	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		step := strings.TrimPrefix(r.URL.Path, "/r/")
		if step == "" || step == r.URL.Path {
			http.Redirect(w, r, "/r/1", http.StatusFound)
			return
		}

		index, err := strconv.Atoi(step)
		if err != nil {
			http.Error(w, "invalid redirect index", http.StatusBadRequest)
			return
		}

		http.Redirect(w, r, "/r/"+strconv.Itoa(index+1), http.StatusFound)
	}))

	t.Cleanup(testServer.Close)

	ctx, err := NewHTTPContext(HTTPOptions{BlockedHosts: []string{"example.com"}})
	require.NoError(t, err)

	req, err := http.NewRequestWithContext(core.WithSameOriginRedirects(t.Context()), http.MethodGet, testServer.URL+"/r/0", nil)
	require.NoError(t, err)

	_, err = ctx.Do(req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stopped after 10 redirects")
	assert.GreaterOrEqual(t, hits.Load(), int32(10))
}

func TestHTTPContextSameOriginRedirectsForBearerPOST(t *testing.T) {
	const origin = "https://service.example"
	for _, test := range []struct {
		name, destination string
		wantStatus        int
	}{
		{"same origin", origin + "/final", http.StatusOK},
		{"subdomain", "https://sub.service.example/final", http.StatusTemporaryRedirect},
		{"other origin", "https://other.example/final", http.StatusTemporaryRedirect},
	} {
		t.Run(test.name, func(t *testing.T) {
			httpCtx, err := NewHTTPContext(HTTPOptions{})
			require.NoError(t, err)
			var paths []string
			httpCtx.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				require.Equal(t, "service.example", req.URL.Host)
				require.Equal(t, http.MethodPost, req.Method)
				require.Equal(t, "Bearer dummy-token", req.Header.Get("Authorization"))
				paths = append(paths, req.URL.Path)
				response := &http.Response{StatusCode: http.StatusTemporaryRedirect, Body: http.NoBody}
				switch req.URL.Path {
				case "/mcp":
					response.Header = http.Header{"Location": {"/intermediate"}}
				case "/intermediate":
					response.Header = http.Header{"Location": {test.destination}}
				case "/final":
					response.StatusCode = http.StatusOK
				default:
					t.Fatalf("unexpected redirect path: %s", req.URL.Path)
				}
				return response, nil
			})

			ctx := core.WithSameOriginRedirects(t.Context())
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/mcp", strings.NewReader("{}"))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer dummy-token")
			resp, err := httpCtx.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, test.wantStatus, resp.StatusCode)
			wantPaths := []string{"/mcp", "/intermediate"}
			if test.wantStatus == http.StatusOK {
				wantPaths = append(wantPaths, "/final")
			}
			assert.Equal(t, wantPaths, paths)
		})
	}
}

func TestHTTPContextChecksEachRedirectBeforeSending(t *testing.T) {
	httpContext, err := NewHTTPContext(HTTPOptions{})
	require.NoError(t, err)
	httpContext.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		var location string
		switch req.URL.Path {
		case "/mcp":
			location = "/mcp/"
		case "/mcp/":
			location = "/other"
		default:
			t.Fatalf("unexpected request to %s", req.URL)
		}
		return &http.Response{StatusCode: http.StatusTemporaryRedirect, Body: http.NoBody, Header: http.Header{"Location": {location}}}, nil
	})
	ctx := core.WithRedirectCheck(t.Context(), func(req *http.Request, _ []*http.Request) error {
		if req.URL.Path != "/mcp/" {
			return http.ErrUseLastResponse
		}
		return nil
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://service.example/mcp", strings.NewReader("{}"))
	require.NoError(t, err)
	resp, err := httpContext.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, "/other", resp.Header.Get("Location"))
}

func Test__HTTPContext__Do__KeepsAuthorizationOnOriginalOrigin(t *testing.T) {
	const originalURL = "https://service.example:8443/graphql"
	const authorization = "Bearer dummy-token"

	for _, test := range []struct {
		name        string
		destination string
		wantAuth    string
	}{
		{"same origin", "https://service.example:8443/redirected", authorization},
		{"different scheme", "http://service.example:8443/redirected", ""},
		{"different host", "https://sub.service.example:8443/redirected", ""},
		{"different port", "https://service.example:9443/redirected", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			httpCtx, err := NewHTTPContext(HTTPOptions{})
			require.NoError(t, err)

			type requestRecord struct {
				url           string
				authorization string
			}
			var requests []requestRecord
			httpCtx.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests = append(requests, requestRecord{req.URL.String(), req.Header.Get("Authorization")})
				resp := &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}
				if req.URL.String() == originalURL {
					resp.StatusCode = http.StatusFound
					resp.Header = http.Header{"Location": {test.destination}}
				}
				return resp, nil
			})

			ctx := core.WithCredentialRedirectPolicy(context.Background())
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, originalURL, nil)
			require.NoError(t, err)
			req.Header.Set("Authorization", authorization)

			resp, err := httpCtx.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, []requestRecord{
				{originalURL, authorization},
				{test.destination, test.wantAuth},
			}, requests)
		})
	}
}

func Test__HTTPContext__Do__RedirectToBlockedHost(t *testing.T) {
	var hits atomic.Int32

	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "http://example.com/blocked/dummy-code", http.StatusFound)
	}))
	t.Cleanup(testServer.Close)

	ctx, err := NewHTTPContext(HTTPOptions{
		BlockedHosts: []string{"example.com"},
	})
	require.NoError(t, err)

	req, err := http.NewRequest(http.MethodGet, testServer.URL, nil)
	require.NoError(t, err)

	_, err = ctx.Do(req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redirect blocked")
	assert.Contains(t, err.Error(), "access to example.com is not allowed")
	assert.NotContains(t, err.Error(), "dummy-code")
	assert.Equal(t, int32(1), hits.Load())
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// NewHTTPContextWithTransportForTest replaces only the default client's transport.
func NewHTTPContextWithTransportForTest(t *testing.T, transport func(*http.Request) (*http.Response, error)) *HTTPContext {
	t.Helper()
	ctx, err := NewHTTPContext(HTTPOptions{})
	require.NoError(t, err)
	ctx.client.Transport = roundTripFunc(transport)
	return ctx
}

func Test__HTTPContext__Do__ResponseTooLarge_ContentLength(t *testing.T) {
	ctx, err := NewHTTPContext(HTTPOptions{
		MaxResponseBytes: 5,
	})
	require.NoError(t, err)

	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "6")
		_, _ = w.Write([]byte("123456"))
	}))
	t.Cleanup(testServer.Close)

	req, err := http.NewRequest(http.MethodGet, testServer.URL, nil)
	require.NoError(t, err)

	_, err = ctx.Do(req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "response too large")
}

func Test__HTTPContext__Do__ResponseTooLarge_Streaming(t *testing.T) {
	ctx, err := NewHTTPContext(HTTPOptions{
		MaxResponseBytes: 5,
	})
	require.NoError(t, err)

	testServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		_, _ = w.Write([]byte("123456"))
	}))
	t.Cleanup(testServer.Close)

	req, err := http.NewRequest(http.MethodGet, testServer.URL, nil)
	require.NoError(t, err)

	resp, err := ctx.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	body, err := io.ReadAll(resp.Body)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "response too large")
	assert.Len(t, body, 5)
}

func Test__HTTPContext__ValidateIP__DefaultConfiguration(t *testing.T) {
	ctx, err := NewHTTPContext(defaultHTTPOptions())
	require.NoError(t, err)

	tests := []struct {
		name   string
		ipAddr string
	}{
		{
			name:   "0.0.0.0/8",
			ipAddr: "0.1.2.3",
		},
		{
			name:   "10.0.0.0/8",
			ipAddr: "10.1.2.3",
		},
		{
			name:   "172.16.0.0/12",
			ipAddr: "172.16.5.4",
		},
		{
			name:   "192.168.0.0/16",
			ipAddr: "192.168.1.2",
		},
		{
			name:   "127.0.0.0/8",
			ipAddr: "127.0.0.2",
		},
		{
			name:   "169.254.0.0/16",
			ipAddr: "169.254.1.1",
		},
		{
			name:   "::1/128",
			ipAddr: "::1",
		},
		{
			name:   "fc00::/7",
			ipAddr: "fc00::1",
		},
		{
			name:   "fe80::/10",
			ipAddr: "fe80::1",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ip := net.ParseIP(test.ipAddr)
			require.NotNil(t, ip)

			err := ctx.validateIP(ip)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "access to private IP address "+test.ipAddr+" is not allowed")
		})
	}
}

func Test__HTTPContext__PolicyResolver(t *testing.T) {
	var blocked atomic.Bool
	blocked.Store(true)

	ctx, err := NewHTTPContext(HTTPOptions{
		PolicyResolver: func() (HTTPPolicy, error) {
			if blocked.Load() {
				return HTTPPolicy{BlockedHosts: []string{"example.com"}}, nil
			}

			return HTTPPolicy{}, nil
		},
		PolicyCacheTTL: time.Hour,
	})
	require.NoError(t, err)

	parsed, err := url.Parse("https://example.com")
	require.NoError(t, err)

	require.ErrorContains(t, ctx.validateURL(parsed), "access to example.com is not allowed")

	blocked.Store(false)
	require.ErrorContains(t, ctx.validateURL(parsed), "access to example.com is not allowed")

	ctx.InvalidatePolicyCache()
	require.NoError(t, ctx.validateURL(parsed))
}

func TestHTTPContextPolicyRefreshErrorDoesNotExposeRequestURL(t *testing.T) {
	lookupErr := errors.New("policy lookup failed")
	var resolverErr error
	ctx, err := NewHTTPContext(HTTPOptions{
		PolicyResolver: func() (HTTPPolicy, error) { return HTTPPolicy{}, resolverErr },
		PolicyCacheTTL: time.Hour,
	})
	require.NoError(t, err)

	resolverErr = lookupErr
	ctx.InvalidatePolicyCache()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://example.invalid/conversion/test-setup-code", nil)
	require.NoError(t, err)

	_, err = ctx.Do(req)
	require.ErrorIs(t, err, lookupErr)
	assert.NotContains(t, err.Error(), "test-setup-code")
}

func TestHTTPContextInitialPolicyRefreshDoesNotConsumeClientTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)

	const clientTimeout = 500 * time.Millisecond
	refresh := false
	ctx, err := NewHTTPContext(HTTPOptions{
		PolicyResolver: func() (HTTPPolicy, error) {
			if refresh {
				time.Sleep(2 * clientTimeout)
			}
			return HTTPPolicy{}, nil
		},
		PolicyCacheTTL: time.Hour,
	})
	require.NoError(t, err)
	ctx.client.Timeout = clientTimeout
	refresh = true
	ctx.InvalidatePolicyCache()

	require.NoError(t, getRegistryResponse(t.Context(), t, ctx, server.URL))
}

func TestHTTPContextRefreshesBothConnectionPools(t *testing.T) {
	for _, refresh := range []struct {
		name string
		run  func(*HTTPContext)
	}{
		{"invalidation", (*HTTPContext).InvalidatePolicyCache},
		{"expiration", func(ctx *HTTPContext) {
			ctx.policyMu.Lock()
			defer ctx.policyMu.Unlock()
			ctx.policyExpiresAt = time.Now().Add(-time.Second)
		}},
	} {
		t.Run(refresh.name, func(t *testing.T) {
			var connections, hits atomic.Int32
			deniedServer := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				w.WriteHeader(http.StatusNoContent)
			}))
			deniedServer.Config.ConnState = func(_ net.Conn, state http.ConnState) {
				if state == http.StateNew {
					connections.Add(1)
				}
			}
			deniedServer.Start()
			t.Cleanup(deniedServer.Close)
			deniedURL := strings.Replace(deniedServer.URL, "127.0.0.1", "localhost", 1)

			allowedListener, err := net.Listen("tcp4", "127.0.0.2:0")
			require.NoError(t, err)
			allowedServer := &httptest.Server{
				Listener: allowedListener,
				Config: &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusNoContent)
				})},
			}
			allowedServer.Start()
			t.Cleanup(allowedServer.Close)

			policy := HTTPPolicy{
				BlockedHosts:    []string{"example.invalid"},
				PrivateIPRanges: []string{"192.0.2.0/24", "2001:db8::/32"},
			}
			var resolutions int
			ctx, err := NewHTTPContext(HTTPOptions{
				PolicyResolver: func() (HTTPPolicy, error) {
					resolutions++
					return policy, nil
				},
				PolicyCacheTTL: time.Hour,
			})
			require.NoError(t, err)

			long, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			requests := []context.Context{t.Context(), long}
			for _, request := range requests {
				require.NoError(t, getRegistryResponse(request, t, ctx, deniedURL))
			}
			require.Equal(t, int32(2), connections.Load())

			policy.BlockedHosts = []string{"EXAMPLE.INVALID"}
			refresh.run(ctx)
			for _, request := range requests {
				require.NoError(t, getRegistryResponse(request, t, ctx, deniedURL))
			}
			require.Equal(t, 2, resolutions)
			require.Equal(t, int32(2), connections.Load(), "unchanged policy must preserve both pools")

			policy.PrivateIPRanges = []string{"127.0.0.1/32", "::1/128"}
			refresh.run(ctx)
			for _, request := range requests {
				require.NoError(t, getRegistryResponse(request, t, ctx, allowedServer.URL))
				var denial core.NetworkDenial
				assert.ErrorAs(t, getRegistryResponse(request, t, ctx, deniedURL), &denial)
			}
			assert.Equal(t, 3, resolutions)
			assert.Equal(t, int32(4), hits.Load())
		})
	}
}

func TestHTTPContextRedirectUsesNewPolicyWhileHTTP2StreamIsActive(t *testing.T) {
	releaseStream := make(chan struct{})
	var redirectHits atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/redirect":
			http.Redirect(w, req, "/next", http.StatusFound)
		case "/stream":
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			select {
			case <-releaseStream:
				_, _ = io.WriteString(w, "finished")
			case <-req.Context().Done():
			}
		default:
			redirectHits.Add(1)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	destination := strings.Replace(server.URL, "127.0.0.1", "localhost", 1)

	var policy HTTPPolicy
	ctx, err := NewHTTPContext(HTTPOptions{
		PolicyResolver: func() (HTTPPolicy, error) { return policy, nil },
		PolicyCacheTTL: time.Hour,
	})
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	ctx.sharedPolicy.defaultTransport.TLSClientConfig = &tls.Config{RootCAs: roots, ServerName: "127.0.0.1"}

	requestCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, destination+"/stream", nil)
	require.NoError(t, err)
	stream, err := ctx.Do(request)
	require.NoError(t, err)
	defer stream.Body.Close()
	require.Equal(t, 2, stream.ProtoMajor)

	redirectCtx := core.WithRedirectCheck(requestCtx, func(*http.Request, []*http.Request) error {
		policy.PrivateIPRanges = []string{"127.0.0.1/32", "::1/128"}
		ctx.InvalidatePolicyCache()
		return nil
	})
	var denial core.NetworkDenial
	assert.ErrorAs(t, getRegistryResponse(redirectCtx, t, ctx, destination+"/redirect"), &denial)
	assert.Zero(t, redirectHits.Load())

	close(releaseStream)
	body, err := io.ReadAll(stream.Body)
	require.NoError(t, err)
	assert.Equal(t, "finished", string(body))
}

func getRegistryResponse(requestCtx context.Context, t *testing.T, ctx *HTTPContext, endpoint string) error {
	t.Helper()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	require.NoError(t, err)
	response, err := ctx.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	assert.Equal(t, http.StatusNoContent, response.StatusCode)
	_, err = io.Copy(io.Discard, response.Body)
	return err
}

func Test__HTTPContext__PolicyResolverInTransaction(t *testing.T) {
	var transactionResolverCalls atomic.Int32

	ctx, err := NewHTTPContext(HTTPOptions{
		PolicyResolver: func() (HTTPPolicy, error) {
			return HTTPPolicy{BlockedHosts: []string{"example.com"}}, nil
		},
		PolicyResolverInTransaction: func(tx *gorm.DB) (HTTPPolicy, error) {
			transactionResolverCalls.Add(1)
			require.NotNil(t, tx)
			return HTTPPolicy{}, nil
		},
		PolicyCacheTTL: time.Hour,
	})
	require.NoError(t, err)

	parsed, err := url.Parse("https://example.com")
	require.NoError(t, err)

	require.ErrorContains(t, ctx.validateURL(parsed), "access to example.com is not allowed")

	policy, err := ctx.activePolicy(&gorm.DB{})
	require.NoError(t, err)
	require.NoError(t, ctx.validateURLWithPolicy(policy, parsed))
	assert.Equal(t, int32(1), transactionResolverCalls.Load())

	require.ErrorContains(t, ctx.validateURL(parsed), "access to example.com is not allowed")
}

func Test__HTTPContext__PolicyResolverInTransactionDoesNotUpdateSharedCache(t *testing.T) {
	ctx, err := NewHTTPContext(HTTPOptions{
		PolicyResolver: func() (HTTPPolicy, error) {
			return HTTPPolicy{}, nil
		},
		PolicyResolverInTransaction: func(tx *gorm.DB) (HTTPPolicy, error) {
			require.NotNil(t, tx)
			return HTTPPolicy{BlockedHosts: []string{"example.com"}}, nil
		},
		PolicyCacheTTL: time.Hour,
	})
	require.NoError(t, err)

	parsed, err := url.Parse("https://example.com")
	require.NoError(t, err)

	policy, err := ctx.activePolicy(&gorm.DB{})
	require.NoError(t, err)
	require.ErrorContains(t, ctx.validateURLWithPolicy(policy, parsed), "access to example.com is not allowed")

	require.NoError(t, ctx.validateURL(parsed))
}

func Test__HTTPContext__PolicyResolverInTransactionSerializesLookupsForSameTx(t *testing.T) {
	var (
		inFlight    atomic.Int32
		maxInFlight atomic.Int32
		calls       atomic.Int32
	)

	ctx, err := NewHTTPContext(HTTPOptions{
		PolicyResolver: func() (HTTPPolicy, error) {
			return HTTPPolicy{}, nil
		},
		PolicyResolverInTransaction: func(tx *gorm.DB) (HTTPPolicy, error) {
			calls.Add(1)
			current := inFlight.Add(1)
			for {
				max := maxInFlight.Load()
				if current <= max || maxInFlight.CompareAndSwap(max, current) {
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
			inFlight.Add(-1)
			return HTTPPolicy{}, nil
		},
	})
	require.NoError(t, err)

	tx := &gorm.DB{}
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	wg.Add(2)
	for i := 0; i < 2; i++ {
		go func() {
			defer wg.Done()
			_, lookupErr := ctx.activePolicy(tx)
			errCh <- lookupErr
		}()
	}
	wg.Wait()
	close(errCh)

	for lookupErr := range errCh {
		require.NoError(t, lookupErr)
	}
	assert.Equal(t, int32(1), maxInFlight.Load())
	assert.Equal(t, int32(1), calls.Load())
}

func Test__HTTPContext__PolicyResolverInTransactionDoesNotBlockOtherTransactions(t *testing.T) {
	tx1 := &gorm.DB{}
	tx2 := &gorm.DB{}
	tx1Started := make(chan struct{})
	tx1Release := make(chan struct{})
	tx1Done := make(chan error, 1)
	tx2Done := make(chan error, 1)

	ctx, err := NewHTTPContext(HTTPOptions{
		PolicyResolver: func() (HTTPPolicy, error) {
			return HTTPPolicy{}, nil
		},
		PolicyResolverInTransaction: func(tx *gorm.DB) (HTTPPolicy, error) {
			if tx == tx1 {
				close(tx1Started)
				<-tx1Release
			}
			return HTTPPolicy{}, nil
		},
	})
	require.NoError(t, err)

	go func() {
		_, lookupErr := ctx.activePolicy(tx1)
		tx1Done <- lookupErr
	}()
	<-tx1Started

	go func() {
		_, lookupErr := ctx.activePolicy(tx2)
		tx2Done <- lookupErr
	}()

	select {
	case lookupErr := <-tx2Done:
		require.NoError(t, lookupErr)
	case <-time.After(time.Second):
		t.Fatal("lookup for a second transaction blocked on the first")
	}

	close(tx1Release)
	require.NoError(t, <-tx1Done)
}

func Test__HTTPContextInTransaction__DoUsesTransactionPolicy(t *testing.T) {
	ctx, err := NewHTTPContext(HTTPOptions{
		PolicyResolver: func() (HTTPPolicy, error) {
			return HTTPPolicy{}, nil
		},
		PolicyResolverInTransaction: func(tx *gorm.DB) (HTTPPolicy, error) {
			require.NotNil(t, tx)
			return HTTPPolicy{BlockedHosts: []string{"example.com"}}, nil
		},
	})
	require.NoError(t, err)

	request, err := http.NewRequest(http.MethodGet, "https://example.com", nil)
	require.NoError(t, err)

	requestContext, denied := core.TrackNetworkDenials(t.Context())
	tx := &gorm.DB{Statement: &gorm.Statement{Context: requestContext}}
	_, err = (&HTTPContextInTransaction{httpCtx: ctx, tx: tx}).Do(request)
	require.ErrorContains(t, err, "access to example.com is not allowed")
	require.True(t, denied.Load())
}

func TestIntegrationNetworkDenialUsesCallerContext(t *testing.T) {
	httpCtx, err := NewHTTPContext(HTTPOptions{BlockedHosts: []string{"example.com"}})
	require.NoError(t, err)
	ctx, denied := core.TrackNetworkDenials(t.Context())
	req, err := http.NewRequest(http.MethodGet, "https://example.com", nil)
	require.NoError(t, err)
	_, err = httpCtx.ForRequest(ctx).Do(req)
	require.Error(t, err)
	require.True(t, denied.Load())
}

func Test__HTTPContextInTransaction__DoDoesNotUseSharedTransportPool(t *testing.T) {
	var newConnections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "2")
		_, _ = w.Write([]byte("ok"))
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			newConnections.Add(1)
		}
	}
	server.Start()
	defer server.Close()

	ctx, err := NewHTTPContext(HTTPOptions{})
	require.NoError(t, err)

	doRequest := func(httpCtx interface {
		Do(*http.Request) (*http.Response, error)
	}) {
		request, err := http.NewRequest(http.MethodGet, server.URL, nil)
		require.NoError(t, err)

		response, err := httpCtx.Do(request)
		require.NoError(t, err)
		_, err = io.ReadAll(response.Body)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
	}

	doRequest(ctx)
	doRequest(ctx.ForRequest(t.Context()))
	assert.Equal(t, int32(1), newConnections.Load())

	doRequest(&HTTPContextInTransaction{httpCtx: ctx, tx: &gorm.DB{}})
	assert.Equal(t, int32(2), newConnections.Load())

	doRequest(ctx)
	assert.Equal(t, int32(2), newConnections.Load())
}

func defaultHTTPOptions() HTTPOptions {
	return HTTPOptions{
		BlockedHosts: []string{
			"metadata.google.internal",
			"metadata.goog",
			"metadata.azure.com",
			"169.254.169.254",
			"fd00:ec2::254",
			"kubernetes.default",
			"kubernetes.default.svc",
			"kubernetes.default.svc.cluster.local",
			"localhost",
			"127.0.0.1",
			"::1",
			"0.0.0.0",
			"::",
		},
		PrivateIPRanges: []string{
			"0.0.0.0/8",
			"10.0.0.0/8",
			"172.16.0.0/12",
			"192.168.0.0/16",
			"127.0.0.0/8",
			"169.254.0.0/16",
			"::1/128",
			"fc00::/7",
			"fe80::/10",
		},
	}
}

func Test__HTTPContext__ClientSelection(t *testing.T) {
	httpContext, err := NewHTTPContext(HTTPOptions{})
	require.NoError(t, err)

	t.Run("no deadline uses the default client", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, "https://example.com", nil)
		require.NoError(t, err)
		assert.Same(t, httpContext.client, httpContext.clientFor(req))
	})

	t.Run("deadline within the default timeout uses the default client", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com", nil)
		require.NoError(t, err)
		assert.Same(t, httpContext.client, httpContext.clientFor(req))
	})

	t.Run("deadline beyond the default timeout uses the long client", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com", nil)
		require.NoError(t, err)
		assert.Same(t, httpContext.longClient, httpContext.clientFor(req))
	})
}

func Test__HTTPContext__ClientInTransactionTimeout(t *testing.T) {
	httpContext, err := NewHTTPContext(HTTPOptions{})
	require.NoError(t, err)

	t.Run("no deadline keeps the default timeout", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, "https://example.com", nil)
		require.NoError(t, err)
		client := httpContext.clientInTransaction(req, &gorm.DB{})
		assert.Equal(t, defaultRequestTimeout, client.Timeout)
	})

	t.Run("deadline beyond the default gets the long timeout", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com", nil)
		require.NoError(t, err)
		client := httpContext.clientInTransaction(req, &gorm.DB{})
		assert.Equal(t, maxLongRequestTimeout, client.Timeout)
	})
}

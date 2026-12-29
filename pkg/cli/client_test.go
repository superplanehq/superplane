package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMethodSafeRedirectPolicyAllowsSameMethodRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusMovedPermanently)
	}))
	t.Cleanup(redirector.Close)

	client := &http.Client{CheckRedirect: methodSafeRedirectPolicy()}

	resp, err := client.Get(redirector.URL + "/test")
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestMethodSafeRedirectPolicyBlocksPostToGetRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusMovedPermanently)
	}))
	t.Cleanup(redirector.Close)

	client := &http.Client{CheckRedirect: methodSafeRedirectPolicy()}

	req, err := http.NewRequest(http.MethodPost, redirector.URL+"/api/v1/canvases", strings.NewReader(`{}`))
	require.NoError(t, err)

	_, err = client.Do(req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "refusing to follow redirect that changes method")
	require.Contains(t, err.Error(), "try https://")
}

func TestMethodSafeRedirectPolicyAllowsMethodPreservingRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)

	// 307 preserves the original method
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirector.Close)

	client := &http.Client{CheckRedirect: methodSafeRedirectPolicy()}

	req, err := http.NewRequest(http.MethodPost, redirector.URL+"/api/v1/canvases", strings.NewReader(`{}`))
	require.NoError(t, err)

	resp, err := client.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func TestAPITokenUsesTLSFromTheFirstRequestOutsideLoopback(t *testing.T) {
	for _, tc := range []struct{ saved, want string }{
		{"http://example.test:80/stage", "https://example.test/stage"},
		{"http://example.test:8443/stage", "https://example.test:8443/stage"},
		{"http://127.0.0.1:8000/stage", "http://127.0.0.1:8000/stage"},
	} {
		t.Run(tc.saved, func(t *testing.T) {
			api, err := clientForContext(ConfigContext{URL: tc.saved, APIToken: "test-token"})
			require.NoError(t, err)
			api.GetConfig().HTTPClient.Transport = redirectTestTransport(func(req *http.Request) (*http.Response, error) {
				require.Equal(t, tc.want+"/api/v1/me", req.URL.String())
				require.Equal(t, "Bearer test-token", req.Header.Get("Authorization"))
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"user":{}}`))}, nil
			})
			_, _, err = api.MeAPI.MeMe(t.Context()).Execute()
			require.NoError(t, err)
		})
	}
}

func TestAPITokenRedirectsPreserveMethodAndInstallation(t *testing.T) {
	const secureURL = "https://example.test:443/api/v1/test"
	for _, tc := range []struct {
		name      string
		baseURL   string
		target    string
		status    int
		method    string
		downgrade bool
		wantCalls int
		wantError string
	}{
		{name: "upgrade", target: secureURL, status: http.StatusPermanentRedirect, wantCalls: 2},
		{name: "canonical HTTPS port", baseURL: "https://example.test:443", target: "https://example.test/api/v1/test", status: http.StatusPermanentRedirect, wantCalls: 2},
		{name: "different HTTPS port", baseURL: "https://example.test:443", target: "https://example.test:8443/api/v1/test", status: http.StatusPermanentRedirect, wantCalls: 1, wantError: "refusing to redirect"},
		{name: "host change", target: "https://other.example.test/api/v1/test", status: http.StatusPermanentRedirect, wantCalls: 1, wantError: "refusing to redirect"},
		{name: "same installation path", baseURL: "https://example.test/stage", target: "/stage/api/v1/next", status: http.StatusPermanentRedirect, wantCalls: 2},
		{name: "different installation path", baseURL: "https://example.test/stage", target: "/prod/api/v1/test", status: http.StatusPermanentRedirect, wantCalls: 1, wantError: "selected installation"},
		{name: "similar installation path", baseURL: "https://example.test/stage", target: "/stage-other/api/v1/test", status: http.StatusPermanentRedirect, wantCalls: 1, wantError: "selected installation"},
		{name: "noncanonical installation path", baseURL: "https://example.test/stage", target: "https://example.test/stage/%2E%2E/prod/api/v1/test", status: http.StatusPermanentRedirect, wantCalls: 1, wantError: "selected installation"},
		{name: "unrelated port", target: "https://example.test:8443/api/v1/test", status: http.StatusPermanentRedirect, wantCalls: 1, wantError: "refusing to redirect"},
		{name: "method change", method: http.MethodPost, target: secureURL, status: http.StatusFound, wantCalls: 1, wantError: "changes method"},
		{name: "write replay", method: http.MethodPatch, baseURL: "https://example.test/stage", target: "/stage/api/v1/next", status: http.StatusTemporaryRedirect, wantCalls: 1, wantError: "write request"},
		{name: "write upgrade at the same endpoint", method: http.MethodPost, target: secureURL, status: http.StatusPermanentRedirect, wantCalls: 2},
		{name: "write upgrade changes path", method: http.MethodPost, target: "https://example.test/api/v1/next", status: http.StatusPermanentRedirect, wantCalls: 1, wantError: "write request"},
		{name: "write upgrade changes query", method: http.MethodPost, target: secureURL + "?mode=other", status: http.StatusPermanentRedirect, wantCalls: 1, wantError: "write request"},
		{name: "downgrade after upgrade", target: secureURL, status: http.StatusPermanentRedirect, downgrade: true, wantCalls: 2, wantError: "refusing to redirect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseURL := firstTarget(tc.baseURL, "http://example.test:80")
			api, err := clientForContext(ConfigContext{URL: baseURL, APIToken: "test-token"})
			require.NoError(t, err)
			config := api.GetConfig()
			method := firstTarget(tc.method, http.MethodGet)
			calls := 0
			config.HTTPClient.Transport = redirectTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				defer r.Body.Close()
				require.Equal(t, method, r.Method)
				require.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				require.Equal(t, `{}`, string(body))
				response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
				if calls == 1 {
					response.StatusCode = tc.status
					response.Header.Set("Location", tc.target)
				} else if tc.downgrade && calls == 2 {
					response.StatusCode = http.StatusPermanentRedirect
					response.Header.Set("Location", baseURL+"/api/v1/test")
				}
				return response, nil
			})
			req, err := http.NewRequestWithContext(t.Context(), method, baseURL+"/api/v1/test", strings.NewReader(`{}`))
			require.NoError(t, err)
			req.Header.Set("Authorization", config.DefaultHeader["Authorization"])
			response, err := config.HTTPClient.Do(req)
			if tc.wantError == "" {
				require.NoError(t, err)
				response.Body.Close()
				require.Equal(t, http.StatusOK, response.StatusCode)
			} else {
				require.ErrorContains(t, err, tc.wantError)
			}
			require.Equal(t, tc.wantCalls, calls)
		})
	}
}

type redirectTestTransport func(*http.Request) (*http.Response, error)

func (f redirectTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

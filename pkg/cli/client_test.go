package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/commands/workspaces"
	"github.com/superplanehq/superplane/pkg/cli/core"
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

func TestLegacyAPITokenRequiresAnUnauthenticatedUpgrade(t *testing.T) {
	const legacyURL = "http://example.test:80/stage"
	const secureURL = "https://example.test/stage"
	const probePath = "/api/v1/me"
	for _, tc := range []struct {
		name, target string
		status       int
	}{
		{"method preserving upgrade", secureURL + probePath, http.StatusPermanentRedirect},
		{"standard HTTPS upgrade", secureURL + probePath, http.StatusMovedPermanently},
		{"different installation", "https://example.test/prod" + probePath, http.StatusMovedPermanently},
		{"no upgrade", "", http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var probes, authenticated int
			config := clientConfigForURL(legacyURL, true)
			config.APIToken = "test-token"
			config.HTTPClient.Transport = redirectTestTransport(func(req *http.Request) (*http.Response, error) {
				switch req.URL.Scheme {
				case "http":
					probes++
					require.Equal(t, legacyURL+probePath, req.URL.String())
					require.Equal(t, http.MethodGet, req.Method)
					require.Empty(t, req.Header.Get("Authorization"))
					return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {tc.target}}, Body: http.NoBody}, nil
				case "https":
					authenticated++
					require.Equal(t, secureURL+probePath, req.URL.String())
					require.Equal(t, "Bearer test-token", req.Header.Get("Authorization"))
				default:
					t.Fatalf("unexpected scheme %s", req.URL.Scheme)
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"user":{}}`))}, nil
			})
			api := NewAPIClient(config)
			_, _, err := api.MeAPI.MeMe(t.Context()).Execute()
			if tc.target == secureURL+probePath {
				require.NoError(t, err)
				_, _, err = api.MeAPI.MeMe(t.Context()).Execute()
				require.NoError(t, err)
				require.Equal(t, 2, authenticated)
			} else {
				require.ErrorContains(t, err, "could not verify the HTTPS upgrade")
				require.Zero(t, authenticated)
			}
			require.Equal(t, 1, probes)
		})
	}
}

func TestLegacyWorkspaceFollowUpUsesTheSavedInstallationSelector(t *testing.T) {
	const savedURL = "http://example.test/stage"
	workspaceID := uuid.NewString()
	account := ConfigContext{URL: savedURL, APIToken: "test-token", OrganizationID: "current-org"}
	config := clientConfigForURL(savedURL, true)
	config.APIToken = account.APIToken
	config.HTTPClient.Transport = redirectTestTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme == "http" {
			require.Empty(t, req.Header.Get("Authorization"))
			return &http.Response{StatusCode: http.StatusMovedPermanently, Header: http.Header{"Location": {"https://example.test/stage/api/v1/me"}}, Body: http.NoBody}, nil
		}
		require.Equal(t, "/stage/api/v1/factories/"+workspaceID, req.URL.Path)
		body := io.NopCloser(strings.NewReader(fmt.Sprintf(`{"factory":{"id":%q,"key":"DEMO"}}`, workspaceID)))
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Body: body}, nil
	})
	cmd := workspaces.NewCommand(core.BindOptions{
		Configure: func(ctx *core.CommandContext) error {
			ctx.API = NewAPIClient(config)
			ctx.Config = NewCurrentContext(account)
			ctx.InstallationURL = account.URL
			return nil
		},
	}, workspaces.InitOptions{}, nil)
	var output bytes.Buffer
	cmd.SetOut(&output)
	cmd.SetArgs([]string{"describe", workspaceID})
	require.NoError(t, cmd.ExecuteContext(t.Context()))
	require.Contains(t, output.String(), "https://example.test/stage/current-org/workspaces/demo")
	require.Contains(t, output.String(), "--workspace 'http://example.test/stage/current-org/workspaces/"+workspaceID+"'")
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

package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
)

const testPublicHost = "mcp.example.com"

func TestDiscoverRejectsUnrelatedResourceBeforeAuthServerDiscovery(t *testing.T) {
	for _, source := range []string{"challenge", "well-known"} {
		t.Run(source, func(t *testing.T) {
			const endpoint = "https://mcp.example.com/mcp"
			metadata := "https://mcp.example.com/.well-known/oauth-protected-resource/mcp"
			if source == "challenge" {
				metadata = "https://mcp.example.com/resource-metadata"
			}
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				switch req.URL.String() {
				case endpoint:
					header := make(http.Header)
					if source == "challenge" {
						header.Set("WWW-Authenticate", `Bearer resource_metadata="`+metadata+`"`)
					}
					return &http.Response{StatusCode: http.StatusUnauthorized, Header: header, Body: http.NoBody}, nil
				case metadata:
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
						`{"resource":"https://other.example/mcp","authorization_servers":["https://other.example"]}`,
					))}, nil
				default:
					t.Fatalf("unexpected discovery request: %s", req.URL)
					return nil, nil
				}
			})}
			discovery, err := Discover(t.Context(), client, endpoint)
			require.ErrorContains(t, err, "does not match")
			assert.Nil(t, discovery)
		})
	}
}

func TestDiscoverUsesWWWAuthenticate(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="mcp", resource_metadata="https://mcp.example.com/.well-known/oauth-protected-resource"`)
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resource":              "https://mcp.example.com/mcp",
			"authorization_servers": []string{"https://mcp.example.com"},
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 "https://mcp.example.com",
			"authorization_endpoint": "https://mcp.example.com/authorize",
			"token_endpoint":         "https://mcp.example.com/token",
			"registration_endpoint":  "https://mcp.example.com/register",
		})
	})

	client := rewriteClient(t, mux)
	discovery, err := Discover(context.Background(), client, "https://mcp.example.com/mcp")
	require.NoError(t, err)
	assert.Equal(t, "https://mcp.example.com/authorize", discovery.AuthServer.AuthorizationEndpoint)
	assert.Equal(t, "https://mcp.example.com/token", discovery.AuthServer.TokenEndpoint)
}

func TestDiscoverUsesPathProtectedResourceWhenChallengeOmitsMetadata(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource/v1/mcp", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resource":              "https://mcp.example.com/v1/mcp",
			"authorization_servers": []string{"https://mcp.example.com/v1/mcp"},
		})
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("root protected-resource metadata should not be used when the path document exists")
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server/v1/mcp", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 "https://mcp.example.com/v1/mcp",
			"authorization_endpoint": "https://mcp.example.com/authorize",
			"token_endpoint":         "https://mcp.example.com/token",
			"registration_endpoint":  "https://mcp.example.com/register",
		})
	})

	client := rewriteClient(t, mux)
	discovery, err := Discover(context.Background(), client, "https://mcp.example.com/v1/mcp")
	require.NoError(t, err)
	assert.Equal(t, "https://mcp.example.com/v1/mcp", discovery.Resource)
	assert.Equal(t, "https://mcp.example.com/authorize", discovery.AuthServer.AuthorizationEndpoint)
	assert.Equal(t, "https://mcp.example.com/register", discovery.AuthServer.RegistrationEndpoint)
}

func TestDiscoverFallsBackToRootProtectedResource(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "tenant=a/", r.URL.RawQuery)
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"authorization_servers": []string{"https://mcp.example.com"},
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 "https://mcp.example.com",
			"authorization_endpoint": "https://mcp.example.com/authorize",
			"token_endpoint":         "https://mcp.example.com/token",
			"registration_endpoint":  "https://mcp.example.com/register",
		})
	})

	client := rewriteClient(t, mux)
	discovery, err := Discover(context.Background(), client, "https://mcp.example.com/mcp?tenant=a/")
	require.NoError(t, err)
	assert.Equal(t, "https://mcp.example.com/mcp?tenant=a/", discovery.Resource)
	assert.Equal(t, "https://mcp.example.com/token", discovery.AuthServer.TokenEndpoint)
}

func TestSelectClientIDPrefersCIMDThenDCR(t *testing.T) {
	t.Parallel()
	cimd := &Discovery{AuthServer: AuthorizationServerMetadata{ClientIDMetadataDocumentSupported: true}}
	id, useDCR, err := cimd.SelectClientID("https://app.example/.well-known/oauth-client")
	require.NoError(t, err)
	assert.False(t, useDCR)
	assert.Equal(t, "https://app.example/.well-known/oauth-client", id)

	dcr := &Discovery{AuthServer: AuthorizationServerMetadata{RegistrationEndpoint: "https://auth.example/register"}}
	id, useDCR, err = dcr.SelectClientID("https://app.example/.well-known/oauth-client")
	require.NoError(t, err)
	assert.True(t, useDCR)
	assert.Empty(t, id)

	_, _, err = (&Discovery{}).SelectClientID("https://app.example/.well-known/oauth-client")
	require.Error(t, err)
}

func TestS256ChallengeMatchesRFC7636(t *testing.T) {
	t.Parallel()
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	assert.Equal(t, "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM", S256Challenge(verifier))
	assert.True(t, VerifyS256(verifier, S256Challenge(verifier)))
	assert.False(t, VerifyS256(verifier, "other"))
}

func TestAuthorizationURLIncludesPKCEAndResource(t *testing.T) {
	t.Parallel()
	pkce := PKCE{Challenge: "abc", ChallengeMethod: "S256"}
	raw, err := AuthorizationURL("https://auth.example/authorize", "client", "https://app.example/callback", "state-1", "https://api.mobbin.com/mcp", pkce)
	require.NoError(t, err)
	parsed, err := url.Parse(raw)
	require.NoError(t, err)
	query := parsed.Query()
	assert.Equal(t, "code", query.Get("response_type"))
	assert.Equal(t, "abc", query.Get("code_challenge"))
	assert.Equal(t, "https://api.mobbin.com/mcp", query.Get("resource"))
}

func TestExchangeCodePostsVerifier(t *testing.T) {
	var posted url.Values
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		posted, _ = url.ParseQuery(string(body))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "access",
			"refresh_token": "refresh",
			"expires_in":    3600,
		})
	})
	client := rewriteClient(t, mux)

	tokens, err := ExchangeCode(context.Background(), client, "https://mcp.example.com/token", "client", "", "https://app.example/callback", "code-1", "verifier", "https://api.mobbin.com/mcp")
	require.NoError(t, err)
	assert.Equal(t, "access", tokens.AccessToken)
	assert.Equal(t, "code-1", posted.Get("code"))
	assert.Equal(t, "verifier", posted.Get("code_verifier"))
	assert.Equal(t, "https://api.mobbin.com/mcp", posted.Get("resource"))
}

func TestRefreshDoesNotSendCredentialsToAnotherOrigin(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "https://mcp.example.com/token", req.URL.String())
		return &http.Response{
			StatusCode: http.StatusTemporaryRedirect,
			Header:     http.Header{"Location": {"https://other.example/token"}},
			Body:       http.NoBody,
		}, nil
	})}
	_, err := RefreshAccessToken(t.Context(), client, "https://mcp.example.com/token", "client", "secret", "refresh", "https://mcp.example.com/mcp")
	require.ErrorContains(t, err, "HTTP 307")
}

func TestRegisterClientRestrictsRedirects(t *testing.T) {
	const endpoint = "https://mcp.example.com/register"
	for _, test := range []struct {
		name, location string
		status         int
		follow         bool
	}{
		{"canonical", "/registration", http.StatusPermanentRedirect, true},
		{"method change", "/registration", http.StatusSeeOther, false},
		{"other origin", "https://other.example/registration", http.StatusTemporaryRedirect, false},
		{"plain HTTP", "http://mcp.example.com/registration", http.StatusTemporaryRedirect, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() == endpoint {
					return &http.Response{StatusCode: test.status, Header: http.Header{"Location": {test.location}}, Body: http.NoBody}, nil
				}
				require.True(t, test.follow, "registration followed a forbidden redirect")
				assert.Equal(t, http.MethodPost, req.Method)
				var payload struct {
					RedirectURIs []string `json:"redirect_uris"`
				}
				require.NoError(t, json.NewDecoder(req.Body).Decode(&payload))
				assert.Equal(t, []string{"https://app.example/callback"}, payload.RedirectURIs)
				return &http.Response{StatusCode: http.StatusCreated, Body: io.NopCloser(strings.NewReader(`{"client_id":"test-client"}`))}, nil
			})}
			registration, err := RegisterClient(t.Context(), client, endpoint, "https://app.example/callback", "")
			if test.follow {
				require.NoError(t, err)
				assert.Equal(t, "test-client", registration.ClientID)
				return
			}
			require.Error(t, err)
		})
	}
}

func TestRevokeTokenUsesDestinationPolicy(t *testing.T) {
	const endpoint = "https://127.0.0.1/revoke"
	var requests int
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requests++
		assert.NoError(t, req.ParseForm())
		assert.Equal(t, "test-refresh", req.Form.Get("token"))
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	RevokeToken(t.Context(), client, endpoint, "client", "", "test-refresh")
	RevokeToken(t.Context(), client, "http://127.0.0.1/revoke", "client", "", "test-refresh")
	assert.Equal(t, 1, requests)

	blocked, err := registry.NewHTTPContext(registry.HTTPOptions{PrivateIPRanges: []string{"127.0.0.0/8"}})
	require.NoError(t, err)
	ctx, denied := core.TrackNetworkDenials(t.Context())
	RevokeToken(ctx, blocked, endpoint, "client", "", "test-refresh")
	assert.True(t, denied.Load())
}

func TestResourceMetadataFromWWWAuthenticate(t *testing.T) {
	t.Parallel()
	metadataURL := "https://api.mobbin.com/.well-known/oauth-protected-resource"
	header := "Bearer realm=" + `"mcp"` + ", resource_metadata=" + `"` + metadataURL + `"`
	got := resourceMetadataFromWWWAuthenticate(header)
	assert.Equal(t, metadataURL, got)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func rewriteClient(t *testing.T, handler http.Handler) *http.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	require.NoError(t, err)
	return &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			if cloned.URL.Hostname() == testPublicHost {
				cloned.URL.Scheme = target.Scheme
				cloned.URL.Host = target.Host
			}
			return http.DefaultTransport.RoundTrip(cloned)
		}),
	}
}

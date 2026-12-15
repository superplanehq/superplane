package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

func TestNewCLIAuthClientValidatesURL(t *testing.T) {
	for _, raw := range []string{
		"http://example.com",
		"https://user@example.com",
		"https://example.com?x=1",
		"https://example.com#frag",
		"https://",
	} {
		_, err := newCLIAuthClient(raw)
		require.Error(t, err, raw)
	}

	for _, raw := range []string{
		"https://example.com/",
		"http://localhost:8000",
		"http://127.0.0.1:8000",
	} {
		client, err := newCLIAuthClient(raw)
		require.NoError(t, err, raw)
		require.NotEmpty(t, client.baseURL)
	}
}

func TestCLIAuthErrorMessages(t *testing.T) {
	for _, code := range []string{
		cliauth.AccessDenied, cliauth.Expired, "rate_limited",
		"owner_setup_required", "sign_in_required", "other",
	} {
		require.NotEmpty(t, (&cliAuthError{status: 400, code: code}).Error())
	}
	require.Contains(t, (&cliAuthError{status: 418}).Error(), "418")
}

func TestPrintSignedIn(t *testing.T) {
	var out bytes.Buffer
	printSignedIn(&out, "a@example.com", "")
	require.Contains(t, out.String(), "a@example.com")
	require.NotContains(t, out.String(), "Organization")

	out.Reset()
	printSignedIn(&out, "a@example.com", "Acme")
	require.Contains(t, out.String(), "Organization: Acme")
}

func TestCLIAuthClientRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			require.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
			_ = json.NewEncoder(w).Encode(map[string]string{"email": "a@example.com"})
		default:
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(cliauth.Error{Code: cliauth.Pending})
		}
	}))
	defer server.Close()

	client, err := newCLIAuthClient(server.URL)
	require.NoError(t, err)

	var session cliauth.Session
	require.NoError(t, client.request(context.Background(), http.MethodPost, "/ok", "tok", cliauth.DeviceProof{DeviceCode: "x"}, &session))
	require.Equal(t, "a@example.com", session.Email)

	err = client.request(context.Background(), http.MethodGet, "/fail", "", nil, nil)
	var rejection *cliAuthError
	require.ErrorAs(t, err, &rejection)
	require.Equal(t, cliauth.Pending, rejection.code)
	require.Equal(t, http.StatusBadRequest, rejection.status)

	server.Close()
	require.Error(t, client.request(context.Background(), http.MethodGet, "/ok", "", nil, nil))
}

func TestWaitForApproval(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&calls, 1) < 2 {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(cliauth.Error{Code: cliauth.Pending})
			return
		}
		_ = json.NewEncoder(w).Encode(cliauth.TokenGrant{AccessToken: "sp_cli_token"})
	}))
	defer server.Close()

	client, err := newCLIAuthClient(server.URL)
	require.NoError(t, err)

	grant, err := client.waitForApproval(context.Background(), cliauth.DeviceProof{DeviceCode: "x"}, time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, "sp_cli_token", grant.AccessToken)
	require.EqualValues(t, 2, atomic.LoadInt32(&calls))
}

func TestWaitForApprovalDenied(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(cliauth.Error{Code: cliauth.AccessDenied})
	}))
	defer server.Close()

	client, err := newCLIAuthClient(server.URL)
	require.NoError(t, err)

	_, err = client.waitForApproval(context.Background(), cliauth.DeviceProof{}, time.Millisecond)
	var rejection *cliAuthError
	require.ErrorAs(t, err, &rejection)
	require.Equal(t, cliauth.AccessDenied, rejection.code)
}

func TestWaitForApprovalContextDone(t *testing.T) {
	client, err := newCLIAuthClient("http://127.0.0.1:1")
	require.NoError(t, err)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = client.waitForApproval(cancelled, cliauth.DeviceProof{}, time.Hour)
	require.ErrorContains(t, err, "cancelled")

	expired, cancelExpired := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancelExpired()
	_, err = client.waitForApproval(expired, cliauth.DeviceProof{}, time.Hour)
	var rejection *cliAuthError
	require.ErrorAs(t, err, &rejection)
	require.Equal(t, cliauth.Expired, rejection.code)
}

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
	"github.com/zalando/go-keyring"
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

func TestBrowserLoginRejectsSessionWithoutOrganization(t *testing.T) {
	setupViper(t)
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)

	accountID := uuid.New()
	var cancelled atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case cliauth.DevicePath:
			_ = json.NewEncoder(w).Encode(cliauth.DeviceGrant{
				RequestID: uuid.New(), DeviceCode: strings.Repeat("x", 43), UserCode: "TEST-CODE", Interval: 1, ExpiresIn: 10,
			})
		case cliauth.TokenPath:
			_ = json.NewEncoder(w).Encode(cliauth.TokenGrant{
				AccessToken: cliauth.CredentialPrefix + strings.Repeat("x", 43),
				Session:     cliauth.Session{AccountID: accountID, Email: "user@example.com"},
			})
		case cliauth.CancelPath:
			cancelled.Store(true)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := newCLIAuthClient(server.URL)
	require.NoError(t, err)
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	cmd.SetOut(&bytes.Buffer{})

	require.Error(t, loginWithBrowser(cmd, client, true))
	require.Empty(t, GetContexts())
	require.True(t, cancelled.Load())
}

func TestLogoutOfflineRequiresLocalFlag(t *testing.T) {
	setupViper(t)
	t.Setenv(EnvURL, "")
	t.Setenv(EnvToken, "")

	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	selected := ConfigContext{URL: server.URL, CredentialID: uuid.NewString(), CredentialKind: deviceCredential, CredentialInFile: true}
	require.NoError(t, writeCredentialFile(selected.CredentialID, cliauth.CredentialPrefix+strings.Repeat("x", 43)))
	require.NoError(t, SaveContexts([]ConfigContext{selected}))
	_, err := saveCurrent(selected)
	require.NoError(t, err)

	logout, _, err := RootCmd.Find([]string{"auth", "logout"})
	require.NoError(t, err)
	var output, warnings bytes.Buffer
	logout.SetContext(t.Context())
	logout.SetOut(&output)
	logout.SetErr(&warnings)
	t.Cleanup(func() {
		logout.SetContext(context.Background())
		logout.SetOut(nil)
		logout.SetErr(nil)
	})
	require.ErrorContains(t, logout.RunE(logout, nil), "--local")
	require.Len(t, GetContexts(), 1)
	_, err = selected.loadCredential()
	require.NoError(t, err)

	require.NoError(t, logout.Flags().Set("local", "true"))
	t.Cleanup(func() { _ = logout.Flags().Set("local", "false") })
	require.NoError(t, logout.RunE(logout, nil))
	require.Contains(t, warnings.String(), "may still be active")
	require.Empty(t, GetContexts())
	_, err = selected.loadCredential()
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestWhoamiUsesOrganizationMembershipIdentity(t *testing.T) {
	setupViper(t)

	memberID, orgID, accountID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != cliauth.SessionPath {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{
			"account_id": accountID, "user_id": memberID, "email": "user@example.com",
			"organization_id": orgID, "organization": "Example Team", "organization_slug": "example",
		})
	}))
	defer server.Close()
	selected := ConfigContext{URL: server.URL, CredentialID: uuid.NewString(), CredentialKind: deviceCredential, CredentialInFile: true}
	require.NoError(t, writeCredentialFile(selected.CredentialID, cliauth.CredentialPrefix+strings.Repeat("x", 43)))
	require.NoError(t, SaveContexts([]ConfigContext{selected}))
	_, err := saveCurrent(selected)
	require.NoError(t, err)

	var output bytes.Buffer
	renderer, err := core.NewRenderer("json", &output)
	require.NoError(t, err)
	require.NoError(t, (&whoamiCommand{}).Execute(core.CommandContext{Context: t.Context(), Renderer: renderer}))
	var identity map[string]string
	require.NoError(t, json.Unmarshal(output.Bytes(), &identity))
	require.Equal(t, memberID, identity["id"])
	require.Equal(t, "Example Team", identity["organizationName"])
	require.Equal(t, "example", identity["organizationSlug"])
	current, ok := GetCurrentContext()
	require.True(t, ok)
	require.Equal(t, "user@example.com", current.Email)
	require.Equal(t, "Example Team", current.Organization)
	require.Equal(t, "example", current.OrganizationSlug)
}

func TestConnectRejectsBrowserCredentialBeforeNetworkRequest(t *testing.T) {
	var called atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		http.NotFound(w, r)
	}))
	defer server.Close()

	credential := cliauth.CredentialPrefix + strings.Repeat("x", 43)
	err := (&ConnectCommand{}).Execute(core.CommandContext{
		Context: t.Context(),
		Args:    []string{server.URL, credential},
	})
	require.ErrorContains(t, err, "superplane auth login")
	require.False(t, called.Load())
}

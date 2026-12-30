package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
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

func recordBrowserLaunch(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	opened := filepath.Join(dir, "opened")
	t.Setenv("OPENED", opened)
	t.Setenv("PATH", dir)
	for _, launcher := range []string{"xdg-open", "open"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, launcher), []byte("#!/bin/sh\nprintf %s \"$1\" > \"$OPENED\"\n"), 0755))
	}
	return opened
}

func TestBrowserLoginCopiesCodeAndOpensBrowserOnO(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("uses the desktop browser launcher on Linux and macOS")
	}
	opened := recordBrowserLaunch(t)
	clipboard := opened + ".clipboard"
	t.Setenv("WAYLAND_DISPLAY", "wayland-test")
	for _, name := range []string{"pbcopy", "wl-copy"} {
		script := "#!/bin/sh\ntest ! -e \"$OPENED\" || exit 1\n/bin/cat > \"$OPENED.clipboard\"\n"
		require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(opened), name), []byte(script), 0755))
	}
	master, terminal, err := pty.Open()
	require.NoError(t, err)
	defer master.Close()
	defer terminal.Close()
	require.NoError(t, pty.Setsize(terminal, &pty.Winsize{Rows: 24, Cols: 100}))
	request := uuid.New()
	polling := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case cliauth.DevicePath:
			_ = json.NewEncoder(w).Encode(cliauth.DeviceGrant{
				RequestID: request, DeviceCode: strings.Repeat("x", 43), UserCode: "TEST-CODE", Interval: 1, ExpiresIn: 10,
			})
		case cliauth.TokenPath:
			select {
			case polling <- struct{}{}:
			default:
			}
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(cliauth.Error{Code: cliauth.Pending})
		case cliauth.CancelPath:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	client, err := newCLIAuthClient(server.URL)
	require.NoError(t, err)
	cmd := &cobra.Command{}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd.SetContext(ctx)
	cmd.SetIn(terminal)
	cmd.SetErr(terminal)
	cmd.SetOut(terminal)
	done := make(chan error, 1)
	go func() { done <- loginWithBrowser(cmd, client) }()
	select {
	case <-polling:
	case err := <-done:
		t.Fatalf("login stopped before approval: %v", err)
	}
	require.NoFileExists(t, opened, "login opened the browser before the user pressed O")
	require.NoFileExists(t, clipboard)
	buf := make([]byte, 4096)
	n, err := master.Read(buf)
	require.NoError(t, err)
	require.Contains(t, string(buf[:n]), "TEST-CODE")
	_, err = master.WriteString("o")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		link, _ := os.ReadFile(opened)
		return string(link) == server.URL+cliauth.AuthorizePath+request.String()
	}, 2*time.Second, 10*time.Millisecond)
	copied, err := os.ReadFile(clipboard)
	require.NoError(t, err)
	require.Equal(t, "TEST-CODE", string(copied))
	_, err = master.WriteString("\x03")
	require.NoError(t, err)
	require.ErrorContains(t, <-done, "cancelled")
}

func TestBrowserLoginSavesAccountWithoutOrganization(t *testing.T) {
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
	cmd.SetIn(strings.NewReader(""))
	cmd.Flags().String("config", "", "")
	require.NoError(t, cmd.Flags().Set("config", "stage 'account'.yaml"))
	t.Setenv(envHost, "production.example.test")
	t.Setenv(EnvURL, server.URL)
	t.Setenv(EnvToken, "environment-test-token")
	var output bytes.Buffer
	cmd.SetOut(&output)

	require.NoError(t, loginWithBrowser(cmd, client))
	require.False(t, cancelled.Load())
	require.Contains(t, output.String(), "Open the link above to approve sign-in.")
	require.Contains(t, output.String(), "Signed in to SuperPlane as user@example.com")
	unsetInstructions := strings.Index(output.String(), "Unset "+EnvURL+" and "+EnvToken)
	require.NotEqual(t, -1, unsetInstructions)
	for _, command := range []string{"list", "init"} {
		nextCommand := "superplane workspace " + command + " --hostname '" + server.URL + `' --config 'stage '"'"'account'"'"'.yaml'`
		require.Greater(t, strings.Index(output.String(), nextCommand), unsetInstructions)
	}
	contexts := GetContexts()
	require.Len(t, contexts, 1)
	require.Equal(t, deviceCredential, contexts[0].credentialType())
	require.Empty(t, contexts[0].OrganizationID)
	require.Equal(t, "user@example.com", contexts[0].Email)
}

func TestLoginRequiresUnambiguousInstallation(t *testing.T) {
	setupOrganizationCLI(t)
	const host = "example.test"
	stage, prod := "https://"+host+"/stage", "https://"+host+"/prod"
	for _, installation := range []string{stage, prod} {
		_, err := UpsertContext(ConfigContext{URL: installation, OrganizationID: uuid.NewString(), APIToken: "test-token"})
		require.NoError(t, err)
	}
	RootCmd.SetIn(strings.NewReader(""))
	t.Cleanup(func() { RootCmd.SetIn(nil) })

	_, err := executeOrganizationCLI(t, "auth", "login", "--with-token", "--hostname", host)
	require.ErrorContains(t, err, "pass a full installation URL")
	t.Setenv(envHost, host)
	_, err = executeOrganizationCLI(t, "auth", "login", "--with-token")
	require.ErrorContains(t, err, "pass a full installation URL")
	for _, selector := range [][]string{{"--hostname", stage}, {"--hostname", host, "--url", stage}} {
		_, err := executeOrganizationCLI(t, append([]string{"auth", "login", "--with-token"}, selector...)...)
		require.ErrorContains(t, err, "provide one existing API token on standard input")
	}
}

func TestLogoutRejectsAmbiguousInstallation(t *testing.T) {
	setupOrganizationCLI(t)
	const host = "example.test"
	stage, prod := "https://"+host+"/stage", "https://"+host+"/prod"
	for _, installation := range []string{stage, prod} {
		saved := ConfigContext{URL: installation, OrganizationID: uuid.NewString(), APIToken: "test-token"}
		_, err := UpsertContext(saved)
		require.NoError(t, err)
	}

	_, err := executeOrganizationCLI(t, "auth", "logout", "--hostname", host)
	require.ErrorContains(t, err, "pass a full installation URL")
	require.Len(t, GetContexts(), 2)
	_, err = executeOrganizationCLI(t, "auth", "logout", "--hostname", stage)
	require.NoError(t, err)
	accounts := GetContexts()
	require.Len(t, accounts, 1)
	require.Equal(t, prod, accounts[0].URL)
	_, err = executeOrganizationCLI(t, "auth", "logout", "--hostname", host)
	require.NoError(t, err)
	require.Empty(t, GetContexts())
}

func TestLogoutOfflineRequiresLocalFlag(t *testing.T) {
	setupOrganizationCLI(t)
	customConfig := cfgFile + " with 'quotes'.yaml"
	require.NoError(t, os.Rename(cfgFile, customConfig))
	viper.SetConfigFile(customConfig)

	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	selected := ConfigContext{URL: server.URL + "/stage", CredentialID: uuid.NewString(), CredentialKind: deviceCredential, CredentialInFile: true}
	bob := ConfigContext{URL: selected.URL, Email: "bob@example.com", CredentialID: uuid.NewString(), CredentialKind: deviceCredential, CredentialInFile: true}
	require.NoError(t, writeCredentialFile(selected.CredentialID, cliauth.CredentialPrefix+strings.Repeat("x", 43)))
	require.NoError(t, writeCredentialFile(bob.CredentialID, cliauth.CredentialPrefix+strings.Repeat("y", 43)))
	require.NoError(t, SaveContexts([]ConfigContext{bob, selected}))
	production, err := UpsertContext(ConfigContext{URL: "https://production.example.test", APIToken: "test-token", OrganizationID: uuid.NewString()})
	require.NoError(t, err)

	logout, _, err := RootCmd.Find([]string{"auth", "logout"})
	require.NoError(t, err)
	var warnings bytes.Buffer
	logout.SetErr(&warnings)
	t.Cleanup(func() { logout.SetErr(nil) })
	args := []string{"auth", "logout", "--hostname", strings.TrimPrefix(server.URL, "http://"), "--config", customConfig}
	_, err = executeOrganizationCLI(t, args...)
	require.ErrorContains(t, err, "superplane auth logout --local --hostname '"+selected.URL+"' --credential-id '"+selected.CredentialID+"' --config '"+cfgFile+` with '"'"'quotes'"'"'.yaml'`)
	require.Len(t, GetContexts(), 3)
	_, err = selected.loadCredential()
	require.NoError(t, err)

	_, err = executeOrganizationCLI(t, "auth", "switch", "--hostname", selected.URL, "--user", "bob", "--config", customConfig)
	require.NoError(t, err)
	retry := []string{"auth", "logout", "--local", "--hostname", selected.URL, "--credential-id", selected.CredentialID, "--config", customConfig}
	_, err = executeOrganizationCLI(t, retry...)
	require.NoError(t, err)
	require.Contains(t, warnings.String(), "may still be active")
	_, err = selected.loadCredential()
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = executeOrganizationCLI(t, retry...)
	require.ErrorContains(t, err, "no saved sign-in matches")
	require.Equal(t, []ConfigContext{bob, production}, GetContexts())
	_, err = bob.loadCredential()
	require.NoError(t, err)
}

func cliSessionServer(t *testing.T, accountID, memberID, orgID string, headers chan<- string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != cliauth.SessionPath {
			http.NotFound(w, r)
			return
		}
		session := map[string]string{"account_id": accountID, "email": "user@example.com"}
		if header := r.Header.Get(organizationHeader); header != "" {
			if header != orgID && header != "example" {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(cliauth.Error{Code: "organization_unavailable"})
				return
			}
			session["user_id"], session["organization_id"] = memberID, orgID
			session["organization"], session["organization_slug"] = "Example Team", "example"
		}
		if headers != nil {
			headers <- r.Header.Get(organizationHeader)
		}
		_ = json.NewEncoder(w).Encode(session)
	}))
}

func saveDeviceContextForTest(t *testing.T, selected ConfigContext) {
	t.Helper()
	selected.CredentialID, selected.CredentialKind, selected.CredentialInFile = uuid.NewString(), deviceCredential, true
	require.NoError(t, writeCredentialFile(selected.CredentialID, cliauth.CredentialPrefix+strings.Repeat("x", 43)))
	require.NoError(t, SaveContexts([]ConfigContext{selected}))
	_, err := saveCurrent(selected)
	require.NoError(t, err)
}

func TestWhoamiShowsAccountWithoutOrganization(t *testing.T) {
	setupViper(t)
	t.Setenv(EnvURL, "")
	t.Setenv(EnvToken, "")

	accountID := uuid.NewString()
	headers := make(chan string, 1)
	server := cliSessionServer(t, accountID, uuid.NewString(), uuid.NewString(), headers)
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "user@example.com"})

	var output bytes.Buffer
	renderer, err := core.NewRenderer("json", &output)
	require.NoError(t, err)
	selected, _ := GetCurrentContext()
	require.NoError(t, (&whoamiCommand{}).Execute(core.CommandContext{Context: t.Context(), Renderer: renderer, Config: NewCurrentContext(selected)}))
	var identity map[string]string
	require.NoError(t, json.Unmarshal(output.Bytes(), &identity))
	require.Equal(t, accountID, identity["id"])
	require.Equal(t, "user@example.com", identity["email"])
	require.NotContains(t, identity, "organizationId")
	require.Empty(t, <-headers)
}

func TestWhoamiUsesSelectedOrganizationMembership(t *testing.T) {
	setupViper(t)
	t.Setenv(EnvURL, "")
	t.Setenv(EnvToken, "")

	memberID, orgID := uuid.NewString(), uuid.NewString()
	headers := make(chan string, 1)
	server := cliSessionServer(t, uuid.NewString(), memberID, orgID, headers)
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "user@example.com", OrganizationID: orgID})

	var output bytes.Buffer
	renderer, err := core.NewRenderer("json", &output)
	require.NoError(t, err)
	selected, _ := GetCurrentContext()
	require.NoError(t, (&whoamiCommand{}).Execute(core.CommandContext{Context: t.Context(), Renderer: renderer, Config: NewCurrentContext(selected)}))
	var identity map[string]string
	require.NoError(t, json.Unmarshal(output.Bytes(), &identity))
	require.Equal(t, memberID, identity["id"])
	require.Equal(t, "Example Team", identity["organizationName"])
	require.Equal(t, "example", identity["organizationSlug"])
	require.Equal(t, orgID, <-headers)
}

func TestWhoamiFallsBackOnlyForSavedOrganization(t *testing.T) {
	setupOrganizationCLI(t)
	accountID, formerOrgID := uuid.NewString(), uuid.NewString()
	server := cliSessionServer(t, accountID, uuid.NewString(), uuid.NewString(), nil)
	defer server.Close()
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "user@example.com", OrganizationID: formerOrgID})

	output, err := executeOrganizationCLI(t, "whoami", "--org", formerOrgID, "-o", "json")
	require.ErrorContains(t, err, "not a member")
	require.Empty(t, output)

	output, err = executeOrganizationCLI(t, "whoami", "-o", "json")
	require.NoError(t, err)
	var identity map[string]string
	require.NoError(t, json.Unmarshal([]byte(output), &identity))
	require.Equal(t, accountID, identity["id"])
	require.NotContains(t, identity, "organizationId")
}

func TestContextSelectsNewlyJoinedOrganizationWithSavedCredential(t *testing.T) {
	setupViper(t)
	t.Setenv(EnvURL, "")
	t.Setenv(EnvToken, "")

	orgID := uuid.NewString()
	server := cliSessionServer(t, uuid.NewString(), uuid.NewString(), orgID, nil)
	defer server.Close()
	app := "old-app"
	saveDeviceContextForTest(t, ConfigContext{URL: server.URL, Email: "user@example.com", App: &app})
	before, ok := GetCurrentContext()
	require.True(t, ok)

	_, handled, err := selectDeviceOrganization(t.Context(), "other", "")
	require.True(t, handled)
	require.Error(t, err)

	selected, handled, err := selectDeviceOrganization(t.Context(), "example", "")
	require.True(t, handled)
	require.NoError(t, err)
	require.Equal(t, orgID, selected.OrganizationID)
	require.Equal(t, "Example Team", selected.Organization)
	require.Equal(t, before.CredentialID, selected.CredentialID)
	require.Nil(t, selected.App)
	current, _ := GetCurrentContext()
	require.Equal(t, orgID, current.OrganizationID)
	require.Len(t, GetContexts(), 1)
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

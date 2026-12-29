package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/google/uuid"
	"github.com/pkg/browser"
	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

const hostedAuthURL = "https://app.superplane.com"

var loginCodePattern = regexp.MustCompile(`^[A-Z0-9]{4}-[A-Z0-9]{4}$`)

type cliAuthClient struct {
	baseURL    string
	http       *http.Client
	credential *ConfigContext
}

type cliAuthError struct {
	status int
	code   string
}

func (e *cliAuthError) Error() string {
	switch e.code {
	case cliauth.AccessDenied:
		return "CLI sign-in was denied or cancelled"
	case cliauth.Expired:
		return "CLI sign-in expired. Run superplane auth login again"
	case "rate_limited":
		return "Too many CLI sign-in requests. Wait a minute and try again"
	case "owner_setup_required":
		return "Complete the SuperPlane owner setup in the browser, then try again"
	case "sign_in_required", cliauth.InvalidGrant:
		return "The CLI session is no longer valid. Run superplane auth login again"
	case "request_unavailable":
		return "Workspace setup is no longer available. Run superplane workspace init again"
	case "organization_unavailable":
		return "your account is not a member of that organization. Join it in the browser, then try again"
	case "sso_required":
		return "this organization requires SSO. Sign in through the organization in your browser, then run superplane auth login again"
	default:
		return fmt.Sprintf("SuperPlane could not complete the CLI authentication request (HTTP %d)", e.status)
	}
}

func newDeviceAuthClient(selected ConfigContext) (*cliAuthClient, error) {
	client, err := newCLIAuthClient(selected.URL)
	if err != nil {
		return nil, err
	}
	client.credential = &selected
	return client, nil
}

func init() {
	browser.Stdout = io.Discard
	browser.Stderr = io.Discard

	auth := &cobra.Command{Use: "auth", Short: "Manage CLI authentication"}
	var baseURL string
	var noBrowser, withToken bool
	login := &cobra.Command{
		Use:   "login",
		Short: "Sign in to SuperPlane",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			host := flagTarget(core.CommandContext{Cmd: cmd}, "hostname")
			installation := baseURL
			if !cmd.Flags().Changed("url") {
				host = firstTarget(host, strings.TrimSpace(os.Getenv(envHost)))
				if host != "" {
					parsed, err := hostSelector(host)
					if err != nil {
						return err
					}
					if parsed.Scheme == "" {
						if err := validateUnambiguousInstallation(host, GetContexts()); err != nil {
							return err
						}
						parsed.Scheme = "https"
					}
					if saved, ok := savedAccountForHost(host); ok {
						installation = saved.URL
					} else {
						installation = parsed.String()
					}
				}
			}
			client, err := newCLIAuthClient(installation)
			if err != nil {
				return err
			}
			if withToken {
				return importAPIToken(cmd, client)
			}
			return loginWithBrowser(cmd, client, noBrowser)
		},
	}
	login.Flags().StringVar(&baseURL, "url", hostedAuthURL, "SuperPlane installation URL")
	login.Flags().BoolVar(&noBrowser, "no-browser", false, "Print the sign-in link without opening a browser")
	login.Flags().BoolVar(&withToken, "with-token", false, "Read an existing API token from standard input")
	logout := &cobra.Command{
		Use:   "logout",
		Short: "Sign out of the active account on a host",
		Args:  cobra.NoArgs,
		RunE:  logoutCLI,
	}
	logout.Flags().Bool("local", false, "Remove the local credential without revoking the session")
	status := &cobra.Command{Use: "status", Short: "List saved sign-ins by hostname", Args: cobra.NoArgs}
	core.Bind(status, authStatusCommand{}, localBindOptions())
	switchCmd := &cobra.Command{Use: "switch", Short: "Select the active account on a host", Args: cobra.NoArgs, RunE: switchAccount}
	switchCmd.Flags().String("user", "", "account email, username, credential ID, or inline API key organization ID")
	auth.AddCommand(login, logout, status, switchCmd)
	RootCmd.AddCommand(auth)
}

func cliAuthInstallationURL(rawURL string) (string, error) {
	baseURL := normalizeBaseURL(rawURL)
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("enter a valid SuperPlane installation URL")
	}
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && isLoopbackHost(parsed.Hostname())) {
		return "", fmt.Errorf("use an HTTPS URL for the SuperPlane installation")
	}
	return baseURL, nil
}

func newCLIAuthClient(rawURL string) (*cliAuthClient, error) {
	baseURL, err := cliAuthInstallationURL(rawURL)
	if err != nil {
		return nil, err
	}
	return &cliAuthClient{
		baseURL: baseURL,
		http: &http.Client{
			Timeout: 20 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

type loginApproval struct {
	grant cliauth.TokenGrant
	err   error
}

type loginPrompt struct {
	ctx    context.Context
	code   string
	link   string
	wait   func() (cliauth.TokenGrant, error)
	result *loginApproval
	opened bool
	status string
}

type loginCodeCopied bool
type loginBrowserFailed struct{}

func copyLoginCode(ctx context.Context, code string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	write := func(name string, args ...string) bool {
		cmd := exec.CommandContext(ctx, name, args...) // #nosec G204 -- only fixed clipboard helper commands are invoked; the code is passed on stdin.
		cmd.Stdin = strings.NewReader(code)
		return cmd.Run() == nil
	}
	switch runtime.GOOS {
	case "darwin":
		return write("pbcopy")
	case "windows":
		return write("clip.exe")
	default:
		if os.Getenv("WAYLAND_DISPLAY") != "" && write("wl-copy") {
			return true
		}
		return write("xclip", "-selection", "clipboard") || write("xsel", "--clipboard", "--input")
	}
}

func (p *loginPrompt) Init() tea.Cmd {
	return func() tea.Msg {
		grant, err := p.wait()
		return loginApproval{grant: grant, err: err}
	}
}

func (p *loginPrompt) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case loginApproval:
		p.result = &msg
		return p, tea.Quit
	case loginCodeCopied:
		p.status = "Code copied. Paste it in your browser."
		if !msg {
			p.status = "Could not copy the code. Enter the code above in your browser."
		}
		return p, func() tea.Msg {
			if err := browser.OpenURL(p.link); err != nil {
				return loginBrowserFailed{}
			}
			return nil
		}
	case loginBrowserFailed:
		p.opened = false
		p.status = "Could not open the browser. Use the link above or press O to retry."
	case tea.KeyPressMsg:
		switch msg.String() {
		case "ctrl+c", "esc":
			return p, tea.Quit
		case "o", "O":
			if p.opened {
				return p, nil
			}
			p.opened = true
			p.status = "Copying the code…"
			return p, func() tea.Msg {
				return loginCodeCopied(copyLoginCode(p.ctx, p.code))
			}
		}
	}
	return p, nil
}

func (p *loginPrompt) View() tea.View {
	switch {
	case p.result != nil:
		return tea.NewView("")
	case p.status != "":
		return tea.NewView(p.status + "    Ctrl+C Cancel")
	default:
		return tea.NewView("Press O to copy the code and open your browser.    Ctrl+C Cancel")
	}
}

func (p *loginPrompt) run(cmd *cobra.Command, noBrowser bool) (cliauth.TokenGrant, error) {
	command := core.CommandContext{Cmd: cmd}
	if noBrowser || !command.IsInteractive() {
		fmt.Fprintln(cmd.OutOrStdout(), "Open the link above to approve sign-in.")
		return p.wait()
	}
	// Keep the link and code in the terminal while the shortcut is active.
	program := tea.NewProgram(p, tea.WithInput(cmd.InOrStdin()), tea.WithOutput(cmd.ErrOrStderr()))
	if _, err := program.Run(); err != nil && !errors.Is(err, tea.ErrInterrupted) {
		return cliauth.TokenGrant{}, err
	}
	if p.result == nil {
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		return cliauth.TokenGrant{}, errors.New("CLI sign-in cancelled")
	}
	return p.result.grant, p.result.err
}

func (client *cliAuthClient) cancelRequest(ctx context.Context, method, path, token string, body any) {
	cancelContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = client.request(cancelContext, method, path, token, body, nil)
}

func loginWithBrowser(cmd *cobra.Command, client *cliAuthClient, noBrowser bool) error {
	ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
	defer stop()

	var device cliauth.DeviceGrant
	if err := client.request(ctx, http.MethodPost, cliauth.DevicePath, "", cliauth.DeviceStart{Refresh: true}, &device); err != nil {
		return err
	}
	if device.RequestID == uuid.Nil || len(device.DeviceCode) != 43 || !loginCodePattern.MatchString(device.UserCode) ||
		device.Interval < 1 || device.Interval > 60 || device.ExpiresIn < 1 || device.ExpiresIn > 3600 {
		return fmt.Errorf("SuperPlane returned an invalid sign-in request")
	}
	proof := cliauth.DeviceProof{DeviceCode: device.DeviceCode}
	saved := false
	defer func() {
		if !saved {
			client.cancelRequest(ctx, http.MethodPost, cliauth.CancelPath, "", proof)
		}
	}()

	link := client.baseURL + cliauth.AuthorizePath + device.RequestID.String()
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Sign in to SuperPlane\n%s\n\nEnter this code in your browser to approve sign-in.\n\n    %s\n\n", link, device.UserCode)

	wait, cancel := context.WithTimeout(ctx, time.Duration(device.ExpiresIn)*time.Second)
	defer cancel()
	prompt := loginPrompt{ctx: wait, link: link, code: device.UserCode, wait: func() (cliauth.TokenGrant, error) {
		return client.waitForApproval(wait, proof, time.Duration(device.Interval)*time.Second)
	}}
	grant, err := prompt.run(cmd, noBrowser)
	if err != nil {
		return err
	}
	if !cliauth.IsCredential(grant.AccessToken) || grant.AccountID == uuid.Nil || grant.Email == "" {
		return fmt.Errorf("SuperPlane returned an invalid CLI session")
	}

	// Sign-in does not select an organization. A command resolves one when
	// it needs it.
	selected := ConfigContext{
		URL:            client.baseURL,
		Email:          grant.Email,
		CredentialKind: deviceCredential,
	}
	stored := grant.AccessToken
	if grant.RefreshToken != "" {
		record, err := credentialRecord(client.baseURL, grant, time.Now())
		if err != nil {
			return err
		}
		serialized, err := json.Marshal(record)
		if err != nil {
			return err
		}
		stored = string(serialized)
	}
	if err := saveCredentialContext(ctx, selected, stored, cmd.ErrOrStderr()); err != nil {
		return err
	}
	saved = true
	printSignedIn(out, grant.Email, "")
	if environment, ok := GetEnvironmentContext(); ok && compatibleHosts(client.baseURL, environment.URL) {
		fmt.Fprintf(out, "  Unset %s and %s to use this sign-in for the commands below.\n", EnvURL, EnvToken)
	}
	args := " --hostname " + core.QuoteShellArgument(client.baseURL) + core.ConfigFlagArgs(cmd)
	fmt.Fprintf(out, "  Run superplane workspace list%s to see your workspaces.\n", args)
	fmt.Fprintf(out, "  Run superplane workspace init%s to set up a workspace.\n", args)
	return nil
}

func (client *cliAuthClient) waitForApproval(ctx context.Context, proof cliauth.DeviceProof, interval time.Duration) (cliauth.TokenGrant, error) {
	var grant cliauth.TokenGrant
	err := pollBrowser(ctx, interval, func() error { return client.request(ctx, http.MethodPost, cliauth.TokenPath, "", proof, &grant) })
	if errors.Is(err, context.Canceled) {
		return grant, fmt.Errorf("CLI sign-in cancelled")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return grant, &cliAuthError{code: cliauth.Expired}
	}
	return grant, err
}

func pollBrowser(ctx context.Context, interval time.Duration, poll func() error) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}

		err := poll()
		if err == nil {
			return nil
		}
		var rejection *cliAuthError
		if errors.As(err, &rejection) {
			switch rejection.code {
			case cliauth.SlowDown:
				interval += 5 * time.Second
			case cliauth.Pending:
			default:
				return err
			}
		} else {
			var networkError net.Error
			if !errors.As(err, &networkError) || !networkError.Timeout() {
				return err
			}
			interval *= 2
		}
		timer.Reset(interval)
	}
}

func importAPIToken(cmd *cobra.Command, client *cliAuthClient) error {
	input, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 4097))
	if err != nil {
		return fmt.Errorf("read API token from standard input: %w", err)
	}
	token := strings.TrimSpace(string(input))
	if token == "" || len(input) > 4096 || strings.ContainsAny(token, " \t\r\n") ||
		cliauth.IsCredential(token) || strings.HasPrefix(token, cliauth.RefreshPrefix) {
		return fmt.Errorf("provide one existing API token on standard input")
	}

	api := NewAPIClient(&ClientConfig{BaseURL: client.baseURL, APIToken: token, HTTPClient: client.http})
	me, _, err := api.MeAPI.MeMe(cmd.Context()).Execute()
	if err != nil || me == nil || me.User == nil || me.User.GetOrganizationId() == "" {
		return fmt.Errorf("SuperPlane could not verify the API token")
	}
	orgID := me.User.GetOrganizationId()
	org, _, err := api.OrganizationAPI.OrganizationsDescribeOrganization(cmd.Context(), orgID).Execute()
	if err != nil || org == nil || org.Organization == nil || org.Organization.Metadata == nil {
		return fmt.Errorf("SuperPlane could not verify the API token organization")
	}
	selected := ConfigContext{
		URL:              client.baseURL,
		Organization:     org.Organization.Metadata.GetName(),
		OrganizationID:   orgID,
		OrganizationSlug: org.Organization.Metadata.GetSlug(),
		Email:            me.User.GetEmail(),
		CredentialKind:   apiTokenCredential,
	}
	if err := saveCredentialContext(cmd.Context(), selected, token, cmd.ErrOrStderr()); err != nil {
		return err
	}
	printSignedIn(cmd.OutOrStdout(), me.User.GetEmail(), selected.Organization)
	return nil
}

func logoutCLI(cmd *cobra.Command, _ []string) error {
	localOnly, err := cmd.Flags().GetBool("local")
	if err != nil {
		return err
	}
	selected, err := logoutAccount(core.CommandContext{Cmd: cmd})
	if err != nil {
		return err
	}
	deviceSession := selected.credentialType() == deviceCredential
	if deviceSession && selected.CredentialID != "" {
		lock, err := selected.lockCredential(cmd.Context())
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	if deviceSession && !localOnly {
		if err := revokeCLISession(cmd.Context(), selected); err != nil {
			if selected.CredentialID == "" {
				return fmt.Errorf("%w. This sign-in has no saved credential ID for a targeted local retry", err)
			}
			args := " --hostname " + core.QuoteShellArgument(selected.URL) +
				" --credential-id " + core.QuoteShellArgument(selected.CredentialID) + core.ConfigFlagArgs(cmd)
			return fmt.Errorf("%w. Use superplane auth logout --local%s to remove only the local credential", err, args)
		}
	}
	if err := removeCredentialContext(cmd.Context(), selected); err != nil {
		return err
	}
	if deviceSession && localOnly {
		fmt.Fprintln(cmd.ErrOrStderr(), "Warning: The remote CLI session may still be active.")
		fmt.Fprintln(cmd.OutOrStdout(), "Removed the local CLI context.")
		return nil
	}
	fmt.Fprintln(cmd.OutOrStdout(), "Signed out of SuperPlane.")
	return nil
}

func logoutAccount(ctx core.CommandContext) (ConfigContext, error) {
	host, credentialID := commandHost(ctx), flagTarget(ctx, "credential-id")
	if credentialID != "" {
		selected, _, err := credentialForTarget(host, credentialID)
		return selected, err
	}
	if host != "" {
		if err := validateUnambiguousInstallation(host, GetContexts()); err != nil {
			return ConfigContext{}, err
		}
	}
	if environment, ok := GetEnvironmentContext(); ok && (host == "" || compatibleHosts(host, environment.URL)) {
		return ConfigContext{}, fmt.Errorf("unset SUPERPLANE_URL and SUPERPLANE_TOKEN to sign out of a saved context")
	}
	selected, ok := savedAccountForHost(host)
	if !ok {
		return ConfigContext{}, fmt.Errorf("there is no active CLI context")
	}
	return selected, nil
}

func revokeCLISession(ctx context.Context, selected ConfigContext) error {
	client, err := newCLIAuthClient(selected.URL)
	if err != nil {
		return err
	}
	record, err := selected.loadCredentialRecord()
	if err != nil {
		return err
	}
	if record.Pending != nil {
		err := client.request(ctx, http.MethodPost, cliauth.RevokePath, "", record.Pending, nil)
		var rejection *cliAuthError
		if !errors.As(err, &rejection) || rejection.code != cliauth.InvalidGrant {
			return err
		}
		// The predecessor could have expired after the server committed the pair.
		successor := cliauth.RefreshExchange{RefreshToken: record.Pending.NextRefreshToken}
		err = client.request(ctx, http.MethodPost, cliauth.RevokePath, "", successor, nil)
		if errors.As(err, &rejection) && rejection.code == cliauth.InvalidGrant {
			return nil
		}
		return err
	}
	return client.request(ctx, http.MethodDelete, cliauth.SessionPath, record.AccessToken, nil, nil)
}

func printSignedIn(out io.Writer, email, organization string) {
	fmt.Fprintf(out, "✓ Signed in to SuperPlane as %s\n", email)
	if organization != "" {
		fmt.Fprintf(out, "  Organization: %s\n", organization)
	}
}

func (client *cliAuthClient) request(ctx context.Context, method, path, token string, payload, result any) error {
	return client.requestWithHeaders(ctx, method, path, token, nil, payload, result)
}

func (client *cliAuthClient) requestWithHeaders(ctx context.Context, method, path, token string, headers map[string]string, payload, result any) error {
	if client.credential != nil {
		var err error
		token, err = client.credential.resolveCredential(ctx)
		if err != nil {
			return err
		}
	}
	var body io.Reader
	if payload != nil {
		request, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(request)
	}
	// #nosec G704 -- The CLI uses the selected, validated installation URL and internal endpoint paths.
	req, err := http.NewRequestWithContext(ctx, method, client.baseURL+path, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}

	// #nosec G704 -- The CLI sends credentials to the selected installation and disables redirects.
	response, err := client.http.Do(req)
	if err != nil {
		return fmt.Errorf("could not reach the SuperPlane installation: %w", err)
	}
	defer response.Body.Close()

	decoder := json.NewDecoder(io.LimitReader(response.Body, 64<<10))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var reply cliauth.Error
		_ = decoder.Decode(&reply)
		return &cliAuthError{status: response.StatusCode, code: reply.Code}
	}
	if result != nil {
		return decoder.Decode(result)
	}
	return nil
}

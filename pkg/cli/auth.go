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
	"os/signal"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pkg/browser"
	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

const hostedAuthURL = "https://app.superplane.com"

type cliAuthClient struct {
	baseURL string
	http    *http.Client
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
	case "sign_in_required":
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
			client, err := newCLIAuthClient(baseURL)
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
		Short: "Sign out of the current CLI context",
		Args:  cobra.NoArgs,
		RunE:  logoutCLI,
	}
	logout.Flags().Bool("local", false, "Remove the local credential without revoking the session")
	auth.AddCommand(login, logout)
	RootCmd.AddCommand(auth)
}

func newCLIAuthClient(rawURL string) (*cliAuthClient, error) {
	baseURL := normalizeBaseURL(rawURL)
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, fmt.Errorf("enter a valid SuperPlane installation URL")
	}
	hostname := parsed.Hostname()
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && (hostname == "localhost" || net.ParseIP(hostname).IsLoopback())) {
		return nil, fmt.Errorf("use an HTTPS URL for the SuperPlane installation")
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

func openBrowser(cmd *cobra.Command, link string) {
	go func() {
		if err := browser.OpenURL(link); err != nil {
			fmt.Fprintln(cmd.ErrOrStderr(), "SuperPlane could not open the browser. Open the link to continue.")
		}
	}()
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
	if err := client.request(ctx, http.MethodPost, cliauth.DevicePath, "", nil, &device); err != nil {
		return err
	}
	if device.RequestID == uuid.Nil || len(device.DeviceCode) != 43 || len(device.UserCode) != 9 ||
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
	fmt.Fprintf(out, "Open this link to sign in to SuperPlane:\n%s\n\nEnter this code in the browser:\n\n    %s\n\n", link, device.UserCode)
	fmt.Fprintln(out, "Waiting for approval…")
	if !noBrowser {
		openBrowser(cmd, link)
	}

	wait, cancel := context.WithTimeout(ctx, time.Duration(device.ExpiresIn)*time.Second)
	defer cancel()
	grant, err := client.waitForApproval(wait, proof, time.Duration(device.Interval)*time.Second)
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
	if err := saveCredentialContext(ctx, selected, grant.AccessToken, cmd.ErrOrStderr()); err != nil {
		return err
	}
	saved = true
	printSignedIn(out, grant.Email, "")
	fmt.Fprintln(out, "  Run superplane workspace init to set up a workspace or superplane context ORGANIZATION to choose an organization.")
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
		cliauth.IsCredential(token) {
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
	if _, ok := GetEnvironmentContext(); ok {
		return fmt.Errorf("unset SUPERPLANE_URL and SUPERPLANE_TOKEN to sign out of a saved context")
	}
	selected, ok := GetCurrentContext()
	if !ok {
		return fmt.Errorf("there is no active CLI context")
	}
	localOnly, err := cmd.Flags().GetBool("local")
	if err != nil {
		return err
	}
	deviceSession := selected.credentialType() == deviceCredential
	if deviceSession && !localOnly {
		if err := revokeCLISession(cmd.Context(), selected); err != nil {
			return fmt.Errorf("%w. Use superplane auth logout --local to remove only the local credential", err)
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

func revokeCLISession(ctx context.Context, selected ConfigContext) error {
	client, err := newCLIAuthClient(selected.URL)
	if err != nil {
		return err
	}
	token, err := selected.loadCredential()
	if err != nil {
		return fmt.Errorf("could not read the local CLI credential: %w", err)
	}
	return client.request(ctx, http.MethodDelete, cliauth.SessionPath, token, nil, nil)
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
	var body io.Reader
	if payload != nil {
		request, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(request)
	}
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

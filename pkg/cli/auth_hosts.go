package cli

import (
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

const activeAccountsKey = "activeAccounts"

func commandHost(ctx core.CommandContext) string {
	host := flagTarget(ctx, "hostname")
	if flagTarget(ctx, "credential-id") != "" {
		return host
	}
	return firstTarget(host, strings.TrimSpace(os.Getenv(envHost)))
}

func hostSelector(raw string) (*url.URL, error) {
	parse := raw
	if !strings.Contains(raw, "://") {
		parse = "//" + raw
	}
	u, err := url.Parse(parse)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme == "" && u.Path != "") || (u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("enter a valid SuperPlane hostname")
	}
	u.Host = strings.ToLower(u.Host)
	return u, nil
}

func hostWithDefaultPortOmitted(u *url.URL, scheme string) string {
	if (scheme == "https" && u.Port() == "443") || (scheme == "http" && u.Port() == "80") {
		return strings.TrimSuffix(u.Host, ":"+u.Port())
	}
	return u.Host
}

func isLoopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func compatibleHosts(a, b string) bool {
	left, err := hostSelector(a)
	if err != nil {
		return false
	}
	right, err := hostSelector(b)
	if err != nil {
		return false
	}
	if left.Scheme != "" && right.Scheme != "" &&
		(left.Scheme != right.Scheme || strings.TrimRight(left.EscapedPath(), "/") != strings.TrimRight(right.EscapedPath(), "/")) {
		return false
	}
	scheme := firstTarget(left.Scheme, right.Scheme)
	if scheme == "http" && (left.Scheme == "" || right.Scheme == "") && !isLoopbackHost(left.Hostname()) {
		return false
	}
	return hostWithDefaultPortOmitted(left, scheme) == hostWithDefaultPortOmitted(right, scheme)
}

func credentialForHost(host string) (ConfigContext, bool, error) {
	return credentialForTarget(host, "")
}

func credentialForTarget(host, credentialID string) (ConfigContext, bool, error) {
	environment, usingEnv, err := environmentContext()
	if err != nil {
		return ConfigContext{}, false, err
	}
	if host != "" {
		if _, err := hostSelector(host); err != nil {
			return ConfigContext{}, false, err
		}
	}
	if credentialID != "" {
		var selected ConfigContext
		for _, account := range GetContexts() {
			if account.CredentialID != credentialID || (host != "" && !compatibleHosts(host, account.URL)) {
				continue
			}
			if selected.URL != "" {
				return ConfigContext{}, false, fmt.Errorf("multiple saved sign-ins match --credential-id %q", credentialID)
			}
			selected = account
		}
		if selected.URL == "" {
			return ConfigContext{}, false, fmt.Errorf("no saved sign-in matches --credential-id %q on the selected installation", credentialID)
		}
		if usingEnv && compatibleHosts(selected.URL, environment.URL) {
			return ConfigContext{}, false, fmt.Errorf("cannot use --credential-id with environment authentication on this installation")
		}
		return selected, false, nil
	}
	if usingEnv && (host == "" || compatibleHosts(host, environment.URL)) {
		// A legacy connect entry can identify the same inline token. Never use
		// the organization of a different credential as the token's scope.
		if saved, ok := savedAccountForHost(environment.URL); ok && saved.CredentialID == "" && saved.APIToken == environment.APIToken {
			environment.OrganizationID, environment.OrganizationSlug, environment.Organization = saved.OrganizationID, saved.OrganizationSlug, saved.Organization
		}
		return environment, true, nil
	}
	if host != "" {
		if err := validateUnambiguousInstallation(host, GetContexts()); err != nil {
			return ConfigContext{}, false, err
		}
	}
	saved, ok := savedAccountForHost(host)
	if ok {
		return saved, false, nil
	}
	if host != "" {
		quotedHost := "'" + strings.ReplaceAll(host, "'", `'\''`) + "'"
		return ConfigContext{}, false, fmt.Errorf("no saved sign-in for %s. Run superplane auth login --hostname %s", host, quotedHost)
	}
	return ConfigContext{URL: DefaultAPIURL}, false, nil
}

func savedInlineTokenForOrganization(active ConfigContext, org string) (ConfigContext, error) {
	if active.credentialType() != apiTokenCredential || active.CredentialID != "" {
		return active, nil
	}
	var selected ConfigContext
	for _, account := range GetContexts() {
		matchesOrganization := strings.EqualFold(account.OrganizationID, org) || strings.EqualFold(account.OrganizationSlug, org)
		if account.CredentialID != "" || account.credentialType() != apiTokenCredential ||
			!compatibleHosts(active.URL, account.URL) || !matchesOrganization {
			continue
		}
		if selected.URL != "" && selected.APIToken != account.APIToken {
			return ConfigContext{}, fmt.Errorf("multiple saved API tokens match organization %q on the selected installation", org)
		}
		if selected.URL == "" || ContextSelector(account) == ContextSelector(active) {
			selected = account
		}
	}
	if selected.URL == "" {
		return active, nil
	}
	return selected, nil
}

func savedAccountForHost(host string) (ConfigContext, bool) {
	current, hasCurrent := GetCurrentContext()
	if host == "" {
		return current, hasCurrent
	}
	if hasCurrent && compatibleHosts(host, current.URL) {
		return current, true
	}
	accounts := viper.GetStringMapString(activeAccountsKey)
	contexts := GetContexts()
	var fallback ConfigContext
	for i := len(contexts) - 1; i >= 0; i-- {
		account := contexts[i]
		if !compatibleHosts(host, account.URL) {
			continue
		}
		if firstTarget(accounts[activeAccountKey(account.URL)], accounts[hostKey(account.URL)]) == ContextSelector(account) {
			return account, true
		}
		if fallback.URL == "" {
			fallback = account
		}
	}
	return fallback, fallback.URL != ""
}

func hostKey(baseURL string) string {
	u, err := hostSelector(baseURL)
	if err != nil {
		return ""
	}
	return hostWithDefaultPortOmitted(u, u.Scheme)
}

func installationURL(baseURL string) string {
	u, err := hostSelector(baseURL)
	if err != nil {
		return ""
	}
	u.Host = hostWithDefaultPortOmitted(u, u.Scheme)
	return normalizeBaseURL(u.String())
}

func activeAccountKey(baseURL string) string {
	// Viper lowercases map keys. Encode the URL to preserve path case.
	return "installation:" + hex.EncodeToString([]byte(installationURL(baseURL)))
}

func setActiveAccount(config *viper.Viper, selected ConfigContext, makeCurrent bool) {
	selector := ContextSelector(selected)
	selectedKey := activeAccountKey(selected.URL)
	accounts := config.GetStringMapString(activeAccountsKey)
	if accounts == nil {
		accounts = make(map[string]string)
	}
	// Preserve the active account on the previous installation when first upgrading
	// a configuration that only has a global current context.
	current := normalizeContextSelector(config.GetString(ConfigKeyCurrentContext))
	for _, account := range readContexts(config) {
		if ContextSelector(account) != current {
			continue
		}
		key := activeAccountKey(account.URL)
		if accounts[key] == "" {
			accounts[key] = current
		}
		makeCurrent = makeCurrent || key == selectedKey
		break
	}
	accounts[selectedKey] = selector
	config.Set(activeAccountsKey, accounts)
	if makeCurrent || current == "" {
		config.Set(ConfigKeyCurrentContext, selector)
	}
}

type authAccount struct {
	Hostname       string `json:"hostname"`
	URL            string `json:"url"`
	User           string `json:"user"`
	Kind           string `json:"kind"`
	CredentialID   string `json:"credentialId,omitempty"`
	OrganizationID string `json:"organizationId,omitempty"`
	Organization   string `json:"organization,omitempty"`
	Active         bool   `json:"active"`
}

type authStatusCommand struct{}

func (authStatusCommand) Execute(ctx core.CommandContext) error {
	host := commandHost(ctx)
	if host != "" {
		if _, err := hostSelector(host); err != nil {
			return err
		}
	}
	accounts := make(map[string][]authAccount)
	activeByInstallation := make(map[string]string)
	contexts := GetContexts()
	for _, saved := range contexts {
		if host != "" && !compatibleHosts(host, saved.URL) {
			continue
		}
		installation := installationURL(saved.URL)
		if _, ok := activeByInstallation[installation]; !ok {
			active, _ := savedAccountForHost(installation)
			activeByInstallation[installation] = ContextSelector(active)
		}
		key := hostKey(saved.URL)
		account := authAccount{Hostname: key, URL: saved.URL, User: saved.Email, Kind: saved.credentialType(),
			CredentialID: saved.CredentialID, Active: ContextSelector(saved) == activeByInstallation[installation]}
		if account.Kind == apiTokenCredential {
			account.Organization = firstTarget(saved.OrganizationSlug, saved.OrganizationID, saved.Organization)
			account.OrganizationID = saved.OrganizationID
		}
		accounts[key] = append(accounts[key], account)
	}
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(accounts)
	}
	return ctx.Renderer.RenderText(func(out io.Writer) error {
		if len(accounts) == 0 {
			_, err := fmt.Fprintln(out, "No saved sign-ins.")
			return err
		}
		hosts := make([]string, 0, len(accounts))
		for host := range accounts {
			hosts = append(hosts, host)
		}
		sort.Strings(hosts)
		for _, host := range hosts {
			fmt.Fprintln(out, host)
			showInstallation := validateUnambiguousInstallation(host, contexts) != nil
			for _, account := range accounts[host] {
				active := " "
				if account.Active {
					active = "*"
				}
				fields := nonemptyAccountFields(account)
				if showInstallation {
					fields = append(fields, installationURL(account.URL))
				}
				fmt.Fprintf(out, "  %s %s\n", active, strings.Join(fields, "  "))
			}
		}
		return nil
	})
}

func nonemptyAccountFields(account authAccount) []string {
	fields := []string{firstTarget(account.User, "API token"), account.Kind}
	if account.Organization != "" {
		fields = append(fields, account.Organization)
	}
	if account.CredentialID != "" {
		fields = append(fields, account.CredentialID)
	}
	if account.Kind == apiTokenCredential && account.CredentialID == "" && account.OrganizationID != "" && account.OrganizationID != account.Organization {
		fields = append(fields, account.OrganizationID)
	}
	return fields
}

func validateUnambiguousInstallation(host string, contexts []ConfigContext) error {
	selector, err := hostSelector(host)
	if err != nil || selector.Scheme != "" {
		return err
	}
	var installation string
	for _, account := range contexts {
		if !compatibleHosts(host, account.URL) {
			continue
		}
		candidate := installationURL(account.URL)
		if installation != "" && candidate != installation {
			return fmt.Errorf("multiple installations match %s; pass a full installation URL with --hostname", host)
		}
		installation = candidate
	}
	return nil
}

func switchAccount(cmd *cobra.Command, _ []string) error {
	ctx := core.CommandContext{Cmd: cmd}
	host := commandHost(ctx)
	if host == "" {
		if current, ok := GetCurrentContext(); ok {
			host = current.URL
		}
	}
	user := flagTarget(ctx, "user")
	if user == "" || host == "" {
		return fmt.Errorf("pass --hostname and --user to select an account")
	}
	contexts := GetContexts()
	if err := validateUnambiguousInstallation(host, contexts); err != nil {
		return err
	}
	if environment, ok := GetEnvironmentContext(); ok && compatibleHosts(host, environment.URL) {
		return fmt.Errorf("environment authentication takes precedence; unset %s and %s to switch saved accounts", EnvURL, EnvToken)
	}
	var selected ConfigContext
	for i := len(contexts) - 1; i >= 0; i-- {
		account := contexts[i]
		if !compatibleHosts(host, account.URL) {
			continue
		}
		if account.CredentialID == user {
			selected = account
			break
		}
		login, _, _ := strings.Cut(account.Email, "@")
		inlineOrganizationMatch := account.credentialType() == apiTokenCredential && account.CredentialID == "" && strings.EqualFold(account.OrganizationID, user)
		if !inlineOrganizationMatch && !strings.EqualFold(account.Email, user) && !strings.EqualFold(login, user) {
			continue
		}
		if selected.URL == "" {
			selected = account
			continue
		}
		if inlineOrganizationMatch || !strings.EqualFold(selected.Email, account.Email) || selected.credentialType() != account.credentialType() ||
			(account.credentialType() == apiTokenCredential && selected.OrganizationID != account.OrganizationID) {
			return fmt.Errorf("multiple sign-ins match %q; run superplane auth status and pass a full email or credential ID", user)
		}
	}
	if selected.URL == "" {
		return fmt.Errorf("no saved sign-in for %q on %s", user, host)
	}
	if err := updateAuthConfig(cmd.Context(), func(config *viper.Viper) error {
		for _, account := range readContexts(config) {
			if ContextSelector(account) == ContextSelector(selected) {
				setActiveAccount(config, account, false)
				return nil
			}
		}
		return fmt.Errorf("the selected sign-in is no longer saved")
	}); err != nil {
		return err
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "Selected %s on %s.\n", user, installationURL(selected.URL))
	return err
}

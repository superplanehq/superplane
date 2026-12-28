package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/viper"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/cliauth"
)

const (
	EnvURL   = "SUPERPLANE_URL"
	EnvToken = "SUPERPLANE_TOKEN"
)

type ConfigContext struct {
	URL                    string                            `json:"url" yaml:"url"`
	Organization           string                            `json:"organization" yaml:"organization"`
	OrganizationSlug       string                            `json:"organizationSlug,omitempty" yaml:"organizationSlug,omitempty"`
	Email                  string                            `json:"email,omitempty" yaml:"email,omitempty"`
	OrganizationID         string                            `json:"organizationId,omitempty" yaml:"organizationId,omitempty"`
	APIToken               string                            `json:"apiToken,omitempty" yaml:"apiToken,omitempty"`
	CredentialID           string                            `json:"credentialId,omitempty" yaml:"credentialId,omitempty"`
	CredentialKind         string                            `json:"credentialKind,omitempty" yaml:"credentialKind,omitempty"`
	PendingWorkspaceSetup  *pendingWorkspaceSetup            `json:"pendingWorkspaceSetup,omitempty" yaml:"pendingWorkspaceSetup,omitempty"`
	PendingWorkspaceSetups map[string]*pendingWorkspaceSetup `json:"pendingWorkspaceSetups,omitempty" yaml:"pendingWorkspaceSetups,omitempty"`
	CredentialInFile       bool                              `json:"credentialInFile,omitempty" yaml:"credentialInFile,omitempty"`
	App                    *string                           `json:"app,omitempty" yaml:"app,omitempty"`
	Canvas                 *string                           `json:"canvas,omitempty" yaml:"canvas,omitempty"`   // deprecated: use app
	Factory                *string                           `json:"factory,omitempty" yaml:"factory,omitempty"` // deprecated: use workspace
	Workspace              *string                           `json:"workspace,omitempty" yaml:"workspace,omitempty"`
}

func activeAppID(context ConfigContext) string {
	if context.App != nil && strings.TrimSpace(*context.App) != "" {
		return strings.TrimSpace(*context.App)
	}
	if context.Canvas != nil {
		return strings.TrimSpace(*context.Canvas)
	}
	return ""
}

func normalizeBaseURL(raw string) string {
	baseURL := strings.TrimSpace(raw)
	return strings.TrimRight(baseURL, "/")
}

func normalizeContext(context ConfigContext) ConfigContext {
	context.URL = normalizeBaseURL(context.URL)
	context.Organization = strings.TrimSpace(context.Organization)
	context.OrganizationID = strings.TrimSpace(context.OrganizationID)
	context.OrganizationSlug = strings.TrimSpace(context.OrganizationSlug)
	context.Email = strings.TrimSpace(context.Email)
	context.APIToken = strings.TrimSpace(context.APIToken)
	return context
}

func ContextSelector(context ConfigContext) string {
	context = normalizeContext(context)
	if context.CredentialID != "" {
		return fmt.Sprintf("%s/@%s", context.URL, context.CredentialID)
	}
	id := context.OrganizationID
	if id == "" {
		id = context.Organization
	}
	return fmt.Sprintf("%s/%s", context.URL, id)
}

func normalizeContextSelector(raw string) string {
	selector := strings.TrimSpace(raw)
	selector = strings.TrimRight(selector, "/")

	splitIndex := strings.LastIndex(selector, "/")
	if splitIndex <= 0 || splitIndex == len(selector)-1 {
		return selector
	}

	baseURL := normalizeBaseURL(selector[:splitIndex])
	organization := strings.TrimSpace(selector[splitIndex+1:])
	return fmt.Sprintf("%s/%s", baseURL, organization)
}

func GetContexts() []ConfigContext {
	return readContexts(viper.GetViper())
}

func readContexts(config *viper.Viper) []ConfigContext {
	var contexts []ConfigContext
	if err := config.UnmarshalKey(ConfigKeyContexts, &contexts); err != nil {
		return nil
	}

	normalized := make([]ConfigContext, 0, len(contexts))
	for _, context := range contexts {
		context = normalizeContext(context)
		if context.URL == "" || (context.APIToken == "" && context.CredentialID == "") {
			continue
		}
		normalized = append(normalized, context)
	}

	return normalized
}

func GetEnvironmentContext() (ConfigContext, bool) {
	context, ok, err := environmentContext()
	if err != nil {
		return ConfigContext{}, false
	}

	return context, ok
}

func ValidateEnvironmentContext() error {
	_, _, err := environmentContext()
	return err
}

func environmentContext() (ConfigContext, bool, error) {
	rawURL, urlSet := os.LookupEnv(EnvURL)
	rawToken, tokenSet := os.LookupEnv(EnvToken)
	if !urlSet && !tokenSet {
		return ConfigContext{}, false, nil
	}

	url := normalizeBaseURL(rawURL)
	token := strings.TrimSpace(rawToken)
	if url == "" || token == "" {
		return ConfigContext{}, false, fmt.Errorf("%s and %s must both be set to use environment CLI authentication", EnvURL, EnvToken)
	}
	if strings.HasPrefix(token, cliauth.RefreshPrefix) {
		return ConfigContext{}, false, fmt.Errorf("%s requires an API token", EnvToken)
	}

	return ConfigContext{
		URL:          url,
		Organization: "environment",
		APIToken:     token,
	}, true, nil
}

func GetCurrentContext() (ConfigContext, bool) {
	contexts := GetContexts()
	if len(contexts) == 0 {
		return ConfigContext{}, false
	}

	currentSelector := normalizeContextSelector(viper.GetString(ConfigKeyCurrentContext))
	if currentSelector == "" {
		return ConfigContext{}, false
	}

	for _, context := range contexts {
		if ContextSelector(context) == currentSelector {
			return context, true
		}
	}

	return ConfigContext{}, false
}

func WriteConfig() error {
	if err := viper.WriteConfig(); err != nil {
		return fmt.Errorf("failed to write configuration: %w", err)
	}

	return nil
}

func SaveContexts(contexts []ConfigContext) error {
	viper.Set(ConfigKeyContexts, contexts)
	return WriteConfig()
}

// SwitchContext makes the context identified by (baseURL, org) current. The
// org argument matches on organization ID first and then on organization name or slug.
func SwitchContext(baseURL, org string) (*ConfigContext, error) {
	contexts := GetContexts()
	if len(contexts) == 0 {
		return nil, fmt.Errorf("no contexts configured")
	}

	url := normalizeBaseURL(baseURL)
	name := strings.TrimSpace(org)
	if url == "" {
		return nil, fmt.Errorf("base URL is required")
	}
	if name == "" {
		return nil, fmt.Errorf("organization is required")
	}

	var matchesByID, matchesByName []ConfigContext
	for _, context := range contexts {
		if context.URL != url {
			continue
		}
		if context.OrganizationID == name {
			matchesByID = append(matchesByID, context)
		}
		if context.Organization == name || context.OrganizationSlug == name {
			matchesByName = append(matchesByName, context)
		}
	}
	if len(matchesByID) > 0 {
		return saveDirectContext(matchesByID)
	}
	if len(matchesByName) > 0 {
		return saveDirectContext(matchesByName)
	}

	return nil, fmt.Errorf("no context found for %s %q", url, name)
}

func saveDirectContext(matches []ConfigContext) (*ConfigContext, error) {
	if hasStoredCredential(matches) {
		return saveCurrent(matches[len(matches)-1])
	}
	return saveCurrent(matches[0])
}

func hasStoredCredential(contexts []ConfigContext) bool {
	return slices.ContainsFunc(contexts, func(context ConfigContext) bool {
		return context.CredentialID != ""
	})
}

// sameOrganization reports whether all contexts share one non-empty organization ID.
func sameOrganization(contexts []ConfigContext) bool {
	id := contexts[0].OrganizationID
	if id == "" {
		return false
	}
	return !slices.ContainsFunc(contexts, func(c ConfigContext) bool {
		return c.OrganizationID != id
	})
}

func contextMatchesOrgArg(c ConfigContext, orgOrID string) bool {
	if c.OrganizationID != "" && c.OrganizationID == orgOrID {
		return true
	}
	return c.Organization == orgOrID || c.OrganizationSlug == orgOrID
}

func distinctBaseURLs(contexts []ConfigContext) []string {
	seen := make(map[string]struct{}, len(contexts))
	for _, c := range contexts {
		if c.URL != "" {
			seen[c.URL] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for u := range seen {
		out = append(out, u)
	}
	sort.Strings(out)
	return out
}

func formatURLBulletList(urls []string) string {
	var b strings.Builder
	for _, u := range urls {
		b.WriteString("- ")
		b.WriteString(u)
		b.WriteString("\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// savedOrganizationMatch reports the single organization ID and installation URL
// that saved contexts match for orgOrID. ok is false when nothing matches or the
// matches are ambiguous, so callers can fall back to SwitchContextByOrganization.
// errNoSavedContext marks lookups that matched no saved context, as opposed to
// ambiguous matches that the user must resolve.
var errNoSavedContext = errors.New("no context found")

func savedOrganizationMatch(orgOrID, urlFilter string) (organizationID, baseURL string, ok bool) {
	orgOrID = strings.TrimSpace(orgOrID)
	wantURL := normalizeBaseURL(urlFilter)
	var candidates []ConfigContext
	for _, c := range GetContexts() {
		if !contextMatchesOrgArg(c, orgOrID) || (wantURL != "" && c.URL != wantURL) {
			continue
		}
		candidates = append(candidates, c)
	}
	if len(candidates) == 0 || len(distinctBaseURLs(candidates)) != 1 || !sameOrganization(candidates) {
		return "", "", false
	}
	return candidates[0].OrganizationID, candidates[0].URL, candidates[0].OrganizationID != ""
}

// SwitchContextByOrganization sets the current context using organization ID, name,
// or slug across saved installations. When urlFilter is non-empty, only contexts
// at that base URL are considered (so multiple matches are always same-installation
// duplicates, never cross-installation ambiguity). Multiple matches on different
// base URLs without urlFilter returns an error that lists installations and suggests --url.
func SwitchContextByOrganization(orgOrID, urlFilter string) (*ConfigContext, error) {
	orgOrID = strings.TrimSpace(orgOrID)
	if orgOrID == "" {
		return nil, fmt.Errorf("organization id or name is required")
	}

	contexts := GetContexts()
	if len(contexts) == 0 {
		return nil, fmt.Errorf("no contexts configured")
	}

	wantURL := normalizeBaseURL(urlFilter)
	var candidates []ConfigContext
	for _, c := range contexts {
		if !contextMatchesOrgArg(c, orgOrID) {
			continue
		}
		if wantURL != "" && c.URL != wantURL {
			continue
		}
		candidates = append(candidates, c)
	}

	if len(candidates) == 0 {
		if wantURL != "" {
			return nil, fmt.Errorf("%w for %q at %s", errNoSavedContext, orgOrID, wantURL)
		}
		return nil, fmt.Errorf("%w for organization %q", errNoSavedContext, orgOrID)
	}

	if len(candidates) == 1 {
		return saveCurrent(candidates[0])
	}

	urls := distinctBaseURLs(candidates)
	if len(urls) == 1 {
		// Repeated sign-ins retain previous credentials as separate contexts.
		if hasStoredCredential(candidates) && sameOrganization(candidates) {
			return saveCurrent(candidates[len(candidates)-1])
		}
		return nil, fmt.Errorf(
			"multiple saved contexts match %q at %s; remove duplicate entries from your config",
			orgOrID,
			urls[0],
		)
	}

	return nil, fmt.Errorf(
		"ambiguous organization %q matches multiple installations:\n%s\n\nUse: superplane context %q --url <base-url>",
		orgOrID,
		formatURLBulletList(urls),
		orgOrID,
	)
}

func saveCurrent(selected ConfigContext) (*ConfigContext, error) {
	selector := ContextSelector(selected)
	err := updateAuthConfig(context.Background(), func(config *viper.Viper) error {
		for _, current := range readContexts(config) {
			if ContextSelector(current) == selector {
				selected = current
				setActiveAccount(config, current, true)
				return nil
			}
		}
		return fmt.Errorf("the selected CLI context is no longer saved")
	})
	if err != nil {
		return nil, err
	}
	return &selected, nil
}

func UpsertContext(selected ConfigContext) (ConfigContext, error) {
	selected = normalizeContext(selected)
	if selected.URL == "" {
		return ConfigContext{}, fmt.Errorf("organization URL is required")
	}
	if selected.APIToken == "" && selected.CredentialID == "" {
		return ConfigContext{}, fmt.Errorf("API token is required")
	}

	err := updateAuthConfig(context.Background(), func(config *viper.Viper) error {
		contexts := readContexts(config)
		existingIndex := findMatchingContextIndex(contexts, selected)

		if existingIndex >= 0 {
			contexts[existingIndex] = selected
		} else {
			if selected.CredentialID != "" {
				return fmt.Errorf("the selected CLI context is no longer saved")
			}
			contexts = append(contexts, selected)
		}

		config.Set(ConfigKeyContexts, contexts)
		setActiveAccount(config, selected, true)
		return nil
	})
	if err != nil {
		return ConfigContext{}, err
	}

	return selected, nil
}

func findMatchingContextIndex(contexts []ConfigContext, context ConfigContext) int {
	selector := ContextSelector(context)
	for i, existing := range contexts {
		if ContextSelector(existing) == selector {
			return i
		}
	}

	if context.OrganizationID == "" || context.Organization == "" {
		return -1
	}

	for i, existing := range contexts {
		if existing.OrganizationID != "" || existing.CredentialID != "" {
			continue
		}
		if existing.URL == context.URL && existing.Organization == context.Organization {
			return i
		}
	}

	return -1
}

/*
 * Implementation of the core.ConfigContext interface,
 * which uses the current context as the source for operations..
 */
type CurrentContext struct {
	context              ConfigContext
	saved                *ConfigContext
	readOnly             bool
	organizationSelected bool
}

func NewCurrentContext(context ConfigContext) core.ConfigContext {
	return &CurrentContext{context: context}
}

func NewEnvironmentContext(context ConfigContext) core.ConfigContext {
	return &CurrentContext{context: context, readOnly: true}
}

func (c *CurrentContext) GetActiveApp() string {
	return activeAppID(c.context)
}

func (c *CurrentContext) SetActiveApp(appID string) error {
	if c.readOnly {
		return fmt.Errorf("cannot set active automation when using %s and %s; pass --automation instead", EnvURL, EnvToken)
	}

	appID = strings.TrimSpace(appID)
	if c.saved != nil {
		return c.saveDefaults(func(saved *ConfigContext) { saved.App, saved.Canvas = &appID, nil })
	}
	c.context.App = &appID
	c.context.Canvas = nil
	_, err := UpsertContext(c.context)
	return err
}

func (c *CurrentContext) GetActiveWorkspace() string {
	if c.context.Workspace != nil {
		if v := strings.TrimSpace(*c.context.Workspace); v != "" {
			return v
		}
	}
	if c.context.Factory != nil {
		return strings.TrimSpace(*c.context.Factory)
	}
	return ""
}

func (c *CurrentContext) SetActiveWorkspace(workspaceID string) error {
	if c.readOnly {
		return fmt.Errorf("cannot set active workspace when using %s and %s; pass --workspace instead", EnvURL, EnvToken)
	}

	workspaceID = strings.TrimSpace(workspaceID)
	if c.saved != nil {
		return c.saveDefaults(func(saved *ConfigContext) { saved.Workspace, saved.Factory = &workspaceID, nil })
	}
	c.context.Workspace = &workspaceID
	_, err := UpsertContext(c.context)
	return err
}

func (c *CurrentContext) saveDefaults(update func(*ConfigContext)) error {
	return updateAuthConfig(context.Background(), func(config *viper.Viper) error {
		contexts := readContexts(config)
		for i := range contexts {
			saved := &contexts[i]
			if ContextSelector(*saved) != ContextSelector(*c.saved) || saved.OrganizationID != c.saved.OrganizationID {
				continue
			}
			if saved.OrganizationID != c.context.OrganizationID {
				return errors.New("set the default organization with superplane organizations set first")
			}
			update(saved)
			config.Set(ConfigKeyContexts, contexts)
			return nil
		}
		return errors.New("the saved CLI organization changed; run the command again")
	})
}

func (c *CurrentContext) GetURL() string {
	return c.context.URL
}

func (c *CurrentContext) GetOrganizationID() string {
	return c.context.OrganizationID
}

package gitlab

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
)

func OAuthStartPath(id uuid.UUID) string {
	return "/api/v1/integrations/" + id.String() + "/gitlab/oauth:start"
}

func OAuthCallbackURL(baseURL string, id uuid.UUID) string {
	return strings.TrimRight(baseURL, "/") + "/api/v1/integrations/" + id.String() + "/callback"
}

func (c Configuration) OAuthSetupAction(baseURL string, id uuid.UUID) core.BrowserAction {
	if c.ClientID == "" || c.ClientSecret == "" {
		return core.BrowserAction{
			OpenInNewTab: true,
			Description:  fmt.Sprintf(appSetupDescription, OAuthCallbackURL(baseURL, id), strings.Join(scopeList, ", ")),
			URL:          normalizeBaseURL(c.BaseURL) + "/-/user_settings/applications",
			Method:       http.MethodGet,
		}
	}
	return core.BrowserAction{
		Description: "Click **Open GitLab** to authorize SuperPlane to access your GitLab account.",
		URL:         OAuthStartPath(id),
		Method:      http.MethodPost,
	}
}

func (c Configuration) AuthorizationURL(callbackURL, state string) (string, error) {
	endpoint, err := url.Parse(normalizeBaseURL(c.BaseURL))
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return "", fmt.Errorf("invalid GitLab URL")
	}
	endpoint = endpoint.JoinPath("oauth", "authorize")
	endpoint.RawQuery = url.Values{
		"client_id":     {c.ClientID},
		"redirect_uri":  {callbackURL},
		"response_type": {"code"},
		"scope":         {strings.Join(scopeList, " ")},
		"state":         {state},
	}.Encode()
	return endpoint.String(), nil
}

func (c Configuration) ExchangeOAuth(httpClient core.HTTPContext, code, callbackURL string) (*TokenResponse, *Metadata, error) {
	baseURL := normalizeBaseURL(c.BaseURL)
	tokens, err := NewAuth(httpClient).exchangeCode(baseURL, c.ClientID, c.ClientSecret, code, callbackURL)
	if err != nil {
		return nil, nil, err
	}
	if tokens.AccessToken == "" {
		return nil, nil, fmt.Errorf("GitLab did not return an access token")
	}
	client := Client{baseURL: baseURL, token: tokens.AccessToken, authType: AuthTypeAppOAuth, groupID: c.GroupID, httpClient: httpClient}
	metadata, err := client.fetchMetadata()
	return tokens, metadata, err
}

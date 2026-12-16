package config

import (
	"os"
	"strings"
)

const (
	EnvSlackAppID               = "SUPERPLANE_SLACK_APP_ID"
	EnvSlackClientID            = "SUPERPLANE_SLACK_CLIENT_ID"
	EnvSlackClientSecret        = "SUPERPLANE_SLACK_CLIENT_SECRET"
	EnvSlackSigningSecret       = "SUPERPLANE_SLACK_SIGNING_SECRET"
	EnvSlackAuthorizationsToken = "SUPERPLANE_SLACK_AUTHORIZATIONS_TOKEN"
	EnvSlackMarketplaceApp      = "SUPERPLANE_SLACK_MARKETPLACE_APP"
)

type SlackAppConfig struct {
	AppID               string
	ClientID            string
	ClientSecret        string
	SigningSecret       string
	AuthorizationsToken string
	Marketplace         bool
}

func LoadSlackAppConfig() SlackAppConfig {
	return SlackAppConfig{
		AppID:               strings.TrimSpace(os.Getenv(EnvSlackAppID)),
		ClientID:            strings.TrimSpace(os.Getenv(EnvSlackClientID)),
		ClientSecret:        strings.TrimSpace(os.Getenv(EnvSlackClientSecret)),
		SigningSecret:       strings.TrimSpace(os.Getenv(EnvSlackSigningSecret)),
		AuthorizationsToken: strings.TrimSpace(os.Getenv(EnvSlackAuthorizationsToken)),
		Marketplace:         strings.EqualFold(strings.TrimSpace(os.Getenv(EnvSlackMarketplaceApp)), "true"),
	}
}

func (c SlackAppConfig) Enabled() bool {
	return c.AppID != "" && c.ClientID != "" && c.ClientSecret != "" &&
		c.SigningSecret != "" && c.AuthorizationsToken != ""
}

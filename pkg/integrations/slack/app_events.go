package slack

import (
	"context"
	"net/url"
	"slices"

	"github.com/superplanehq/superplane/pkg/config"
	"github.com/superplanehq/superplane/pkg/core"
)

type AppEvent struct {
	EventPayload
	AppID               string               `json:"api_app_id"`
	TeamID              string               `json:"team_id"`
	EventID             string               `json:"event_id"`
	EventTime           int64                `json:"event_time"`
	EventContext        string               `json:"event_context"`
	ContextEnterpriseID string               `json:"context_enterprise_id"`
	ExternalChannel     bool                 `json:"is_ext_shared_channel"`
	Authorizations      []EventAuthorization `json:"authorizations"`
}

type EventAuthorization struct {
	TeamID            string `json:"team_id"`
	Bot               bool   `json:"is_bot"`
	EnterpriseInstall bool   `json:"is_enterprise_install"`
}

func (e AppEvent) WorkspaceIDs(ctx context.Context, transport core.HTTPContext, app config.SlackAppConfig) ([]string, error) {
	if e.Event["type"] == "app_uninstalled" || e.Event["type"] == "tokens_revoked" {
		if e.TeamID == "" {
			return nil, nil
		}
		return []string{e.TeamID}, nil
	}
	authorizations := e.Authorizations
	if (e.ExternalChannel || e.ContextEnterpriseID != "") && e.EventContext != "" {
		var err error
		authorizations, err = eventAuthorizations(ctx, transport, app.AuthorizationsToken, e.EventContext)
		if err != nil {
			return nil, err
		}
	}
	var teams []string
	for _, authorization := range authorizations {
		if authorization.Bot && !authorization.EnterpriseInstall && authorization.TeamID != "" &&
			!slices.Contains(teams, authorization.TeamID) {
			teams = append(teams, authorization.TeamID)
		}
	}
	return teams, nil
}

func eventAuthorizations(ctx context.Context, transport core.HTTPContext, token, eventContext string) ([]EventAuthorization, error) {
	client := Client{ctx: ctx, http: transport, botToken: token}
	form := url.Values{"event_context": {eventContext}}
	var authorizations []EventAuthorization
	for {
		var page struct {
			Authorizations []EventAuthorization
			Metadata       responseMetadata `json:"response_metadata"`
		}
		if err := client.postForm("apps.event.authorizations.list", form, &page); err != nil {
			return nil, err
		}
		authorizations = append(authorizations, page.Authorizations...)
		if page.Metadata.NextCursor == "" {
			return authorizations, nil
		}
		form.Set("cursor", page.Metadata.NextCursor)
	}
}

func (e AppEvent) RevokedBot() bool {
	tokens, _ := e.Event["tokens"].(map[string]any)
	bot, _ := tokens["bot"].([]any)
	return len(bot) > 0
}

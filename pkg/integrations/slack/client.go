package slack

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/core"
)

const maxResponseBytes = 4 << 20

type Client struct {
	botToken string
	http     core.HTTPContext
	ctx      context.Context
}

func NewClient(ctx context.Context, integration core.IntegrationContext, transport core.HTTPContext) (*Client, error) {
	var token []byte
	var err error
	if OAuthMetadata(integration.GetMetadata()).OAuthAppID != "" {
		token, err = oauthToken(integration)
	} else {
		token, err = integration.GetConfig("botToken")
	}
	if err != nil || len(token) == 0 {
		return nil, fmt.Errorf("Slack bot token is unavailable")
	}
	if transport == nil {
		transport = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &Client{botToken: string(token), http: transport, ctx: ctx}, nil
}

type APIError struct {
	StatusCode int
	code       string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("Slack rejected the request (status %d)", e.StatusCode)
}

func slackErrorStatus(code string) int {
	switch code {
	case "ratelimited":
		return http.StatusTooManyRequests
	case "not_authed", "invalid_auth", "token_revoked", "account_inactive", "already_uninstalled":
		return http.StatusUnauthorized
	case "missing_scope", "not_in_channel", "no_permission", "not_allowed_token_type", "cant_update_message", "cant_delete_message":
		return http.StatusForbidden
	case "channel_not_found", "message_not_found", "user_not_found", "users_not_found", "file_not_found", "thread_not_found", "no_reaction":
		return http.StatusNotFound
	case "invalid_arguments", "invalid_cursor", "invalid_blocks", "invalid_text", "msg_too_long", "no_text":
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}

func (c *Client) api(method, endpoint string, query url.Values, input, output any) error {
	var body io.Reader
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			return fmt.Errorf("could not encode Slack request")
		}
		body = bytes.NewReader(encoded)
	}
	apiURL := "https://slack.com/api/" + endpoint
	if len(query) != 0 {
		apiURL += "?" + query.Encode()
	}
	response, err := c.request(method, apiURL, body, "application/json", c.botToken)
	if err != nil {
		return err
	}
	return decodeAPIResponse(response, output)
}

func decodeAPIResponse(response []byte, output any) error {
	var envelope struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if json.Unmarshal(response, &envelope) != nil {
		return fmt.Errorf("Slack returned an invalid response")
	}
	if !envelope.OK {
		return &APIError{StatusCode: slackErrorStatus(envelope.Error), code: envelope.Error}
	}
	if output != nil && json.Unmarshal(response, output) != nil {
		return fmt.Errorf("Slack returned an invalid result")
	}
	return nil
}

func (c *Client) request(method, address string, body io.Reader, contentType, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(c.ctx, method, address, body)
	if err != nil {
		return nil, fmt.Errorf("could not create Slack request")
	}
	// Do not replay writes on a redirect. Never send the token to an upload URL.
	req.GetBody = nil
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := c.http.Do(req)
	if err != nil {
		if c.ctx.Err() != nil {
			return nil, c.ctx.Err()
		}
		return nil, fmt.Errorf("Slack request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		status := resp.StatusCode
		if status < 400 || status >= 500 {
			status = http.StatusBadGateway
		}
		return nil, &APIError{StatusCode: status}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes {
		return nil, fmt.Errorf("could not read Slack response within the size limit")
	}
	return data, nil
}

type AuthTestResponse struct {
	URL    string `json:"url"`
	Team   string `json:"team"`
	TeamID string `json:"team_id"`
	User   string `json:"user"`
	UserID string `json:"user_id"`
	BotID  string `json:"bot_id"`
}

func (c *Client) AuthTest() (*AuthTestResponse, error) {
	var result AuthTestResponse
	err := c.api(http.MethodPost, "auth.test", nil, nil, &result)
	return &result, err
}

type ChannelInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	IsMember bool   `json:"is_member"`
}

type responseMetadata struct {
	NextCursor string `json:"next_cursor"`
}

func (c *Client) GetChannelInfo(channel string) (*ChannelInfo, error) {
	var result struct{ Channel *ChannelInfo }
	err := c.api(http.MethodGet, "conversations.info", url.Values{"channel": {channel}}, nil, &result)
	return result.Channel, err
}

func (c *Client) ListChannels() ([]ChannelInfo, error) {
	return c.listChannels(url.Values{})
}

func (c *Client) ListJoinedChannels() ([]ChannelInfo, error) {
	channels, err := c.listChannels(url.Values{
		"types": {"public_channel,private_channel"}, "exclude_archived": {"true"},
	})
	return slices.DeleteFunc(channels, func(channel ChannelInfo) bool { return !channel.IsMember }), err
}

func (c *Client) listChannels(query url.Values) ([]ChannelInfo, error) {
	var channels []ChannelInfo
	query.Set("limit", "200")
	seen := map[string]bool{}
	for range 50 {
		var page struct {
			Channels []ChannelInfo
			Metadata responseMetadata `json:"response_metadata"`
		}
		if err := c.api(http.MethodGet, "conversations.list", query, nil, &page); err != nil {
			return nil, err
		}
		channels = append(channels, page.Channels...)
		next := strings.TrimSpace(page.Metadata.NextCursor)
		if next == "" {
			return channels, nil
		}
		if seen[next] {
			return nil, fmt.Errorf("Slack returned a repeated cursor")
		}
		seen[next] = true
		query.Set("cursor", next)
	}
	return nil, fmt.Errorf("Slack channel listing exceeded the page limit")
}

type ChatPostMessageRequest struct {
	Channel         string `json:"channel"`
	Text            string `json:"text,omitempty"`
	Blocks          []any  `json:"blocks,omitempty"`
	ThreadTimestamp string `json:"thread_ts,omitempty"`
}

type ChatPostMessageResponse struct {
	Channel string         `json:"channel"`
	TS      string         `json:"ts"`
	Message map[string]any `json:"message"`
}

func (c *Client) PostMessage(req ChatPostMessageRequest) (*ChatPostMessageResponse, error) {
	var result ChatPostMessageResponse
	err := c.api(http.MethodPost, "chat.postMessage", nil, req, &result)
	return &result, err
}

package telegram

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/superplanehq/superplane/pkg/core"
)

const defaultBaseURL = "https://api.telegram.org"

// Client talks to the Telegram Bot API on behalf of an integration.
type Client struct {
	BotToken string
	BaseURL  string
	http     core.HTTPContext
}

// APIError is an error response returned by the Telegram Bot API.
type APIError struct {
	StatusCode  int
	ErrorCode   int
	Description string
}

func (e *APIError) Error() string {
	if e.Description != "" {
		return fmt.Sprintf("Telegram API error (%d): %s", e.ErrorCode, e.Description)
	}

	return fmt.Sprintf("Telegram API request failed with status %d", e.StatusCode)
}

// NewClient builds a Telegram API client from the integration's configuration.
func NewClient(httpClient core.HTTPContext, ctx core.IntegrationContext) (*Client, error) {
	if ctx == nil {
		return nil, fmt.Errorf("no integration context")
	}

	botToken, err := ctx.GetConfig("botToken")
	if err != nil {
		return nil, fmt.Errorf("botToken is required: %w", err)
	}

	token := strings.TrimSpace(string(botToken))
	if token == "" {
		return nil, fmt.Errorf("botToken is required")
	}

	return &Client{
		BotToken: token,
		BaseURL:  defaultBaseURL,
		http:     httpClient,
	}, nil
}

// BotUser describes the bot associated with the configured token.
type BotUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	Username  string `json:"username"`
}

// GetMe verifies the bot token and returns the bot's profile.
func (c *Client) GetMe() (*BotUser, error) {
	responseBody, err := c.doRequest(http.MethodGet, "/getMe", nil)
	if err != nil {
		return nil, err
	}

	user := BotUser{}
	if err := json.Unmarshal(responseBody, &user); err != nil {
		return nil, fmt.Errorf("failed to parse bot info response: %w", err)
	}

	return &user, nil
}

// SetWebhook registers the webhook URL that receives updates for this bot.
// The secret token is sent back by Telegram in the
// X-Telegram-Bot-Api-Secret-Token header of every update delivery.
func (c *Client) SetWebhook(url string, secretToken string) error {
	payload := map[string]string{
		"url":          url,
		"secret_token": secretToken,
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("failed to marshal webhook request: %w", err)
	}

	_, err = c.doRequest(http.MethodPost, "/setWebhook", body)
	return err
}

// SendMessageRequest is the payload sent to the sendMessage endpoint.
type SendMessageRequest struct {
	ChatID             string              `json:"chat_id"`
	Text               string              `json:"text"`
	ParseMode          string              `json:"parse_mode,omitempty"`
	LinkPreviewOptions *LinkPreviewOptions `json:"link_preview_options,omitempty"`
}

// LinkPreviewOptions controls the link preview of a sent message.
type LinkPreviewOptions struct {
	IsDisabled bool `json:"is_disabled"`
}

// TelegramMessage is a message returned by the Telegram Bot API.
type TelegramMessage struct {
	MessageID int64  `json:"message_id"`
	From      *User  `json:"from,omitempty"`
	Chat      Chat   `json:"chat"`
	Text      string `json:"text,omitempty"`
	Date      int64  `json:"date"`
}

// User describes a Telegram user or bot.
type User struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
}

// Chat describes a Telegram chat.
type Chat struct {
	ID    int64  `json:"id"`
	Type  string `json:"type"`
	Title string `json:"title,omitempty"`
}

// SendMessage sends a text message and returns the sent message.
func (c *Client) SendMessage(request SendMessageRequest) (*TelegramMessage, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal message request: %w", err)
	}

	responseBody, err := c.doRequest(http.MethodPost, "/sendMessage", body)
	if err != nil {
		return nil, err
	}

	message := TelegramMessage{}
	if err := json.Unmarshal(responseBody, &message); err != nil {
		return nil, fmt.Errorf("failed to parse message response: %w", err)
	}

	return &message, nil
}

type apiResponse struct {
	OK          bool            `json:"ok"`
	Result      json.RawMessage `json:"result"`
	ErrorCode   int             `json:"error_code"`
	Description string          `json:"description"`
}

// doRequest executes an HTTP request against the Telegram Bot API and unwraps
// the {ok, result} envelope, turning {ok: false} responses into APIError.
func (c *Client) doRequest(method, endpoint string, body []byte) ([]byte, error) {
	url := fmt.Sprintf("%s/bot%s%s", strings.TrimSuffix(c.BaseURL, "/"), c.BotToken, endpoint)

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}

	// Transport errors can include the full URL, which contains the bot token.
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		return nil, fmt.Errorf("failed to create request for Telegram %s", strings.TrimPrefix(endpoint, "/"))
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request for Telegram %s", strings.TrimPrefix(endpoint, "/"))
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response for Telegram %s", strings.TrimPrefix(endpoint, "/"))
	}

	envelope := apiResponse{}
	if err := json.Unmarshal(responseBody, &envelope); err != nil {
		return nil, &APIError{
			StatusCode: resp.StatusCode,
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 || !envelope.OK {
		return nil, &APIError{
			StatusCode:  resp.StatusCode,
			ErrorCode:   envelope.ErrorCode,
			Description: strings.ReplaceAll(strings.TrimSpace(envelope.Description), c.BotToken, "[redacted]"),
		}
	}

	return envelope.Result, nil
}

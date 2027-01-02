package zulip

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/superplanehq/superplane/pkg/core"
)

const zulipAPIPrefix = "/api/v1"

// Client talks to the Zulip REST API using HTTP basic authentication with the
// bot's email address and API key.
type Client struct {
	ServerURL string
	BotEmail  string
	APIKey    string
	http      core.HTTPContext
}

// APIError is an error response returned by the Zulip API. Zulip signals
// failures both through the HTTP status code and through a JSON body with
// result=error, a machine-readable code, and a human-readable message.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	Body       string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		if e.Code != "" {
			return fmt.Sprintf("Zulip API error (%d, %s): %s", e.StatusCode, e.Code, e.Message)
		}
		return fmt.Sprintf("Zulip API error (%d): %s", e.StatusCode, e.Message)
	}

	return fmt.Sprintf("Zulip API request failed with status %d: %s", e.StatusCode, e.Body)
}

func NewClient(httpClient core.HTTPContext, ctx core.IntegrationContext) (*Client, error) {
	if ctx == nil {
		return nil, fmt.Errorf("no integration context")
	}

	serverURL, err := ctx.GetConfig("serverUrl")
	if err != nil {
		return nil, fmt.Errorf("serverUrl is required: %w", err)
	}

	botEmail, err := ctx.GetConfig("botEmail")
	if err != nil {
		return nil, fmt.Errorf("botEmail is required: %w", err)
	}

	apiKey, err := ctx.GetConfig("apiKey")
	if err != nil {
		return nil, fmt.Errorf("apiKey is required: %w", err)
	}

	if strings.TrimSpace(string(serverURL)) == "" {
		return nil, fmt.Errorf("serverUrl is required")
	}

	// Every API call sends the bot credentials using HTTP Basic auth.
	baseURL := strings.TrimSpace(string(serverURL))
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" ||
		parsed.User != nil || strings.ContainsAny(baseURL, "?#") {
		return nil, fmt.Errorf("serverUrl must be a valid HTTPS URL without credentials, query or fragment, e.g. https://acme.zulipchat.com")
	}

	if strings.TrimSpace(string(botEmail)) == "" {
		return nil, fmt.Errorf("botEmail is required")
	}

	if strings.TrimSpace(string(apiKey)) == "" {
		return nil, fmt.Errorf("apiKey is required")
	}

	return &Client{
		ServerURL: strings.TrimRight(baseURL, "/"),
		BotEmail:  strings.TrimSpace(string(botEmail)),
		APIKey:    strings.TrimSpace(string(apiKey)),
		http:      httpClient,
	}, nil
}

// OwnUser describes the bot account behind the configured credentials.
type OwnUser struct {
	UserID   int64  `json:"user_id"`
	Email    string `json:"email"`
	FullName string `json:"full_name"`
	IsBot    bool   `json:"is_bot"`
}

// GetOwnUser verifies the configured credentials against the Zulip server.
func (c *Client) GetOwnUser() (*OwnUser, error) {
	responseBody, err := c.doRequest(http.MethodGet, "/users/me", nil)
	if err != nil {
		return nil, err
	}

	user := OwnUser{}
	if err := json.Unmarshal(responseBody, &user); err != nil {
		return nil, fmt.Errorf("failed to parse user response: %w", err)
	}

	return &user, nil
}

// SendMessageRequest is the request sent to POST /api/v1/messages.
type SendMessageRequest struct {
	Type    string // "stream" or "private"
	To      string // channel name/ID for streams; JSON-encoded recipient list for DMs
	Topic   string // stream messages only
	Content string
}

// SendMessageResponse is the response of POST /api/v1/messages.
type SendMessageResponse struct {
	ID     int64  `json:"id"`
	Result string `json:"result"`
	Msg    string `json:"msg"`
}

// SendMessage sends a channel (stream) or direct message.
func (c *Client) SendMessage(request SendMessageRequest) (*SendMessageResponse, error) {
	form := url.Values{}
	form.Set("type", request.Type)
	form.Set("to", request.To)
	if request.Topic != "" {
		form.Set("topic", request.Topic)
	}
	form.Set("content", request.Content)

	responseBody, err := c.doRequest(http.MethodPost, "/messages", form)
	if err != nil {
		return nil, err
	}

	response := SendMessageResponse{}
	if err := json.Unmarshal(responseBody, &response); err != nil {
		return nil, fmt.Errorf("failed to parse message response: %w", err)
	}

	return &response, nil
}

func (c *Client) doRequest(method, endpoint string, form url.Values) ([]byte, error) {
	var reader io.Reader
	if form != nil {
		reader = strings.NewReader(form.Encode())
	}

	req, err := http.NewRequest(method, c.ServerURL+zulipAPIPrefix+endpoint, reader)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.SetBasicAuth(c.BotEmail, c.APIKey)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send request: %w", err)
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseAPIError(resp.StatusCode, responseBody)
	}

	// Zulip can report failures with a 2xx status as well.
	envelope := struct {
		Result string `json:"result"`
		Code   string `json:"code"`
		Msg    string `json:"msg"`
	}{}
	if err := json.Unmarshal(responseBody, &envelope); err == nil && envelope.Result == "error" {
		return nil, &APIError{StatusCode: resp.StatusCode, Code: envelope.Code, Message: envelope.Msg, Body: string(responseBody)}
	}

	return responseBody, nil
}

func parseAPIError(statusCode int, body []byte) *APIError {
	apiError := &APIError{
		StatusCode: statusCode,
		Body:       strings.TrimSpace(string(body)),
	}

	parsed := struct {
		Code string `json:"code"`
		Msg  string `json:"msg"`
	}{}
	if err := json.Unmarshal(body, &parsed); err == nil {
		apiError.Code = strings.TrimSpace(parsed.Code)
		apiError.Message = strings.TrimSpace(parsed.Msg)
	}

	return apiError
}

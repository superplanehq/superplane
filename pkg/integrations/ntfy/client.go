package ntfy

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/superplanehq/superplane/pkg/core"
)

const maxResponseSize = 1 * 1024 * 1024

type Client struct {
	ServerURL   string
	AccessToken string
	http        core.HTTPContext
}

type Notification struct {
	Topic    string
	Message  string
	Title    string
	Priority string
	Tags     string
	ClickURL string
}

type PublishResult struct {
	ID       string   `json:"id,omitempty"`
	Time     int64    `json:"time,omitempty"`
	Event    string   `json:"event,omitempty"`
	Topic    string   `json:"topic,omitempty"`
	Title    string   `json:"title,omitempty"`
	Message  string   `json:"message,omitempty"`
	Priority int      `json:"priority,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Click    string   `json:"click,omitempty"`
}

func NewClient(http core.HTTPContext, ctx core.IntegrationContext) (*Client, error) {
	serverURL := defaultServerURL
	if raw, err := ctx.GetConfig("serverURL"); err == nil && len(raw) > 0 {
		if trimmed := strings.TrimSpace(string(raw)); trimmed != "" {
			serverURL = trimmed
		}
	}

	serverURL = strings.TrimRight(serverURL, "/")
	if err := validateServerURL(serverURL); err != nil {
		return nil, err
	}

	accessToken := ""
	if raw, err := ctx.GetConfig("accessToken"); err == nil {
		accessToken = strings.TrimSpace(string(raw))
	}

	return &Client{
		ServerURL:   serverURL,
		AccessToken: accessToken,
		http:        http,
	}, nil
}

func validateServerURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid server URL: %w", err)
	}

	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("server URL must use http or https")
	}

	if parsed.Host == "" {
		return fmt.Errorf("server URL must include a host")
	}

	return nil
}

func (c *Client) VerifyConnection() error {
	if c.AccessToken != "" {
		return c.verifyAccount()
	}

	return c.verifyHealth()
}

func (c *Client) verifyHealth() error {
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/v1/health", c.ServerURL), nil)
	if err != nil {
		return fmt.Errorf("failed to build request: %w", err)
	}

	req.Header.Set("Accept", "application/json")

	if _, err := c.doRequest(req); err != nil {
		return fmt.Errorf("health check failed: %w", err)
	}

	return nil
}

func (c *Client) verifyAccount() error {
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/v1/account", c.ServerURL), nil)
	if err != nil {
		return fmt.Errorf("failed to build request: %w", err)
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.AccessToken)

	if _, err := c.doRequest(req); err != nil {
		return fmt.Errorf("account check failed: %w", err)
	}

	return nil
}

func (c *Client) Publish(notification Notification) (*PublishResult, error) {
	publishURL := fmt.Sprintf("%s/%s", c.ServerURL, url.PathEscape(notification.Topic))
	req, err := http.NewRequest(http.MethodPost, publishURL, strings.NewReader(notification.Message))
	if err != nil {
		return nil, fmt.Errorf("failed to build request: %w", err)
	}

	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	if notification.Title != "" {
		req.Header.Set("Title", notification.Title)
	}
	if notification.Priority != "" {
		req.Header.Set("Priority", notification.Priority)
	}
	if notification.Tags != "" {
		req.Header.Set("Tags", notification.Tags)
	}
	if notification.ClickURL != "" {
		req.Header.Set("Click", notification.ClickURL)
	}
	if c.AccessToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.AccessToken)
	}

	body, err := c.doRequest(req)
	if err != nil {
		return nil, err
	}

	if len(body) == 0 {
		return &PublishResult{
			Topic:    notification.Topic,
			Message:  notification.Message,
			Title:    notification.Title,
			Tags:     splitTags(notification.Tags),
			Click:    notification.ClickURL,
			Priority: parsePriority(notification.Priority),
		}, nil
	}

	var result PublishResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("failed to parse response: %w", err)
	}

	return &result, nil
}

func (c *Client) doRequest(req *http.Request) ([]byte, error) {
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute request: %w", err)
	}
	defer res.Body.Close()

	body, err := io.ReadAll(io.LimitReader(res.Body, maxResponseSize))
	if err != nil {
		return nil, fmt.Errorf("failed to read response: %w", err)
	}

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("ntfy request failed with status %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
	}

	return body, nil
}

func splitTags(tags string) []string {
	if tags == "" {
		return nil
	}

	parts := strings.Split(tags, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			result = append(result, trimmed)
		}
	}

	return result
}

func parsePriority(priority string) int {
	switch priority {
	case "1":
		return 1
	case "2":
		return 2
	case "3":
		return 3
	case "4":
		return 4
	case "5":
		return 5
	default:
		return 0
	}
}

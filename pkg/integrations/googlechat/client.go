package googlechat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/superplanehq/superplane/pkg/core"
)

const (
	webhookHost             = "chat.googleapis.com"
	webhookPathPrefix       = "/v1/spaces/"
	webhookPathSuffix       = "/messages"
	threadReplyOption       = "REPLY_MESSAGE_FALLBACK_TO_NEW_THREAD"
	maxErrorBodyBytes       = 512
	maxResponseBodyBytes    = 1 << 20
	redactedValue           = "REDACTED"
	invalidWebhookURLFormat = "webhookUrl must be a Google Chat webhook URL: https://chat.googleapis.com/v1/spaces/{space}/messages?key=...&token=..."
)

type SendMessageRequest struct {
	Text   string  `json:"text"`
	Thread *Thread `json:"thread,omitempty"`
}

type Thread struct {
	ThreadKey string `json:"threadKey,omitempty"`
	Name      string `json:"name,omitempty"`
}

type Space struct {
	Name string `json:"name,omitempty"`
}

type Message struct {
	Name   string  `json:"name"`
	Text   string  `json:"text"`
	Thread *Thread `json:"thread,omitempty"`
	Space  *Space  `json:"space,omitempty"`
}

func ValidateWebhookURL(rawURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return errors.New(invalidWebhookURLFormat)
	}

	if parsed.Scheme != "https" || !strings.EqualFold(parsed.Hostname(), webhookHost) || parsed.Port() != "" {
		return errors.New(invalidWebhookURLFormat)
	}

	path := strings.TrimSuffix(parsed.Path, "/")
	if !strings.HasPrefix(path, webhookPathPrefix) || !strings.HasSuffix(path, webhookPathSuffix) {
		return errors.New(invalidWebhookURLFormat)
	}

	spacePath := strings.TrimSuffix(strings.TrimPrefix(path, webhookPathPrefix), webhookPathSuffix)
	if spacePath == "" || strings.Contains(spacePath, "/") {
		return errors.New(invalidWebhookURLFormat)
	}

	query := parsed.Query()
	if query.Get("key") == "" || query.Get("token") == "" {
		return errors.New(invalidWebhookURLFormat)
	}

	return nil
}

func RedactWebhookURL(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "[redacted webhook URL]"
	}

	query := parsed.Query()
	for _, name := range []string{"key", "token"} {
		if query.Has(name) {
			query.Set(name, redactedValue)
		}
	}
	parsed.RawQuery = query.Encode()

	return parsed.String()
}

// BuildMessageURL returns the webhook URL for a send. When a thread key is
// provided, Google Chat replies in that thread and falls back to a new thread
// when the key has not been used yet.
func BuildMessageURL(webhookURL, threadKey string) (string, error) {
	if err := ValidateWebhookURL(webhookURL); err != nil {
		return "", err
	}

	parsed, err := url.Parse(strings.TrimSpace(webhookURL))
	if err != nil {
		return "", errors.New(invalidWebhookURLFormat)
	}

	if threadKey != "" {
		query := parsed.Query()
		query.Set("messageReplyOption", threadReplyOption)
		parsed.RawQuery = query.Encode()
	}

	return parsed.String(), nil
}

func PostMessage(httpCtx core.HTTPContext, webhookURL, text, threadKey string) (*Message, error) {
	targetURL, err := BuildMessageURL(webhookURL, threadKey)
	if err != nil {
		return nil, err
	}

	payload := SendMessageRequest{Text: text}
	if threadKey != "" {
		payload.Thread = &Thread{ThreadKey: threadKey}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal message: %w", err)
	}

	req, err := http.NewRequest(http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpCtx.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send Google Chat message: %s", redactRequestError(err, webhookURL))
	}
	defer resp.Body.Close()

	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to read Google Chat response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf(
			"Google Chat webhook returned status %d: %s",
			resp.StatusCode,
			redactSecrets(responseSnippet(responseBody), webhookURL),
		)
	}

	message := &Message{}
	if len(bytes.TrimSpace(responseBody)) > 0 {
		if err := json.Unmarshal(responseBody, message); err != nil {
			return nil, fmt.Errorf("failed to decode Google Chat response: %w", err)
		}
	}

	if message.Text == "" {
		message.Text = text
	}

	return message, nil
}

func responseSnippet(body []byte) string {
	snippet := strings.TrimSpace(string(body))
	if len(snippet) > maxErrorBodyBytes {
		snippet = snippet[:maxErrorBodyBytes]
	}
	return snippet
}

func redactRequestError(err error, webhookURL string) string {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Sprintf("%s request failed: %s", urlErr.Op, redactSecrets(urlErr.Err.Error(), webhookURL))
	}
	return redactSecrets(err.Error(), webhookURL)
}

func redactSecrets(message, webhookURL string) string {
	redacted := strings.ReplaceAll(message, strings.TrimSpace(webhookURL), RedactWebhookURL(webhookURL))

	parsed, err := url.Parse(strings.TrimSpace(webhookURL))
	if err != nil {
		return redacted
	}

	query := parsed.Query()
	for _, name := range []string{"key", "token"} {
		if value := query.Get(name); value != "" {
			redacted = strings.ReplaceAll(redacted, value, redactedValue)
		}
	}

	return redacted
}

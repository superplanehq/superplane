// Package claudeusage reads the usage windows and the models of a Claude
// subscription with the token that `claude setup-token` created.
//
// Those tokens only carry the user:inference scope, so Anthropic's
// /api/oauth/usage endpoint (which needs user:profile) rejects them. Claude Code
// itself learns the remaining 5-hour and 7-day quota from the
// anthropic-ratelimit-unified-* response headers of an inference call. This
// package reads the same headers from a one-token message call.
package claudeusage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

const (
	DefaultBaseURL = "https://api.anthropic.com"

	anthropicVersion = "2023-06-01"
	oauthBeta        = "oauth-2025-04-20"
	// OAuth tokens only work for requests that identify as Claude Code.
	claudeCodeSystemPrompt = "You are Claude Code, Anthropic's official CLI for Claude."
	fallbackProbeModel     = "claude-haiku-4-5"
	requestTimeout         = 10 * time.Second
	maxResponseBytes       = 1 << 20
)

// ErrTokenRejected means Anthropic refused the token.
var ErrTokenRejected = errors.New("claude token rejected")

// Snapshot is what one successful read returns.
type Snapshot struct {
	Windows []models.ClaudeUsageWindow
	Models  []models.ClaudeModel
}

// Client talks to the Anthropic API.
type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func NewClient() *Client {
	return &Client{BaseURL: DefaultBaseURL, HTTP: &http.Client{Timeout: requestTimeout}}
}

// Fetch reads the models, then the usage headers of a one-token message call.
// A failed model list is not an error: the usage read still counts.
func (c *Client) Fetch(ctx context.Context, token string) (*Snapshot, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrTokenRejected
	}
	snapshot := &Snapshot{}
	listed, err := c.listModels(ctx, token)
	if errors.Is(err, ErrTokenRejected) {
		return nil, err
	}
	if err == nil {
		snapshot.Models = listed
	}
	windows, err := c.readWindows(ctx, token, probeModel(listed))
	if err != nil {
		return nil, err
	}
	snapshot.Windows = windows
	return snapshot, nil
}

func (c *Client) listModels(ctx context.Context, token string) ([]models.ClaudeModel, error) {
	request, err := c.newRequest(ctx, http.MethodGet, "/v1/models?limit=100", token, nil)
	if err != nil {
		return nil, err
	}
	response, err := c.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err := statusError(response.StatusCode); err != nil {
		return nil, err
	}
	var payload struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	out := make([]models.ClaudeModel, 0, len(payload.Data))
	for _, item := range payload.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" || !strings.HasPrefix(id, "claude-") {
			continue
		}
		name := strings.TrimSpace(item.DisplayName)
		if name == "" {
			name = id
		}
		out = append(out, models.ClaudeModel{ID: id, DisplayName: name})
	}
	return out, nil
}

func (c *Client) readWindows(ctx context.Context, token, model string) ([]models.ClaudeUsageWindow, error) {
	payload, _ := json.Marshal(map[string]any{
		"model":      model,
		"max_tokens": 1,
		"system":     []map[string]string{{"type": "text", "text": claudeCodeSystemPrompt}},
		"messages":   []map[string]string{{"role": "user", "content": "hi"}},
	})
	request, err := c.newRequest(ctx, http.MethodPost, "/v1/messages", token, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxResponseBytes))
	// A subscription at its limit answers 429 and still reports the windows.
	if response.StatusCode != http.StatusTooManyRequests {
		if err := statusError(response.StatusCode); err != nil {
			return nil, err
		}
	}
	return ParseWindows(response.Header), nil
}

func (c *Client) newRequest(ctx context.Context, method, path, token string, body io.Reader) (*http.Request, error) {
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}
	request, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("anthropic-version", anthropicVersion)
	request.Header.Set("anthropic-beta", oauthBeta)
	return request, nil
}

func statusError(status int) error {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ErrTokenRejected
	case status < 200 || status > 299:
		return fmt.Errorf("anthropic answered HTTP %d", status)
	default:
		return nil
	}
}

func probeModel(listed []models.ClaudeModel) string {
	for _, model := range listed {
		if strings.Contains(model.ID, "haiku") {
			return model.ID
		}
	}
	if len(listed) > 0 {
		return listed[len(listed)-1].ID
	}
	return fallbackProbeModel
}

// ParseWindows reads the unified rate limit headers. Utilization is a fraction
// of the window and the reset is a Unix time in seconds, as Claude Code reads
// them.
func ParseWindows(header http.Header) []models.ClaudeUsageWindow {
	var windows []models.ClaudeUsageWindow
	for _, spec := range []struct{ prefix, id, label string }{
		{"5h", models.ClaudeUsageWindowFiveHour, "5-hour limit"},
		{"7d", models.ClaudeUsageWindowSevenDay, "Weekly limit"},
	} {
		raw := strings.TrimSpace(header.Get("anthropic-ratelimit-unified-" + spec.prefix + "-utilization"))
		if raw == "" {
			continue
		}
		utilization, err := strconv.ParseFloat(raw, 64)
		if err != nil || utilization < 0 {
			continue
		}
		window := models.ClaudeUsageWindow{ID: spec.id, Label: spec.label, UsedPercent: min(utilization*100, 100)}
		if reset, err := strconv.ParseInt(strings.TrimSpace(header.Get("anthropic-ratelimit-unified-"+spec.prefix+"-reset")), 10, 64); err == nil && reset > 0 {
			at := time.Unix(reset, 0).UTC()
			window.ResetsAt = &at
		}
		windows = append(windows, window)
	}
	return windows
}

// Refresh stores a fresh snapshot for a ready connection whose snapshot is
// stale. It is best effort: a failed read keeps the previous snapshot. The
// caller must not hold a transaction open, because the read waits for Anthropic.
func Refresh(ctx context.Context, db *gorm.DB, encryptor crypto.Encryptor, client *Client, connection *models.FactoryClaudeConnection, now time.Time) error {
	if client == nil || encryptor == nil || connection == nil || connection.Status != models.ClaudeConnectionStatusReady ||
		!connection.HasUsableToken(now) || !connection.UsageStale(now) {
		return nil
	}
	token, err := encryptor.Decrypt(ctx, connection.TokenCiphertext, []byte(connection.ID.String()))
	if err != nil {
		return fmt.Errorf("decrypt claude token: %w", err)
	}
	snapshot, err := client.Fetch(ctx, string(token))
	if err != nil {
		return err
	}
	return connection.RecordUsage(db, snapshot.Windows, snapshot.Models, now)
}

// RefreshAll refreshes every stale connection at once, ignoring individual
// failures so one member's expired token does not hide the others.
func RefreshAll(ctx context.Context, db *gorm.DB, encryptor crypto.Encryptor, client *Client, connections []models.FactoryClaudeConnection, now time.Time) {
	var wg sync.WaitGroup
	for i := range connections {
		wg.Add(1)
		go func(connection *models.FactoryClaudeConnection) {
			defer wg.Done()
			_ = Refresh(ctx, db, encryptor, client, connection, now)
		}(&connections[i])
	}
	wg.Wait()
}

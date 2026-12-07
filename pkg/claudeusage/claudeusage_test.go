package claudeusage

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseWindowsReadsTheUnifiedRateLimitHeaders(t *testing.T) {
	header := http.Header{}
	header.Set("anthropic-ratelimit-unified-5h-utilization", "0.42")
	header.Set("anthropic-ratelimit-unified-5h-reset", "1790000000")
	header.Set("anthropic-ratelimit-unified-7d-utilization", "1.3")

	windows := ParseWindows(header)

	require.Len(t, windows, 2)
	assert.Equal(t, "five_hour", windows[0].ID)
	assert.InDelta(t, 42, windows[0].UsedPercent, 0.001)
	require.NotNil(t, windows[0].ResetsAt)
	assert.Equal(t, time.Unix(1790000000, 0).UTC(), *windows[0].ResetsAt)
	assert.Equal(t, "seven_day", windows[1].ID)
	assert.Equal(t, float64(100), windows[1].UsedPercent, "usage never exceeds the whole window")
	assert.Nil(t, windows[1].ResetsAt)
}

func TestParseWindowsIgnoresMissingAndInvalidHeaders(t *testing.T) {
	header := http.Header{}
	header.Set("anthropic-ratelimit-unified-5h-utilization", "soon")
	assert.Empty(t, ParseWindows(header))
	assert.Empty(t, ParseWindows(http.Header{}))
}

func fakeAnthropic(t *testing.T, messageStatus int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer sk-ant-oat01-test", r.Header.Get("Authorization"))
		assert.Equal(t, "oauth-2025-04-20", r.Header.Get("anthropic-beta"))
		switch r.URL.Path {
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{
				{"id": "claude-opus-4-5", "display_name": "Claude Opus 4.5"},
				{"id": "claude-haiku-4-5", "display_name": "Claude Haiku 4.5"},
				{"id": "not-a-claude-model", "display_name": "Other"},
			}})
		case "/v1/messages":
			var body struct {
				Model     string `json:"model"`
				MaxTokens int    `json:"max_tokens"`
				System    []struct {
					Text string `json:"text"`
				} `json:"system"`
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, "claude-haiku-4-5", body.Model, "the probe uses the cheapest listed model")
			assert.Equal(t, 1, body.MaxTokens)
			assert.Contains(t, body.System[0].Text, "Claude Code")
			w.Header().Set("anthropic-ratelimit-unified-5h-utilization", "0.25")
			w.Header().Set("anthropic-ratelimit-unified-5h-reset", "1790000000")
			w.Header().Set("anthropic-ratelimit-unified-7d-utilization", "0.5")
			w.WriteHeader(messageStatus)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestFetchReadsModelsAndUsage(t *testing.T) {
	server := fakeAnthropic(t, http.StatusOK)
	defer server.Close()

	snapshot, err := (&Client{BaseURL: server.URL, HTTP: server.Client()}).Fetch(t.Context(), "sk-ant-oat01-test")

	require.NoError(t, err)
	require.Len(t, snapshot.Models, 2)
	assert.Equal(t, "Claude Opus 4.5", snapshot.Models[0].DisplayName)
	require.Len(t, snapshot.Windows, 2)
	assert.InDelta(t, 25, snapshot.Windows[0].UsedPercent, 0.001)
	assert.InDelta(t, 50, snapshot.Windows[1].UsedPercent, 0.001)
}

func TestFetchStillReportsUsageWhenTheSubscriptionIsAtItsLimit(t *testing.T) {
	server := fakeAnthropic(t, http.StatusTooManyRequests)
	defer server.Close()

	snapshot, err := (&Client{BaseURL: server.URL, HTTP: server.Client()}).Fetch(t.Context(), "sk-ant-oat01-test")

	require.NoError(t, err)
	assert.Len(t, snapshot.Windows, 2)
}

func TestFetchReportsARejectedToken(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	_, err := (&Client{BaseURL: server.URL, HTTP: server.Client()}).Fetch(t.Context(), "sk-ant-oat01-test")

	assert.ErrorIs(t, err, ErrTokenRejected)
}

func TestFetchKeepsUsageWhenTheModelListFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("anthropic-ratelimit-unified-5h-utilization", "0.1")
	}))
	defer server.Close()

	snapshot, err := (&Client{BaseURL: server.URL, HTTP: server.Client()}).Fetch(t.Context(), "sk-ant-oat01-test")

	require.NoError(t, err)
	assert.Empty(t, snapshot.Models)
	assert.Len(t, snapshot.Windows, 1)
}

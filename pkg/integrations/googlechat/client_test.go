package googlechat

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test__ValidateWebhookURL(t *testing.T) {
	tests := []struct {
		name    string
		url     string
		wantErr bool
	}{
		{
			name: "valid webhook url",
			url:  testWebhookURL,
		},
		{
			name: "valid webhook url without reply option",
			url:  "https://chat.googleapis.com/v1/spaces/AAAAspace/messages?key=secret-key&token=secret-token",
		},
		{
			name:    "empty",
			url:     "",
			wantErr: true,
		},
		{
			name:    "not a url",
			url:     "not-a-url",
			wantErr: true,
		},
		{
			name:    "http scheme",
			url:     "http://chat.googleapis.com/v1/spaces/AAAAspace/messages?key=secret-key&token=secret-token",
			wantErr: true,
		},
		{
			name:    "different host",
			url:     "https://example.com/v1/spaces/AAAAspace/messages?key=secret-key&token=secret-token",
			wantErr: true,
		},
		{
			name:    "spoofed host suffix",
			url:     "https://chat.googleapis.com.evil.example/v1/spaces/AAAAspace/messages?key=secret-key&token=secret-token",
			wantErr: true,
		},
		{
			name:    "missing key",
			url:     "https://chat.googleapis.com/v1/spaces/AAAAspace/messages?token=secret-token",
			wantErr: true,
		},
		{
			name:    "missing token",
			url:     "https://chat.googleapis.com/v1/spaces/AAAAspace/messages?key=secret-key",
			wantErr: true,
		},
		{
			name:    "missing space",
			url:     "https://chat.googleapis.com/v1/spaces//messages?key=secret-key&token=secret-token",
			wantErr: true,
		},
		{
			name:    "not a messages endpoint",
			url:     "https://chat.googleapis.com/v1/spaces/AAAAspace?key=secret-key&token=secret-token",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateWebhookURL(tt.url)
			if tt.wantErr {
				require.Error(t, err)
				assert.NotContains(t, err.Error(), "secret-key")
				assert.NotContains(t, err.Error(), "secret-token")
				return
			}
			require.NoError(t, err)
		})
	}
}

func Test__RedactWebhookURL(t *testing.T) {
	redacted := RedactWebhookURL(testWebhookURL)

	assert.NotContains(t, redacted, "secret-key")
	assert.NotContains(t, redacted, "secret-token")
	assert.Contains(t, redacted, "key=REDACTED")
	assert.Contains(t, redacted, "token=REDACTED")
	assert.Contains(t, redacted, "chat.googleapis.com/v1/spaces/AAAAspace/messages")
}

func Test__BuildMessageURL(t *testing.T) {
	t.Run("without thread key", func(t *testing.T) {
		got, err := BuildMessageURL(testWebhookURL, "")
		require.NoError(t, err)
		assert.NotContains(t, got, "messageReplyOption")
		assert.Contains(t, got, "key=secret-key")
		assert.Contains(t, got, "token=secret-token")
	})

	t.Run("with thread key", func(t *testing.T) {
		got, err := BuildMessageURL(testWebhookURL, "deploy-42")
		require.NoError(t, err)
		assert.Contains(t, got, "messageReplyOption=REPLY_MESSAGE_FALLBACK_TO_NEW_THREAD")
		assert.Contains(t, got, "key=secret-key")
		assert.Contains(t, got, "token=secret-token")
	})

	t.Run("invalid url", func(t *testing.T) {
		_, err := BuildMessageURL("https://example.com/webhook", "deploy-42")
		require.Error(t, err)
	})
}

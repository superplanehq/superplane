package githubapp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
)

func TestPublicManifestJSON(t *testing.T) {
	raw, err := PublicManifestJSON("https://app.example", "https://hooks.example")
	require.NoError(t, err)

	var manifest map[string]any
	require.NoError(t, json.Unmarshal([]byte(raw), &manifest))
	assert.Equal(t, true, manifest["public"])
	assert.Equal(t, "SuperPlane", manifest["name"])
	assert.Equal(t, "https://app.example/api/v1/github/app/setup", manifest["setup_url"])
	assert.Equal(t, "https://app.example/api/v1/github/app/created", manifest["redirect_url"])
	_, hasCallbackURLs := manifest["callback_urls"]
	assert.False(t, hasCallbackURLs)
	hooks, ok := manifest["hook_attributes"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "https://hooks.example/api/v1/github/app/webhook", hooks["url"])
	events, ok := manifest["default_events"].([]any)
	require.True(t, ok)
	assert.Equal(t, []any{"member", "membership", "organization", "team", "team_add", "repository", "create"}, events)
	permissions, ok := manifest["default_permissions"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "write", permissions["contents"])
	assert.Equal(t, "write", permissions["checks"])
	assert.Equal(t, "read", permissions["members"])
	_, hasEmailPermission := permissions["email_addresses"]
	assert.False(t, hasEmailPermission)
}

func TestConvertManifest(t *testing.T) {
	httpCtx := &stubHTTP{
		status: http.StatusCreated,
		body: `{
			"id": 44,
			"slug": "superplane-self",
			"webhook_secret": "whsec",
			"pem": "-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----"
		}`,
	}

	cfg, err := ConvertManifest(httpCtx, "manifest-code")
	require.NoError(t, err)
	assert.Equal(t, int64(44), cfg.ID)
	assert.Equal(t, "superplane-self", cfg.Slug)
	assert.Equal(t, "whsec", cfg.WebhookSecret)
	assert.Empty(t, cfg.ClientID)
	assert.Empty(t, cfg.ClientSecret)
	assert.Contains(t, cfg.PrivateKey, "BEGIN RSA PRIVATE KEY")
	require.NotNil(t, httpCtx.request)
	assert.Equal(t, http.MethodPost, httpCtx.request.Method)
	assert.Equal(t, "https://api.github.com/app-manifests/manifest-code/conversions", httpCtx.request.URL.String())
}

func TestConvertManifestRejectsIncompleteApp(t *testing.T) {
	_, err := ConvertManifest(&stubHTTP{status: http.StatusOK, body: `{"id":1,"slug":"x"}`}, "code")
	require.Error(t, err)
}

func TestConvertManifestSafeResponseDiagnostics(t *testing.T) {
	const code = "dummy-setup-code"
	readErr := fmt.Errorf("failed to read response for %s: %w", code, context.DeadlineExceeded)
	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{"failed read", http.StatusCreated, "timed out"},
		{"rejected by GitHub", http.StatusUnprocessableEntity, "GitHub returned 422"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ConvertManifest(&stubHTTP{status: tc.status, readErr: readErr}, code)
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.want)
			assert.NotContains(t, err.Error(), code)
			assert.NotErrorIs(t, err, readErr)
		})
	}
}

func TestSafeReturnPath(t *testing.T) {
	assert.Equal(t, "/org/workspaces/new/setup?step=vcs", SafeReturnPath("/org/workspaces/new/setup?step=vcs"))
	assert.Equal(t, "/", SafeReturnPath(""))
	assert.Equal(t, "/", SafeReturnPath("https://evil.example"))
	assert.Equal(t, "/", SafeReturnPath("//evil.example"))
}

type stubHTTP struct {
	status  int
	body    string
	readErr error
	request *http.Request
}

func (s *stubHTTP) Do(request *http.Request) (*http.Response, error) {
	s.request = request
	var body io.Reader = strings.NewReader(s.body)
	if s.readErr != nil {
		body = iotest.ErrReader(s.readErr)
	}
	return &http.Response{
		StatusCode: s.status,
		Body:       io.NopCloser(body),
		Header:     make(http.Header),
		Request:    request,
	}, nil
}

var _ core.HTTPContext = (*stubHTTP)(nil)

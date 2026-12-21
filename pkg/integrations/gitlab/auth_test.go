package gitlab

import (
	"io"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/superplanehq/superplane/test/support/contexts"
)

func Test__Auth__exchangeCode(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		mock := &contexts.HTTPContext{
			Responses: []*http.Response{
				GitlabMockResponse(http.StatusOK, `{
					"access_token": "access-123",
					"refresh_token": "refresh-123",
					"expires_in": 7200
				}`),
			},
		}

		service := NewAuth(mock)
		resp, err := service.exchangeCode("https://gitlab.com", "id", "secret", "code-123", "redirect")

		require.NoError(t, err)
		assert.Equal(t, "access-123", resp.AccessToken)
		assert.Equal(t, "refresh-123", resp.RefreshToken)
		assert.Equal(t, 7200, resp.ExpiresIn)

		require.Len(t, mock.Requests, 1)
		req := mock.Requests[0]
		assert.Equal(t, "POST", req.Method)
		assert.Equal(t, "https://gitlab.com/oauth/token", req.URL.String())

		body, _ := io.ReadAll(req.Body)
		values, _ := url.ParseQuery(string(body))
		assert.Equal(t, "authorization_code", values.Get("grant_type"))
		assert.Equal(t, "code-123", values.Get("code"))
	})

	t.Run("error response", func(t *testing.T) {
		mock := &contexts.HTTPContext{
			Responses: []*http.Response{
				GitlabMockResponse(http.StatusBadRequest, `{"error": "invalid_grant"}`),
			},
		}

		service := NewAuth(mock)
		_, err := service.exchangeCode("https://gitlab.com", "id", "secret", "code", "redirect")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "status 400")
	})
}

func Test__Auth__RefreshToken(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		mock := &contexts.HTTPContext{
			Responses: []*http.Response{
				GitlabMockResponse(http.StatusOK, `{
					"access_token": "access-new",
					"refresh_token": "refresh-new",
					"expires_in": 7200
				}`),
			},
		}

		service := NewAuth(mock)
		resp, err := service.RefreshToken("https://gitlab.com", "id", "secret", "refresh-old")

		require.NoError(t, err)
		assert.Equal(t, "access-new", resp.AccessToken)

		require.Len(t, mock.Requests, 1)
		req := mock.Requests[0]
		assert.Equal(t, "POST", req.Method)

		body, _ := io.ReadAll(req.Body)
		values, _ := url.ParseQuery(string(body))
		assert.Equal(t, "refresh_token", values.Get("grant_type"))
		assert.Equal(t, "refresh-old", values.Get("refresh_token"))
	})
}

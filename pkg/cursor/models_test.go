package cursor

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListModelsUsesTheConnectedAccountsCatalog(t *testing.T) {
	previous := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = previous })
	http.DefaultClient = &http.Client{Transport: roundTripper(func(request *http.Request) (*http.Response, error) {
		assert.Equal(t, "https://api.cursor.com/v1/models", request.URL.String())
		assert.Equal(t, http.MethodGet, request.Method)
		key, password, ok := request.BasicAuth()
		assert.True(t, ok)
		assert.Equal(t, "member-key", key)
		assert.Empty(t, password)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"items":[
			{"id":"sonnet","displayName":"Claude Sonnet"},
			{"id":"composer-2.5","displayName":"Composer 2.5"},
			{"id":"sonnet","displayName":"Duplicate"},
			{"id":"auto-smart"}, {"id":""}
		]}`))}, nil
	})}
	models, err := ListModels(context.Background(), "member-key")
	require.NoError(t, err)
	assert.Equal(t, []Model{
		{ID: "auto-smart", Name: "auto-smart"},
		{ID: "composer-2.5", Name: "Composer 2.5"},
		{ID: "sonnet", Name: "Claude Sonnet"},
	}, models)
}

func TestListModelsDoesNotUseAFallbackForProviderErrors(t *testing.T) {
	previous := http.DefaultClient
	t.Cleanup(func() { http.DefaultClient = previous })
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests} {
		http.DefaultClient = &http.Client{Transport: roundTripper(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("provider-private-details"))}, nil
		})}
		models, err := ListModels(context.Background(), "member-key")
		require.Error(t, err)
		assert.Empty(t, models)
		assert.NotContains(t, err.Error(), "provider-private-details")
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (transport roundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

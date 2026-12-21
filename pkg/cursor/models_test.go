package cursor

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestListModelsUsesSDKContract(t *testing.T) {
	client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, http.MethodGet, req.Method)
		require.Equal(t, "https://api.cursor.com/v1/models", req.URL.String())
		require.Equal(t, "Bearer fixture-key", req.Header.Get("Authorization"))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{
			"items":[{"id":"z","displayName":"Zed","isDefault":true,"variants":[{"displayName":"High","params":[{"id":"thinking","value":"high"}]}]},{"id":"a"},{"id":"z"}]
		}`))}, nil
	})}
	models, err := ListModels(t.Context(), client, "fixture-key")
	require.NoError(t, err)
	require.Len(t, models, 2)
	require.Equal(t, "a", models[0].Name)
	require.Equal(t, "Zed", models[1].Name)
	require.True(t, models[1].Default)
	require.Len(t, models[1].Variants, 1)
	require.Equal(t, "thinking=high", models[1].Variants[0].Key())
}

func TestListModelsRejectsUnusableResponses(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"outage":      {http.StatusServiceUnavailable, "private-provider-detail"},
		"wrong shape": {http.StatusOK, `{"models":[]}`},
		"too large":   {http.StatusOK, `{"items":[]}` + strings.Repeat(" ", 1<<20)},
	} {
		t.Run(name, func(t *testing.T) {
			client := &http.Client{Transport: transportFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			_, err := ListModels(t.Context(), client, "fixture-key")
			require.Error(t, err)
			require.NotContains(t, err.Error(), "private-provider-detail")
		})
	}
}

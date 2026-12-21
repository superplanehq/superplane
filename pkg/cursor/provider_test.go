package cursor

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProviderScopesExchangesAndNeverReplaysRPC(t *testing.T) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf(`{"exp":%d}`, time.Now().Add(time.Hour).Unix())))
	var exchanges, runs atomic.Int32
	p := Provider{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, "api2.cursor.sh", r.URL.Host)
		assert.Empty(t, r.Header.Get("Cookie"))
		if r.URL.Path == Exchange {
			assert.Equal(t, "Bearer fixture", r.Header.Get("Authorization"))
			n := exchanges.Add(1)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"accessToken":"header.%s.%d"}`, payload, n)))}, nil
		}
		runs.Add(1)
		assert.Equal(t, "Bearer header."+payload+".1", r.Header.Get("Authorization"))
		return &http.Response{StatusCode: 401, Body: http.NoBody}, nil
	})}
	ctx := t.Context()
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			token, err := p.Access(ctx, "first", "fixture")
			assert.NoError(t, err)
			assert.Equal(t, "header."+payload+".1", token)
		})
	}
	group.Wait()
	require.EqualValues(t, 1, exchanges.Load())
	token, err := p.Access(ctx, "first", "fixture")
	require.NoError(t, err)
	_, err = p.RPC(ctx, Stream, "first", token, nil, http.Header{"Cookie": {"untrusted"}, "Authorization": {"untrusted"}})
	require.Error(t, err)
	require.EqualValues(t, 1, runs.Load())
	_, err = p.Access(ctx, "first", "fixture")
	require.NoError(t, err)
	_, err = p.Access(ctx, "replaced", "fixture")
	require.NoError(t, err)
	require.EqualValues(t, 3, exchanges.Load())
}

func TestCursorProviderReportsOnlyActionableFailures(t *testing.T) {
	for code, want := range map[int]error{http.StatusForbidden: ErrCatalogAccessDenied, http.StatusTooManyRequests: ErrRateLimited, http.StatusServiceUnavailable: errProvider} {
		p := Provider{Transport: transportFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader("private provider message"))}, nil
		})}
		_, data, err := p.Selection(t.Context(), "fixture", "native", nil)
		require.ErrorIs(t, err, want)
		require.Empty(t, data)
	}
}

func TestSubscriptionCatalogReturnsOnlyTheSelectedNativeVariantFamily(t *testing.T) {
	p := Provider{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "https://api.cursor.com/v1/models", r.URL.String())
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"items":[
{"id":"malformed","parameters":{"unexpected":true}},
{"id":"other","variants":[{"params":[{"id":"level","value":"fast"}]}]},
{"id":"legacy","parameters":[{"id":"level","values":[{"value":"fast"},{"value":"slow"}]}]},
{"id":"allowed","parameters":true,"variants":[{"params":[{"id":"fast","value":"false"}]},{"isDefault":true,"isMaxMode":true,"params":[{"id":"fast","value":"true"}]}]}
]}`))}, nil
	})}
	model, data, err := p.Selection(t.Context(), "fixture", "allowed", nil)
	require.NoError(t, err)
	require.Equal(t, Selection{ID: "allowed", MaxMode: true, Params: []Parameter{{ID: "fast", Value: "true"}}}, model)
	require.NotContains(t, string(data), "other")
	model, _, err = p.Selection(t.Context(), "fixture", "allowed", new("fast=false"))
	require.NoError(t, err)
	require.Equal(t, Selection{ID: "allowed", Params: []Parameter{{ID: "fast", Value: "false"}}}, model)
	_, _, err = p.Selection(t.Context(), "fixture", "allowed", new("fast=true"))
	require.Error(t, err)
	_, _, err = p.Selection(t.Context(), "fixture", "missing", nil)
	require.ErrorIs(t, err, ErrSelectionUnavailable)
	_, _, err = p.Selection(t.Context(), "fixture", "malformed", nil)
	require.ErrorIs(t, err, errProvider)
	model, _, err = p.Selection(t.Context(), "fixture", "malformed", new(""))
	require.NoError(t, err)
	require.Equal(t, Selection{ID: "malformed"}, model)
	for _, id := range []string{"other", "legacy"} {
		model, _, err = p.Selection(t.Context(), "fixture", id, nil)
		require.NoError(t, err)
		require.Equal(t, Selection{ID: id, Params: []Parameter{{ID: "level", Value: "fast"}}}, model)
		model, data, err = p.Selection(t.Context(), "fixture", id, new(""))
		require.NoError(t, err)
		require.Equal(t, Selection{ID: id}, model)
		require.JSONEq(t, fmt.Sprintf(`{"items":[{"id":%q}]}`, id), string(data))
	}
}

func TestSubscriptionProviderRejectsRedirects(t *testing.T) {
	p := Provider{Transport: transportFunc(func(r *http.Request) (*http.Response, error) {
		assert.Equal(t, "api2.cursor.sh", r.URL.Host)
		return &http.Response{StatusCode: 307, Header: http.Header{"Location": {"https://example.invalid/"}}, Body: http.NoBody}, nil
	})}
	_, err := p.Access(t.Context(), "version", "fixture")
	require.Error(t, err)
}

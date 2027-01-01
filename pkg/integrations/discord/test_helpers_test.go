package discord

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"testing"
)

type httpContextFunc func(*http.Request) (*http.Response, error)

func (f httpContextFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func blockDefaultTransport(t *testing.T) {
	t.Helper()
	original := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Errorf("request bypassed the installation HTTP context: %s %s", req.Method, req.URL)
		return nil, errors.New("unexpected default transport request")
	})
	t.Cleanup(func() {
		http.DefaultTransport = original
	})
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(bytes.NewBufferString(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}
}

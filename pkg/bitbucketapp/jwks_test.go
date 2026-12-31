package bitbucketapp

import (
	"context"
	"crypto/rsa"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	initialJWKS = `{"keys":[{"kid":"initial","kty":"RSA","n":"AQ","e":"AQAB"}]}`
	rotatedJWKS = `{"keys":[{"kid":"rotated","kty":"RSA","n":"Ag","e":"AQAB"}]}`
)

func TestKeyCacheLimitsRefreshAttemptsPerEndpoint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		requests := map[string]int{}
		fakeJWKSClient(t, func(r *http.Request) (*http.Response, error) {
			requests[r.URL.Host]++
			if r.URL.Host == "primary.invalid" && requests[r.URL.Host] == 1 {
				return jwksResponse(http.StatusOK, initialJWKS), nil
			}
			return jwksResponse(http.StatusServiceUnavailable, ""), nil
		})
		primary := testEndpointCache(t, "primary.invalid")
		secondary := testEndpointCache(t, "secondary.invalid")
		ctx := context.Background()

		initial, err := primary.key(ctx, "initial")
		require.NoError(t, err)
		for _, kid := range []string{"missing-1", "missing-2"} {
			_, err := primary.key(ctx, kid)
			require.Error(t, err)
		}
		require.Equal(t, 1, requests["primary.invalid"])

		time.Sleep(30 * time.Second) // Advance the synctest clock to the next refresh window.
		for _, kid := range []string{"missing-3", "missing-4"} {
			_, err := primary.key(ctx, kid)
			require.Error(t, err)
		}
		key, err := primary.key(ctx, "initial")
		require.NoError(t, err)
		assert.Same(t, initial, key)
		assert.Equal(t, 2, requests["primary.invalid"])

		for _, kid := range []string{"missing-3", "missing-4"} {
			_, err := secondary.key(ctx, kid)
			require.Error(t, err)
		}
		assert.Equal(t, 1, requests["secondary.invalid"])
	})
}

func TestKeyCacheSharesRotationWithoutBlockingFreshKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		releaseRefresh := sync.OnceFunc(func() { close(release) })
		defer releaseRefresh()
		requests := 0
		fakeJWKSClient(t, func(r *http.Request) (*http.Response, error) {
			requests++
			if requests == 1 {
				return jwksResponse(http.StatusOK, initialJWKS), nil
			}
			if requests == 2 {
				select {
				case <-release:
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			}
			return jwksResponse(http.StatusOK, rotatedJWKS), nil
		})
		cache := testEndpointCache(t, "rotation.invalid")
		ctx := context.Background()
		initial, err := cache.key(ctx, "initial")
		require.NoError(t, err)

		time.Sleep(30 * time.Second) // Advance the synctest clock to the next refresh window.
		caller, cancel := context.WithCancel(ctx)
		defer cancel()
		canceled := make(chan error, 1)
		go func() {
			_, err := cache.key(caller, "missing")
			canceled <- err
		}()
		synctest.Wait()
		require.Equal(t, 2, requests)

		rotated := make(chan *rsa.PublicKey, 1)
		go func() {
			key, err := cache.key(ctx, "rotated")
			assert.NoError(t, err)
			rotated <- key
		}()
		fresh := make(chan *rsa.PublicKey, 1)
		go func() {
			key, err := cache.key(ctx, "initial")
			assert.NoError(t, err)
			fresh <- key
		}()
		synctest.Wait()
		select {
		case key := <-fresh:
			assert.Same(t, initial, key)
		default:
			t.Error("fresh key lookup waited for the refresh")
		}
		select {
		case <-rotated:
			t.Fatal("rotated key lookup completed before the provider responded")
		default:
		}

		cancel()
		synctest.Wait()
		select {
		case err := <-canceled:
			assert.ErrorIs(t, err, context.Canceled)
		default:
			t.Error("canceled lookup waited for the refresh")
		}
		releaseRefresh()
		key := <-rotated
		require.NotNil(t, key)
		assert.Equal(t, int64(2), key.N.Int64())
		fallback, err := cache.key(ctx, "")
		require.NoError(t, err)
		assert.Same(t, key, fallback)
		_, err = cache.key(ctx, "initial")
		assert.Error(t, err)
		assert.Equal(t, 2, requests)
	})
}

type jwksTransport func(*http.Request) (*http.Response, error)

func (f jwksTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func fakeJWKSClient(t *testing.T, transport jwksTransport) {
	t.Helper()
	client := jwksClient
	jwksClient = &http.Client{Transport: transport, Timeout: client.Timeout}
	t.Cleanup(func() { jwksClient = client })
}

func jwksResponse(status int, document string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(document))}
}

func testEndpointCache(t *testing.T, host string) *keyCache {
	t.Helper()
	endpoint := "https://" + host + "/jwks"
	t.Cleanup(func() {
		jwksMu.Lock()
		defer jwksMu.Unlock()
		delete(jwksCaches, endpoint)
	})
	return cacheFor(endpoint)
}

func TestKeyCacheRejectsExpiredKeysWhenRefreshFails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)

	cached := &rsa.PublicKey{}
	cache := &keyCache{
		url:       server.URL,
		keys:      map[string]*rsa.PublicKey{"kid-1": cached},
		fetchedAt: time.Now().Add(-2 * jwksTTL),
	}

	key, err := cache.key(context.Background(), "kid-1")
	require.Error(t, err)
	assert.Nil(t, key)
}

func TestKeyCacheKeepsFreshKeysWhenRefreshWouldFail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)

	cached := &rsa.PublicKey{}
	cache := &keyCache{
		url:       server.URL,
		keys:      map[string]*rsa.PublicKey{"kid-1": cached},
		fetchedAt: time.Now(),
	}

	key, err := cache.key(context.Background(), "kid-1")
	require.NoError(t, err)
	assert.Same(t, cached, key)
}

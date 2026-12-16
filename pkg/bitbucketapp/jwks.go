package bitbucketapp

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	jwtlib "github.com/golang-jwt/jwt/v4"
)

const (
	jwksTTL             = time.Hour
	jwksRefreshInterval = 30 * time.Second
)

type jwksDocument struct {
	Keys []jwkKey `json:"keys"`
}

type jwkKey struct {
	Kid string `json:"kid"`
	Kty string `json:"kty"`
	N   string `json:"n"`
	E   string `json:"e"`
}

type keyCache struct {
	mu              sync.Mutex
	url             string
	keys            map[string]*rsa.PublicKey
	fetchedAt       time.Time
	lastAttempt     time.Time
	inFlightRefresh *keyRefresh
}

type keyRefresh struct {
	done chan struct{}
	err  error
}

var (
	jwksMu     sync.Mutex
	jwksCaches = map[string]*keyCache{}
	jwksClient = &http.Client{Timeout: 10 * time.Second}
)

// VerificationKeyfunc supplies keys to verify Forge Invocation Tokens.
// Fresh cached keys remain usable during a refresh. Lookups that need a refresh
// share one attempt per endpoint, with at least 30 seconds between attempts.
func VerificationKeyfunc(ctx context.Context, jwksURL string) (jwtlib.Keyfunc, error) {
	if jwksURL == "" {
		return nil, fmt.Errorf("forge jwks url is required")
	}
	cache := cacheFor(jwksURL)
	return func(token *jwtlib.Token) (any, error) {
		if token.Method == nil || token.Method.Alg() != jwtlib.SigningMethodRS256.Alg() {
			return nil, fmt.Errorf("forge invocation token must use RS256")
		}
		kid, _ := token.Header["kid"].(string)
		return cache.key(ctx, kid)
	}, nil
}

func cacheFor(jwksURL string) *keyCache {
	jwksMu.Lock()
	defer jwksMu.Unlock()
	cache, ok := jwksCaches[jwksURL]
	if ok {
		return cache
	}
	cache = &keyCache{url: jwksURL}
	jwksCaches[jwksURL] = cache
	return cache
}

func (c *keyCache) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	c.mu.Lock()
	if key := c.freshKey(kid); key != nil {
		c.mu.Unlock()
		return key, nil
	}
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	refresh := c.inFlightRefresh
	startRefresh := refresh == nil
	if startRefresh {
		now := time.Now()
		if now.Sub(c.lastAttempt) < jwksRefreshInterval {
			c.mu.Unlock()
			return nil, fmt.Errorf("forge verification key is unavailable during the refresh interval")
		}
		refresh = &keyRefresh{done: make(chan struct{})}
		c.lastAttempt = now
		c.inFlightRefresh = refresh
	}
	c.mu.Unlock()
	if startRefresh {
		// The HTTP client timeout bounds the shared fetch even if all callers leave.
		go c.refresh(context.WithoutCancel(ctx), refresh)
	}

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-refresh.done:
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if key := c.freshKey(kid); key != nil {
		return key, nil
	}
	if refresh.err != nil {
		return nil, refresh.err
	}
	if kid == "" {
		return nil, fmt.Errorf("forge invocation token has no key id")
	}
	return nil, fmt.Errorf("forge verification key was not found")
}

// freshKey returns a verification key only while the cache mutex is held and
// the snapshot has not expired.
func (c *keyCache) freshKey(kid string) *rsa.PublicKey {
	if c.fetchedAt.IsZero() || time.Since(c.fetchedAt) >= jwksTTL {
		return nil
	}
	if kid != "" {
		return c.keys[kid]
	}
	if len(c.keys) == 1 {
		for _, key := range c.keys {
			return key
		}
	}
	return nil
}

func (c *keyCache) refresh(ctx context.Context, refresh *keyRefresh) {
	keys, err := c.fetchKeys(ctx)

	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		c.keys = keys
		c.fetchedAt = time.Now()
	}
	refresh.err = err
	c.inFlightRefresh = nil
	close(refresh.done)
}

func (c *keyCache) fetchKeys(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	response, err := jwksClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("load forge verification keys: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("load forge verification keys: status %d", response.StatusCode)
	}
	var document jwksDocument
	if err := json.NewDecoder(response.Body).Decode(&document); err != nil {
		return nil, fmt.Errorf("decode forge verification keys: %w", err)
	}
	keys := make(map[string]*rsa.PublicKey, len(document.Keys))
	for _, entry := range document.Keys {
		if entry.Kty != "" && entry.Kty != "RSA" {
			continue
		}
		if entry.N == "" || entry.E == "" {
			continue
		}
		publicKey, err := RSAPublicKey(entry.N, entry.E)
		if err != nil {
			return nil, err
		}
		keys[entry.Kid] = publicKey
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("forge verification keys are empty")
	}
	return keys, nil
}

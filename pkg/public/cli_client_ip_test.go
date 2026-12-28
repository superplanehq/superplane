package public

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestResolveClientIP(t *testing.T) {
	trusted := parseTrustedProxies("10.0.0.0/8, 192.168.1.5")

	build := func(remote, xff string) string {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = remote + ":1234"
		if xff != "" {
			r.Header.Set("X-Forwarded-For", xff)
		}
		return resolveClientIP(r, trusted)
	}

	t.Run("different clients behind the same ingress get different keys", func(t *testing.T) {
		assert.Equal(t, "203.0.113.1", build("10.1.2.3", "203.0.113.1"))
		assert.Equal(t, "203.0.113.2", build("10.1.2.3", "203.0.113.2"))
	})

	t.Run("skips trusted proxies from the right", func(t *testing.T) {
		assert.Equal(t, "203.0.113.9", build("10.1.2.3", "198.51.100.1, 203.0.113.9, 10.9.9.9, 192.168.1.5"))
	})

	t.Run("spoofed client entries to the left are ignored", func(t *testing.T) {
		assert.Equal(t, "203.0.113.9", build("10.1.2.3", "1.1.1.1, 203.0.113.9"))
	})

	t.Run("untrusted peer cannot change the key", func(t *testing.T) {
		assert.Equal(t, "198.51.100.7", build("198.51.100.7", "203.0.113.1"))
	})

	t.Run("trusted peer without usable forwarding uses connection ip", func(t *testing.T) {
		assert.Equal(t, "10.1.2.3", build("10.1.2.3", ""))
		assert.Equal(t, "10.1.2.3", build("10.1.2.3", "garbage"))
		assert.Equal(t, "10.1.2.3", build("10.1.2.3", "10.4.4.4"))
	})

	t.Run("no trusted proxies configured", func(t *testing.T) {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = "10.1.2.3:1"
		r.Header.Set("X-Forwarded-For", "203.0.113.1")
		assert.Equal(t, "10.1.2.3", resolveClientIP(r, nil))
	})
}

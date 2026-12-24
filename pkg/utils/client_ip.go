package utils

import (
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
)

// TrustedProxiesEnv lists the IPs or CIDRs (comma separated) of proxies whose
// X-Forwarded-For header may be used to resolve the client IP.
const TrustedProxiesEnv = "TRUSTED_PROXIES"

// ConnectionPeerIP returns the peer address without using forwarding headers.
func ConnectionPeerIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

// TrustedClientIP resolves the client address using the configured proxy list.
func TrustedClientIP(r *http.Request) string {
	return resolveClientIP(r, parseTrustedProxies(os.Getenv(TrustedProxiesEnv)))
}

func parseTrustedProxies(raw string) []netip.Prefix {
	var prefixes []netip.Prefix
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if prefix, err := netip.ParsePrefix(part); err == nil {
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		if addr, err := netip.ParseAddr(part); err == nil {
			addr = addr.Unmap()
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	return prefixes
}

func isTrustedProxy(addr netip.Addr, trusted []netip.Prefix) bool {
	addr = addr.Unmap()
	for _, prefix := range trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// resolveClientIP returns the connection IP, unless the immediate peer is a
// trusted proxy. In that case trusted proxies are skipped from the right of the
// X-Forwarded-For chain and the first address outside the list is returned.
func resolveClientIP(r *http.Request, trusted []netip.Prefix) string {
	peer := ConnectionPeerIP(r)
	peerAddr, err := netip.ParseAddr(peer)
	if err != nil || !isTrustedProxy(peerAddr, trusted) {
		return peer
	}

	parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		value := strings.TrimSpace(parts[i])
		if value == "" {
			continue
		}
		addr, err := netip.ParseAddr(value)
		if err != nil {
			return peer
		}
		if isTrustedProxy(addr, trusted) {
			continue
		}
		return net.IP(addr.Unmap().AsSlice()).String()
	}
	return peer
}

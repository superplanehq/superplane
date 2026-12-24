package mcp

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/superplanehq/superplane/pkg/core"
)

const maxRedirects = 3

// ResourceMatchesEndpoint reports whether the OAuth resource names the endpoint
// or a same-origin ancestor. It does not change either URL.
func ResourceMatchesEndpoint(resource, endpoint string) bool {
	r, err := url.Parse(resource)
	if err != nil || r.User != nil || strings.Contains(resource, "#") || resource != strings.TrimSpace(resource) {
		return false
	}
	e, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || !sameHTTPSOrigin(r, e) {
		return false
	}
	if (r.ForceQuery || r.RawQuery != "") && (r.RawQuery != e.RawQuery || r.ForceQuery != e.ForceQuery) {
		return false
	}
	rPath, ePath := r.EscapedPath(), e.EscapedPath()
	if ambiguousResourcePath(rPath) || ambiguousResourcePath(ePath) {
		return false
	}
	rPath, ePath = strings.TrimSuffix(rPath, "/"), strings.TrimSuffix(ePath, "/")
	return rPath == "" || rPath == ePath || strings.HasPrefix(ePath, rPath+"/")
}

func sameHTTPSOrigin(a, b *url.URL) bool {
	aHost, aPort, aOK := httpsOrigin(a)
	bHost, bPort, bOK := httpsOrigin(b)
	return aOK && bOK && aPort == bPort && core.SameOriginHostname(aHost, bHost)
}

func httpsOrigin(parsed *url.URL) (string, uint64, bool) {
	host := parsed.Hostname()
	if parsed.Scheme != "https" || parsed.User != nil || host == "" || strings.HasSuffix(parsed.Host, ":") {
		return "", 0, false
	}
	if strings.HasPrefix(parsed.Host, "[") {
		addr, err := netip.ParseAddr(host)
		if err != nil || !addr.Is6() {
			return "", 0, false
		}
		host = addr.String()
	} else if strings.Contains(host, ":") {
		return "", 0, false
	}
	if parsed.Port() == "" {
		return host, 443, true
	}
	port, err := strconv.ParseUint(parsed.Port(), 10, 16)
	return host, port, err == nil
}

func ambiguousResourcePath(escaped string) bool {
	lower := strings.ToLower(escaped)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%2e") {
		return true
	}
	for part := range strings.SplitSeq(escaped, "/") {
		if part == "." || part == ".." {
			return true
		}
	}
	return false
}

// ValidatePublicHTTPSURL rejects empty, non-https, and private MCP endpoints.
func ValidatePublicHTTPSURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("MCP URL is required")
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("MCP URL is not valid")
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return fmt.Errorf("MCP URL must use https")
	}
	host := parsed.Hostname()
	if host == "" {
		return fmt.Errorf("MCP URL must have a host")
	}
	return rejectPrivateHost(host)
}

func rejectPrivateHost(host string) error {
	lower := strings.ToLower(strings.TrimSpace(host))
	if lower == "localhost" || strings.HasSuffix(lower, ".localhost") {
		return core.NetworkDenial("MCP URL must not use a private host")
	}

	ip := net.ParseIP(host)
	if ip == nil {
		return nil
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return core.NetworkDenial("MCP URL must not use a private IP")
	}
	return nil
}

func parseHTTPSURL(raw string) (*url.URL, error) {
	if err := ValidatePublicHTTPSURL(raw); err != nil {
		return nil, err
	}
	return url.Parse(strings.TrimSpace(raw))
}

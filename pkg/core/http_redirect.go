package core

import (
	"context"
	"net/http"
	"strings"
)

type redirectCheckKey struct{}

// WithRedirectCheck adds a request-specific restriction to the HTTP client's redirect policy.
func WithRedirectCheck(ctx context.Context, check func(*http.Request, []*http.Request) error) context.Context {
	return context.WithValue(ctx, redirectCheckKey{}, check)
}

func CheckRequestRedirect(req *http.Request, via []*http.Request) error {
	check, _ := via[0].Context().Value(redirectCheckKey{}).(func(*http.Request, []*http.Request) error)
	if check == nil {
		return nil
	}
	return check(req, via)
}

type credentialRedirectKey struct{}

// WithCredentialRedirectPolicy keeps credentials on their original origin and
// prevents redirects from replaying mutations.
func WithCredentialRedirectPolicy(ctx context.Context) context.Context {
	return context.WithValue(ctx, credentialRedirectKey{}, true)
}

func UsesCredentialRedirectPolicy(ctx context.Context) bool {
	return ctx.Value(credentialRedirectKey{}) == true
}

type sameOriginRedirectKey struct{}

// WithSameOriginRedirects stops redirects that leave the initial request origin.
func WithSameOriginRedirects(ctx context.Context) context.Context {
	return context.WithValue(ctx, sameOriginRedirectKey{}, true)
}

func RequiresSameOriginRedirects(ctx context.Context) bool {
	return ctx.Value(sameOriginRedirectKey{}) == true
}

// SameOriginHostname compares DNS names using ASCII case folding. An IPv6 zone
// can name a case-sensitive network interface.
func SameOriginHostname(a, b string) bool {
	hostA, zoneA, hasZoneA := strings.Cut(a, "%")
	hostB, zoneB, hasZoneB := strings.Cut(b, "%")
	if zoneA != zoneB || hasZoneA != hasZoneB || len(hostA) != len(hostB) {
		return false
	}
	for i := range len(hostA) {
		if lowerASCII(hostA[i]) != lowerASCII(hostB[i]) {
			return false
		}
	}
	return true
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

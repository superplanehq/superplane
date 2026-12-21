package core

import "context"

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

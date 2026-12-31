package authentication

import (
	"context"

	"github.com/google/uuid"
)

type browserAccountKey struct{}

// WithBrowserAccount carries the account selected by browser authentication.
// This value stays in the in-process gateway context and is not gRPC metadata.
func WithBrowserAccount(ctx context.Context, id uuid.UUID) context.Context {
	return context.WithValue(ctx, browserAccountKey{}, id)
}

func BrowserAccountID(ctx context.Context) uuid.UUID {
	id, _ := ctx.Value(browserAccountKey{}).(uuid.UUID)
	return id
}

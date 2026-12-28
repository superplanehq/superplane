package core

import (
	"context"
	"sync/atomic"
)

type networkDenialKey struct{}

// TrackNetworkDenials records policy decisions without retaining URLs or credentials.
func TrackNetworkDenials(ctx context.Context) (context.Context, *atomic.Bool) {
	denied := new(atomic.Bool)
	return context.WithValue(ctx, networkDenialKey{}, denied), denied
}

func NoteNetworkDenial(ctx context.Context) {
	if denied, ok := ctx.Value(networkDenialKey{}).(*atomic.Bool); ok {
		denied.Store(true)
	}
}

// NetworkDenial distinguishes policy decisions from bad URLs and transport failures.
type NetworkDenial string

func (e NetworkDenial) Error() string { return string(e) }

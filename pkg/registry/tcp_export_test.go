package registry

import (
	"context"
	"net"
	"net/netip"

	"github.com/superplanehq/superplane/pkg/core"
)

func (c *HTTPContext) TCPDialerForTest(
	lookup func(context.Context, string, string) ([]netip.Addr, error),
	dial func(context.Context, netip.AddrPort) (net.Conn, error),
) core.TCPDialer {
	return func(ctx context.Context, address string) (net.Conn, error) {
		return c.dialTCP(ctx, nil, address, lookup, dial)
	}
}

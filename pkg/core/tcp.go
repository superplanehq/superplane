package core

import (
	"context"
	"errors"
	"net"
)

// ErrDestinationPolicy means the destination was denied or its policy could not be checked.
var ErrDestinationPolicy = errors.New("destination policy")

// TCPDialer connects to a TCP address allowed by the installation network policy.
type TCPDialer func(ctx context.Context, address string) (net.Conn, error)

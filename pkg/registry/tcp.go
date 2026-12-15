package registry

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/core"
	"gorm.io/gorm"
)

// These destinations remain blocked even when the installation allows private access.
var mandatoryTCPBlockedHosts = []string{
	"localhost",
	"metadata.google.internal",
	"metadata.goog",
	"metadata.azure.com",
	"metadata.tencentyun.com",
	"instance-data.ec2.internal",
}

var mandatoryTCPBlockedIPs = []netip.Addr{
	netip.MustParseAddr("169.254.169.254"),
	netip.MustParseAddr("fd00:ec2::254"),
	netip.MustParseAddr("fd00:ec2::23"),    // Amazon EKS Pod Identity.
	netip.MustParseAddr("100.100.100.200"), // Alibaba Cloud metadata.
}

func (c *HTTPContext) DialTCP(ctx context.Context, address string) (net.Conn, error) {
	return c.dialTCP(ctx, nil, address, net.DefaultResolver.LookupNetIP, connectTCP)
}

func (c *HTTPContextInTransaction) DialTCP(ctx context.Context, address string) (net.Conn, error) {
	return c.httpCtx.dialTCP(ctx, c.tx, address, net.DefaultResolver.LookupNetIP, connectTCP)
}

func (c *HTTPContext) dialTCP(
	ctx context.Context,
	tx *gorm.DB,
	address string,
	lookup func(context.Context, string, string) ([]netip.Addr, error),
	dial func(context.Context, netip.AddrPort) (net.Conn, error),
) (net.Conn, error) {
	if c == nil || c.client == nil || (tx == nil && c.policyResolver == nil && c.policyResolverInTransaction != nil) {
		return nil, fmt.Errorf("%w: installation network policy is unavailable", core.ErrDestinationPolicy)
	}
	policy, err := c.activePolicy(tx)
	if err != nil {
		return nil, fmt.Errorf("%w: installation network policy is unavailable", core.ErrDestinationPolicy)
	}

	host, portText, err := net.SplitHostPort(address)
	if err != nil || host == "" {
		return nil, fmt.Errorf("invalid TCP destination %q", address)
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("invalid TCP port %q", portText)
	}
	if tcpHostBlocked(policy, host) {
		return nil, tcpDestinationDenied(host)
	}

	ips, err := resolveTCPAddresses(ctx, host, lookup)
	if err != nil {
		return nil, err
	}
	var allowed []netip.Addr
	for _, ip := range ips {
		ip = ip.Unmap()
		if c.tcpIPAllowed(policy, ip) {
			allowed = append(allowed, ip)
		}
	}
	if len(allowed) == 0 {
		return nil, tcpDestinationDenied(host)
	}

	var dialErr error
	for i, ip := range allowed {
		// Use the checked numeric address so the dial cannot resolve the host again.
		conn, err := dialTCPAddress(ctx, netip.AddrPortFrom(ip, uint16(port)), len(allowed)-i, dial)
		if err == nil {
			return conn, nil
		}
		if dialErr == nil {
			dialErr = err
		}
	}
	return nil, dialErr
}

func resolveTCPAddresses(ctx context.Context, host string, lookup func(context.Context, string, string) ([]netip.Addr, error)) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip}, nil
	}
	return lookup(ctx, "ip", host)
}

func tcpHostBlocked(policy compiledHTTPPolicy, host string) bool {
	host = normalizeTCPHost(host)
	for _, blocked := range mandatoryTCPBlockedHosts {
		if matchesBlockedHost(host, blocked) {
			return true
		}
	}
	for _, blocked := range policy.blockedHosts {
		if blocked = normalizeTCPHost(blocked); blocked != "" && matchesBlockedHost(host, blocked) {
			return true
		}
	}
	return false
}

func normalizeTCPHost(host string) string {
	host = strings.TrimRight(strings.ToLower(host), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Unmap().WithZone("").String()
	}
	return host
}

func (c *HTTPContext) tcpIPAllowed(policy compiledHTTPPolicy, ip netip.Addr) bool {
	ip = ip.WithZone("")
	if !ip.IsValid() || ip.IsUnspecified() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || slices.Contains(mandatoryTCPBlockedIPs, ip) {
		return false
	}
	return !tcpHostBlocked(policy, ip.String()) && c.validateIPWithPolicy(policy, ip.AsSlice()) == nil
}

func tcpDestinationDenied(host string) error {
	return fmt.Errorf("%w: access to %s is not allowed by the installation network policy", core.ErrDestinationPolicy, host)
}

func dialTCPAddress(ctx context.Context, address netip.AddrPort, remaining int, dial func(context.Context, netip.AddrPort) (net.Conn, error)) (net.Conn, error) {
	if deadline, ok := ctx.Deadline(); ok && remaining > 1 {
		// Leave time for fallback addresses if the first address does not respond.
		budget := max(time.Until(deadline)/time.Duration(remaining), 2*time.Second)
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	return dial(ctx, address)
}

func connectTCP(ctx context.Context, address netip.AddrPort) (net.Conn, error) {
	return (&net.Dialer{}).DialTCP(ctx, "tcp", netip.AddrPort{}, address)
}

package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	ModePublic    = "public"
	modeAllowlist = "allowlist"
	modeOffline   = "offline"
)

var (
	errDenied = errors.New("destination denied")
	errDNS    = errors.New("DNS lookup failed")
)

// Config comes from the fleet operator, never from a task payload.
type Config struct {
	Mode         string   `json:"mode,omitempty"`
	Destinations []string `json:"destinations,omitempty"`
	Images       []string `json:"images,omitempty"`
}

type Policy struct {
	mode         string
	runnerIP     netip.Addr
	vpcNetworks  []netip.Prefix
	destinations map[string]struct{}
	images       map[string]struct{}
}

var domain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
var digestImage = regexp.MustCompile(`^[a-z0-9.-]+(?::[0-9]+)?/[a-z0-9][a-z0-9._/-]*@sha256:[a-f0-9]{64}$`)

var blockedNames = map[string]bool{
	"instance-data.ec2.internal": true, "metadata.tencentyun.com": true,
	"metadata.google.internal": true, "metadata.goog": true, "metadata.azure.com": true,
	"kubernetes.default": true, "kubernetes.default.svc": true, "kubernetes.default.svc.cluster.local": true,
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

var blockedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("3fff::/20"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2002::/16"),
}

func Compile(config Config) (*Policy, error) {
	mode := config.Mode
	switch mode {
	case "":
		mode = modeOffline
		if len(config.Destinations) > 0 {
			mode = modeAllowlist
		}
	case modeAllowlist:
	case ModePublic, modeOffline:
		if len(config.Destinations) > 0 {
			return nil, fmt.Errorf("task egress mode %q cannot specify destinations", mode)
		}
	default:
		return nil, fmt.Errorf("unknown task egress mode %q", mode)
	}
	p := &Policy{mode: mode, destinations: map[string]struct{}{}, images: map[string]struct{}{}}
	for _, entry := range config.Destinations {
		address, err := destination(entry)
		if err != nil {
			return nil, err
		}
		p.destinations[address] = struct{}{}
	}
	for _, image := range config.Images {
		registry, _, _ := strings.Cut(image, "/")
		if !digestImage.MatchString(image) || !strings.Contains(registry, ".") {
			return nil, fmt.Errorf("task image must name a registry and a SHA-256 digest: %q", image)
		}
		p.images[image] = struct{}{}
	}
	return p, nil
}

func (p *Policy) AllowsImage(image string) bool {
	_, allowed := p.images[image]
	return allowed
}

func (p *Policy) Online() bool { return p.mode == ModePublic || len(p.destinations) != 0 }

func destination(address string) (string, error) {
	host, port, err := net.SplitHostPort(address)
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	number, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || number == 0 || len(host) > 253 || !domain.MatchString(host) || blockedNames[host] || net.ParseIP(host) != nil {
		return "", fmt.Errorf("invalid task egress destination %q: use a public DNS name and port", address)
	}
	return net.JoinHostPort(host, strconv.FormatUint(number, 10)), nil
}

func publicAddress(ip netip.Addr) bool {
	if ip.Zone() != "" {
		return false
	}
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !globalIPv6.Contains(ip)) {
		return false
	}
	for _, prefix := range blockedNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// Check every answer before dialing any address. The OS interface list
// excludes the public IPv4 address that EC2 maps to the runner.
func (p *Policy) checkAnswers(addresses []netip.Addr) error {
	if len(addresses) == 0 {
		return errDNS
	}
	if p.mode == ModePublic && (!p.runnerIP.IsValid() || len(p.vpcNetworks) == 0) {
		return errDenied
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		return errDenied
	}
	for _, ip := range addresses {
		if !publicAddress(ip) {
			return errDenied
		}
		ip = ip.Unmap()
		if ip == p.runnerIP || slices.ContainsFunc(p.vpcNetworks, func(prefix netip.Prefix) bool { return prefix.Contains(ip) }) {
			return errDenied
		}
		for _, addr := range local {
			host, ok := addr.(*net.IPNet)
			if ok && host.IP.Equal(net.IP(ip.AsSlice())) {
				return errDenied
			}
		}
	}
	return nil
}

func (p *taskProxy) dial(ctx context.Context, network, requested string, publicPorts ...string) (net.Conn, error) {
	address, err := destination(requested)
	if err != nil {
		return nil, errDenied
	}
	host, port, _ := net.SplitHostPort(address)
	_, listed := p.destinations[address]
	if !listed && (p.mode != ModePublic || !slices.Contains(publicPorts, port)) {
		return nil, errDenied
	}
	var addresses []netip.Addr
	if p.mode == ModePublic {
		addresses, err = internetDNS.lookupNetIP(ctx, host+".")
	} else {
		addresses, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errDNS, err)
	}
	if err := p.checkAnswers(addresses); err != nil {
		return nil, err
	}
	var dialer net.Dialer
	return p.dialAnswers(ctx, network, port, addresses, dialer.DialContext)
}

func (p *taskProxy) dialAnswers(ctx context.Context, network, port string, addresses []netip.Addr, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	deadline, hasDeadline := ctx.Deadline()
	var lastErr error
	for i, ip := range addresses {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Count retries as well as the initial request against the task budget.
		if i > 0 && p.mode == ModePublic && !p.attempts.Allow() {
			return nil, errLimited
		}
		attempt, cancel := ctx, func() {}
		if remaining := len(addresses) - i; hasDeadline && remaining > 1 {
			// Reserve part of the remaining deadline for each alternate address.
			attempt, cancel = context.WithTimeout(ctx, time.Until(deadline)/time.Duration(remaining))
		}
		conn, err := dial(attempt, network, net.JoinHostPort(ip.Unmap().String(), port))
		cancel()
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// SetPublicNetwork must run before a public policy serves any tasks.
func (p *Policy) SetPublicNetwork(ip netip.Addr, vpcNetworks []netip.Prefix) error {
	if !ip.Is4() || !publicAddress(ip) {
		return errors.New("EC2 task egress requires a public IPv4 address")
	}
	if len(vpcNetworks) == 0 || slices.ContainsFunc(vpcNetworks, func(prefix netip.Prefix) bool {
		return !prefix.IsValid() || prefix.Bits() == 0 || prefix.Addr().Is4In6()
	}) {
		return errors.New("EC2 task egress requires valid VPC address ranges")
	}
	p.runnerIP = ip
	p.vpcNetworks = slices.Clone(vpcNetworks)
	return nil
}

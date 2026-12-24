package egress

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// Config comes from the fleet operator, never from a task payload.
type Config struct {
	Destinations []string `json:"destinations,omitempty"`
	Images       []string `json:"images,omitempty"`
}

type Policy struct {
	destinations map[string]struct{}
	images       map[string]struct{}
}

var domain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
var digestImage = regexp.MustCompile(`^[a-z0-9.-]+(?::[0-9]+)?/[a-z0-9][a-z0-9._/-]*@sha256:[a-f0-9]{64}$`)

var blockedNames = map[string]bool{
	"metadata.google.internal": true, "metadata.goog": true, "metadata.azure.com": true,
	"kubernetes.default": true, "kubernetes.default.svc": true, "kubernetes.default.svc.cluster.local": true,
}

var blockedNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b::/96"), netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2002::/16"),
}

func Compile(config Config) (*Policy, error) {
	p := &Policy{destinations: map[string]struct{}{}, images: map[string]struct{}{}}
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

func (p *Policy) Online() bool { return len(p.destinations) != 0 }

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
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	for _, prefix := range blockedNetworks {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

// Resolve only approved names. Reject mixed answers and dial a checked literal address.
func (p *Policy) dial(ctx context.Context, network, requested string) (net.Conn, error) {
	address, err := destination(requested)
	if err != nil {
		return nil, err
	}
	if _, allowed := p.destinations[address]; !allowed {
		return nil, fmt.Errorf("task egress destination is not approved")
	}
	host, port, _ := net.SplitHostPort(address)
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host+".")
	if err != nil || len(addresses) == 0 {
		return nil, fmt.Errorf("cannot resolve task egress destination")
	}
	local, err := net.InterfaceAddrs()
	if err != nil {
		return nil, err
	}
	for _, ip := range addresses {
		ip = ip.Unmap()
		if !publicAddress(ip) {
			return nil, fmt.Errorf("task egress destination resolved to a blocked address")
		}
		for _, addr := range local {
			host, ok := addr.(*net.IPNet)
			if ok && host.IP.Equal(net.IP(ip.AsSlice())) {
				return nil, fmt.Errorf("task egress destination resolved to the runner host")
			}
		}
	}
	var dialer net.Dialer
	for _, ip := range addresses {
		var conn net.Conn
		conn, err = dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, err
}

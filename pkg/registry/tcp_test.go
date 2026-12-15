package registry

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/networkpolicy"
	"gorm.io/gorm"
)

func TestTCPDialUsesInstallationPolicy(t *testing.T) {
	for _, key := range []string{"BLOCKED_HTTP_HOSTS", "BLOCKED_PRIVATE_IP_RANGES"} {
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
	defaults := networkpolicy.ResolveHTTPPolicyForSetting(false)
	allowPrivate := networkpolicy.ResolveHTTPPolicyForSetting(true)
	t.Setenv("BLOCKED_HTTP_HOSTS", "Internal.Example.")
	t.Setenv("BLOCKED_PRIVATE_IP_RANGES", "192.0.2.0/24")
	custom := networkpolicy.ResolveHTTPPolicyForSetting(true)
	t.Setenv("BLOCKED_HTTP_HOSTS", "")
	t.Setenv("BLOCKED_PRIVATE_IP_RANGES", "")
	empty := networkpolicy.ResolveHTTPPolicyForSetting(true)

	for _, tc := range []struct {
		name     string
		policy   *networkpolicy.HTTPPolicy
		host     string
		answers  []string
		wantDial string
	}{
		{name: "default blocked name", policy: defaults, host: "Kubernetes.Default."},
		{name: "default private literal", policy: defaults, host: "10.0.0.1"},
		{name: "all DNS answers blocked", policy: defaults, host: "ssh.example", answers: []string{"::ffff:10.0.0.1", "fe80::1%eth0"}},
		{name: "mixed DNS answers", policy: defaults, host: "ssh.example", answers: []string{"10.0.0.1", "2001:db8::1"}, wantDial: "[2001:db8::1]:22"},
		{name: "private access enabled", policy: allowPrivate, host: "10.0.0.1", wantDial: "10.0.0.1:22"},
		{name: "custom hostname", policy: custom, host: "SSH.Internal.Example."},
		{name: "custom CIDR", policy: custom, host: "::ffff:192.0.2.1"},
		{name: "mandatory block with custom lists", policy: custom, host: "metadata.goog"},
		{name: "localhost", policy: empty, host: "LOCALHOST."},
		{name: "IPv4 loopback", policy: empty, host: "::ffff:127.0.0.2"},
		{name: "IPv6 loopback", policy: empty, host: "::1"},
		{name: "IPv4 link-local", policy: empty, host: "169.254.1.1"},
		{name: "IPv6 link-local", policy: empty, host: "fe80::1%eth0"},
		{name: "IPv4 unspecified", policy: empty, host: "0.0.0.0"},
		{name: "IPv6 unspecified", policy: empty, host: "::"},
		{name: "metadata hostname", policy: empty, host: "METADATA.GOOGLE.INTERNAL."},
		{name: "metadata IPv6", policy: empty, host: "ssh.example", answers: []string{"fd00:ec2::254"}},
		{name: "metadata IPv4", policy: empty, host: "100.100.100.200"},
		{name: "unavailable policy", host: "192.0.2.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := &gorm.DB{}
			httpCtx, err := NewHTTPContext(HTTPOptions{
				PolicyResolverInTransaction: func(got *gorm.DB) (HTTPPolicy, error) {
					require.Same(t, tx, got)
					if tc.policy == nil {
						return HTTPPolicy{}, errors.New("policy lookup failed")
					}
					return HTTPPolicy{BlockedHosts: tc.policy.BlockedHosts, PrivateIPRanges: tc.policy.PrivateIPRanges}, nil
				},
			})
			require.NoError(t, err)
			lookup := func(_ context.Context, network, host string) ([]netip.Addr, error) {
				require.NotEmpty(t, tc.answers, "unexpected DNS lookup for %s", host)
				require.Equal(t, "ip", network)
				require.Equal(t, tc.host, host)
				var answers []netip.Addr
				for _, answer := range tc.answers {
					answers = append(answers, netip.MustParseAddr(answer))
				}
				return answers, nil
			}
			connectionError := errors.New("fixture connection failure")
			var attempts []string
			dial := func(_ context.Context, address netip.AddrPort) (net.Conn, error) {
				attempts = append(attempts, address.String())
				return nil, connectionError
			}
			_, err = httpCtx.dialTCP(t.Context(), tx, net.JoinHostPort(tc.host, "22"), lookup, dial)
			if tc.wantDial == "" {
				require.ErrorIs(t, err, core.ErrDestinationPolicy)
				require.Empty(t, attempts)
				return
			}
			require.ErrorIs(t, err, connectionError)
			require.Equal(t, []string{tc.wantDial}, attempts)
		})
	}
}

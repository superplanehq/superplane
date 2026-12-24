package egress

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
)

func TestFleetPolicyModes(t *testing.T) {
	for _, tc := range []struct {
		policy  string
		online  bool
		invalid bool
	}{
		{`{}`, false, false},
		{`{"destinations":["git.example:8443"]}`, true, false},
		{`{"mode":"offline"}`, false, false},
		{`{"mode":"public"}`, true, false},
		{`{"mode":"allowlist","destinations":["git.example:8443"]}`, true, false},
		{`{"mode":"offline","destinations":["git.example:443"]}`, false, true},
		{`{"mode":"public","destinations":["git.example:443"]}`, false, true},
		{`{"mode":"unknown"}`, false, true},
	} {
		t.Run(tc.policy, func(t *testing.T) {
			var config Config
			require.NoError(t, json.Unmarshal([]byte(tc.policy), &config))
			policy, err := Compile(config)
			if tc.invalid {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.online, policy.Online())
		})
	}
}

func TestPublicAnswers(t *testing.T) {
	p, err := Compile(Config{Mode: ModePublic})
	require.NoError(t, err)
	web := netip.MustParseAddr("93.184.216.2")
	require.ErrorIs(t, p.checkAnswers([]netip.Addr{web}), errDenied)
	vpc := []netip.Prefix{netip.MustParsePrefix("93.184.217.0/24"), netip.MustParsePrefix("2606:4700:1000::/56")}
	require.Error(t, p.SetPublicNetwork(netip.MustParseAddr("10.1.2.3"), vpc))
	require.Error(t, p.SetPublicNetwork(netip.MustParseAddr("93.184.216.4"), nil))
	require.NoError(t, p.SetPublicNetwork(netip.MustParseAddr("93.184.216.4"), vpc))
	require.NoError(t, p.checkAnswers([]netip.Addr{web, netip.MustParseAddr("2606:4700:4700::1111")}))
	require.ErrorIs(t, p.checkAnswers(nil), errDNS)
	for _, ip := range []string{
		"93.184.216.4", "::ffff:93.184.216.4", "::ffff:169.254.169.254", "::ffff:127.0.0.1",
		"10.1.2.3", "172.16.1.2", "192.168.2.1", "100.100.100.200", "169.254.169.254", "127.0.0.1",
		"0.0.0.0", "192.0.2.1", "198.51.100.1", "203.0.113.1", "198.18.0.1", "224.0.0.1", "240.0.0.1",
		"::1", "fd00:ec2::254", "fe80::1", "64:ff9b::a9fe:a9fe", "2002::1", "2001:db8::1", "3fff::1",
		"93.184.217.22", "::ffff:93.184.217.22", "2606:4700:1000:1::5",
	} {
		// One unsafe answer must invalidate the complete result, even after a public answer.
		require.ErrorIs(t, p.checkAnswers([]netip.Addr{web, netip.MustParseAddr(ip)}), errDenied, ip)
	}
}

func TestPublicProxyDeniesUnexpectedPorts(t *testing.T) {
	p, err := Compile(Config{Mode: ModePublic})
	require.NoError(t, err)
	require.NoError(t, p.SetPublicNetwork(netip.MustParseAddr("93.184.216.4"), []netip.Prefix{netip.MustParsePrefix("10.0.0.0/16")}))
	handler := p.Handler(t.Context(), "task")
	for _, tc := range []struct{ method, target string }{
		{"GET", "http://example.org:443/path"},
		{"CONNECT", "example.org:8443"},
		{"CONNECT", "example.org:22"},
		{"CONNECT", "169.254.169.254:443"},
		{"GET", "http://metadata.google.internal/"},
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(tc.method, tc.target, nil))
		require.Equal(t, http.StatusForbidden, w.Code, tc.target)
	}
}

func TestProxyFailureResponses(t *testing.T) {
	for _, tc := range []struct {
		cause  error
		status int
	}{
		{errDenied, 403}, {errLimited, 429}, {errDNS, 502}, {context.DeadlineExceeded, 504}, {io.EOF, 502},
	} {
		status, _ := failure(fmt.Errorf("connect: %w", tc.cause))
		require.Equal(t, tc.status, status)
	}
}

func TestPublicConnectionBudgetIsPerTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy, err := Compile(Config{Mode: ModePublic})
		require.NoError(t, err)
		require.NoError(t, policy.SetPublicNetwork(netip.MustParseAddr("93.184.216.4"), []netip.Prefix{netip.MustParsePrefix("10.0.0.0/16")}))
		first := policy.Handler(t.Context(), "one")
		second := policy.Handler(t.Context(), "two")
		// Use denied attempts so this test never needs a DNS lookup or live connection.
		attempt := func(handler http.Handler) int {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodConnect, "example.org:22", nil))
			return w.Code
		}
		for range 100 {
			require.Equal(t, http.StatusForbidden, attempt(first))
		}
		require.Equal(t, http.StatusTooManyRequests, attempt(first))
		require.Equal(t, http.StatusForbidden, attempt(second))
		time.Sleep(20 * time.Millisecond)
		require.Equal(t, http.StatusForbidden, attempt(first))
		require.Equal(t, http.StatusTooManyRequests, attempt(first))
	})
}

func TestPublicDialRetriesWithinDeadlineAndBudget(t *testing.T) {
	for _, burst := range []int{1, 2} {
		synctest.Test(t, func(t *testing.T) {
			policy, err := Compile(Config{Mode: ModePublic})
			require.NoError(t, err)
			p := &taskProxy{Policy: policy, attempts: rate.NewLimiter(0, burst)}
			require.True(t, p.attempts.Allow()) // Admission pays for the first dial.
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			addresses := []netip.Addr{netip.MustParseAddr("93.184.216.2"), netip.MustParseAddr("93.184.216.3")}
			client, server := net.Pipe()
			defer client.Close()
			defer server.Close()
			conn, err := p.dialAnswers(ctx, "tcp", "443", addresses, func(attempt context.Context, _, address string) (net.Conn, error) {
				if address == "93.184.216.2:443" {
					<-attempt.Done()
					return nil, attempt.Err()
				}
				if err := attempt.Err(); err != nil {
					return nil, err
				}
				return client, nil
			})
			if burst == 1 {
				require.ErrorIs(t, err, errLimited)
				require.Nil(t, conn)
				return
			}
			require.NoError(t, err)
			require.Same(t, client, conn)
			require.False(t, p.attempts.Allow())
		})
	}
}

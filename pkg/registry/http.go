package registry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/superplanehq/superplane/pkg/core"
	"gorm.io/gorm"
)

type HTTPPolicy struct {
	BlockedHosts    []string
	PrivateIPRanges []string
}

const (
	// defaultRequestTimeout bounds every outbound request that does not ask
	// for more time via a context deadline on the request.
	defaultRequestTimeout = 30 * time.Second
	// maxLongRequestTimeout is the hard backstop for requests that opt into a
	// longer deadline (e.g. LLM generations); the request context's own
	// deadline still applies below it.
	maxLongRequestTimeout = 10 * time.Minute
)

type HTTPContext struct {
	client                      *http.Client
	longClient                  *http.Client
	maxResponseBytes            int64
	policyResolver              func() (HTTPPolicy, error)
	policyResolverInTransaction func(*gorm.DB) (HTTPPolicy, error)
	policyCacheTTL              time.Duration
	policyMu                    sync.RWMutex
	policy                      compiledHTTPPolicy
	policyExpiresAt             time.Time
	txPoliciesMu                sync.Mutex
	txPolicies                  map[*gorm.DB]*txPolicyState
}

type txPolicyState struct {
	mu      sync.Mutex
	waiters int
	policy  compiledHTTPPolicy
	err     error
	loaded  bool
}

type HTTPOptions struct {
	BlockedHosts                []string
	PrivateIPRanges             []string
	MaxResponseBytes            int64
	PolicyResolver              func() (HTTPPolicy, error)
	PolicyResolverInTransaction func(*gorm.DB) (HTTPPolicy, error)
	PolicyCacheTTL              time.Duration
}

type compiledHTTPPolicy struct {
	blockedHosts    []string
	privateIPRanges []*net.IPNet
}

type HTTPContextInTransaction struct {
	httpCtx *HTTPContext
	tx      *gorm.DB
}

func NewHTTPContext(options HTTPOptions) (*HTTPContext, error) {
	httpCtx := &HTTPContext{
		maxResponseBytes:            options.MaxResponseBytes,
		policyResolver:              options.PolicyResolver,
		policyResolverInTransaction: options.PolicyResolverInTransaction,
		policyCacheTTL:              options.PolicyCacheTTL,
	}

	if httpCtx.policyResolver == nil && httpCtx.policyResolverInTransaction == nil {
		compiledPolicy, err := compileHTTPPolicy(HTTPPolicy{
			BlockedHosts:    options.BlockedHosts,
			PrivateIPRanges: options.PrivateIPRanges,
		})
		if err != nil {
			return nil, err
		}
		httpCtx.policy = compiledPolicy
	}

	//
	// Creates a new HTTP dialer that validates IP addresses at connection time.
	// This prevents DNS rebinding attacks by checking the resolved IP just before connecting.
	//
	httpCtx.client = &http.Client{
		Timeout:   defaultRequestTimeout,
		Transport: httpCtx.transport(nil, false),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return httpCtx.checkRedirect(req, via, nil)
		},
	}

	// Requests that carry an explicit context deadline beyond the default
	// timeout (e.g. LLM generations that block until the model finishes) are
	// served by a client with a longer cap; the request context still
	// enforces the caller's deadline.
	httpCtx.longClient = &http.Client{
		Timeout:   maxLongRequestTimeout,
		Transport: httpCtx.transport(nil, false),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return httpCtx.checkRedirect(req, via, nil)
		},
	}

	if _, err := httpCtx.activePolicy(nil); err != nil {
		return nil, err
	}

	return httpCtx, nil
}

func (c *HTTPContext) clientInTransaction(request *http.Request, tx *gorm.DB) *http.Client {
	timeout := defaultRequestTimeout
	if wantsLongTimeout(request) {
		timeout = maxLongRequestTimeout
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: c.transport(tx, true),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return c.checkRedirect(req, via, tx)
		},
	}
}

func (c *HTTPContext) transport(tx *gorm.DB, disableKeepAlives bool) *http.Transport {
	return &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DisableKeepAlives:     disableKeepAlives,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return c.dialer(tx).DialContext(ctx, network, addr)
		},
	}
}

func (c *HTTPContext) checkRedirect(req *http.Request, via []*http.Request, tx *gorm.DB) error {
	if len(via) >= 10 {
		return fmt.Errorf("stopped after 10 redirects")
	}
	first := via[0]
	if core.RequiresSameOriginRedirects(first.Context()) && !sameHTTPOrigin(first.URL, req.URL) {
		return http.ErrUseLastResponse
	}
	if core.UsesCredentialRedirectPolicy(first.Context()) {
		if first.Method != http.MethodGet && first.Method != http.MethodHead {
			return http.ErrUseLastResponse
		}
		previous := via[len(via)-1]
		if req.URL.Scheme != previous.URL.Scheme || !strings.EqualFold(req.URL.Host, previous.URL.Host) {
			req.Header.Del("Referer")
		}
		// net/http may copy headers from the first request on each hop.
		if req.URL.Scheme != first.URL.Scheme || !strings.EqualFold(req.URL.Host, first.URL.Host) {
			req.Header.Del("Authorization")
			req.Header.Del("Private-Token")
		}
	}

	policy, err := c.activePolicy(tx)
	if err != nil {
		return err
	}

	if err := c.validateURLWithPolicy(policy, req.URL); err != nil {
		return fmt.Errorf("redirect blocked: %w", err)
	}

	return nil
}

func sameHTTPOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme &&
		sameOriginHostname(a.Hostname(), b.Hostname()) &&
		effectiveHTTPPort(a) == effectiveHTTPPort(b)
}

func sameOriginHostname(a, b string) bool {
	// An IPv6 zone can name a case-sensitive network interface.
	hostA, zoneA, hasZoneA := strings.Cut(a, "%")
	hostB, zoneB, hasZoneB := strings.Cut(b, "%")
	if zoneA != zoneB || hasZoneA != hasZoneB || len(hostA) != len(hostB) {
		return false
	}
	for i := range len(hostA) {
		if lowerASCII(hostA[i]) != lowerASCII(hostB[i]) {
			return false
		}
	}
	return true
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func effectiveHTTPPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return strings.TrimLeft(port, "0")
	}
	switch u.Scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func (c *HTTPContext) dialer(tx *gorm.DB) *net.Dialer {
	return &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("invalid address: %w", err)
			}

			ip := net.ParseIP(host)
			if ip == nil {
				return fmt.Errorf("invalid IP address: %s", host)
			}

			policy, err := c.activePolicy(tx)
			if err != nil {
				return err
			}

			if err := c.validateIPWithPolicy(policy, ip); err != nil {
				return fmt.Errorf("connection blocked: %w", err)
			}

			return nil
		},
	}
}

// ForRequest attributes denials from integrations that construct their own
// requests. Keep their deadlines and the shared client's connection pool.
func (c *HTTPContext) ForRequest(ctx context.Context) core.HTTPContext {
	return &requestHTTPContext{httpCtx: c, ctx: ctx}
}

type requestHTTPContext struct {
	httpCtx *HTTPContext
	ctx     context.Context
}

func (c *requestHTTPContext) Do(request *http.Request) (*http.Response, error) {
	return c.httpCtx.sendAndTrack(c.ctx, request, nil)
}

func (c *HTTPContext) Do(request *http.Request) (*http.Response, error) {
	return c.sendAndTrack(nil, request, nil)
}

// clientFor selects the client for a request: requests whose context carries
// an explicit deadline beyond the default timeout use the long-request client
// (the http.Client timeout would otherwise override the caller's deadline).
func (c *HTTPContext) clientFor(request *http.Request) *http.Client {
	if wantsLongTimeout(request) {
		return c.longClient
	}
	return c.client
}

// wantsLongTimeout reports whether the request's context carries an explicit
// deadline beyond the default timeout (e.g. LLM generation calls).
func wantsLongTimeout(request *http.Request) bool {
	deadline, ok := request.Context().Deadline()
	return ok && time.Until(deadline) > defaultRequestTimeout
}

func (c *HTTPContextInTransaction) Do(request *http.Request) (*http.Response, error) {
	return c.httpCtx.sendAndTrack(nil, request, c.tx)
}

// DB returns the transaction this HTTP context is bound to.
func (c *HTTPContextInTransaction) DB() *gorm.DB {
	return c.tx
}

func (c *HTTPContext) sendAndTrack(caller context.Context, request *http.Request, tx *gorm.DB) (*http.Response, error) {
	response, err := c.send(request, tx)
	var denial core.NetworkDenial
	if errors.As(err, &denial) {
		noteNetworkDenial(request.Context(), tx)
		if caller != nil {
			core.NoteNetworkDenial(caller)
		}
	}
	return response, err
}

func noteNetworkDenial(ctx context.Context, tx *gorm.DB) {
	core.NoteNetworkDenial(ctx)
	if tx != nil && tx.Statement != nil && tx.Statement.Context != nil {
		core.NoteNetworkDenial(tx.Statement.Context)
	}
}

func (c *HTTPContext) send(request *http.Request, tx *gorm.DB) (*http.Response, error) {
	policy, err := c.activePolicy(tx)
	if err != nil {
		return nil, err
	}

	if len(policy.privateIPRanges) == 0 && len(policy.blockedHosts) == 0 {
		return c.do(request, tx)
	}

	if err := c.validateURLWithPolicy(policy, request.URL); err != nil {
		return nil, err
	}

	return c.do(request, tx)
}

func (c *HTTPContext) InvalidatePolicyCache() {
	c.policyMu.Lock()
	defer c.policyMu.Unlock()

	c.policyExpiresAt = time.Time{}
}

func (c *HTTPContext) do(request *http.Request, tx *gorm.DB) (*http.Response, error) {
	client := c.clientFor(request)
	if tx != nil {
		client = c.clientInTransaction(request, tx)
	}

	resp, err := client.Do(request) // #nosec G704 -- validateURLWithPolicy rejects disallowed destinations and DNS rebinding above.
	if err != nil {
		return nil, err
	}

	if c.maxResponseBytes <= 0 {
		return resp, nil
	}

	//
	// Content-Length is not truly reliable,
	// but it's a good first check to enforce the maximum response size.
	//
	if resp.ContentLength > c.maxResponseBytes {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("response too large: %d bytes exceeds maximum size of %d bytes", resp.ContentLength, c.maxResponseBytes)
	}

	//
	// We replace the body with a LimitedReadCloser that will return an error
	// if the response body is larger than the maximum allowed size.
	//
	resp.Body = &LimitedReadCloser{
		reader:          resp.Body,
		remaining:       c.maxResponseBytes,
		maxResponseSize: c.maxResponseBytes,
	}

	return resp, nil
}

type LimitedReadCloser struct {
	reader          io.ReadCloser
	remaining       int64
	maxResponseSize int64
}

func (r *LimitedReadCloser) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		var buf [1]byte
		n, err := r.reader.Read(buf[:])
		if n > 0 {
			return 0, fmt.Errorf("response too large: exceeds maximum size of %d bytes", r.maxResponseSize)
		}
		return 0, err
	}

	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}

	n, err := r.reader.Read(p)
	r.remaining -= int64(n)
	return n, err
}

func (r *LimitedReadCloser) Close() error {
	return r.reader.Close()
}

/*
 * Performs URL-level SSRF checks (scheme, blocked hostnames).
 * IP-level checks are performed at connection time by the dialer's Control function
 * to prevent DNS rebinding attacks.
 */
func (c *HTTPContext) validateURL(URL *url.URL) error {
	policy, err := c.activePolicy(nil)
	if err != nil {
		return err
	}

	return c.validateURLWithPolicy(policy, URL)
}

func (c *HTTPContext) validateURLWithPolicy(policy compiledHTTPPolicy, URL *url.URL) error {
	scheme := strings.ToLower(URL.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("only http and https schemes are allowed")
	}

	host := URL.Hostname()
	if host == "" {
		return fmt.Errorf("URL must have a host")
	}

	//
	// Check blocked hostnames
	//
	hostLower := strings.ToLower(host)
	for _, blocked := range policy.blockedHosts {
		if matchesBlockedHost(hostLower, blocked) {
			return core.NetworkDenial(fmt.Sprintf("access to %s is not allowed", host))
		}
	}

	//
	// If host is an IP address, validate it immediately
	// For hostnames, IP validation happens at connection time via the dialer.
	//
	if ip := net.ParseIP(host); ip != nil {
		if err := c.validateIPWithPolicy(policy, ip); err != nil {
			return err
		}
	}

	return nil
}

func matchesBlockedHost(host, blocked string) bool {
	return host == blocked || strings.HasSuffix(host, "."+blocked)
}

func (c *HTTPContext) validateIP(ip net.IP) error {
	policy, err := c.activePolicy(nil)
	if err != nil {
		return err
	}

	return c.validateIPWithPolicy(policy, ip)
}

func (c *HTTPContext) validateIPWithPolicy(policy compiledHTTPPolicy, ip net.IP) error {
	//
	// Handle IPv4-mapped IPv6 addresses (e.g., ::ffff:127.0.0.1)
	//
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}

	for _, ipNet := range policy.privateIPRanges {
		if ipNet.Contains(ip) {
			return core.NetworkDenial(fmt.Sprintf("access to private IP address %s is not allowed", ip.String()))
		}
	}

	return nil
}

func (c *HTTPContext) activePolicy(tx *gorm.DB) (compiledHTTPPolicy, error) {
	if c.policyResolver == nil && c.policyResolverInTransaction == nil {
		return c.policy, nil
	}

	if tx != nil && c.policyResolverInTransaction != nil {
		return c.policyForTransaction(tx)
	}

	now := time.Now()

	c.policyMu.RLock()
	if !c.policyExpiresAt.IsZero() && now.Before(c.policyExpiresAt) {
		policy := c.policy
		c.policyMu.RUnlock()
		return policy, nil
	}
	c.policyMu.RUnlock()

	c.policyMu.Lock()
	defer c.policyMu.Unlock()

	now = time.Now()
	if !c.policyExpiresAt.IsZero() && now.Before(c.policyExpiresAt) {
		return c.policy, nil
	}

	if c.policyResolver == nil {
		return c.policy, nil
	}

	policy, err := c.policyResolver()
	if err != nil {
		return compiledHTTPPolicy{}, err
	}

	compiledPolicy, err := compileHTTPPolicy(policy)
	if err != nil {
		return compiledHTTPPolicy{}, err
	}

	c.policy = compiledPolicy
	if c.policyCacheTTL <= 0 {
		c.policyExpiresAt = time.Time{}
	} else {
		c.policyExpiresAt = now.Add(c.policyCacheTTL)
	}

	return c.policy, nil
}

// policyForTransaction resolves SSRF policy through the caller's GORM
// transaction. GORM transactions are not goroutine-safe, so concurrent HTTP
// on the same tx shares one lookup. Other transactions do not wait.
func (c *HTTPContext) policyForTransaction(tx *gorm.DB) (compiledHTTPPolicy, error) {
	state := c.beginTxPolicyLookup(tx)
	defer c.finishTxPolicyLookup(tx, state)

	state.mu.Lock()
	defer state.mu.Unlock()

	if state.loaded {
		return state.policy, state.err
	}

	policy, err := c.policyResolverInTransaction(tx)
	if err != nil {
		state.policy = compiledHTTPPolicy{}
		state.err = err
		state.loaded = true
		return compiledHTTPPolicy{}, err
	}

	compiledPolicy, err := compileHTTPPolicy(policy)
	state.policy = compiledPolicy
	state.err = err
	state.loaded = true
	return compiledPolicy, err
}

func (c *HTTPContext) beginTxPolicyLookup(tx *gorm.DB) *txPolicyState {
	c.txPoliciesMu.Lock()
	defer c.txPoliciesMu.Unlock()

	if c.txPolicies == nil {
		c.txPolicies = make(map[*gorm.DB]*txPolicyState)
	}

	state, ok := c.txPolicies[tx]
	if !ok {
		state = &txPolicyState{}
		c.txPolicies[tx] = state
	}
	state.waiters++
	return state
}

func (c *HTTPContext) finishTxPolicyLookup(tx *gorm.DB, state *txPolicyState) {
	c.txPoliciesMu.Lock()
	defer c.txPoliciesMu.Unlock()

	state.waiters--
	if state.waiters == 0 && c.txPolicies[tx] == state {
		delete(c.txPolicies, tx)
	}
}

func compileHTTPPolicy(policy HTTPPolicy) (compiledHTTPPolicy, error) {
	compiledPolicy := compiledHTTPPolicy{
		blockedHosts:    make([]string, 0, len(policy.BlockedHosts)),
		privateIPRanges: make([]*net.IPNet, 0, len(policy.PrivateIPRanges)),
	}

	for _, host := range policy.BlockedHosts {
		compiledPolicy.blockedHosts = append(compiledPolicy.blockedHosts, strings.ToLower(host))
	}

	for _, cidr := range policy.PrivateIPRanges {
		_, ipNet, err := net.ParseCIDR(cidr)
		if err != nil {
			return compiledHTTPPolicy{}, fmt.Errorf("invalid private IP range: %w", err)
		}

		compiledPolicy.privateIPRanges = append(compiledPolicy.privateIPRanges, ipNet)
	}

	return compiledPolicy, nil
}

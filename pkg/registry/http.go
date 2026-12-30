package registry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"reflect"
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
	sharedPolicy                *sharedHTTPPolicy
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

type sharedHTTPPolicy struct {
	policy           compiledHTTPPolicy
	defaultTransport *http.Transport
	longTransport    *http.Transport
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

	if httpCtx.policyResolver == nil {
		var policy compiledHTTPPolicy
		if httpCtx.policyResolverInTransaction == nil {
			compiled, err := compileHTTPPolicy(HTTPPolicy{
				BlockedHosts:    options.BlockedHosts,
				PrivateIPRanges: options.PrivateIPRanges,
			})
			if err != nil {
				return nil, err
			}
			policy = compiled
		}
		httpCtx.sharedPolicy = httpCtx.newSharedPolicy(policy)
	}

	if _, err := httpCtx.activeSharedPolicy(); err != nil {
		return nil, err
	}

	httpCtx.client = httpCtx.sharedClient(defaultRequestTimeout)
	// Requests that carry an explicit context deadline beyond the default
	// timeout (e.g. LLM generations that block until the model finishes) are
	// served by a client with a longer cap; the request context still
	// enforces the caller's deadline.
	httpCtx.longClient = httpCtx.sharedClient(maxLongRequestTimeout)
	return httpCtx, nil
}

func (c *HTTPContext) sharedClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		Transport:     sharedHTTPTransport{httpCtx: c, long: timeout == maxLongRequestTimeout},
		CheckRedirect: checkRedirect,
	}
}

type sharedHTTPTransport struct {
	httpCtx         *HTTPContext
	initialPolicy   *sharedHTTPPolicy
	initialResponse *http.Response
	long            bool
}

type sharedPolicyRefreshError struct{ error }

func (t sharedHTTPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	transport, err := t.transportFor(req)
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	return transport.RoundTrip(req)
}

func (t sharedHTTPTransport) transportFor(req *http.Request) (*http.Transport, error) {
	state := t.initialPolicy
	// net/http sets Response to the previous hop's response on a redirect.
	redirect := req.Response != t.initialResponse
	if state == nil || redirect {
		// Each redirect selects the current policy and its pool together.
		var err error
		state, err = t.httpCtx.activeSharedPolicy()
		if err != nil {
			return nil, sharedPolicyRefreshError{err}
		}
	}
	if err := t.httpCtx.validateURLWithPolicy(state.policy, req.URL); err != nil {
		if redirect {
			return nil, fmt.Errorf("redirect blocked: %w", err)
		}
		return nil, err
	}
	if t.long {
		return state.longTransport, nil
	}
	return state.defaultTransport, nil
}

func (c *HTTPContext) clientInTransaction(request *http.Request, tx *gorm.DB) *http.Client {
	timeout := defaultRequestTimeout
	if wantsLongTimeout(request) {
		timeout = maxLongRequestTimeout
	}
	resolvePolicy := func() (compiledHTTPPolicy, error) { return c.activePolicy(tx) }
	return &http.Client{
		Timeout:   timeout,
		Transport: newHTTPTransport(c.dialer(resolvePolicy), true),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if err := checkRedirect(req, via); err != nil {
				return err
			}
			policy, err := c.activePolicy(tx)
			if err != nil {
				return err
			}
			if err := c.validateURLWithPolicy(policy, req.URL); err != nil {
				return fmt.Errorf("redirect blocked: %w", err)
			}
			return nil
		},
	}
}

func (c *HTTPContext) newSharedPolicy(policy compiledHTTPPolicy) *sharedHTTPPolicy {
	// Every connection in a pool must pass the policy that owns that pool.
	dialer := c.dialer(func() (compiledHTTPPolicy, error) { return policy, nil })
	return &sharedHTTPPolicy{
		policy:           policy,
		defaultTransport: newHTTPTransport(dialer, false),
		longTransport:    newHTTPTransport(dialer, false),
	}
}

func newHTTPTransport(dialer *net.Dialer, disableKeepAlives bool) *http.Transport {
	return &http.Transport{
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		DisableKeepAlives:     disableKeepAlives,
		DialContext:           dialer.DialContext,
	}
}

func checkRedirect(req *http.Request, via []*http.Request) error {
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
	return core.CheckRequestRedirect(req, via)
}

func sameHTTPOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme &&
		core.SameOriginHostname(a.Hostname(), b.Hostname()) &&
		effectiveHTTPPort(a) == effectiveHTTPPort(b)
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

func (c *HTTPContext) dialer(resolvePolicy func() (compiledHTTPPolicy, error)) *net.Dialer {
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

			policy, err := resolvePolicy()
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
	response, err := c.do(request, tx)
	var denial core.NetworkDenial
	if errors.As(err, &denial) {
		noteNetworkDenial(request.Context(), tx)
		if caller != nil {
			core.NoteNetworkDenial(caller)
		}
		// http.Client adds the request URL, which can contain credentials.
		if urlErr, ok := err.(*url.Error); ok {
			return response, urlErr.Err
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

func (c *HTTPContext) validateTransactionRequest(request *http.Request, tx *gorm.DB) error {
	policy, err := c.activePolicy(tx)
	if err != nil {
		return err
	}

	if len(policy.privateIPRanges) == 0 && len(policy.blockedHosts) == 0 {
		return nil
	}

	return c.validateURLWithPolicy(policy, request.URL)
}

func (c *HTTPContext) InvalidatePolicyCache() {
	c.policyMu.Lock()
	defer c.policyMu.Unlock()

	c.policyExpiresAt = time.Time{}
}

func (c *HTTPContext) do(request *http.Request, tx *gorm.DB) (*http.Response, error) {
	client := c.clientFor(request)
	if tx != nil {
		if err := c.validateTransactionRequest(request, tx); err != nil {
			return nil, err
		}
		client = c.clientInTransaction(request, tx)
	} else if transport, ok := client.Transport.(sharedHTTPTransport); ok {
		// Resolve the initial policy before the HTTP client starts its timeout.
		state, err := c.activeSharedPolicy()
		if err != nil {
			if request.Body != nil {
				_ = request.Body.Close()
			}
			return nil, err
		}
		transport.initialPolicy = state
		transport.initialResponse = request.Response
		requestClient := *client
		requestClient.Transport = transport
		client = &requestClient
	}

	resp, err := client.Do(request) // #nosec G704 -- URL and dial-time checks enforce the network policy.
	if err != nil {
		// Policy refresh errors do not need the URL that http.Client adds.
		if urlErr, ok := err.(*url.Error); ok {
			if refreshErr, ok := urlErr.Err.(sharedPolicyRefreshError); ok {
				return nil, refreshErr.error
			}
		}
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
	if tx != nil && c.policyResolverInTransaction != nil {
		return c.policyForTransaction(tx)
	}

	state, err := c.activeSharedPolicy()
	if err != nil {
		return compiledHTTPPolicy{}, err
	}
	return state.policy, nil
}

func (c *HTTPContext) activeSharedPolicy() (*sharedHTTPPolicy, error) {
	if c.policyResolver == nil {
		return c.sharedPolicy, nil
	}

	c.policyMu.RLock()
	if time.Now().Before(c.policyExpiresAt) {
		state := c.sharedPolicy
		c.policyMu.RUnlock()
		return state, nil
	}
	c.policyMu.RUnlock()

	c.policyMu.Lock()
	var retired *sharedHTTPPolicy
	defer func() {
		c.policyMu.Unlock()
		if retired != nil {
			// New round trips cannot select retired pools, even if they still have active streams.
			retired.defaultTransport.CloseIdleConnections()
			retired.longTransport.CloseIdleConnections()
		}
	}()

	now := time.Now()
	if now.Before(c.policyExpiresAt) {
		return c.sharedPolicy, nil
	}

	policy, err := c.policyResolver()
	if err != nil {
		return nil, err
	}

	compiledPolicy, err := compileHTTPPolicy(policy)
	if err != nil {
		return nil, err
	}

	if c.sharedPolicy == nil || !reflect.DeepEqual(c.sharedPolicy.policy, compiledPolicy) {
		retired = c.sharedPolicy
		c.sharedPolicy = c.newSharedPolicy(compiledPolicy)
	}
	if c.policyCacheTTL <= 0 {
		c.policyExpiresAt = time.Time{}
	} else {
		c.policyExpiresAt = now.Add(c.policyCacheTTL)
	}

	return c.sharedPolicy, nil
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

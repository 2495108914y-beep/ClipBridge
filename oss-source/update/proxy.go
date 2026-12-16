package update

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ProxyResolver returns a locally configured proxy for the allowed HTTPS
// resource URL (no request headers or credentials). (nil, nil) is valid
// ONLY when the platform explicitly resolved DIRECT, including no proxy
// configured. A resolver error NEVER causes silent bypass.
type ProxyResolver func(context.Context, *url.URL) (*url.URL, error)

var (
	ErrProxyConfiguration = errors.New("configured system proxy could not be resolved or is unsupported")
	ErrProxyAuth          = errors.New("system proxy requires authentication (CONNECT HTTP 407)")
	ErrProxyTransport     = errors.New("update HTTPS tunnel through the configured system proxy failed")
	ErrProxyTimeout       = errors.New("system proxy resolution or HTTPS tunnel timed out")
	ErrProxyTLS           = errors.New("HTTPS certificate or TLS policy rejected the selected proxy path")
)

const proxyLookupBudget = 5 * time.Second

type proxyTraceContextKey struct{}
type proxyTrace struct {
	used       atomic.Bool
	once       sync.Once
	choice     *url.URL
	resolveErr error
}
type connectStatus struct{ code int }

func (e *connectStatus) Error() string {
	return fmt.Sprintf("update HTTPS tunnel rejected (CONNECT HTTP %d)", e.code)
}
func (e *connectStatus) Unwrap() error { return ErrProxyTransport }

// Direct and host-policy aware constructors do not change trusted origins,
// exact preset paths, signature verification, cache verification or floor.
func NewSourceWithProxy(base, target string, key *ecdsa.PublicKey, proxy ProxyResolver) (*Source, error) {
	c, e := systemProxyClient(proxy)
	if e != nil {
		return nil, e
	}
	return newSource(base, target, key, c)
}
func NewRoutedSourceWithProxy(officialBase, mirrorBase, target string, key *ecdsa.PublicKey, preferMirror bool, proxy ProxyResolver) (*RoutedSource, error) {
	c, e := systemProxyClient(proxy)
	if e != nil {
		return nil, e
	}
	return newRoutedSource(officialBase, mirrorBase, target, key, preferMirror, c)
}
func validateProxyURL(u *url.URL) (*url.URL, error) {
	if u == nil {
		return nil, nil
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Opaque != "" || u.User != nil || u.Host == "" || len(u.Host) > 272 ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" || u.RawFragment != "" || u.ForceQuery || u.OmitHost {
		return nil, ErrProxyConfiguration
	}
	host := u.Hostname()
	port := u.Port()
	ip := net.ParseIP(host)
	if host == "" || len(host) > 253 {
		return nil, ErrProxyConfiguration
	}
	if ip == nil {
		labels := strings.Split(strings.ToLower(host), ".")
		for _, label := range labels {
			if !dnsLabel.MatchString(label) {
				return nil, ErrProxyConfiguration
			}
		}
	}
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if port != "" {
		number, e := strconv.ParseUint(port, 10, 16)
		if e != nil || number == 0 || strconv.FormatUint(number, 10) != port {
			return nil, ErrProxyConfiguration
		}
		authority = net.JoinHostPort(host, port)
	}
	if u.Host != authority {
		return nil, ErrProxyConfiguration
	}
	return &url.URL{Scheme: u.Scheme, Host: authority}, nil
}

type proxyReply struct {
	url *url.URL
	err error
}

// Cap the footprint if a platform PAC call ignores cancellation. Both
// official and mirror share this one resolver/client gate.
func resolveProxy(ctx context.Context, target *url.URL, r ProxyResolver, g chan struct{}) (*url.URL, error) {
	if target == nil || target.Scheme != "https" || target.Host == "" || target.User != nil {
		return nil, ErrProxyConfiguration
	}
	deadline, stop := context.WithTimeout(ctx, proxyLookupBudget)
	defer stop()
	clockError := func() error {
		if errors.Is(ctx.Err(), context.Canceled) {
			return context.Canceled
		}
		return ErrProxyTimeout
	}
	select {
	case <-deadline.Done():
		return nil, clockError()
	case g <- struct{}{}:
	}
	result := make(chan proxyReply, 1)
	copied := *target
	go func() {
		defer func() { <-g }()
		address, e := r(deadline, &copied)
		if e != nil {
			if errors.Is(e, context.DeadlineExceeded) || errors.Is(e, ErrProxyTimeout) {
				result <- proxyReply{err: ErrProxyTimeout}
			} else if errors.Is(e, ErrProxyAuth) {
				result <- proxyReply{err: ErrProxyAuth}
			} else if errors.Is(e, ErrProxyTLS) {
				result <- proxyReply{err: ErrProxyTLS}
			} else {
				result <- proxyReply{err: ErrProxyConfiguration}
			}
			return
		}
		approved, e := validateProxyURL(address)
		result <- proxyReply{url: approved, err: e}
	}()
	select {
	case <-deadline.Done():
		return nil, clockError()
	case out := <-result:
		if deadline.Err() != nil {
			return nil, clockError()
		}
		return out.url, out.err
	}
}
func systemProxyClient(resolver ProxyResolver) (*http.Client, error) {
	if resolver == nil {
		return nil, ErrProxyConfiguration
	}
	tr := directUpdateTransport()
	gate := make(chan struct{}, 1)
	tr.Proxy = func(req *http.Request) (*url.URL, error) {
		trace, ok := req.Context().Value(proxyTraceContextKey{}).(*proxyTrace)
		if !ok {
			return resolveProxy(req.Context(), req.URL, resolver, gate)
		}
		// net/http can replay an idempotent request on stale connections.
		// Keep its first OS decision for all retries of this same request;
		// changing settings/PAC must not transform a proxy retry to DIRECT.
		trace.once.Do(func() {
			trace.choice, trace.resolveErr = resolveProxy(req.Context(), req.URL, resolver, gate)
			trace.used.Store(trace.choice != nil)
		})
		if trace.choice == nil {
			return nil, trace.resolveErr
		}
		cloned := *trace.choice
		return &cloned, trace.resolveErr
	}
	tr.OnProxyConnectResponse = func(ctx context.Context, p *url.URL, req *http.Request, resp *http.Response) error {
		if resp.StatusCode == http.StatusOK {
			return nil
		}
		if resp.StatusCode == http.StatusProxyAuthRequired {
			return ErrProxyAuth
		}
		// Log only the numeric status, not the proxy URL, user details,
		// text reason, authentication challenge, headers or response body.
		return &connectStatus{code: resp.StatusCode}
	}
	return &http.Client{Transport: tr, Timeout: 3 * time.Minute}, nil
}

// Suppress sensitive system/PAC error strings and never turn proxy failure
// into a mirrored-source availability retry that could select DIRECT.
func safeProxyFailure(err error, trace *proxyTrace) error {
	for _, reason := range []error{ErrProxyConfiguration, ErrProxyAuth, ErrProxyTimeout, ErrProxyTLS} {
		if errors.Is(err, reason) {
			return reason
		}
	}
	var status *connectStatus
	if errors.As(err, &status) {
		return status
	}
	if errors.Is(err, ErrProxyTransport) {
		return ErrProxyTransport
	}
	if trace == nil || !trace.used.Load() {
		return nil
	}
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout() {
		return ErrProxyTimeout
	}
	if tlsPolicyFailure(err) {
		return ErrProxyTLS
	}
	return ErrProxyTransport
}

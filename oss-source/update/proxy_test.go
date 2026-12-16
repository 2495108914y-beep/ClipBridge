package update

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type tunnel struct {
	// The fixture is not a general proxy. The one allowed loopback origin
	// is selected by test setup and never supplied by a request.
	target     string
	status     atomic.Int32
	connects   atomic.Int32
	directAuth atomic.Int32
}

func (p *tunnel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.connects.Add(1)
	if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Cookie") != "" {
		p.directAuth.Add(1)
	}
	if r.Method != http.MethodConnect || r.Host != p.target {
		w.WriteHeader(403)
		return
	}
	if code := int(p.status.Load()); code != 200 {
		w.Header().Set("Proxy-Authenticate", "Basic realm=local-fixture")
		w.WriteHeader(code)
		w.Write([]byte("proxy-diagnostic-should-not-escape"))
		return
	}
	upstream, e := net.DialTimeout("tcp", p.target, time.Second)
	if e != nil {
		w.WriteHeader(503)
		return
	}
	downstream, buf, e := w.(http.Hijacker).Hijack()
	if e != nil {
		upstream.Close()
		return
	}
	// Whatever hangs is forcibly reaped, rather than opening a real service.
	upstream.SetDeadline(time.Now().Add(8 * time.Second))
	downstream.SetDeadline(time.Now().Add(8 * time.Second))
	buf.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
	if e = buf.Flush(); e != nil {
		upstream.Close()
		downstream.Close()
		return
	}
	go func() {
		defer downstream.Close()
		defer upstream.Close()
		done := make(chan struct{})
		go func() { defer close(done); io.Copy(upstream, buf.Reader); upstream.Close() }()
		io.Copy(downstream, upstream)
		downstream.Close()
		<-done
	}()
}

func TestProxyTunnelOriginTLSAndArtifactTrust(t *testing.T) {
	key := newKey(t)
	good := signed(t, key, WindowsTarget, 1070000, testNow.Unix()+3600, testAsset)
	var mode atomic.Int32
	var originCalls, redirected atomic.Int32
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCalls.Add(1)
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("credentials reached update origin")
		}
		switch r.URL.Path {
		case "/updates/stable/windows-x64.cbu":
			if mode.Load() == 2 {
				w.Header().Set("Location", "/trap")
				w.WriteHeader(302)
				return
			}
			w.Header().Set("Set-Cookie", "shouldNot=beStored")
			if mode.Load() == 3 {
				w.Write(bytes.Replace(good, []byte("version=1.7.0"), []byte("version=9.1.9"), 1))
				return
			}
			w.Write(good)
		case "/releases/stable/1070000/ClipBridge-Windows-x64.exe":
			if mode.Load() == 1 {
				w.Write(bytes.Repeat([]byte{'x'}, len(testAsset)))
				return
			}
			w.Write(testAsset)
		case "/trap":
			redirected.Add(1)
			w.Write(testAsset)
		default:
			w.WriteHeader(404)
		}
	}))
	defer origin.Close()
	gate := &tunnel{target: strings.TrimPrefix(origin.URL, "https://")}
	gate.status.Store(200)
	proxyServer := httptest.NewServer(gate)
	defer proxyServer.Close()
	proxyAddr, _ := url.Parse(proxyServer.URL)
	var resolved atomic.Int32
	resolve := func(_ context.Context, u *url.URL) (*url.URL, error) {
		if u.Scheme != "https" || u.Host != gate.target || u.User != nil || u.RawQuery != "" {
			t.Error("resolver got unexpected input")
		}
		resolved.Add(1)
		return proxyAddr, nil
	}
	c, e := systemProxyClient(resolve)
	if e != nil {
		t.Fatal(e)
	}
	roots := x509.NewCertPool()
	roots.AddCert(origin.Certificate())
	c.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
	source, e := newSource(origin.URL, WindowsTarget, &key.PublicKey, c)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	m, e := source.Check(ctx, 0, Floor{}, testNow)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = source.Stage(ctx, m, t.TempDir()); e != nil {
		t.Fatal(e)
	}
	if originCalls.Load() != 2 || gate.connects.Load() < 1 || resolved.Load() < 2 || gate.directAuth.Load() != 0 {
		t.Fatal(originCalls.Load(), gate.connects.Load(), resolved.Load(), gate.directAuth.Load())
	}
	if _, e = source.Check(ctx, m.Build+1, m.NextFloor(), testNow); !errors.Is(e, ErrRollback) {
		t.Fatal(e)
	}
	mode.Store(1)
	if _, e = source.Stage(ctx, m, t.TempDir()); !errors.Is(e, ErrIntegrity) {
		t.Fatal(e)
	}
	mode.Store(2)
	if _, e = source.Check(ctx, 0, Floor{}, testNow); !errors.Is(e, ErrFetch) || errors.Is(e, ErrSourceUnavailable) {
		t.Fatal(e)
	}
	if redirected.Load() != 0 {
		t.Fatal("HTTPS redirect unexpectedly followed")
	}
	mode.Store(3)
	if _, e = source.Check(ctx, 0, Floor{}, testNow); !errors.Is(e, ErrSignature) {
		t.Fatal(e)
	}
	mode.Store(0)
	untrusted, e := NewSourceWithProxy(origin.URL, WindowsTarget, &key.PublicKey, resolve)
	if e != nil {
		t.Fatal(e)
	}
	before := originCalls.Load()
	if _, e = untrusted.Check(ctx, 0, Floor{}, testNow); !errors.Is(e, ErrProxyTLS) || errors.Is(e, ErrSourceUnavailable) {
		t.Fatal(e)
	}
	if originCalls.Load() != before {
		t.Fatal("untrusted origin requested")
	}
}

func TestProxyAuthAndTunnelFailureNeverTryAnotherOrigin(t *testing.T) {
	key := newKey(t)
	var officialHits atomic.Int32
	official := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		officialHits.Add(1)
		w.WriteHeader(503)
	}))
	defer official.Close()
	authServer := &tunnel{target: "localhost:1"}
	proxy := httptest.NewServer(authServer)
	defer proxy.Close()
	address, _ := url.Parse(proxy.URL)
	var directDecisions atomic.Int32
	resolver := func(_ context.Context, u *url.URL) (*url.URL, error) {
		if u.Host == strings.TrimPrefix(official.URL, "https://") {
			directDecisions.Add(1)
			return nil, nil
		}
		return address, nil
	}
	c, e := systemProxyClient(resolver)
	if e != nil {
		t.Fatal(e)
	}
	off, e := newSource(official.URL, WindowsTarget, &key.PublicKey, c)
	if e != nil {
		t.Fatal(e)
	}
	mirror, e := newSource("https://localhost:1", WindowsTarget, &key.PublicKey, c)
	if e != nil {
		t.Fatal(e)
	}
	routed := &RoutedSource{official: off, mirror: mirror}
	for _, tt := range []struct {
		code int32
		want error
	}{
		{407, ErrProxyAuth}, {503, ErrProxyTransport}, {302, ErrProxyTransport},
	} {
		authServer.status.Store(tt.code)
		_, e = routed.Check(context.Background(), 0, Floor{}, testNow)
		if !errors.Is(e, tt.want) || errors.Is(e, ErrSourceUnavailable) {
			t.Fatal(e)
		}
		if strings.Contains(e.Error(), address.Host) || strings.Contains(e.Error(), "proxy-diagnostic") || strings.Contains(e.Error(), "local-fixture") {
			t.Fatal("unbounded diagnostic", e)
		}
	}
	if officialHits.Load() != 0 || directDecisions.Load() != 0 || authServer.connects.Load() != 3 {
		t.Fatal("configured proxy failure silently bypassed", officialHits.Load(), directDecisions.Load(), authServer.connects.Load())
	}
}

func TestProxyConfigurationCancellationAndExplicitDirect(t *testing.T) {
	key := newKey(t)
	if _, e := NewSourceWithProxy("https://localhost:1", WindowsTarget, &key.PublicKey, nil); !errors.Is(e, ErrProxyConfiguration) {
		t.Fatal(e)
	}
	for _, bad := range []string{
		"http://user:private@localhost:7890", "socks5://localhost:7890", "http://localhost:0", "http://localhost:",
		"http://localhost:7890/pac", "http://localhost:7890/?private=x", "file:///etc/local",
	} {
		u, e := url.Parse(bad)
		if e != nil {
			t.Fatal(e)
		}
		s, e := NewSourceWithProxy("https://localhost:1", WindowsTarget, &key.PublicKey, func(context.Context, *url.URL) (*url.URL, error) { return u, nil })
		if e != nil {
			t.Fatal(e)
		}
		if _, e = s.Check(context.Background(), 0, Floor{}, testNow); !errors.Is(e, ErrProxyConfiguration) || strings.Contains(e.Error(), "private") {
			t.Fatal(e)
		}
	}
	s, e := NewSourceWithProxy("https://localhost:1", WindowsTarget, &key.PublicKey, func(context.Context, *url.URL) (*url.URL, error) {
		return nil, ErrProxyAuth
	})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Check(context.Background(), 0, Floor{}, testNow); !errors.Is(e, ErrProxyAuth) {
		t.Fatal(e)
	}

	var workers atomic.Int32
	wait, started := make(chan struct{}), make(chan struct{})
	var once sync.Once
	blocked := func(context.Context, *url.URL) (*url.URL, error) {
		workers.Add(1)
		once.Do(func() { close(started) })
		<-wait
		return nil, nil
	}
	s, e = NewSourceWithProxy("https://localhost:1", WindowsTarget, &key.PublicKey, blocked)
	if e != nil {
		t.Fatal(e)
	}
	defer close(wait)
	ctx1, cancel1 := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel1()
	if _, e = s.Check(ctx1, 0, Floor{}, testNow); !errors.Is(e, ErrProxyTimeout) {
		t.Fatal(e)
	}
	<-started
	ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel2()
	if _, e = s.Check(ctx2, 0, Floor{}, testNow); !errors.Is(e, ErrProxyTimeout) || workers.Load() != 1 {
		t.Fatal(e, workers.Load())
	}

	good := signed(t, key, WindowsTarget, 1070000, testNow.Unix()+3600, testAsset)
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(good) }))
	defer origin.Close()
	c, e := systemProxyClient(func(context.Context, *url.URL) (*url.URL, error) { return nil, nil })
	if e != nil {
		t.Fatal(e)
	}
	roots := x509.NewCertPool()
	roots.AddCert(origin.Certificate())
	c.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
	s, e = newSource(origin.URL, WindowsTarget, &key.PublicKey, c)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Check(context.Background(), 0, Floor{}, testNow); e != nil {
		t.Fatal("system explicitly DIRECT", e)
	}
}

func TestSystemProxyChoiceIsFixedPerHTTPRequest(t *testing.T) {
	address, _ := url.Parse("http://127.0.0.1:7890")
	var calls atomic.Int32
	c, e := systemProxyClient(func(context.Context, *url.URL) (*url.URL, error) {
		if calls.Add(1) > 1 {
			return nil, nil
		}
		return address, nil
	})
	if e != nil {
		t.Fatal(e)
	}
	trace := &proxyTrace{}
	req, e := http.NewRequestWithContext(context.WithValue(context.Background(), proxyTraceContextKey{}, trace),
		http.MethodGet, "https://example.test/updates/stable/windows-x64.cbu", nil)
	if e != nil {
		t.Fatal(e)
	}
	fn := c.Transport.(*http.Transport).Proxy
	first, e := fn(req)
	if e != nil || first == nil || first.Host != address.Host {
		t.Fatal(first, e)
	}
	first.Host = "changed.test:8080" // can't mutate cached, approved URL
	second, e := fn(req)
	if e != nil || second == nil || second.Host != address.Host || calls.Load() != 1 {
		t.Fatal(second, e, calls.Load())
	}
	other, e := fn(req.WithContext(context.WithValue(context.Background(), proxyTraceContextKey{}, &proxyTrace{})))
	if e != nil || other != nil || calls.Load() != 2 {
		t.Fatal(other, e, calls.Load())
	}
}

func TestProxyCONNECTTimeoutAndTLSProxyCertificate(t *testing.T) {
	key := newKey(t)
	started := make(chan struct{}, 1)
	stop := make(chan struct{})
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	defer proxy.Close()
	defer close(stop)
	u, _ := url.Parse(proxy.URL)
	s, e := NewSourceWithProxy("https://localhost:1", WindowsTarget, &key.PublicKey, func(context.Context, *url.URL) (*url.URL, error) { return u, nil })
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	if _, e = s.Check(ctx, 0, Floor{}, testNow); !errors.Is(e, ErrProxyTimeout) || errors.Is(e, ErrSourceUnavailable) {
		t.Fatal(e)
	}
	select {
	case <-started:
	default:
		t.Fatal("test did not reach CONNECT timeout")
	}

	stub := &tunnel{target: "localhost:1"}
	stub.status.Store(407)
	tlsProxy := httptest.NewTLSServer(stub)
	defer tlsProxy.Close()
	proxyAddr, _ := url.Parse(tlsProxy.URL)
	// Trust the default test certificate only with matching hostname.
	c, e := systemProxyClient(func(context.Context, *url.URL) (*url.URL, error) { return proxyAddr, nil })
	if e != nil {
		t.Fatal(e)
	}
	roots := x509.NewCertPool()
	roots.AddCert(tlsProxy.Certificate())
	c.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
	verifier, e := newSource("https://localhost:1", WindowsTarget, &key.PublicKey, c)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = verifier.Check(context.Background(), 0, Floor{}, testNow); !errors.Is(e, ErrProxyAuth) {
		t.Fatal(e)
	}
	other, _ := url.Parse(tlsProxy.URL)
	other.Host = net.JoinHostPort("localhost", other.Port())
	c, e = systemProxyClient(func(context.Context, *url.URL) (*url.URL, error) { return other, nil })
	if e != nil {
		t.Fatal(e)
	}
	c.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
	wrong, e := newSource("https://localhost:1", WindowsTarget, &key.PublicKey, c)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = wrong.Check(context.Background(), 0, Floor{}, testNow); !errors.Is(e, ErrProxyTLS) || errors.Is(e, ErrSourceUnavailable) {
		t.Fatal("unverified proxy", e)
	}
	if stub.connects.Load() != 1 {
		t.Fatal("unverified HTTPS proxy received a CONNECT request")
	}
}

func TestSystemProxyOriginMissingStillUsesAgreedMirrorFallback(t *testing.T) {
	key := newKey(t)
	metadata := signed(t, key, WindowsTarget, 1070000, testNow.Unix()+3600, testAsset)
	var reached atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		switch r.URL.Path {
		case "/mirror/updates/stable/windows-x64.cbu":
			w.WriteHeader(http.StatusNotFound)
		case "/official/updates/stable/windows-x64.cbu":
			w.Write(metadata)
		case "/official/releases/stable/1070000/ClipBridge-Windows-x64.exe":
			w.Write(testAsset)
		default:
			t.Errorf("unexpected approved origin resource: %s", r.URL.Path)
			w.WriteHeader(403)
		}
	}))
	defer server.Close()
	connector := &tunnel{target: strings.TrimPrefix(server.URL, "https://")}
	connector.status.Store(200)
	proxy := httptest.NewServer(connector)
	defer proxy.Close()
	addr, _ := url.Parse(proxy.URL)
	var resolves atomic.Int32
	configured, e := systemProxyClient(func(context.Context, *url.URL) (*url.URL, error) { resolves.Add(1); return addr, nil })
	if e != nil {
		t.Fatal(e)
	}
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	configured.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
	off, e := newSource(server.URL+"/official", WindowsTarget, &key.PublicKey, configured)
	if e != nil {
		t.Fatal(e)
	}
	mir, e := newSource(server.URL+"/mirror", WindowsTarget, &key.PublicKey, configured)
	if e != nil {
		t.Fatal(e)
	}
	r := &RoutedSource{official: off, mirror: mir}
	cand, e := r.Check(context.Background(), 0, Floor{}, testNow)
	if e != nil || cand.Source != OfficialSource {
		t.Fatal(cand, e)
	}
	result, e := r.Stage(context.Background(), cand, t.TempDir())
	if e != nil || result.Source != OfficialSource {
		t.Fatal(result, e)
	}
	if reached.Load() != 3 || resolves.Load() != 3 || connector.connects.Load() < 1 {
		t.Fatal("authorized origin fallback didn't keep Windows proxy policy", reached.Load(), resolves.Load(), connector.connects.Load())
	}
}

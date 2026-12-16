package main

import (
	"bufio"
	"crypto/tls"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestVPNIPv4Allowlist(t *testing.T) {
	for _, good := range []string{"10.2.0.1", "172.16.0.1", "172.31.255.254", "192.168.14.99", "100.64.0.1", "100.127.255.254"} {
		if _, ok := parseVPNIPv4(good); !ok {
			t.Errorf("rejected %s", good)
		}
	}
	for _, bad := range []string{"0.0.0.0", "127.0.0.1", "169.254.1.1", "100.63.255.255", "100.128.0.1", "172.15.0.1", "172.32.0.1", "8.8.8.8", "224.1.1.1", "192.0.2.3", "localhost", "phone.example", "192.168.003.2", "192.168.1.2/24", "::ffff:100.64.0.1", "fd00::1", "100.64.0.1:45873", " 100.64.0.1"} {
		if _, ok := parseVPNIPv4(bad); ok {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestVPNSelectWindowsReportedAdapterAndExactAddress(t *testing.T) {
	ip := func(s string) netip.Addr { return netip.MustParseAddr(s) }
	rows := []vpnAdapter{
		{"nice-name-only", "Tailscale", "Realtek PCIe GbE Family Controller", 2, true, false, []netip.Addr{ip("100.66.0.9")}},
		{"actual-id", "customer-prod", "WireGuard Tunnel #2", 3, true, false, []netip.Addr{ip("100.90.0.2"), ip("192.168.44.14"), ip("8.8.4.4")}},
		{"down", "Tailscale", "Tailscale Tunnel", 4, false, false, []netip.Addr{ip("100.64.0.3")}},
		{"wrong", "ZeroTier", "ZeroTier Virtual Port", 5, true, true, []netip.Addr{ip("10.5.8.3")}},
		{"duplicate", "Other", "Ethernet adapter", 6, true, false, []netip.Addr{ip("192.168.44.14")}},
		{"tap", "TAP network", "TAP-Windows Adapter V9", 7, true, false, []netip.Addr{ip("10.58.42.5")}},
		{"fake", "WireGuard", "Vendor really not a WireGuard Tunnel", 8, true, false, []netip.Addr{ip("100.64.0.9")}},
	}
	list := vpnCandidates(rows)
	if len(list) != 2 {
		t.Fatalf("unexpected endpoints: %#v", list)
	}
	if e, ok := findVPNEndpoint(list, "ACTUAL-ID", "100.90.0.2"); !ok || e.index != 3 {
		t.Fatal("failed to match saved adapter and its /32-capable IPv4")
	}
	if _, ok := findVPNEndpoint(list, "actual-id", "192.168.44.14"); ok {
		t.Fatal("duplicate address across adapters used")
	}
	if _, ok := findVPNEndpoint(list, "TAP", "100.90.0.2"); ok {
		t.Fatal("match switched adapter")
	}
	if _, ok := findVPNEndpoint(list, "actual-id", "100.90.0.3"); ok {
		t.Fatal("match switched IP")
	}
}

func TestVPNURI(t *testing.T) {
	keys, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(keys.vpnURI(netip.MustParseAddr("100.91.6.2")))
	if err != nil || u.Scheme != "clipbridge" || u.Path != "/vpn" || u.Host != "100.91.6.2:45873" ||
		len(u.Query()) != 2 || len(u.Query().Get("fp")) != 64 || len(u.Query().Get("key")) != 43 {
		t.Fatalf("invalid canonical /vpn pairing shape, error=%v", err)
	}
	if keys.vpnURI(netip.MustParseAddr("1.2.3.4")) != "" || strings.Contains(keys.uri("192.168.0.2"), "/vpn") {
		t.Fatal("changed LAN wire or emitted an invalid /vpn URI")
	}
}

type vpnFakeFabric struct {
	bound   net.Addr
	sockets chan net.Conn
	done    chan struct{}
	hold    sync.Once
}

func (l *vpnFakeFabric) Addr() net.Addr { return l.bound }
func (l *vpnFakeFabric) Close() error   { l.hold.Do(func() { close(l.done) }); return nil }
func (l *vpnFakeFabric) Accept() (net.Conn, error) {
	select {
	case x := <-l.sockets:
		return x, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}
func (l *vpnFakeFabric) SetDeadline(time.Time) error { return nil }

type vpnFakeSocket struct {
	net.Conn
	local, remote net.Addr
	reads         atomic.Int64
}

func (s *vpnFakeSocket) LocalAddr() net.Addr        { return s.local }
func (s *vpnFakeSocket) RemoteAddr() net.Addr       { return s.remote }
func (s *vpnFakeSocket) Read(b []byte) (int, error) { s.reads.Add(1); return s.Conn.Read(b) }

func testVPNFabric(portNumber int) (*vpnFakeFabric, vpnScope) {
	v := vpnScope{netip.MustParseAddr("100.70.1.8"), netip.MustParseAddr("100.123.2.91")}
	return &vpnFakeFabric{bound: &net.TCPAddr{IP: net.IP(v.local.AsSlice()), Port: portNumber}, sockets: make(chan net.Conn, 2), done: make(chan struct{})}, v
}
func testVPNSocket(f *vpnFakeFabric, peerAddress string) (*vpnFakeSocket, net.Conn) {
	raw, wire := net.Pipe()
	_ = wire.SetDeadline(time.Now().Add(time.Second))
	c := &vpnFakeSocket{Conn: raw, local: f.bound, remote: &net.TCPAddr{IP: net.ParseIP(peerAddress), Port: 42517}}
	f.sockets <- c
	return c, wire
}

func TestVPNChecksExactSourceBeforeRealClipboardTLS(t *testing.T) {
	f, v := testVPNFabric(port)
	var routeChecks atomic.Int64
	l, err := newVPNListener(f, v, func() bool { routeChecks.Add(1); return true })
	if err != nil {
		t.Fatal(err)
	}
	id, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan event, 8)
	s, err := listen(l, nil, id, func(e event) bool { events <- e; return true })
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	wrong, client := testVPNSocket(f, "100.123.2.92")
	defer client.Close()
	var b [1]byte
	if _, err = client.Read(b[:]); err == nil || wrong.reads.Load() != 0 || routeChecks.Load() != 0 {
		t.Fatal("unexpected phone got a protocol read/route probe")
	}
	_, client2 := testVPNSocket(f, v.phone.String())
	p := tls.Client(client2, &tls.Config{InsecureSkipVerify: true}) // ephemeral in-memory fixture
	defer p.Close()
	if _, err = p.Write(encodeFrame(frame{T: "hello", Key: id.token(), FileV: 2, FileLarge: 1})); err != nil {
		t.Fatal(err)
	}
	result, err := readFrame(bufio.NewReader(p), 2048)
	if err != nil || result.T != "ok" || result.FileV != 2 || result.FileLarge != 0 {
		t.Fatalf("invalid authenticated VPN reply: %v %v", result.T, err)
	}
	if routeChecks.Load() != 1 {
		t.Fatal("route check was not scoped to exact peer")
	}
}

func TestVPNWrongBindAndLostRouteRejectBeforeTLS(t *testing.T) {
	f, v := testVPNFabric(audioPort)
	f.bound = &net.TCPAddr{IP: net.IPv4zero, Port: audioPort}
	if _, err := newVPNListener(f, v, func() bool { return true }); err == nil {
		t.Fatal("allowed wildcard audio listener")
	}
	f, v = testVPNFabric(audioPort)
	l, err := newVPNListener(f, v, func() bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	socket, client := testVPNSocket(f, v.phone.String())
	defer client.Close()
	if _, err = l.Accept(); err == nil || socket.reads.Load() != 0 {
		t.Fatal("stale VPN route reached TLS")
	}
	select {
	case <-f.done:
	default:
		t.Fatal("stale route left listener accepting")
	}
}

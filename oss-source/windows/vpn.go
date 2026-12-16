package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"
	"time"
)

var overlayCGNAT = netip.MustParsePrefix("100.64.0.0/10")

// Parse only a canonical IPv4 literal, never DNS, IPv6, a scope or a subnet.
func parseVPNIPv4(s string) (netip.Addr, bool) {
	ip, err := netip.ParseAddr(s)
	return ip, err == nil && isVPNIPv4(ip) && ip.String() == s
}
func isVPNIPv4(ip netip.Addr) bool {
	return ip.Is4() && (ip.IsPrivate() || overlayCGNAT.Contains(ip))
}

type vpnAdapter struct {
	id, name, driver string
	index            uint32
	up, loopback     bool
	ips              []netip.Addr
}

type vpnEndpoint struct {
	id, name, driver string
	index            uint32
	ip               netip.Addr
}

// Recognize Windows-reported driver descriptions, not an arbitrary interface
// label or its address. Generic virtual adapters and physical adapters are
// not VPNs; system tunnels such as Teredo do not qualify.
func supportedVPNDriver(description string) bool {
	d := strings.ToLower(strings.TrimSpace(description))
	for _, family := range []string{
		"tailscale tunnel", "wireguard tunnel", "wireguard adapter",
		"zerotier virtual port", "zerotier one virtual port",
		"wintun userspace tunnel", "wintun adapter",
		"tap-windows adapter v9", "openvpn data channel offload",
	} {
		if d == family {
			return true
		}
		if serial, ok := strings.CutPrefix(d, family+" #"); ok && len(serial) > 0 {
			digits := true
			for _, c := range serial {
				digits = digits && c >= '0' && c <= '9'
			}
			if digits {
				return true
			}
		}
	}
	return false
}

func vpnCandidates(adapters []vpnAdapter) []vpnEndpoint {
	seen := make(map[netip.Addr]uint32)
	duplicate := make(map[netip.Addr]bool)
	for _, a := range adapters {
		if !a.up || a.loopback || a.index == 0 {
			continue
		}
		for _, ip := range a.ips {
			if isVPNIPv4(ip) {
				old, exists := seen[ip]
				if exists && old != a.index {
					duplicate[ip] = true
				}
				seen[ip] = a.index
			}
		}
	}
	var out []vpnEndpoint
	for _, a := range adapters {
		if !a.up || a.loopback || a.id == "" || a.index == 0 || !supportedVPNDriver(a.driver) {
			continue
		}
		for _, ip := range a.ips {
			if isVPNIPv4(ip) && !duplicate[ip] {
				out = append(out, vpnEndpoint{a.id, a.name, a.driver, a.index, ip})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.name != y.name {
			return x.name < y.name
		}
		return x.ip.Less(y.ip)
	})
	return out
}

func findVPNEndpoint(in []vpnEndpoint, id, address string) (vpnEndpoint, bool) {
	ip, ok := parseVPNIPv4(address)
	if id == "" || !ok {
		return vpnEndpoint{}, false
	}
	for _, e := range in {
		if strings.EqualFold(e.id, id) && e.ip == ip {
			return e, true
		}
	}
	return vpnEndpoint{}, false
}

type vpnScope struct {
	local, phone netip.Addr
}

func (v vpnScope) valid() bool {
	return isVPNIPv4(v.local) && isVPNIPv4(v.phone) && v.local != v.phone
}
func (v vpnScope) accepts(local, remote net.Addr) bool {
	addr := func(a net.Addr) netip.Addr {
		if tcp, ok := a.(*net.TCPAddr); ok && tcp != nil && tcp.Zone == "" && tcp.Port > 0 {
			if ip, ok := netip.AddrFromSlice(tcp.IP); ok {
				return ip.Unmap()
			}
		}
		return netip.Addr{}
	}
	return v.valid() && addr(local) == v.local && addr(remote) == v.phone
}

type vpnListener struct {
	net.Listener
	scope vpnScope
	ready func() bool
}

func newVPNListener(ln net.Listener, scope vpnScope, ready func() bool) (*vpnListener, error) {
	bound, ok := ln.Addr().(*net.TCPAddr)
	if !scope.valid() || !ok || bound == nil || !bound.IP.Equal(net.IP(scope.local.AsSlice())) || ready == nil {
		ln.Close()
		return nil, errors.New("组网监听地址无效")
	}
	return &vpnListener{ln, scope, ready}, nil
}

func (l *vpnListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		// Never instantiate TLS, allocate a handshake slot or log the
		// connection for unknown sources. The exact phone still needs
		// the pinned TLS identity and pairing key on both channels.
		if !l.scope.accepts(c.LocalAddr(), c.RemoteAddr()) {
			c.Close()
			continue
		}
		if !l.ready() {
			c.Close()
			l.Close()
			return nil, errors.New("组网网卡已不可用，或手机路由已改变")
		}
		return c, nil
	}
}

func (l *vpnListener) SetDeadline(t time.Time) error {
	if inner, ok := l.Listener.(interface{ SetDeadline(time.Time) error }); ok {
		return inner.SetDeadline(t)
	}
	return errors.New("组网监听无超时支持")
}

func (id *identity) vpnURI(ip netip.Addr) string {
	if !isVPNIPv4(ip) {
		return ""
	}
	fp := sha256.Sum256(id.Cert)
	return fmt.Sprintf("clipbridge://%s:%d/vpn?fp=%x&key=%s", ip, port, fp, id.token())
}

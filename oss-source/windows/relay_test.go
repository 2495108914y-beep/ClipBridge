package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"io"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"
)

func testRelayConfig() relayConfig {
	return relayConfig{"relay.qa.example", 443, "0123456789abcdef0123456789abcdef",
		base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x42}, 32)),
		base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x56}, 32))}
}
func TestRelayFormatsAndRoleSeparation(t *testing.T) {
	cfg := testRelayConfig()
	setup := "clipbridge://" + cfg.Host + "/setup?room=" + cfg.Room + "&host=" + cfg.HostToken + "&client=" + cfg.ClientToken
	parsed, err := parseRelaySetup(setup)
	if err != nil || parsed != cfg {
		t.Fatal("setup failed", err)
	}
	for _, bad := range []string{
		strings.Replace(setup, cfg.Host, cfg.Host+":8443", 1),
		strings.Replace(setup, cfg.Host, "127.0.0.1", 1),
		strings.Replace(setup, cfg.Host, "host.123", 1),
		strings.Replace(setup, cfg.Host, "relay.internal", 1),
		setup + "&room=" + cfg.Room,
		setup + "&target=http://localhost/",
		strings.Replace(setup, cfg.ClientToken, cfg.HostToken, 1),
	} {
		if _, err = parseRelaySetup(bad); err == nil {
			t.Fatal("invalid setup accepted")
		}
	}
	id, _ := generate()
	if !cfg.distinctFrom(id) {
		t.Fatal("unexpected separation failure")
	}
	same := cfg
	same.HostToken = id.token()
	if same.distinctFrom(id) {
		t.Fatal("forwarded end-to-end key to relay as a host token")
	}
	qr := cfg.pair(id)
	if strings.Contains(qr, cfg.HostToken) {
		t.Fatal("host role token in Android pairing string")
	}
	u, err := url.Parse(qr)
	if err != nil || u.Host != cfg.addr() || u.Path != "/relay" || u.Query().Get("client") != cfg.ClientToken || u.Query().Get("key") != id.token() || len(u.Query().Get("fp")) != 64 {
		t.Fatal("relay pairing wire mismatch")
	}
	for _, purpose := range []byte{relayClip, relaySound} {
		got, err := cfg.hello(purpose)
		if err != nil || string(got[:8]) != "CBRELAY1" || got[8] != 1 || got[9] != purpose || !bytes.Equal(got[26:], bytes.Repeat([]byte{0x42}, 32)) {
			t.Fatal("wrong registered relay role or wire length")
		}
	}
}
func TestRelayBridgesOnlyFixedLoopbackTargets(t *testing.T) {
	cfg := testRelayConfig()
	for _, purpose := range []byte{relayClip, relaySound} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		outer, remote := net.Pipe()
		local, service := net.Pipe()
		defer cancel()
		defer service.Close()
		defer remote.Close()
		states := make(chan relayStatus, 8)
		done := make(chan error, 1)
		go func() {
			done <- bridgeRelayOnce(ctx, cfg, purpose,
				func(_ context.Context, addr string) (net.Conn, error) {
					if addr != cfg.addr() {
						t.Error("unexpected outer endpoint")
					}
					return outer, nil
				},
				func(_ context.Context, addr string) (net.Conn, error) {
					if addr != fixedRelayTarget(purpose) {
						t.Error("unexpected loopback target")
					}
					return local, nil
				}, func(state relayStatus) { states <- state })
		}()
		var hello [58]byte
		if _, err := io.ReadFull(remote, hello[:]); err != nil || hello[9] != purpose {
			t.Fatal("no relay registration", err)
		}
		remote.Write([]byte{0, 1})
		if <-states != relayStandby || <-states != relayConnected {
			t.Fatal("relay registration states")
		}
		go remote.Write([]byte("opaque TLS bytes"))
		var buf [16]byte
		if _, err := io.ReadFull(service, buf[:]); err != nil || string(buf[:]) != "opaque TLS bytes" {
			t.Fatal("unexpected service bytes", err)
		}
		go service.Write([]byte("opaque reply"))
		if _, err := io.ReadFull(remote, buf[:len("opaque reply")]); err != nil || string(buf[:len("opaque reply")]) != "opaque reply" {
			t.Fatal("unexpected client bytes", err)
		}
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("cancel didn't close both sides")
		}
	}
	if c, err := relayDialFixed(context.Background(), "192.0.2.1:443"); err == nil {
		c.Close()
		t.Fatal("arbitrary relay connect allowed")
	}
}
func TestRelayOuterTLSDoesNotTrustSelfSignedUnknownServer(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ident, _ := generate()
	cfg, _ := ident.config()
	s := tls.NewListener(listener, cfg)
	ready := make(chan struct{})
	go func() {
		defer close(ready)
		c, err := s.Accept()
		if err == nil {
			defer c.Close()
			c.SetDeadline(time.Now().Add(time.Second))
			var x [1]byte
			c.Read(x[:])
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c, err := relayDialTLS(testRelayConfig())(ctx, listener.Addr().String())
	if err == nil {
		c.Close()
		t.Fatal("outer TLS trusted unrelated self-signed peer")
	}
	<-ready
}

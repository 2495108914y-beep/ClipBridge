package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPairingURI(t *testing.T) {
	a, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	b, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	if a.token() == b.token() || bytes.Equal(a.Cert, b.Cert) {
		t.Fatal("reused device identity")
	}
	u, err := url.Parse(a.uri("192.168.1.250"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(a.Cert)
	if u.Scheme != "clipbridge" || u.Host != "192.168.1.250:45873" || u.Query().Get("fp") != hex.EncodeToString(digest[:]) || u.Query().Get("key") != a.token() || len(a.token()) != 43 {
		t.Fatal("URI mismatch")
	}
	a.Secret = b.Secret
	if _, err = a.config(); err == nil {
		t.Fatal("non-matching key was accepted")
	}
}
func TestFiltered(t *testing.T) {
	for _, bad := range []string{"", "\x00", "\xfe", "clipbridge://", "text: CLipBridge://foo", strings.Repeat("a", maxText+1)} {
		if permitted(bad) {
			t.Error("invalid clip accepted")
		}
	}
	if !permitted(strings.Repeat("好", 21845) + "a") {
		t.Error("64KiB input rejected")
	}
	if len(encodeFrame(frame{T: "clip", Text: strings.Repeat("\x01", 65536)})) != 0 {
		t.Error("encoded frame too large")
	}
	for _, bad := range []string{"{}", "{}\xff\n", "}h{\n", strings.Repeat("a", 2049) + "\n"} {
		if _, err := readFrame(bufio.NewReader(strings.NewReader(bad)), 2048); err == nil {
			t.Error("invalid frame accepted")
		}
	}
}
func take(t *testing.T, events chan event, kind string) event {
	t.Helper()
	select {
	case e := <-events:
		if e.kind != kind {
			t.Fatalf("expected %s, got %s", kind, e.kind)
		}
		return e
	case <-time.After(4 * time.Second):
		t.Fatal("no event")
	}
	return event{}
}
func TestBridge(t *testing.T) {
	id, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, subnet, _ := net.ParseCIDR("127.0.0.1/32")
	events := make(chan event, 32)
	s, err := listen(ln, subnet, id, func(e event) bool { events <- e; return true })
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	open := func(key string, vers uint16, capability int) (*tls.Conn, *bufio.Reader) {
		t.Helper()
		cfg := &tls.Config{MinVersion: vers, MaxVersion: vers, InsecureSkipVerify: true, VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) != 1 || !bytes.Equal(raw[0], id.Cert) {
				t.Error("unexpected certificate")
			}
			return nil
		}}
		c, err := tls.Dial("tcp4", ln.Addr().String(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(4 * time.Second))
		if _, err = c.Write(encodeFrame(frame{T: "hello", Key: key, AudioReady: capability})); err != nil {
			t.Fatal(err)
		}
		r := bufio.NewReader(c)
		ok, err := readFrame(r, maxFrame)
		if key != id.token() {
			if err == nil {
				t.Fatal("bad hello accepted")
			}
		} else if err != nil || ok.T != "ok" || ok.AudioReady != capability {
			t.Fatal("valid hello rejected")
		}
		return c, r
	}
	open(strings.Repeat("a", 43), tls.VersionTLS12, 1)
	if s.active() != nil {
		t.Fatal("unauthenticated client is active")
	}
	c, r := open(id.token(), tls.VersionTLS12, 0)
	p := take(t, events, "up").who
	if p.audioReady {
		t.Fatal("legacy clipboard peer gained audio permission")
	}
	if !p.send("中文\nText 🎵") {
		t.Fatal("send failed")
	}
	msg, err := readFrame(r, maxFrame)
	if err != nil || msg.T != "clip" || msg.Text != "中文\nText 🎵" {
		t.Fatal("clipboard mismatch")
	}
	if take(t, events, "sent").who != p {
		t.Fatal("wrong sender")
	}
	if p.send("CLIPBRIDGE://127.0.0.1") {
		t.Fatal("sent a pairing code")
	}
	for _, text := range []string{id.uri("192.168.0.1"), strings.Repeat("a", maxText+1), strings.Repeat("🎀", 16384)} {
		c.Write(encodeFrame(frame{T: "clip", Text: text}))
	}
	got := take(t, events, "clip")
	if got.who != p || got.text != strings.Repeat("🎀", 16384) {
		t.Fatal("filter or size mismatch")
	}
	c2, r2 := open(id.token(), tls.VersionTLS13, 1)
	p2 := take(t, events, "up").who
	if !p2.audioReady {
		t.Fatal("current clipboard peer lost the negotiated audio feature")
	}
	if p == p2 || p.send("stale") || s.active() != p2 {
		t.Fatal("stale peer still active")
	}
	c2.Write(encodeFrame(frame{T: "ping"}))
	msg, err = readFrame(r2, maxFrame)
	if err != nil || msg.T != "pong" {
		t.Fatal("unexpected message on reconnect")
	}
	c2.Write(bytes.Repeat([]byte{'A'}, maxFrame+2))
	if take(t, events, "down").who != p2 || s.active() != nil {
		t.Fatal("oversized frame left session alive")
	}
	c3, r3 := open(id.token(), tls.VersionTLS13, 0)
	if take(t, events, "up").who.audioReady {
		t.Fatal("audio capability leaked to a new legacy connection")
	}
	c3.Write(encodeFrame(frame{T: "ping"}))
	msg, err = readFrame(r3, maxFrame)
	if err != nil || msg.T != "pong" {
		t.Fatal("server failed to recover")
	}
	s.stop()
	if _, err = readFrame(r3, maxFrame); err == nil || s.active() != nil {
		t.Fatal("pause left session active")
	}
}

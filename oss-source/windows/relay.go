package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type relayConfig struct {
	Host                         string
	Port                         int
	Room, HostToken, ClientToken string
}

const (
	relayClip  byte = 1
	relaySound byte = 2
)

var errRelayInput = errors.New("中继私有配置格式无效")
var errRelayDenied = errors.New("中继拒绝主机注册")

func relayDNS(h string) bool {
	if len(h) > 253 || !strings.Contains(h, ".") || net.ParseIP(h) != nil {
		return false
	}
	labels := strings.Split(h, ".")
	tld := labels[len(labels)-1]
	numerical := true
	for _, r := range tld {
		if r < '0' || r > '9' {
			numerical = false
		}
	}
	if numerical || tld == "local" || tld == "localhost" || tld == "internal" {
		return false
	}
	for _, p := range labels {
		if len(p) < 1 || len(p) > 63 || p[0] == '-' || p[len(p)-1] == '-' {
			return false
		}
		for _, c := range p {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
func validRelayToken(s string) bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(s)
	defer clear(raw)
	return len(s) == 43 && err == nil && len(raw) == 32
}
func (r relayConfig) valid() bool {
	room, err := hex.DecodeString(r.Room)
	return relayDNS(r.Host) && r.Port == 443 && len(room) == 16 && err == nil && strings.ToLower(r.Room) == r.Room &&
		validRelayToken(r.HostToken) && validRelayToken(r.ClientToken) && r.HostToken != r.ClientToken
}
func parseRelaySetup(s string) (relayConfig, error) {
	s = strings.TrimSpace(s)
	if len(s) > 1024 {
		return relayConfig{}, errRelayInput
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "clipbridge" || u.RawPath != "" || u.Path != "/setup" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return relayConfig{}, errRelayInput
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != 3 || len(q["room"]) != 1 || len(q["host"]) != 1 || len(q["client"]) != 1 {
		return relayConfig{}, errRelayInput
	}
	dialPort := 443
	if p := u.Port(); p != "" {
		dialPort, err = strconv.Atoi(p)
		if err != nil || strconv.Itoa(dialPort) != p {
			return relayConfig{}, errRelayInput
		}
	}
	host := strings.ToLower(u.Hostname())
	if u.Port() == "" && !strings.EqualFold(u.Host, host) {
		return relayConfig{}, errRelayInput
	}
	r := relayConfig{host, dialPort, q.Get("room"), q.Get("host"), q.Get("client")}
	if !r.valid() {
		return relayConfig{}, errRelayInput
	}
	return r, nil
}
func (r relayConfig) distinctFrom(id *identity) bool {
	return id != nil && r.HostToken != id.token() && r.ClientToken != id.token()
}
func (r relayConfig) addr() string { return net.JoinHostPort(r.Host, strconv.Itoa(r.Port)) }
func (r relayConfig) pair(id *identity) string {
	fp := sha256.Sum256(id.Cert)
	// Only the Android client's role token travels in a pairing code.
	q := url.Values{"room": {r.Room}, "client": {r.ClientToken}, "fp": {hex.EncodeToString(fp[:])}, "key": {id.token()}}
	return (&url.URL{Scheme: "clipbridge", Host: r.addr(), Path: "/relay", RawQuery: q.Encode()}).String()
}
func (r relayConfig) hello(purpose byte) ([58]byte, error) {
	var h [58]byte
	if !r.valid() || purpose != relayClip && purpose != relaySound {
		return h, errRelayInput
	}
	private, err := base64.RawURLEncoding.Strict().DecodeString(r.HostToken)
	if err != nil {
		return h, errRelayInput
	}
	defer clear(private)
	room, err := hex.DecodeString(r.Room)
	if err != nil {
		return h, errRelayInput
	}
	copy(h[:], []byte("CBRELAY1"))
	h[8], h[9] = 1, purpose
	copy(h[10:26], room)
	copy(h[26:], private)
	return h, nil
}
func fixedRelayTarget(purpose byte) string {
	switch purpose {
	case relayClip:
		return "127.0.0.1:45873"
	case relaySound:
		return "127.0.0.1:45874"
	default:
		return ""
	}
}

type relayDial func(context.Context, string) (net.Conn, error)

func relayDialTLS(r relayConfig) relayDial {
	return func(ctx context.Context, addr string) (net.Conn, error) {
		d := tls.Dialer{NetDialer: &net.Dialer{Timeout: 7 * time.Second}, Config: &tls.Config{ServerName: r.Host, MinVersion: tls.VersionTLS12}}
		return d.DialContext(ctx, "tcp", addr)
	}
}
func relayDialFixed(ctx context.Context, addr string) (net.Conn, error) {
	if addr != fixedRelayTarget(relayClip) && addr != fixedRelayTarget(relaySound) {
		return nil, errRelayInput
	}
	return (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "tcp4", addr)
}

type relayStatus uint8

const (
	relayConnecting relayStatus = iota
	relayStandby
	relayConnected
	relayOffline
	relayDenied
)

func bridgeRelayOnce(ctx context.Context, cfg relayConfig, purpose byte, outer, local relayDial, notify func(relayStatus)) error {
	header, err := cfg.hello(purpose)
	if err != nil {
		return err
	}
	defer clear(header[:])
	conn, err := outer(ctx, cfg.addr())
	if err != nil {
		return err
	}
	defer conn.Close()
	cancel := context.AfterFunc(ctx, func() { conn.Close() })
	defer cancel()
	if err = conn.SetDeadline(time.Now().Add(7 * time.Second)); err != nil {
		return err
	}
	n, err := conn.Write(header[:])
	if err != nil {
		return err
	}
	if n != len(header) {
		return io.ErrShortWrite
	}
	var status [1]byte
	if _, err = io.ReadFull(conn, status[:]); err != nil {
		return err
	}
	if status[0] != 0 {
		if status[0] == 0x10 {
			notify(relayDenied)
			return errRelayDenied
		}
		return fmt.Errorf("relay registration status %02x", status[0])
	}
	notify(relayStandby)
	if err = conn.SetReadDeadline(time.Now().Add(52 * time.Second)); err != nil {
		return err
	}
	if _, err = io.ReadFull(conn, status[:]); err != nil {
		return err
	}
	if status[0] == 0x13 {
		return nil
	} // Old standby expired; register a new standby.
	if status[0] != 1 {
		return fmt.Errorf("relay link status %02x", status[0])
	}
	if err = conn.SetDeadline(time.Time{}); err != nil {
		return err
	}
	target := fixedRelayTarget(purpose)
	if target == "" {
		return errRelayInput
	}
	last, err := local(ctx, target)
	if err != nil {
		return err
	}
	defer last.Close()
	cancelLocal := context.AfterFunc(ctx, func() { last.Close() })
	defer cancelLocal()
	notify(relayConnected)
	// Outer transport carries only opaque bytes. The fixed local services
	// independently parse, pin and authenticate the inner TLS stream.
	done := make(chan error, 2)
	go func() { _, e := io.Copy(last, conn); done <- e }()
	go func() { _, e := io.Copy(conn, last); done <- e }()
	e := <-done
	conn.Close()
	last.Close()
	<-done
	// Any end signals both peers. Do not auto-repeat the former data.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return e
}
func runRelay(ctx context.Context, cfg relayConfig, purpose byte, notify func(relayStatus)) {
	outer := relayDialTLS(cfg)
	delay := 350 * time.Millisecond
	for ctx.Err() == nil {
		notify(relayConnecting)
		if err := bridgeRelayOnce(ctx, cfg, purpose, outer, relayDialFixed, notify); err != nil && ctx.Err() == nil {
			if errors.Is(err, errRelayDenied) {
				return
			}
			notify(relayOffline)
			t := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			delay = min(8*time.Second, 2*delay)
		} else {
			delay = 350 * time.Millisecond
		}
	}
}

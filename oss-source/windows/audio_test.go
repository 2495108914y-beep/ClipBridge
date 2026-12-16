package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func receiveAudioState(t *testing.T, ch chan string, want string) {
	t.Helper()
	select {
	case state := <-ch:
		if state != want {
			t.Fatalf("got audio state %s; want %s", state, want)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("waiting for audio state %s", want)
	}
}
func audioClient(t *testing.T, ln net.Listener, id *identity) *tls.Conn {
	t.Helper()
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // A private self-signed endpoint pinned against the test identity.
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) != 1 || subtle.ConstantTimeCompare(cs.PeerCertificates[0].Raw, id.Cert) != 1 {
				return errors.New("test pin mismatch")
			}
			return nil
		},
	}
	c, err := tls.DialWithDialer(&net.Dialer{Timeout: time.Second}, "tcp4", ln.Addr().String(), tlsCfg)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(3 * time.Second))
	t.Cleanup(func() { c.Close() })
	return c
}
func serveTestAudio(t *testing.T, expected net.IP, capture audioSource) (*audioSession, net.Listener, *identity, chan struct{}, chan string) {
	t.Helper()
	id, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := id.config()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	peerEnd := make(chan struct{})
	states := make(chan string, 16)
	s := beginAudio(ln, cfg, id.Token, expected, peerEnd, capture, func(state string) { states <- state })
	t.Cleanup(func() {
		s.stop()
		select {
		case <-s.done:
		case <-time.After(4 * time.Second):
			t.Error("audio didn't shut down")
		}
	})
	receiveAudioState(t, states, "waiting")
	return s, ln, id, peerEnd, states
}
func TestAudioConsentAuthAndPeerLifetime(t *testing.T) {
	payload := []byte{0x12, 0x34, 0xAB, 0xCD}
	var captures atomic.Int32
	s, ln, id, peerEnd, states := serveTestAudio(t, net.IPv4(127, 0, 0, 1), func(ctx context.Context, rate chan<- int, frames chan []byte) error {
		captures.Add(1)
		rate <- 48000
		b, err := pcm(payload, 1, false, false)
		if err != nil {
			return err
		}
		enqueue(frames, b)
		<-ctx.Done()
		return ctx.Err()
	})
	if captures.Load() != 0 {
		t.Fatal("audio capture started without an authenticated request")
	}
	bad := audioClient(t, ln, id)
	if _, err := bad.Write(append([]byte("CBA1"), make([]byte, 32)...)); err != nil {
		t.Fatal(err)
	}
	badHeader := make([]byte, 8)
	if n, err := io.ReadFull(bad, badHeader); err == nil || n > 0 {
		t.Fatal("wrong token received data")
	}
	bad.Close()
	receiveAudioState(t, states, "auth_error")
	if captures.Load() != 0 {
		t.Fatal("capture started for invalid token")
	}
	client := audioClient(t, ln, id)
	if _, err := client.Write(append(append([]byte("CBA1"), id.Token...), 1)); err != nil {
		t.Fatal(err)
	}
	var header [8]byte
	if _, err := io.ReadFull(client, header[:]); err != nil {
		t.Fatal(err)
	}
	if string(header[:4]) != "PCM1" || binary.BigEndian.Uint32(header[4:]) != 48000 {
		t.Fatal("incorrect rate header")
	}
	receiveAudioState(t, states, "connected")
	receiveAudioState(t, states, "playing")
	var n [4]byte
	if _, err := io.ReadFull(client, n[:]); err != nil || binary.BigEndian.Uint32(n[:]) != 4 {
		t.Fatal("invalid frame length", err)
	}
	var got [4]byte
	if _, err := io.ReadFull(client, got[:]); err != nil || !bytes.Equal(got[:], payload) {
		t.Fatalf("unexpected audio payload")
	}
	if captures.Load() != 1 {
		t.Fatal("capture not exactly once")
	}
	if _, err := net.DialTimeout("tcp4", ln.Addr().String(), 250*time.Millisecond); err == nil {
		t.Fatal("second audio client could connect")
	}
	close(peerEnd)
	receiveAudioState(t, states, "ended")
	select {
	case <-s.done:
	case <-time.After(2 * time.Second):
		t.Fatal("clipboard disconnect didn't stop capture")
	}
}
func TestAudioDropStaleAndStopPendingHandshake(t *testing.T) {
	q := make(chan []byte, 2)
	enqueue(q, []byte{1})
	enqueue(q, []byte{2})
	enqueue(q, []byte{3})
	if (<-q)[0] != 2 || (<-q)[0] != 3 {
		t.Fatal("latency queue did not drop stale audio")
	}
	var captures atomic.Int32
	s, ln, _, _, _ := serveTestAudio(t, net.IPv4(127, 0, 0, 1), func(ctx context.Context, _ chan<- int, _ chan []byte) error {
		captures.Add(1)
		return ctx.Err()
	})
	c, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	s.stop()
	select {
	case <-s.done:
	case <-time.After(time.Second):
		t.Fatal("pending audio handshake wasn't aborted")
	}
	if captures.Load() != 0 {
		t.Fatal("capture began before successful handshake")
	}
}
func TestAudioIgnoresWrongPeerIP(t *testing.T) {
	var captures atomic.Int32
	_, ln, _, _, _ := serveTestAudio(t, net.IPv4(127, 0, 0, 2), func(ctx context.Context, _ chan<- int, _ chan []byte) error {
		captures.Add(1)
		return ctx.Err()
	})
	c, err := net.Dial("tcp4", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(time.Second))
	var r [1]byte
	if n, err := c.Read(r[:]); n != 0 || err == nil {
		t.Fatal("wrong IP was allowed to connect")
	}
	c.Close()
	if captures.Load() != 0 {
		t.Fatal("wrong IP began capture")
	}
}

func TestAudioReadyRequiresPCMPlayedAndNegotiatedAck(t *testing.T) {
	id, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := id.config()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	states := make(chan string, 8)
	playback := make(chan []byte, 2)
	phoneReady := make(chan struct{})
	closed := make(chan struct{})
	s := beginAudio(ln, cfg, id.Token, net.IPv4(127, 0, 0, 1), closed, func(ctx context.Context, rate chan<- int, frames chan []byte) error {
		rate <- 48000
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case p := <-playback:
				enqueue(frames, p)
			}
		}
	}, func(v string) { states <- v }, phoneReady)
	defer s.stop()
	receiveAudioState(t, states, "waiting")
	c := audioClient(t, ln, id)
	if _, err = c.Write(append([]byte("CBA1"), id.Token...)); err != nil {
		t.Fatal(err)
	}
	var header [8]byte
	if _, err = io.ReadFull(c, header[:]); err != nil {
		t.Fatal(err)
	}
	receiveAudioState(t, states, "connected")
	receiveAudioState(t, states, "playing")
	noReady := func() {
		t.Helper()
		select {
		case <-phoneReady:
			t.Fatal("playback became ready prematurely")
		case <-time.After(35 * time.Millisecond):
		}
	}
	write := func(k byte) {
		t.Helper()
		if _, err := c.Write([]byte{k}); err != nil {
			t.Fatal(err)
		}
	}
	clipFrame := func(payload []byte) {
		t.Helper()
		wire, err := pcm(payload, 1, false, false)
		if err != nil {
			t.Fatal(err)
		}
		playback <- wire
		var got [8]byte
		if _, err = io.ReadFull(c, got[:]); err != nil || !bytes.Equal(got[:], wire) {
			t.Fatal("did not receive synthetic frame", err)
		}
	}
	write(2)
	noReady()
	clipFrame([]byte{0, 0, 0, 0})
	write(2)
	noReady()
	clipFrame([]byte{1, 2, 3, 4})
	write(1)
	noReady()
	write(2)
	select {
	case <-phoneReady:
	case <-time.After(time.Second):
		t.Fatal("actual playback acknowledgement was ignored")
	}
	write(2) // Duplicate ACK is harmless.
	close(closed)
	receiveAudioState(t, states, "ended")
}

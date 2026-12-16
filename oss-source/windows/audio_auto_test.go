package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

const autoID = "00112233445566778899aabbccddeeff"
const secondAutoID = "10112233445566778899aabbccddeeff"

func TestExplicitAudioRequestGate(t *testing.T) {
	var g audioRequestGate
	now := time.Now()
	if g.check("audio_cancel", autoID, now) != audioIgnore ||
		g.check("audio_start", "INVALID", now) != audioIgnore {
		t.Fatal("invalid or unsolicited message created a request")
	}
	if g.check("audio_start", autoID, now) != audioPost {
		t.Fatal("new tap did not post")
	}
	if age, fresh := g.ageForGrant(autoID, now.Add(2*time.Second)); !fresh || age != 2*time.Second {
		t.Fatal("request age is not anchored at authenticated receipt")
	}
	if _, fresh := g.ageForGrant(autoID, now.Add(audioReplyWindow)); fresh {
		t.Fatal("late UI dispatch could reopen an expired request")
	}
	if g.check("audio_start", autoID, now.Add(time.Minute)) != audioIgnore ||
		g.check("audio_cancel", autoID, now) != audioPost ||
		g.check("audio_cancel", autoID, now) != audioIgnore {
		t.Fatal("explicit request or matching one-shot cancel was replayed or blocked")
	}
	if _, fresh := g.ageForGrant(autoID, now.Add(time.Millisecond)); fresh {
		t.Fatal("request canceled before desktop dispatch was still live")
	}
	if g.check("audio_start", secondAutoID, now) != audioDeny ||
		g.check("audio_start", secondAutoID, now.Add(time.Minute)) != audioIgnore {
		t.Fatal("rate-limited request was accepted or revived")
	}
}

func TestAutomaticAudioProofVector(t *testing.T) {
	var key [32]byte
	for i := range key {
		key[i] = byte(i)
	}
	got, ok := automaticAudioProof(key[:], autoID)
	if !ok || hex.EncodeToString(got[:]) != "95a29a7941201be4ad15cf841d66cb790ca360ee9de9c4337fffac858c3b4f41" {
		t.Fatal("HMAC fixture differs from reference")
	}
	next, ok := automaticAudioProof(key[:], secondAutoID)
	if !ok || got == next || got == key {
		t.Fatal("did not bind proof to the new request ID")
	}
	if _, ok := automaticAudioProof(key[:31], autoID); ok {
		t.Fatal("malformed main pairing key was accepted")
	}
}

func TestControlAudioRequestNeedAuthenticatedNegotiation(t *testing.T) {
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
	s, err := listenFull(ln, subnet, id, func(e event) bool { events <- e; return true }, false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	send := func(w io.Writer, f frame) {
		t.Helper()
		if _, err := w.Write(encodeFrame(f)); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(r *bufio.Reader, kind string, capability int) {
		t.Helper()
		f, err := readFrame(r, 2048)
		if err != nil || f.T != kind || f.AudioAuto != capability {
			t.Fatalf("expected %s / capability %d, got %s / %d / %v", kind, capability, f.T, f.AudioAuto, err)
		}
	}
	empty := func() {
		t.Helper()
		select {
		case e := <-events:
			t.Fatalf("unexpected desktop event %s", e.kind)
		default:
		}
	}
	bad := audioClient(t, ln, id)
	send(bad, frame{T: "hello", Key: "not the pairing key", AudioAuto: 1})
	if _, err := readFrame(bufio.NewReader(bad), 2048); err == nil {
		t.Fatal("no valid key but capability negotiation succeeded")
	}
	old := audioClient(t, ln, id)
	oldReader := bufio.NewReader(old)
	send(old, frame{T: "hello", Key: id.token()})
	expect(oldReader, "ok", 0)
	p1 := take(t, events, "up").who
	send(old, frame{T: "audio_start", ID: autoID})
	expect(oldReader, "audio_denied", 0)
	empty()

	c := audioClient(t, ln, id)
	r := bufio.NewReader(c)
	send(c, frame{T: "hello", Key: id.token(), AudioAuto: 1})
	expect(r, "ok", 1)
	p2 := take(t, events, "up").who
	if p2 == p1 || p2 != s.active() {
		t.Fatal("generation did not change")
	}
	empty() // Negotiation does not start or arm audio by itself.
	send(c, frame{T: "audio_start", ID: autoID})
	request := take(t, events, "audio_start")
	if request.source != s || request.who != p2 || request.text != autoID {
		t.Fatal("request detached from the current authenticated generation")
	}
	if !p2.enqueue(frame{T: "audio_prepared", ID: autoID, AudioProof: 1}) {
		t.Fatal("could not acknowledge prepared fixture")
	}
	f, err := readFrame(r, 2048)
	if err != nil || f.T != "audio_prepared" || f.ID != autoID || f.AudioProof != 1 {
		t.Fatal("wrong prepared payload")
	}
	send(c, frame{T: "audio_start", ID: autoID})
	send(c, frame{T: "audio_cancel", ID: secondAutoID})
	send(c, frame{T: "ping"})
	expect(r, "pong", 0)
	empty()
	send(c, frame{T: "audio_cancel", ID: autoID})
	if take(t, events, "audio_cancel").text != autoID {
		t.Fatal("cancel not bound to request")
	}

	s.setAudioAutoEnabled(false)
	off := audioClient(t, ln, id)
	send(off, frame{T: "hello", Key: id.token(), AudioAuto: 1})
	expect(bufio.NewReader(off), "ok", 0)
	_ = take(t, events, "up")
	empty()
}

func TestAutomaticAudioSocketProofAndWait(t *testing.T) {
	id, err := generate()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := id.config()
	if err != nil {
		t.Fatal(err)
	}
	p, _ := automaticAudioProof(id.Token, autoID)
	var captures atomic.Int32
	clips := func(ctx context.Context, rate chan<- int, frames chan []byte) error {
		captures.Add(1)
		rate <- 48000
		b, _ := pcm([]byte{1, 2, 3, 4}, 1, false, false)
		enqueue(frames, b)
		<-ctx.Done()
		return ctx.Err()
	}
	t.Run("expires-without-tap-socket", func(t *testing.T) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		states := make(chan string, 8)
		s := beginAudioTimed(ln, cert, p[:], net.IPv4(127, 0, 0, 1), make(chan struct{}), clips,
			func(state string) { states <- state }, nil, 60*time.Millisecond)
		t.Cleanup(s.stop)
		receiveAudioState(t, states, "waiting")
		receiveAudioState(t, states, "expired")
		if captures.Load() != 0 {
			t.Fatal("listener reached the capture path without authentication")
		}
	})
	t.Run("proof-required-on-current-generation", func(t *testing.T) {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		states := make(chan string, 12)
		peerEnd := make(chan struct{})
		s := beginAudioTimed(ln, cert, p[:], net.IPv4(127, 0, 0, 1), peerEnd, clips,
			func(state string) { states <- state }, nil, 4*time.Second)
		t.Cleanup(s.stop)
		receiveAudioState(t, states, "waiting")
		c := audioClient(t, ln, id)
		if _, err := c.Write(append([]byte("CBA1"), id.Token...)); err != nil {
			t.Fatal(err)
		}
		receiveAudioState(t, states, "auth_error")
		if captures.Load() != 0 {
			t.Fatal("main pairing key silently substituted for the one-shot credential")
		}
		c = audioClient(t, ln, id)
		if _, err := c.Write(append([]byte("CBA1"), p[:]...)); err != nil {
			t.Fatal(err)
		}
		var header [8]byte
		if _, err := io.ReadFull(c, header[:]); err != nil || string(header[:4]) != "PCM1" {
			t.Fatalf("single-request proof did not start existing PCM stream: %v", err)
		}
		receiveAudioState(t, states, "connected")
		receiveAudioState(t, states, "playing")
		if captures.Load() != 1 || s.waiting() {
			t.Fatal("session must authorize exactly one time")
		}
		close(peerEnd)
		receiveAudioState(t, states, "ended")
		select {
		case <-s.done:
		case <-time.After(time.Second):
			t.Fatal("detached main generation did not stop audio")
		}
	})
}

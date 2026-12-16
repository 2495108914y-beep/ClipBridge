package main

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

const audioPort = 45874
const sampleLimit = 4800
const audioWait = 2 * time.Minute

// AudioTrack accepts little-endian signed PCM16. Stereo only.
func pcm(src []byte, frames int, floating, silent bool) ([]byte, error) {
	if frames <= 0 || frames > sampleLimit {
		return nil, errors.New("异常的系统音频块大小")
	}
	n := frames * 4
	b := make([]byte, 4+n)
	binary.BigEndian.PutUint32(b, uint32(n))
	if silent {
		return b, nil
	}
	if !floating && len(src) == n {
		copy(b[4:], src)
		return b, nil
	}
	if !floating || len(src) != n*2 {
		return nil, io.ErrUnexpectedEOF
	}
	for k := 0; k < n; k += 2 {
		v := math.Float32frombits(binary.LittleEndian.Uint32(src[2*k:]))
		switch {
		case v != v:
			v = 0
		case v >= 1:
			v = 32767.0 / 32768
		case v < -1:
			v = -1
		}
		binary.LittleEndian.PutUint16(b[4+k:], uint16(int16(v*32768)))
	}
	return b, nil
}
func enqueue(q chan []byte, p []byte) {
	select {
	case q <- p:
		return
	default:
	}
	select {
	case <-q:
	default:
	}
	select {
	case q <- p:
	default:
	}
}

// audioSource is always supplied by the platform (WASAPI output-only on Windows).
type audioSource func(context.Context, chan<- int, chan []byte) error
type audioSession struct {
	cancel     context.CancelFunc
	ln         net.Listener
	done       chan struct{}
	guard      sync.Mutex
	conn       net.Conn
	stopping   bool
	authorized bool
	// These three fields belong to the Windows UI thread. The socket/capture
	// worker never owns or reads the main-control request.
	owner      *peer
	grant      *audioGrant
	relayReady bool
}

type audioGrant struct {
	request   event
	automatic bool
	replied   bool
}

func (s *audioSession) stop() {
	s.guard.Lock()
	defer s.guard.Unlock()
	if s.stopping {
		return
	}
	s.stopping = true
	s.cancel()
	s.ln.Close()
	if s.conn != nil {
		s.conn.Close()
	}
}
func (s *audioSession) track(c net.Conn) bool {
	s.guard.Lock()
	defer s.guard.Unlock()
	if s.stopping {
		c.Close()
		return false
	}
	s.conn = c
	return true
}
func (s *audioSession) discard(c net.Conn) {
	s.guard.Lock()
	if s.conn == c {
		s.conn = nil
	}
	c.Close()
	s.guard.Unlock()
}
func (s *audioSession) waiting() bool {
	s.guard.Lock()
	defer s.guard.Unlock()
	return !s.stopping && !s.authorized
}
func (s *audioSession) authorize() bool {
	s.guard.Lock()
	defer s.guard.Unlock()
	if s.stopping || s.authorized {
		return false
	}
	s.authorized = true
	return true
}
func beginAudio(ln net.Listener, cfg *tls.Config, token []byte, peerIP net.IP, peerEnd <-chan struct{}, capture audioSource, update func(string), phoneChannels ...chan struct{}) *audioSession {
	var ready chan struct{}
	if len(phoneChannels) > 0 {
		ready = phoneChannels[0]
	}
	return beginAudioTimed(ln, cfg, token, peerIP, peerEnd, capture, update, ready, audioWait)
}
func beginAudioTimed(ln net.Listener, cfg *tls.Config, token []byte, peerIP net.IP, peerEnd <-chan struct{}, capture audioSource, update func(string), ready chan struct{}, wait time.Duration) *audioSession {
	// A caller can clear its derived proof immediately. Never clear the
	// long-lived pairing key in place for the manual path.
	expected := append([]byte(nil), token...)
	ctx, cancel := context.WithCancel(context.Background())
	s := &audioSession{cancel: cancel, ln: ln, done: make(chan struct{})}
	// Bound to this immutable authenticated clipboard connection, not a
	// future client on the same address. Reconnect must explicitly re-arm.
	go func() {
		select {
		case <-peerEnd:
			s.stop()
		case <-s.done:
		}
	}()
	go func() {
		defer close(s.done)
		defer s.stop()
		defer clear(expected)
		until := time.Now().Add(wait)
		expire := time.AfterFunc(wait, func() { ln.Close() })
		defer expire.Stop()
		if l, ok := ln.(interface{ SetDeadline(time.Time) error }); ok {
			l.SetDeadline(until)
		}
		var c *tls.Conn
		var raw net.Conn
		reportedAuthFailure := false
		update("waiting")
		for {
			if ctx.Err() != nil {
				update("ended")
				return
			}
			r, err := ln.Accept()
			if err != nil {
				if ctx.Err() != nil {
					update("ended")
				} else if !time.Now().Before(until) {
					update("expired")
				} else {
					update("listener_error")
				}
				return
			}
			remote, ok := r.RemoteAddr().(*net.TCPAddr)
			if !ok || !peerIP.Equal(remote.IP) {
				r.Close()
				continue
			}
			if !s.track(r) {
				update("ended")
				return
			}
			t := tls.Server(r, cfg)
			deadline := minTime(until, time.Now().Add(4*time.Second))
			t.SetDeadline(deadline)
			var auth [36]byte
			_, err = io.ReadFull(t, auth[:])
			matches := subtle.ConstantTimeCompare(auth[4:], expected) == 1
			verified := err == nil && string(auth[:4]) == "CBA1" && matches
			clear(auth[:])
			if !verified || !time.Now().Before(until) {
				s.discard(r)
				if !reportedAuthFailure && err == nil {
					reportedAuthFailure = true
					update("auth_error")
				}
				continue
			}
			c, raw = t, r
			break
		}
		if !s.authorize() {
			update("ended")
			return
		}
		expire.Stop()
		clear(expected)
		// The port accepts only this single player for this authorization.
		ln.Close()
		if tc, ok := raw.(*net.TCPConn); ok {
			tc.SetNoDelay(true)
			tc.SetWriteBuffer(32768)
		}
		if c.SetDeadline(time.Time{}) != nil {
			update("ended")
			return
		}
		select {
		case <-peerEnd:
			update("ended")
			return
		default:
		}
		update("connected")
		update(streamAudio(ctx, c, raw, capture, func() { update("playing") }, ready))
	}()
	return s
}
func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
func streamAudio(parent context.Context, c net.Conn, raw net.Conn, capture audioSource, playing func(), phoneReady chan struct{}) string {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	pingEnd := make(chan struct{})
	var pcmStarted, pcmSent, accepted atomic.Bool
	var markReady sync.Once
	maybeReady := func() {
		if phoneReady != nil && ctx.Err() == nil && pcmSent.Load() && accepted.Load() {
			markReady.Do(func() { close(phoneReady) })
		}
	}
	go func() {
		defer close(pingEnd)
		var b [1]byte
		for {
			c.SetReadDeadline(time.Now().Add(6 * time.Second))
			if _, err := io.ReadFull(c, b[:]); err != nil {
				cancel()
				raw.Close()
				return
			}
			switch b[0] {
			case 1: // Legacy heartbeat.
			case 2:
				if phoneReady == nil {
					cancel()
					raw.Close()
					return
				}
				// Ignore an unsolicited ready before the first meaningful packet was sent.
				if pcmStarted.Load() {
					accepted.Store(true)
					maybeReady()
				}
			default:
				cancel()
				raw.Close()
				return
			}
		}
	}()

	defer func() { raw.Close(); <-pingEnd }()
	rate := make(chan int, 1)
	frames := make(chan []byte, 4)
	captureEnd := make(chan error, 1)
	captureDone := make(chan struct{})
	go func() { defer close(captureDone); captureEnd <- capture(ctx, rate, frames) }()
	defer func() { cancel(); <-captureDone }()
	var hz int
	timeout := time.NewTimer(8 * time.Second)
	defer timeout.Stop()
	select {
	case <-ctx.Done():
		return "ended"
	case <-timeout.C:
		return "capture_error"
	case <-captureEnd:
		if ctx.Err() != nil {
			return "ended"
		}
		return "capture_error"
	case hz = <-rate:
	}
	if hz != 44100 && hz != 48000 && hz != 96000 {
		return "capture_error"
	}
	if ctx.Err() != nil {
		return "ended"
	}
	header := [8]byte{'P', 'C', 'M', '1'}
	binary.BigEndian.PutUint32(header[4:], uint32(hz))
	if !writeAudio(c, header[:], time.Second) {
		return "ended"
	}
	if ctx.Err() != nil {
		return "ended"
	}
	playing()
	heartbeat := time.NewTicker(time.Second)
	defer heartbeat.Stop()
	silence := [4]byte{}
	for ctx.Err() == nil {
		var block []byte
		select {
		case <-ctx.Done():
			return "ended"
		case <-captureEnd:
			if ctx.Err() != nil {
				return "ended"
			}
			return "capture_error"
		case block = <-frames:
		case <-heartbeat.C:
			block = silence[:]
		}
		if len(block) < 4 || len(block) > sampleLimit*4+4 {
			return "capture_error"
		}
		useful := false
		if phoneReady != nil && !pcmSent.Load() && len(block) > 4 {
			for _, sampleByte := range block[4:] {
				if sampleByte != 0 {
					useful = true
					break
				}
			}
			if useful {
				pcmStarted.Store(true)
			}
		}
		if !writeAudio(c, block, 350*time.Millisecond) {
			return "ended"
		}
		if useful {
			pcmSent.Store(true)
			maybeReady()
		}
	}
	return "ended"
}
func writeAudio(c net.Conn, b []byte, timeout time.Duration) bool {
	if c.SetWriteDeadline(time.Now().Add(timeout)) != nil {
		return false
	}
	n, err := c.Write(b)
	return err == nil && n == len(b)
}

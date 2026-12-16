package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

const audioAutoLease = 12 * time.Second
const audioReplyWindow = 8 * time.Second
const audioRequestGap = time.Second
const maxAudioRequestsPerPeer = 1024
const audioProofDomain = "ClipBridge-Audio-Auto-v1\x00"

type audioAction int

const (
	audioIgnore audioAction = iota
	audioPost
	audioDeny
)

// The control reader claims each nonce once, including denials. The UI also
// consults the original monotonic timestamp before opening the socket or
// sending PREPARED, so a long-blocked UI cannot revive an expired tap.
type audioRequestGate struct {
	mu   sync.Mutex
	last time.Time
	seen map[string]time.Time // zero means denied or already canceled
}

func (g *audioRequestGate) check(kind, id string, now time.Time) audioAction {
	if !fileID(id) {
		return audioIgnore
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	switch kind {
	case "audio_start":
		if _, duplicate := g.seen[id]; duplicate {
			return audioIgnore
		}
		if len(g.seen) >= maxAudioRequestsPerPeer {
			return audioDeny
		}
		if g.seen == nil {
			g.seen = make(map[string]time.Time)
		}
		if !g.last.IsZero() && now.Sub(g.last) < audioRequestGap {
			g.seen[id] = time.Time{}
			return audioDeny
		}
		g.last, g.seen[id] = now, now
		return audioPost
	case "audio_cancel":
		if !g.seen[id].IsZero() {
			g.seen[id] = time.Time{}
			return audioPost
		}
	}
	return audioIgnore
}

func (g *audioRequestGate) ageForGrant(id string, now time.Time) (time.Duration, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	issued := g.seen[id]
	if issued.IsZero() {
		return 0, false
	}
	age := now.Sub(issued)
	return age, age >= 0 && age < audioReplyWindow
}

func (s *server) handleAudioControl(p *peer, f frame) bool {
	if !p.audioAuto || s.active() != p {
		if f.T == "audio_start" && fileID(f.ID) && s.active() == p {
			return p.enqueue(frame{T: "audio_denied", ID: f.ID})
		}
		return true
	}
	switch p.audioGate.check(f.T, f.ID, time.Now()) {
	case audioPost:
		// Do not operate a listener or device on this worker. The desktop UI
		// revalidates the source, current peer, policy and transport binding.
		return s.notify(event{s, p, f.T, f.ID})
	case audioDeny:
		return p.enqueue(frame{T: "audio_denied", ID: f.ID})
	default:
		return true
	}
}

// Derive a one-shot credential without changing the existing CBA1 framing.
// The raw pairing key is never accepted for an automatically prepared socket.
func automaticAudioProof(key []byte, requestID string) ([sha256.Size]byte, bool) {
	var proof [sha256.Size]byte
	if len(key) != sha256.Size || !fileID(requestID) {
		return proof, false
	}
	var nonce [16]byte
	if n, err := hex.Decode(nonce[:], []byte(requestID)); err != nil || n != len(nonce) {
		return proof, false
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(audioProofDomain))
	_, _ = mac.Write(nonce[:])
	mac.Sum(proof[:0])
	clear(nonce[:])
	return proof, true
}

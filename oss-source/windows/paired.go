package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"
)

// A book contains only remembered one-to-one links. There is never a fan-out
// list. The selected phone is a complete SHA-256 SPKI digest, not a name/IP.
const phoneLimit = 16

type savedPhone struct {
	Pin, Name string
	Token     []byte
	Seen      int64
	VPNPhone  string
}
type phoneList struct {
	Bound    bool // tombstone survives forgetting the last phone; no legacy fallback
	Selected string
	Phones   []savedPhone
}
type phoneBook struct {
	Version int
	Desktop string
	Routes  [3]phoneList // LAN, relay, VPN; each has a separate selection
}

func validPin(pin string) bool {
	b, e := hex.DecodeString(pin)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == pin
}
func (list phoneList) find(pin string) (savedPhone, bool) {
	for _, p := range list.Phones {
		if p.Pin == pin {
			return p, true
		}
	}
	return savedPhone{}, false
}
func (list phoneList) selected() (savedPhone, bool) { return list.find(list.Selected) }
func (list phoneList) valid() bool {
	if len(list.Phones) > phoneLimit || !list.Bound && len(list.Phones) != 0 {
		return false
	}
	seen := map[string]bool{}
	tokens := map[string]bool{}
	for _, p := range list.Phones {
		if !validPin(p.Pin) || seen[p.Pin] || len(p.Token) != 32 || tokens[string(p.Token)] || p.Name == "" || p.Name != safeDeviceName(p.Name, "") {
			return false
		}
		seen[p.Pin] = true
		tokens[string(p.Token)] = true
	}
	return list.Selected == "" || seen[list.Selected]
}
func (b phoneBook) valid(pin string) bool {
	if b.Version != 1 || !validPin(pin) || b.Desktop != pin {
		return false
	}
	for _, route := range b.Routes {
		if !route.valid() {
			return false
		}
	}
	return true
}

// Copy-on-write: a failed DPAPI or filesystem commit must not modify the
// in-memory selection or let a new peer become trusted for this process.
func (list phoneList) remember(p savedPhone) (phoneList, error) {
	next := list
	next.Bound = true
	next.Selected = p.Pin
	next.Phones = append([]savedPhone(nil), list.Phones...)
	found := false
	for i, old := range next.Phones {
		if old.Pin == p.Pin {
			next.Phones[i] = p
			found = true
		}
	}
	if !found {
		next.Phones = append(next.Phones, p)
	}
	if !next.valid() {
		return list, errors.New("invalid or full peer list")
	}
	return next, nil
}
func (list phoneList) forget() phoneList {
	out := phoneList{Bound: true}
	for _, p := range list.Phones {
		if p.Pin != list.Selected {
			out.Phones = append(out.Phones, p)
		}
	}
	return out
}

// Connection authentication is separate from the optional file grant. On
// every new socket the phone signs a fresh challenge for this certificate
// and this route. A file signature is not a login and cannot answer it.
type deviceGate struct {
	route    string
	expected string
	legacy   bool
	pending  *peer // protected by server.lock
}

func deviceDigest(cert, route, nonce, pin string) [32]byte {
	return sha256.Sum256([]byte("ClipBridge.PeerSelection.1\n" + cert + "\n" + route + "\n" + nonce + "\n" + pin))
}
func verifyDeviceProof(cert, route, nonce string, proof frame) string {
	if !validPin(cert) || !validPin(nonce) || (route != "LAN" && route != "RELAY" && route != "VPN") || proof.T != "device_identity" {
		return ""
	}
	der, err := base64.StdEncoding.Strict().DecodeString(proof.DeviceKey)
	if err != nil || len(der) > 128 {
		return ""
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return ""
	}
	key, ok := pub.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return ""
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(proof.DeviceSignature)
	if err != nil || len(sig) > 80 {
		return ""
	}
	sum := sha256.Sum256(der)
	pin := hex.EncodeToString(sum[:])
	digest := deviceDigest(cert, route, nonce, pin)
	if !ecdsa.VerifyASN1(key, digest[:], sig) {
		return ""
	}
	return pin
}
func (g *deviceGate) permits(pin string) bool {
	if g == nil {
		return true
	} // test/legacy transport entry points, not desktop UI
	if g.expected != "" {
		return validPin(pin) && pin == g.expected
	}
	return pin == "" && g.legacy && g.pending == nil
}
func (s *server) identify(p *peer, hi frame, reader *bufio.Reader, ack *frame) bool {
	g := s.gate
	if g == nil {
		return true
	}
	s.lock.Lock()
	legacy, review := g.permits(""), g.expected == ""
	s.lock.Unlock()
	if hi.DeviceV != 1 {
		return hi.DeviceV == 0 && legacy
	}
	var challenge [32]byte
	if _, err := rand.Read(challenge[:]); err != nil {
		return false
	}
	nonce := hex.EncodeToString(challenge[:])
	req := frame{T: "device_challenge", DeviceV: 1, DeviceNonce: nonce, DeviceRoute: g.route}
	if review {
		req.DeviceReview = 1
	}
	if !p.write(encodeFrame(req)) {
		return false
	}
	proof, err := readFrame(reader, 2048)
	if err != nil {
		return false
	}
	leaf := sha256.Sum256(s.cfg.Certificates[0].Certificate[0])
	pin := verifyDeviceProof(hex.EncodeToString(leaf[:]), g.route, nonce, proof)
	if pin == "" {
		return false
	}
	p.devicePin = pin
	s.lock.Lock()
	if s.stopped {
		s.lock.Unlock()
		return false
	}
	if g.expected != "" {
		yes := g.permits(pin)
		s.lock.Unlock()
		if !yes {
			return false
		}
	} else {
		if g.pending != nil || s.current != nil {
			s.lock.Unlock()
			return false
		}
		p.review = make(chan bool, 1)
		g.pending = p
		s.lock.Unlock()
		p.raw.SetDeadline(time.Now().Add(95 * time.Second))
		yes := false
		if s.notify(event{s, p, "enroll", ""}) {
			timer := time.NewTimer(90 * time.Second)
			select {
			case yes = <-p.review:
			case <-p.end:
			case <-timer.C:
			}
			timer.Stop()
		}
		s.lock.Lock()
		if g.pending == p {
			g.pending = nil
		}
		allowed := yes && !s.stopped && g.permits(pin)
		s.lock.Unlock()
		if !allowed {
			return false
		}
		p.raw.SetDeadline(time.Now().Add(9 * time.Second))
	}
	// Neither an old shared pairing URI nor a previous session authenticates
	// the audio side channel after a phone has been selected.
	p.deviceAudio = make([]byte, 32)
	if _, err = rand.Read(p.deviceAudio); err != nil {
		return false
	}
	ack.DeviceV = 1
	ack.DeviceAudio = base64.RawURLEncoding.EncodeToString(p.deviceAudio)
	return true
}

// ClipBridge is a deliberately single-peer, stateless clipboard transport.
// It never reads the system clipboard itself. A new session starts empty.
package main

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	port     = 45873
	maxText  = 65536
	maxFrame = 360000
)

type identity struct {
	Cert   []byte
	Secret []byte
	Token  []byte
}

func generate() (*identity, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	sn, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: sn.Add(sn, big.NewInt(1)),
		Subject:      pkix.Name{CommonName: "ClipBridge"},
		NotBefore:    now.Add(-24 * time.Hour), NotAfter: now.AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	cert, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, err
	}
	secret, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return nil, err
	}
	id := &identity{Cert: cert, Secret: secret, Token: make([]byte, 32)}
	_, err = rand.Read(id.Token)
	return id, err
}
func (id *identity) config() (*tls.Config, error) {
	key, err := x509.ParseECPrivateKey(id.Secret)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(id.Cert)
	if err != nil {
		return nil, err
	}
	if len(id.Token) != 32 || !key.PublicKey.Equal(cert.PublicKey) || time.Now().After(cert.NotAfter) {
		return nil, errors.New("invalid device identity")
	}
	return &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{id.Cert}, PrivateKey: key, Leaf: cert}}, MinVersion: tls.VersionTLS12, SessionTicketsDisabled: true}, nil
}
func (id *identity) token() string { return base64.RawURLEncoding.EncodeToString(id.Token) }
func (id *identity) uri(ip string) string {
	fp := sha256.Sum256(id.Cert)
	return fmt.Sprintf("clipbridge://%s:%d?fp=%s&key=%s", ip, port, hex.EncodeToString(fp[:]), id.token())
}
func permitted(s string) bool {
	return len(s) > 0 && len(s) <= maxText && utf8.ValidString(s) && !strings.ContainsRune(s, 0) && !strings.Contains(strings.ToLower(s), "clipbridge://")
}

func safeDeviceName(raw, fallback string) string {
	runes := make([]rune, 0, 48)
	for _, r := range strings.TrimSpace(raw) {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\ufffd' {
			continue
		}
		runes = append(runes, r)
		if len(runes) == 48 {
			break
		}
	}
	cleaned := strings.TrimSpace(string(runes))
	if cleaned == "" {
		return fallback
	}
	return cleaned
}

type frame struct {
	DeviceV         int    `json:"deviceV,omitempty"`
	DeviceReview    int    `json:"deviceReview,omitempty"`
	DeviceNonce     string `json:"deviceNonce,omitempty"`
	DeviceRoute     string `json:"deviceRoute,omitempty"`
	DeviceKey       string `json:"deviceKey,omitempty"`
	DeviceSignature string `json:"deviceSignature,omitempty"`
	DeviceAudio     string `json:"deviceAudio,omitempty"`

	FileTrust     int    `json:"fileTrust,omitempty"`
	FileNonce     string `json:"fileNonce,omitempty"`
	FileKey       string `json:"fileKey,omitempty"`
	FileSignature string `json:"fileSignature,omitempty"`
	AudioReady    int    `json:"audioReady,omitempty"`
	AudioAuto     int    `json:"audioAuto,omitempty"`
	AudioProof    int    `json:"audioProof,omitempty"`
	FileV         int    `json:"fileV,omitempty"`
	FileLarge     int    `json:"fileLarge,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
	ID            string `json:"id,omitempty"`
	Name          string `json:"name,omitempty"`
	Size          *int64 `json:"size,omitempty"`
	Data          string `json:"data,omitempty"`
	T             string `json:"t"`
	Key           string `json:"key,omitempty"`
	Text          string `json:"text,omitempty"`
}

func encodeFrame(f frame) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(f) != nil || b.Len() > maxFrame+1 {
		return nil
	}
	return b.Bytes()
}
func readFrame(r *bufio.Reader, limit int) (frame, error) {
	var line []byte
	for {
		// Inspect each available chunk; do not wait for another full buffer
		// or a delimiter once a sender has already crossed the size limit.
		if _, err := r.Peek(1); err != nil {
			return frame{}, err
		}
		chunk, _ := r.Peek(r.Buffered())
		n := bytes.IndexByte(chunk, '\n')
		if n >= 0 {
			chunk = chunk[:n]
		}
		if len(line)+len(chunk) > limit {
			return frame{}, errors.New("oversized frame")
		}
		line = append(line, chunk...)
		if n >= 0 {
			r.Discard(n + 1)
			break
		}
		r.Discard(len(chunk))
	}
	var f frame
	if !utf8.Valid(line) || json.Unmarshal(line, &f) != nil {
		return frame{}, errors.New("invalid message")
	}
	return f, nil
}

// A peer owns one authenticated TLS stream. Its queue and pending UI events
// must not survive a reconnect, pause or key rotation.
type packet struct {
	// File bytes are counted only after their entire TLS frame was written.
	written func()
	stop    <-chan struct{}
	data    []byte
	clip    bool
}
type peer struct {
	filePhonePin string // never sourced from the display name, address or shared pairing code
	name         string
	audioReady   bool // Only true after this same authenticated clipboard connection negotiated it.
	audioAuto    bool // Negotiated once, after paired authentication.
	audioGate    audioRequestGate
	fileV2       bool // Immutable after authentication. Omitted hello capability = legacy transport.
	fileLarge    bool // Effective file V3. Only authenticated direct physical LAN may negotiate it.
	devicePin    string
	deviceAudio  []byte
	review       chan bool
	bulk         chan packet
	files        *transfers
	raw          net.Conn
	conn         *tls.Conn
	out          chan packet
	end          chan struct{}
	once         sync.Once
}

func (p *peer) close() { p.once.Do(func() { close(p.end); p.raw.Close() }) }
func (p *peer) write(b []byte) bool {
	p.conn.SetWriteDeadline(time.Now().Add(6 * time.Second))
	n, err := p.conn.Write(b)
	return err == nil && n == len(b)
}
func (p *peer) enqueue(f frame) bool {
	b := encodeFrame(f)
	if len(b) == 0 {
		return false
	}
	select {
	case <-p.end:
		return false
	default:
	}
	select {
	case p.out <- packet{data: b, clip: f.T == "clip"}:
		return true
	default:
		return false
	}
}
func (p *peer) send(text string) bool {
	return permitted(text) && p.enqueue(frame{T: "clip", Text: text})
}
func (p *peer) writer(s *server) {
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	defer p.close()
	for {
		// Drain pending interactive traffic first. Bulk is unbuffered; at
		// most one chunk can be in a TLS write ahead of clipboard changes.
		var b packet
		select {
		case <-p.end:
			return
		case b = <-p.out:
		default:
			select {
			case <-p.end:
				return
			case b = <-p.out:
			case b = <-p.bulk:
			case <-tick.C:
				b.data = encodeFrame(frame{T: "ping"})
			}
		}
		select {
		case <-b.stop:
			continue
		case <-p.end:
			return
		default:
		}
		if !p.write(b.data) {
			return
		}
		if b.written != nil {
			b.written()
		}
		if b.clip {
			s.notify(event{s, p, "sent", ""})
		}
	}
}

type event struct {
	source *server
	who    *peer
	kind   string
	text   string
}
type server struct {
	gate      *deviceGate
	largeLAN  bool
	audioAuto atomic.Bool // may be changed by the desktop owner during a session
	name      string
	ln        net.Listener
	subnet    *net.IPNet
	cfg       *tls.Config
	key       string
	notify    func(event) bool // non-blocking; only the current source + peer may update the UI
	lock      sync.Mutex
	stopped   bool
	live      map[*peer]bool
	current   *peer
}

func listen(ln net.Listener, subnet *net.IPNet, id *identity, notify func(event) bool, names ...string) (*server, error) {
	return listenFileMode(ln, subnet, id, notify, false, names...)
}

// File V3 must be deliberately enabled by the direct physical LAN entry
// point. A relay or tunnel listener can never grant it even if miswired.
func listenFileMode(ln net.Listener, subnet *net.IPNet, id *identity, notify func(event) bool, allowUnlimitedLAN bool, names ...string) (*server, error) {
	return listenFull(ln, subnet, id, notify, allowUnlimitedLAN, false, names...)
}

func listenFull(ln net.Listener, subnet *net.IPNet, id *identity, notify func(event) bool, allowUnlimitedLAN, allowAudioAuto bool, names ...string) (*server, error) {
	return listenSelected(ln, subnet, id, notify, allowUnlimitedLAN, allowAudioAuto, nil, names...)
}
func listenSelected(ln net.Listener, subnet *net.IPNet, id *identity, notify func(event) bool, allowUnlimitedLAN, allowAudioAuto bool, gate *deviceGate, names ...string) (*server, error) {
	cfg, err := id.config()
	if err != nil {
		ln.Close()
		return nil, err
	}
	name := "Windows 电脑"
	if len(names) > 0 {
		name = safeDeviceName(names[0], name)
	}
	s := &server{gate: gate, name: name, ln: ln, subnet: subnet, cfg: cfg, key: id.token(), notify: notify, live: make(map[*peer]bool), largeLAN: allowUnlimitedLAN && directLANBind(ln, subnet)}
	s.setAudioAutoEnabled(allowAudioAuto)
	go s.run()
	return s, nil
}
func (s *server) setAudioAutoEnabled(enabled bool) { s.audioAuto.Store(enabled) }
func privateIPv4LAN(addr net.Addr, subnet *net.IPNet) bool {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || tcp == nil || subnet == nil || tcp.IP.To4() == nil || !tcp.IP.IsPrivate() {
		return false
	}
	ones, bits := subnet.Mask.Size()
	return bits == 32 && ones > 0 && subnet.Contains(tcp.IP)
}
func directLANBind(ln net.Listener, subnet *net.IPNet) bool {
	tcp, ok := ln.(*net.TCPListener)
	return ok && tcp != nil && privateIPv4LAN(tcp.Addr(), subnet)
}
func negotiatedFileV(hello frame, largeLAN bool) (v2, large bool) {
	if hello.FileV != 2 {
		return false, false
	}
	return true, largeLAN && hello.FileLarge == 1
}
func (s *server) active() *peer {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.current
}
func (s *server) stop() {
	s.lock.Lock()
	s.stopped = true
	s.current = nil
	s.ln.Close()
	var pending []*transfers
	for p := range s.live {
		p.close()
		if p.files != nil {
			pending = append(pending, p.files)
		}
	}
	s.lock.Unlock()
	for _, f := range pending {
		f.drain()
	}
}
func (s *server) run() {
	for {
		raw, err := s.ln.Accept()
		if err != nil {
			s.lock.Lock()
			if !s.stopped {
				s.notify(event{s, nil, "error", ""})
			}
			s.lock.Unlock()
			return
		}
		addr, ok := raw.RemoteAddr().(*net.TCPAddr)
		// A VPN listener has already checked the exact bound local/phone
		// addresses and current route before returning the socket. LAN and
		// relay retain their original same-subnet and private-IP checks.
		_, overlay := s.ln.(*vpnListener)
		if !ok || !overlay && (s.subnet == nil || !s.subnet.Contains(addr.IP) || (!addr.IP.IsPrivate() && !s.subnet.IP.IsLoopback())) {
			raw.Close()
			continue
		}
		p := &peer{raw: raw, conn: tls.Server(raw, s.cfg), out: make(chan packet, 16), bulk: make(chan packet), end: make(chan struct{})}
		s.lock.Lock()
		if s.stopped || len(s.live) >= 5 {
			s.lock.Unlock()
			p.close()
			continue
		}
		s.live[p] = true
		s.lock.Unlock()
		go s.serve(p)
	}
}
func (s *server) serve(p *peer) {
	defer func() {
		p.close()
		if p.files != nil {
			p.files.drain()
		}
		s.lock.Lock()
		delete(s.live, p)
		if s.current == p {
			s.current = nil
			s.notify(event{s, p, "down", ""})
		}
		s.lock.Unlock()
	}()
	p.raw.SetDeadline(time.Now().Add(9 * time.Second))
	if p.conn.Handshake() != nil {
		return
	}
	r := bufio.NewReaderSize(p.conn, 40<<10)
	hi, err := readFrame(r, 2048)
	if err != nil || hi.T != "hello" || subtle.ConstantTimeCompare([]byte(hi.Key), []byte(s.key)) != 1 {
		return
	}
	p.name = safeDeviceName(hi.Name, "安卓手机")
	ok := frame{T: "ok", Name: s.name}
	if hi.AudioReady == 1 {
		p.audioReady = true
		ok.AudioReady = 1
	}
	if hi.AudioAuto == 1 && s.audioAuto.Load() {
		p.audioAuto = true
		ok.AudioAuto = 1
	}
	// Keep the literal fileV 2 handshake for old peers which check equality.
	// New peers layer an extension flag over the same bounded, hashed frames.
	p.fileV2, p.fileLarge = negotiatedFileV(hi, s.largeLAN && privateIPv4LAN(p.raw.LocalAddr(), s.subnet) && privateIPv4LAN(p.raw.RemoteAddr(), s.subnet))
	if p.fileV2 {
		ok.FileV = 2
	}
	if p.fileLarge {
		ok.FileLarge = 1
	}
	if !s.identify(p, hi, r, &ok) {
		if hi.DeviceV == 1 {
			p.write(encodeFrame(frame{T: "device_not_selected"}))
		}
		return
	}
	if !s.acknowledgeFiles(p, hi, ok, r) {
		return
	}
	s.lock.Lock()
	if s.stopped || !s.gate.permits(p.devicePin) {
		s.lock.Unlock()
		return
	}
	if prev := s.current; prev != nil {
		prev.close()
	}
	p.files = newTransfers(p, s)
	s.current = p
	ready := s.notify(event{s, p, "up", ""})
	s.lock.Unlock()
	if !ready {
		return
	}
	go p.writer(s)
	for {
		p.conn.SetReadDeadline(time.Now().Add(65 * time.Second))
		msg, err := readFrame(r, maxFrame)
		if err != nil {
			return
		}
		switch msg.T {
		case "file_offer", "file_chunk", "file_accept", "file_reject", "file_cancel", "file_done", "file_end":
			p.files.handle(msg)
		case "audio_start", "audio_cancel":
			if !s.handleAudioControl(p, msg) {
				return
			}
		case "ping":
			if !p.enqueue(frame{T: "pong"}) {
				return
			}
		case "pong":
		case "clip":
			if permitted(msg.Text) && !s.notify(event{s, p, "clip", msg.Text}) {
				return
			}
		default:
			return
		}
	}
}

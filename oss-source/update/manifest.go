// Package update validates a narrowly scoped, signed ClipBridge update.
// It never starts an installer or changes installed files.
package update

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	MaxManifest   = 2048
	MaxBuild      = 2100000000
	WindowsTarget = "windows-x64"
	AndroidTarget = "android"
	MaxTTL        = 14 * 24 * time.Hour
	ClockSkew     = 5 * time.Minute
)

var (
	ErrInvalid     = errors.New("invalid signed update manifest")
	ErrSignature   = errors.New("update signature is not from the configured release key")
	ErrClock       = errors.New("update metadata expired or system clock is incorrect")
	ErrCurrent     = errors.New("already on this build")
	ErrRollback    = errors.New("older or conflicting build refused")
	versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,3})[.](0|[1-9][0-9]{0,3})[.](0|[1-9][0-9]{0,3})$`)
	decimalPattern = regexp.MustCompile(`^[1-9][0-9]{0,11}$`)
)

type Manifest struct {
	Target, Version    string
	Build              int64
	Published, Expires int64
	Size               int64
	Digest             [32]byte
	proof              *verifiedProof
}

type verifiedProof struct {
	manifest manifestSnapshot
	keyHash  [32]byte
	raw      []byte
}
type manifestSnapshot struct {
	target, version                 string
	build, published, expires, size int64
	digest                          [32]byte
}

func (m Manifest) snapshot() manifestSnapshot {
	return manifestSnapshot{m.Target, m.Version, m.Build, m.Published, m.Expires, m.Size, m.Digest}
}
func hashKey(key *ecdsa.PublicKey) ([32]byte, error) {
	if key == nil || key.Curve != elliptic.P256() {
		return [32]byte{}, ErrSignature
	}
	der, e := x509.MarshalPKIXPublicKey(key)
	if e != nil {
		return [32]byte{}, ErrSignature
	}
	return sha256.Sum256(der), nil
}
func (m Manifest) verified() bool {
	return m.proof != nil && m.proof.manifest == m.snapshot()
}

// SignedBytes returns a detached copy of the originally verified wire object.
// A separate process must Verify these bytes with its own compiled release key,
// local floor and clock. They are not an authorization or a bypass of Verify.
func (m Manifest) SignedBytes() []byte {
	if !m.verified() {
		return nil
	}
	return append([]byte(nil), m.proof.raw...)
}

// Floor is durable, trusted local state in a real app. Save the highest
// accepted build and its artifact digest atomically after validating metadata.
// Do not initialize it from network data other than a verified manifest.
type Floor struct {
	Build  int64
	Digest [32]byte
}

func (m Manifest) NextFloor() Floor { return Floor{m.Build, m.Digest} }

func maxSize(target string) int64 {
	switch target {
	case WindowsTarget:
		return 128 << 20
	case AndroidTarget:
		return 64 << 20
	default:
		return 0
	}
}
func (m Manifest) ArtifactPath() string {
	name := "ClipBridge-Windows-x64.exe"
	if m.Target == AndroidTarget {
		name = "ClipBridge-Android.apk"
	}
	return fmt.Sprintf("/releases/stable/%d/%s", m.Build, name)
}

func ParsePublicPEM(data []byte) (*ecdsa.PublicKey, error) {
	der, tail := pem.Decode(data)
	if der == nil || der.Type != "PUBLIC KEY" || len(bytes.TrimSpace(tail)) != 0 {
		return nil, ErrSignature
	}
	raw, e := x509.ParsePKIXPublicKey(der.Bytes)
	if e != nil {
		return nil, ErrSignature
	}
	key, ok := raw.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, ErrSignature
	}
	return key, nil
}
func fields(raw []byte) (Manifest, []byte, []byte, error) {
	var m Manifest
	if len(raw) == 0 || len(raw) > MaxManifest {
		return m, nil, nil, ErrInvalid
	}
	for _, b := range raw {
		if b != '\n' && (b < 0x20 || b > 0x7e) {
			return m, nil, nil, ErrInvalid
		}
	}
	parts := strings.Split(string(raw), "\n")
	if len(parts) != 12 || parts[0] != "CBU1" || parts[1] != "product=clipbridge" || parts[2] != "track=stable" || parts[11] != "" {
		return m, nil, nil, ErrInvalid
	}
	keys := []string{"target=", "version=", "build=", "published=", "expires=", "size=", "sha256=", "sig="}
	val := make([]string, len(keys))
	for i, k := range keys {
		if !strings.HasPrefix(parts[i+3], k) {
			return m, nil, nil, ErrInvalid
		}
		val[i] = parts[i+3][len(k):]
	}
	m.Target, m.Version = val[0], val[1]
	if maxSize(m.Target) == 0 || !versionPattern.MatchString(m.Version) {
		return m, nil, nil, ErrInvalid
	}
	ints := []*int64{&m.Build, &m.Published, &m.Expires, &m.Size}
	for i, p := range ints {
		if !decimalPattern.MatchString(val[2+i]) {
			return m, nil, nil, ErrInvalid
		}
		*p, _ = strconv.ParseInt(val[2+i], 10, 64)
	}
	if m.Build > MaxBuild || m.Size > maxSize(m.Target) || m.Expires <= m.Published || m.Expires-m.Published > int64(MaxTTL/time.Second) {
		return m, nil, nil, ErrInvalid
	}
	b, e := hex.DecodeString(val[6])
	if e != nil || len(b) != 32 || hex.EncodeToString(b) != val[6] {
		return m, nil, nil, ErrInvalid
	}
	copy(m.Digest[:], b)
	sign, e := base64.RawURLEncoding.Strict().DecodeString(val[7])
	if e != nil || len(sign) < 8 || len(sign) > 72 || base64.RawURLEncoding.EncodeToString(sign) != val[7] {
		return m, nil, nil, ErrInvalid
	}
	prefix := raw[:len(raw)-len(parts[10])-1]
	return m, prefix, sign, nil
}

// Verify must use the release key compiled into the app, never a key served
// alongside an update. "installed" is the running build's monotone code.
func Verify(raw []byte, key *ecdsa.PublicKey, target string, installed int64, floor Floor, now time.Time) (Manifest, error) {
	m, payload, sig, e := fields(raw)
	if e != nil {
		return Manifest{}, e
	}
	if key == nil || key.Curve != elliptic.P256() {
		return Manifest{}, ErrSignature
	}
	digest := sha256.Sum256(payload)
	if !ecdsa.VerifyASN1(key, digest[:], sig) {
		return Manifest{}, ErrSignature
	}
	if m.Target != target || installed < 0 || installed > MaxBuild || floor.Build < 0 || floor.Build > MaxBuild {
		return Manifest{}, ErrInvalid
	}
	unix := now.Unix()
	if m.Expires <= unix || m.Published > unix+int64(ClockSkew/time.Second) {
		return Manifest{}, ErrClock
	}
	if m.Build < installed || m.Build < floor.Build || (m.Build == floor.Build && m.Digest != floor.Digest) {
		return Manifest{}, ErrRollback
	}
	if m.Build == installed {
		return Manifest{}, ErrCurrent
	}
	pin, e := hashKey(key)
	if e != nil {
		return Manifest{}, e
	}
	m.proof = &verifiedProof{m.snapshot(), pin, append([]byte(nil), raw...)}
	return m, nil
}

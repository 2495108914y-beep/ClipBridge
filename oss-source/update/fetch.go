package update

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	ErrFetch             = errors.New("release source not available or rejected")
	ErrSourceUnavailable = errors.New("release source temporarily unavailable or package missing")
	ErrIntegrity         = errors.New("download does not match signed length or SHA-256")
)

type Source struct {
	base, target string
	key          *ecdsa.PublicKey
	client       *http.Client
}

// NewSource accepts a compiled-in HTTPS origin and optional fixed repository
// prefix, e.g. https://owner.github.io/clipbridge, not a URL from the feed.
func NewSource(base, target string, key *ecdsa.PublicKey) (*Source, error) {
	return newSource(base, target, key, directUpdateClient())
}
func directUpdateTransport() *http.Transport {
	// Use a private updater transport, not a process-wide proxy, jar or
	// auth handler. The platform may deliberately supply a proxy below.
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	tr.Proxy = nil // No system HTTP proxy or login/session.
	tr.DialContext = (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = 8 * time.Second
	tr.ResponseHeaderTimeout = 12 * time.Second
	tr.MaxResponseHeaderBytes = 64 << 10
	tr.DisableCompression = true
	return tr
}
func directUpdateClient() *http.Client {
	return &http.Client{Transport: directUpdateTransport(), Timeout: 3 * time.Minute}
}

var repositoryPrefix = regexp.MustCompile(`^/[A-Za-z0-9_][A-Za-z0-9._-]{0,99}/?$`)

func publicationBase(raw string) (string, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" ||
		u.RawFragment != "" || u.Fragment != "" || u.ForceQuery || u.String() != raw {
		return "", ErrFetch
	}
	// Inspect the escaped representation. No nesting, dot segments, escapes,
	// double slashes or trust in server-side redirect normalization.
	p := u.EscapedPath()
	if p != "" && p != "/" && !repositoryPrefix.MatchString(p) {
		return "", ErrFetch
	}
	return strings.TrimSuffix(raw, "/"), nil
}

func newSource(base, target string, key *ecdsa.PublicKey, client *http.Client) (*Source, error) {
	canonical, e := publicationBase(base)
	if e != nil {
		return nil, ErrFetch
	}
	return sourceWithFixedBase(canonical, target, key, client)
}

// Only callers which validate against publicationBase or the exact preset
// list may build this Source. Never receive a URL from an update manifest.
func sourceWithFixedBase(canonical, target string, key *ecdsa.PublicKey, client *http.Client) (*Source, error) {
	if maxSize(target) == 0 || key == nil || client == nil {
		return nil, ErrFetch
	}
	c := *client
	c.Jar = nil
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Source{canonical, target, key, &c}, nil
}

// Even the private transport only accepts our own metadata path or a
// versioned artifact for this target. In particular a fixed proxy preset
// cannot be repurposed to forward arbitrary raw URLs.
func (s *Source) resourceAllowed(path string) bool {
	if path == "/updates/stable/"+s.target+".cbu" {
		return true
	}
	const prefix = "/releases/stable/"
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	parts := strings.Split(path[len(prefix):], "/")
	if len(parts) != 2 || !decimalPattern.MatchString(parts[0]) {
		return false
	}
	build, e := strconv.ParseInt(parts[0], 10, 64)
	if e != nil || build > MaxBuild {
		return false
	}
	return path == (Manifest{Target: s.target, Build: build}).ArtifactPath()
}
func (s *Source) read(ctx context.Context, path string) (*http.Response, error) {
	// Paths are wholly derived from trusted local target and signed int build.
	if !s.resourceAllowed(path) {
		return nil, ErrFetch
	}
	trace := &proxyTrace{}
	networkCtx := context.WithValue(ctx, proxyTraceContextKey{}, trace)
	req, e := http.NewRequestWithContext(networkCtx, http.MethodGet, s.base+path, nil)
	if e != nil {
		return nil, ErrFetch
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, e := s.client.Do(req)
	if e != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil, ctx.Err()
		}
		if p := safeProxyFailure(e, trace); p != nil {
			return nil, fmt.Errorf("%w: %w", ErrFetch, p)
		}
		if isAvailabilityError(e) {
			return nil, fmt.Errorf("%w: %w (%v)", ErrFetch, ErrSourceUnavailable, e)
		}
		return nil, fmt.Errorf("%w: %w", ErrFetch, e)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if statusUnavailable(resp.StatusCode) {
			return nil, fmt.Errorf("%w: %w (HTTP %d)", ErrFetch, ErrSourceUnavailable, resp.StatusCode)
		}
		return nil, fmt.Errorf("%w (HTTP %d)", ErrFetch, resp.StatusCode)
	}
	encoding := resp.Header.Get("Content-Encoding")
	if encoding != "" && !strings.EqualFold(encoding, "identity") {
		resp.Body.Close()
		return nil, fmt.Errorf("%w (unexpected content encoding)", ErrFetch)
	}
	return resp, nil
}
func statusUnavailable(code int) bool {
	switch code {
	case 404, 410, 408, 429, 500, 502, 503, 504:
		return true
	default:
		return false
	}
}

// Deliberately classify only known endpoint availability failures. A TLS
// alert, untrusted certificate, broken redirect, or malformed response is
// not mirrored silently. Loss after accepting a 200 body is handled by
// size/hash verification, which likewise does not authorize fallback.
func tlsPolicyFailure(e error) bool {
	if e == nil {
		return false
	}
	var cert *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var host x509.HostnameError
	var invalid x509.CertificateInvalidError
	var tlsAlert tls.AlertError
	var tlsHeader tls.RecordHeaderError
	var roots x509.SystemRootsError
	return errors.As(e, &cert) || errors.As(e, &unknown) || errors.As(e, &host) || errors.As(e, &invalid) ||
		errors.As(e, &tlsAlert) || errors.As(e, &tlsHeader) || errors.As(e, &roots) || strings.Contains(e.Error(), "tls:")
}
func isAvailabilityError(e error) bool {
	if tlsPolicyFailure(e) {
		return false
	}
	var ne net.Error
	// *url.Error itself implements net.Error for any wrapped cause.
	var wrapper *url.Error
	if errors.As(e, &wrapper) {
		e = wrapper.Err
	}
	return errors.Is(e, context.DeadlineExceeded) || errors.Is(e, io.EOF) || errors.As(e, &ne)
}

func (s *Source) Check(ctx context.Context, installed int64, floor Floor, now time.Time) (Manifest, error) {
	window, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	r, e := s.read(window, "/updates/stable/"+s.target+".cbu")
	if e != nil {
		return Manifest{}, e
	}
	defer r.Body.Close()
	if r.ContentLength > MaxManifest {
		return Manifest{}, ErrInvalid
	}
	raw, e := io.ReadAll(io.LimitReader(r.Body, MaxManifest+1))
	if e != nil {
		return Manifest{}, e
	}
	return Verify(raw, s.key, s.target, installed, floor, now)
}

// CheckArtifact verifies an already-open installation candidate without
// executing it. A caller must first validate the signed manifest and must
// not allow the file to be replaced between checking and installation.
func CheckArtifact(r io.Reader, m Manifest) error {
	return copyArtifact(io.Discard, r, m)
}
func copyArtifact(w io.Writer, r io.Reader, m Manifest) error {
	if !m.verified() || m.Size < 1 || m.Size > maxSize(m.Target) {
		return ErrIntegrity
	}
	hash := sha256.New()
	n, e := io.Copy(io.MultiWriter(w, hash), io.LimitReader(r, m.Size+1))
	if e != nil {
		return e
	}
	var digest [32]byte
	copy(digest[:], hash.Sum(nil))
	if n != m.Size || digest != m.Digest {
		return ErrIntegrity
	}
	return nil
}

// Stage only writes a verified cache file, never a path picked by the feed.
// Call Check just before Stage and keep cacheDir private to the application.
// An integrator should re-check both metadata and file before offering install.
// Renaming or executing files in the installed application is NOT part of this prototype.
func (s *Source) Stage(ctx context.Context, m Manifest, cacheDir string) (path string, err error) {
	if pin, e := hashKey(s.key); e != nil || !m.verified() || m.proof.keyHash != pin || m.Target != s.target || m.Build < 1 || m.Build > MaxBuild || m.Size < 1 || m.Size > maxSize(m.Target) {
		return "", ErrInvalid
	}
	if m.Expires <= time.Now().Unix() {
		return "", ErrClock
	}
	r, e := s.read(ctx, m.ArtifactPath())
	if e != nil {
		return "", e
	}
	defer r.Body.Close()
	if r.ContentLength >= 0 && r.ContentLength != m.Size {
		return "", ErrIntegrity
	}
	tmp, e := os.CreateTemp(cacheDir, ".clipbridge-update-*")
	if e != nil {
		return "", e
	}
	keep := false
	defer func() {
		tmp.Close()
		if !keep {
			os.Remove(tmp.Name())
		}
	}()
	if e = copyArtifact(tmp, r.Body, m); e != nil {
		if errors.Is(e, io.ErrUnexpectedEOF) {
			return "", fmt.Errorf("%w: %v", ErrIntegrity, e)
		}
		return "", e
	}
	if e = tmp.Sync(); e != nil {
		return "", e
	}
	if e = tmp.Close(); e != nil {
		return "", e
	}
	keep = true
	return tmp.Name(), nil
}

package update

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var (
	ErrMirrorConfiguration = errors.New("mirror must be a distinct public HTTPS domain, with an optional fixed project path")
	dnsLabel               = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	dnsTLD                 = regexp.MustCompile(`^[a-z]{2,63}$`)
)

type RouteID string

const (
	OfficialSource RouteID = "official"
	MirrorSource   RouteID = "mirror"
)

// NormalizeMirror permits an explicitly configured DNS host, not an
// acceleration proxy or a link from the feed. Empty means unconfigured.
func NormalizeMirror(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	base, e := publicationBase(raw)
	if e != nil || len(base) > 384 {
		return "", ErrMirrorConfiguration
	}
	u, e := url.Parse(base)
	if e != nil || (u.Port() != "" && u.Port() != "443") {
		return "", ErrMirrorConfiguration
	}
	host := strings.ToLower(u.Hostname())
	authority := strings.ToLower(u.Host)
	if authority != host && authority != host+":443" {
		return "", ErrMirrorConfiguration
	}
	// Require a public-shaped DNS name. TLS still performs normal certificate
	// and hostname validation; this is not a promise about DNS routing.
	labels := strings.Split(host, ".")
	if len(host) > 253 || net.ParseIP(host) != nil || len(labels) < 2 {
		return "", ErrMirrorConfiguration
	}
	tld := labels[len(labels)-1]
	if !dnsTLD.MatchString(tld) || tld == "local" || tld == "localhost" || tld == "internal" || tld == "test" || tld == "invalid" || tld == "example" || tld == "lan" || tld == "home" || tld == "localdomain" || tld == "arpa" || tld == "onion" || tld == "corp" {
		return "", ErrMirrorConfiguration
	}
	for _, l := range labels {
		if !dnsLabel.MatchString(l) {
			return "", ErrMirrorConfiguration
		}
	}
	return "https://" + host + u.EscapedPath(), nil
}

type RoutedSource struct {
	official, mirror *Source
}
type Candidate struct {
	Manifest Manifest
	Source   RouteID
	owner    *RoutedSource
	original RouteID
}
type Staged struct {
	Path   string
	Source RouteID
}

// Both origins use the same embedded release key and caller-supplied
// official-channel rollback floor. Mirror selection is explicit opt-in.
func NewRoutedSource(officialBase, mirrorBase, target string, key *ecdsa.PublicKey, preferMirror bool) (*RoutedSource, error) {
	return newRoutedSource(officialBase, mirrorBase, target, key, preferMirror, directUpdateClient())
}
func newRoutedSource(officialBase, mirrorBase, target string, key *ecdsa.PublicKey, preferMirror bool, client *http.Client) (*RoutedSource, error) {
	official, e := newSource(officialBase, target, key, client)
	if e != nil {
		return nil, e
	}
	r := &RoutedSource{official: official}
	if !preferMirror {
		return r, nil
	}
	if preset, ok := lookupPreset(mirrorBase); ok {
		r.mirror, e = newPresetSource(official.base, preset, target, key, client)
		if e != nil {
			return nil, e
		}
		return r, nil
	}
	mirrorBase, e = NormalizeMirror(mirrorBase)
	if e != nil || mirrorBase == "" || strings.EqualFold(mirrorBase, official.base) {
		return nil, ErrMirrorConfiguration
	}
	// Treat the official address with or without an explicit :443 as the
	// same server/repository. Mirror comparison never uses DNS resolution.
	if normalized, e := NormalizeMirror(official.base); e == nil && strings.EqualFold(normalized, mirrorBase) {
		return nil, ErrMirrorConfiguration
	}
	r.mirror, e = newSource(mirrorBase, target, key, client)
	if e != nil {
		return nil, e
	}
	return r, nil
}
func (r *RoutedSource) source(id RouteID) *Source {
	if id == MirrorSource {
		return r.mirror
	}
	return r.official
}
func alternate(id RouteID) RouteID {
	if id == MirrorSource {
		return OfficialSource
	}
	return MirrorSource
}
func (r *RoutedSource) initial() RouteID {
	if r.mirror != nil {
		return MirrorSource
	}
	return OfficialSource
}
func combineRouteError(first RouteID, e error, other RouteID, second error) error {
	if !errors.Is(second, ErrSourceUnavailable) {
		return fmt.Errorf("%s: %w", other, second)
	}
	return fmt.Errorf("%w: %s and %s: %w (%v; %v)", ErrFetch, first, other, ErrSourceUnavailable, e, second)
}
func (r *RoutedSource) Check(ctx context.Context, installed int64, floor Floor, now time.Time) (Candidate, error) {
	id := r.initial()
	m, e := r.source(id).Check(ctx, installed, floor, now)
	if e == nil {
		return Candidate{m, id, r, id}, nil
	}
	next := alternate(id)
	if r.source(next) == nil || ctx.Err() != nil || !errors.Is(e, ErrSourceUnavailable) {
		return Candidate{}, fmt.Errorf("%s: %w", id, e)
	}
	accepted, e2 := r.source(next).Check(ctx, installed, floor, now)
	if e2 != nil {
		return Candidate{}, combineRouteError(id, e, next, e2)
	}
	return Candidate{accepted, next, r, next}, nil
}

// Start on the same origin that delivered the verified metadata. On a
// mirror transport/availability failure only, permit the official host to deliver the
// exact bytes described by that same manifest. Do not re-fetch metadata.
func (r *RoutedSource) Stage(ctx context.Context, c Candidate, privateDir string) (Staged, error) {
	if c.owner != r || c.Source != c.original || r.source(c.Source) == nil {
		return Staged{}, ErrInvalid
	}
	id := c.Source
	path, e := r.source(id).Stage(ctx, c.Manifest, privateDir)
	if e == nil {
		return Staged{path, id}, nil
	}
	next := OfficialSource
	if id != MirrorSource || ctx.Err() != nil || !errors.Is(e, ErrSourceUnavailable) {
		return Staged{}, fmt.Errorf("%s: %w", id, e)
	}
	path, e2 := r.source(next).Stage(ctx, c.Manifest, privateDir)
	if e2 != nil {
		return Staged{}, combineRouteError(id, e, next, e2)
	}
	return Staged{path, next}, nil
}

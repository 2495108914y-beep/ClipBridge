package update

import (
	"crypto/ecdsa"
	"net/http"
	"strings"
)

// Pre-tested paths for the published ClipBridge project only. These are not
// generic proxy/CDN URL templates or alternatives for other repositories.
const presetOfficialBase = "https://2495108914y-beep.github.io/ClipBridge"
const presetRawBase = "https://raw.githubusercontent.com/2495108914y-beep/ClipBridge/main/docs"
const presetGHProxyBase = "https://gh-proxy.org/" + presetRawBase

type MirrorPreset struct {
	ID, Label, Base string
	ThirdParty      bool
}

var availablePresets = [...]MirrorPreset{
	{"gh-proxy-org", "GH-Proxy.org（第三方加速）", presetGHProxyBase, true},
	{"github-raw", "GitHub Raw（官方备用）", presetRawBase, false},
}

// MirrorPresets is an offline list, not a route selection. Use the exact
// Base for prefill and only enable it after the user's explicit action.
func MirrorPresets() []MirrorPreset { return append([]MirrorPreset(nil), availablePresets[:]...) }

func lookupPreset(raw string) (MirrorPreset, bool) {
	raw = strings.TrimSuffix(strings.TrimSpace(raw), "/")
	for _, entry := range availablePresets {
		if raw == entry.Base {
			return entry, true
		}
	}
	return MirrorPreset{}, false
}

// NormalizeMirrorChoice preserves the ordinary one-segment mirror rules.
// Only the fixed, product-specific strings above go through a distinct
// adapter; there is no variable repository, destination host or nested URL.
func NormalizeMirrorChoice(raw string) (string, error) {
	if p, ok := lookupPreset(raw); ok {
		return p.Base, nil
	}
	return NormalizeMirror(raw)
}

func newPresetSource(officialBase string, preset MirrorPreset, target string, key *ecdsa.PublicKey, client *http.Client) (*Source, error) {
	official, e := publicationBase(officialBase)
	known, ok := lookupPreset(preset.Base)
	if e != nil || official != presetOfficialBase || !ok || known != preset || preset.Base != known.Base {
		return nil, ErrMirrorConfiguration
	}
	return sourceWithFixedBase(known.Base, target, key, client)
}

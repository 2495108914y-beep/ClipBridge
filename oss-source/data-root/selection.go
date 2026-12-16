// Versioned data-location policy independent of native Win32 calls.
package dataroot

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	LocatorName                = "data-location.v1.bin"
	IdentityName               = "identity.bin"
	StableUpdateFloor          = "update-floor.bin"
	StableMuteRecovery         = "temporary-output-mute.bin"
	StableLegacyOutputRecovery = "virtual-output.bin"
	locatorVersion             = 1
	maxLocatorPlain            = 4096
	maxLocatorSealed           = 32768
)

type ReaderVersion uint8

const (
	LegacyDefaultReader ReaderVersion = iota + 1
	LocatorV1Reader
)

var (
	ErrLocator   = errors.New("selected data location is unreadable or not supported")
	ErrIdentity  = errors.New("selected location has no valid ClipBridge identity for the current Windows user")
	ErrBusy      = errors.New("stop ClipBridge and its data writers before changing storage")
	ErrUnsafeACL = errors.New("the folder is not private and writable for the current Windows user")
	ErrStable    = errors.New("current user's stable local data location is unavailable")
)

type Placement struct {
	StableRoot, DataRoot string
	IsDefault            bool
	// Only an untouched default profile may be marked first-run. The app
	// must use its existing explicit initialization path, not generate a
	// new identity to paper over an unreadable populated/selected folder.
	FirstRun bool
}
type locator struct {
	Version int    `json:"version"`
	Mode    string `json:"mode"`
	Path    string `json:"path,omitempty"`
}

func encodeLocator(path string, defaultMode bool) ([]byte, error) {
	wire := locator{Version: locatorVersion, Mode: "default"}
	if !defaultMode {
		p, e := NormalizeLocalWindowsPath(path)
		if e != nil {
			return nil, e
		}
		wire.Mode, wire.Path = "custom", p
	} else if path != "" {
		return nil, ErrLocator
	}
	return json.Marshal(wire)
}
func decodeLocator(raw []byte) (locator, error) {
	var l locator
	if len(raw) == 0 || len(raw) > maxLocatorPlain || !utf8.Valid(raw) || json.Unmarshal(raw, &l) != nil || l.Version != locatorVersion {
		return locator{}, ErrLocator
	}
	var enc []byte
	var e error
	switch l.Mode {
	case "default":
		enc, e = encodeLocator(l.Path, true)
	case "custom":
		enc, e = encodeLocator(l.Path, false)
	default:
		return locator{}, ErrLocator
	}
	// The application emitted canonical locally protected metadata. Reject
	// versions, duplicate/unknown fields, whitespace and altered path alias.
	if e != nil || !bytes.Equal(enc, raw) {
		return locator{}, ErrLocator
	}
	return l, nil
}

func selectPlacement(stable string, reader ReaderVersion, locatorMayExist bool, plain []byte) (Placement, error) {
	root, e := NormalizeLocalWindowsPath(stable)
	if e != nil {
		return Placement{}, ErrStable
	}
	result := Placement{StableRoot: root, DataRoot: root, IsDefault: true}
	switch reader {
	case LegacyDefaultReader:
		// Older versions do not inspect the locator at all.
		return result, nil
	case LocatorV1Reader:
		if !locatorMayExist {
			return result, nil
		}
		l, e := decodeLocator(plain)
		if e != nil {
			return Placement{}, e
		}
		if l.Mode == "default" {
			return result, nil
		}
		if pathsOverlapWindows(root, l.Path) {
			return Placement{}, ErrLocator
		}
		result.DataRoot, result.IsDefault = l.Path, false
		return result, nil
	default:
		return Placement{}, ErrLocator
	}
}

// NormalizeLocalWindowsPath performs strict syntax validation only. Native
// checks separately prove volume, canonical final paths, owners and DACL.
func NormalizeLocalWindowsPath(raw string) (string, error) {
	if !utf8.ValidString(raw) || len(raw) < 4 || len(raw) > 2048 || strings.TrimSpace(raw) != raw {
		return "", ErrPath
	}
	// Accept an ordinary drive-rooted DOS path, not relative drives, UNC,
	// device paths, alternate streams/namespaces, or expanded variables.
	if !(raw[0] >= 'a' && raw[0] <= 'z' || raw[0] >= 'A' && raw[0] <= 'Z') || raw[1] != ':' || raw[2] != '\\' {
		return "", ErrPath
	}
	last := raw[len(raw)-1]
	if last == '\\' || len(utf16.Encode([]rune(raw))) > 240 {
		return "", ErrPath
	}
	for _, part := range strings.Split(raw[3:], "\\") {
		if !safeWindowsComponent(part) {
			return "", ErrPath
		}
	}
	return strings.ToUpper(raw[:1]) + raw[1:], nil
}
func safeWindowsComponent(p string) bool {
	if p == "" || p == "." || p == ".." || strings.HasSuffix(p, ".") || strings.HasSuffix(p, " ") ||
		strings.ContainsAny(p, `/:*?"<>|%`) {
		return false
	}
	for _, r := range p {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
			return false
		}
	}
	stem := strings.TrimRight(strings.SplitN(p, ".", 2)[0], " ")
	stem = strings.ToUpper(stem)
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return false
	}
	if strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT") {
		suffix := stem[3:]
		if suffix != "" && strings.Contains("¹²³123456789", suffix) && len([]rune(suffix)) == 1 {
			return false
		}
	}
	return true
}
func beneathWindows(root, p string) bool {
	if strings.EqualFold(root, p) {
		return true
	}
	// Add the separator before comparing so lowVolume2 is not under lowVolume.
	lowerRoot, lowerPath := strings.ToLower(strings.TrimSuffix(root, "\\")), strings.ToLower(p)
	return strings.HasPrefix(lowerPath, lowerRoot+"\\")
}
func pathsOverlapWindows(a, b string) bool { return beneathWindows(a, b) || beneathWindows(b, a) }

package main

import (
	"clipbridge.local/update"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"os"
	"strings"
	"testing"
)

func TestUpdateExplicitLinkBinding(t *testing.T) {
	// Generate ephemeral signing material in memory: no production secret
	// is read or checked in. Constructing Source makes no network request.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	raw := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub})
	cfg := base64.StdEncoding.EncodeToString(raw)
	if _, err = sourceWithWindowsBinding("https://release.fixture.invalid/ClipBridge", cfg); err != nil {
		t.Fatal(err)
	}
	for _, val := range []struct{ source, key string }{{"", cfg}, {"https://release.fixture.invalid", ""}, {"http://release.fixture.invalid", cfg}, {"https://release.fixture.invalid", "not-base64"}} {
		if origin, err := sourceWithWindowsBinding(val.source, val.key); err == nil || origin != nil {
			t.Fatal("unbound or malformed release source configured")
		}
	}
}
func TestReleaseLinkInjectionNoNetwork(t *testing.T) {
	wantOrigin := os.Getenv("CB_TEST_UPDATE_ORIGIN")
	if wantOrigin == "" {
		if windowsUpdateOrigin != "" || windowsUpdatePublic64 != "" {
			t.Skip("this test binary explicitly received release trust anchors")
		}
		if src, err := sourceWithWindowsBinding(windowsUpdateOrigin, windowsUpdatePublic64); err == nil || src != nil {
			t.Fatal("default source should be inactive")
		}
		return
	}
	if windowsUpdateOrigin != wantOrigin {
		t.Fatal("constructor did not receive the expected pinned origin")
	}
	key, err := base64.StdEncoding.DecodeString(windowsUpdatePublic64)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(key)
	if hex.EncodeToString(digest[:]) != os.Getenv("CB_TEST_UPDATE_PUBLIC_SHA256") {
		t.Fatal("public key binding differs")
	}
	if source, err := sourceWithWindowsBinding(windowsUpdateOrigin, windowsUpdatePublic64); err != nil || source == nil {
		t.Fatal("injected release source could not activate without network", err)
	}
	if src, err := windowsRoutedSource("", false); err != nil || src == nil {
		t.Fatal("injected direct route failed offline", err)
	}
	if src, err := windowsRoutedSource("https://downloads.fixture.net/ClipBridge", true); err != nil || src == nil {
		t.Fatal("injected custom mirror route failed offline", err)
	}
	if src, err := windowsRoutedSource("https://127.0.0.1/ClipBridge", true); err == nil || src != nil {
		t.Fatal("loopback literal accepted as mirror")
	}
	for _, preset := range update.MirrorPresets() {
		if src, err := windowsRoutedSource(preset.Base, true); err != nil || src == nil {
			t.Fatalf("verified preset %s failed offline constructor: %v", preset.ID, err)
		}
	}

}

func TestMirrorPresetsAreExactAndPrivacyLabelled(t *testing.T) {
	presets := update.MirrorPresets()
	if len(presets) != 2 || presets[0].ID != "gh-proxy-org" || !presets[0].ThirdParty ||
		presets[1].ID != "github-raw" || presets[1].ThirdParty {
		t.Fatal("wrong preset identities/privacy")
	}
	for _, p := range presets {
		if base, err := update.NormalizeMirrorChoice(p.Base + "/"); err != nil || base != p.Base {
			t.Fatalf("cannot normalize immutable preset %s: %v", p.ID, err)
		}
		if _, err := update.NormalizeMirrorChoice(p.Base + "/unexpected"); err == nil {
			t.Fatal("variable nested path in fixed preset")
		}
		foreign := strings.Replace(p.Base, "/ClipBridge/", "/OtherRepository/", 1)
		if _, err := update.NormalizeMirrorChoice(foreign); err == nil {
			t.Fatal("preset could target a different repository")
		}
	}
}

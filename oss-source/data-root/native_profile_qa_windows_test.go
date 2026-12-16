//go:build windows

package dataroot

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func qaIsolatedResolver(t *testing.T, stable string) *Resolver {
	t.Helper()
	// Resolve metadata/SIDs only. No reads/writes to real ClipBridge folders.
	r, e := CurrentUserResolver()
	if e != nil {
		t.Fatalf("Windows prerequisites unavailable: %v", e)
	}
	r.stable = stable
	return r
}
func qaMkPrivate(t *testing.T, r *Resolver, path string) {
	t.Helper()
	sid := r.user.String()
	sd, e := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + sid + ")")
	if e != nil {
		t.Fatal(e)
	}
	a := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	if e = windows.CreateDirectory(wide(path), &a); e != nil {
		t.Fatal(e)
	}
}
func qaWritePrivate(t *testing.T, r *Resolver, path string, b []byte) {
	t.Helper()
	f, e := r.privateNewFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if n, e := f.Write(b); e != nil || n != len(b) {
		f.Close()
		t.Fatalf("fixture write %v", e)
	}
	if e := f.Close(); e != nil {
		t.Fatal(e)
	}
}
func qaIdentity(t *testing.T, label string) []byte {
	t.Helper()
	k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	c := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}
	cert, e := x509.CreateCertificate(rand.Reader, c, c, &k.PublicKey, k)
	if e != nil {
		t.Fatal(e)
	}
	priv, e := x509.MarshalECPrivateKey(k)
	if e != nil {
		t.Fatal(e)
	}
	token := sha256.Sum256([]byte("fixture only: " + label))
	b, e := json.Marshal(struct{ Cert, Secret, Token []byte }{cert, priv, token[:]})
	if e != nil {
		t.Fatal(e)
	}
	defer clear(b)
	cipher, e := dpapi(b, true, 1<<20, nil)
	if e != nil {
		t.Fatal(e)
	}
	return cipher
}
func qaDigests(t *testing.T, root string, names []string) map[string][32]byte {
	t.Helper()
	out := make(map[string][32]byte, len(names))
	for _, n := range names {
		b, e := os.ReadFile(filepath.Join(root, n))
		if e != nil {
			t.Fatal(e)
		}
		out[n] = sha256.Sum256(b)
	}
	return out
}
func qaUnchanged(t *testing.T, dir string, before map[string][32]byte) {
	t.Helper()
	for name, want := range before {
		b, e := os.ReadFile(filepath.Join(dir, name))
		if e != nil || sha256.Sum256(b) != want {
			t.Fatalf("%s vanished or changed: %v", name, e)
		}
	}
}
func TestNativePreviewDPAPISelectRestartDefaultLegacyIsolation(t *testing.T) {
	if os.Getenv("CLIPBRIDGE_EPHEMERAL_NATIVE_QA") != "1" {
		t.Skip("requires an explicitly isolated Windows runner")
	}
	root := t.TempDir()
	// Never derive the synthetic stable path from a real LocalAppData record.
	stable, e := NormalizeLocalWindowsPath(filepath.Join(root, "qa-default"))
	if e != nil {
		t.Fatal(e)
	}
	custom, e := NormalizeLocalWindowsPath(filepath.Join(root, "qa-custom"))
	if e != nil {
		t.Fatal(e)
	}
	bad, e := NormalizeLocalWindowsPath(filepath.Join(root, "qa-invalid"))
	if e != nil {
		t.Fatal(e)
	}
	r := qaIsolatedResolver(t, stable)
	qaMkPrivate(t, r, stable)
	qaMkPrivate(t, r, custom)
	qaMkPrivate(t, r, bad)
	names := []string{IdentityName, "settings.json", "history-plain.txt", "history.bin", "relay-config.bin"}
	for _, f := range []struct{ dir, label string }{{stable, "synthetic default"}, {custom, "synthetic custom"}} {
		qaWritePrivate(t, r, filepath.Join(f.dir, IdentityName), qaIdentity(t, f.label))
		qaWritePrivate(t, r, filepath.Join(f.dir, "settings.json"), []byte("{}"))
		qaWritePrivate(t, r, filepath.Join(f.dir, "history-plain.txt"), []byte(f.label))
		for _, name := range []string{"history.bin", "relay-config.bin"} {
			cipher, e := dpapi([]byte("fixture only: "+f.label+name), true, 1<<20, nil)
			if e != nil {
				t.Fatal(e)
			}
			qaWritePrivate(t, r, filepath.Join(f.dir, name), cipher)
		}
	}
	qaWritePrivate(t, r, filepath.Join(bad, IdentityName), []byte("not a DPAPI blob"))
	stableInitial, customInitial := qaDigests(t, stable, names), qaDigests(t, custom, names)
	// Fixed root sentinels prove they aren't copied or changed.
	for _, n := range []string{StableUpdateFloor, StableMuteRecovery, StableLegacyOutputRecovery} {
		qaWritePrivate(t, r, filepath.Join(stable, n), []byte("fixture only stable sidecar: "+n))
		stableInitial[n] = qaDigests(t, stable, []string{n})[n]
	}
	base, e := r.Resolve(LocatorV1Reader)
	if e != nil || !base.IsDefault || base.FirstRun || base.DataRoot != stable {
		t.Fatalf("initial default policy: %+v %v", base, e)
	}
	apply := func(r *Resolver, f func(*SelectionSession) error) error {
		return r.WithExclusive(func() (func(), error) { return func() {}, nil }, f)
	}
	if e = apply(r, func(s *SelectionSession) error { return s.UseExisting(custom) }); e != nil {
		t.Fatalf("existing same-user private profile was not selected: %v", e)
	}
	activeLocator, e := os.ReadFile(filepath.Join(stable, LocatorName))
	if e != nil || len(activeLocator) == 0 || bytes.Contains(activeLocator, []byte(custom)) {
		t.Fatalf("locator not protected: %v", e)
	}
	// Construct a fresh production resolver the same way a new process does,
	// but keep its known stable directory bound to the synthetic temp path.
	r = qaIsolatedResolver(t, stable)
	p, e := r.Resolve(LocatorV1Reader)
	if e != nil || p.IsDefault || p.FirstRun || p.DataRoot != custom || p.StableRoot != stable {
		t.Fatalf("reopen selected profile: %+v %v", p, e)
	}
	legacy, e := r.Resolve(LegacyDefaultReader)
	if e != nil || !legacy.IsDefault || legacy.DataRoot != stable {
		t.Fatalf("older-reader policy: %+v %v", legacy, e)
	}
	// Model an older app writing a known file at its default target. This is
	// not a launch of the old binary and doesn't touch OS clipboard/GUI.
	if e = os.WriteFile(filepath.Join(legacy.DataRoot, "settings.json"), []byte("{\"legacyFixture\":true}"), 0600); e != nil {
		t.Fatal(e)
	}
	stableInitial["settings.json"] = qaDigests(t, stable, []string{"settings.json"})["settings.json"]
	qaUnchanged(t, custom, customInitial)
	if e = apply(r, func(s *SelectionSession) error { return s.UseExisting(bad) }); e == nil {
		t.Fatal("invalid protected identity selected")
	}
	after, e := os.ReadFile(filepath.Join(stable, LocatorName))
	if e != nil || !bytes.Equal(activeLocator, after) {
		t.Fatalf("failed select changed locator: %v", e)
	}
	qaUnchanged(t, stable, stableInitial)
	qaUnchanged(t, custom, customInitial)
	if e = apply(r, func(s *SelectionSession) error { return s.UseDefault() }); e != nil {
		t.Fatal(e)
	}
	r = qaIsolatedResolver(t, stable)
	p, e = r.Resolve(LocatorV1Reader)
	if e != nil || !p.IsDefault || p.FirstRun || p.DataRoot != stable {
		t.Fatalf("reopen old default: %+v %v", p, e)
	}
	qaUnchanged(t, stable, stableInitial)
	qaUnchanged(t, custom, customInitial)
}

package update

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

var testNow = time.Now().Truncate(time.Second)
var testAsset = []byte("Not an installer; ClipBridge synthetic update payload.\n")

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	return key
}
func signed(t *testing.T, k *ecdsa.PrivateKey, target string, build, expires int64, artifact []byte) []byte {
	t.Helper()
	hash := sha256.Sum256(artifact)
	raw := []byte(fmt.Sprintf("CBU1\nproduct=clipbridge\ntrack=stable\ntarget=%s\nversion=1.7.0\nbuild=%d\npublished=%d\nexpires=%d\nsize=%d\nsha256=%x\n",
		target, build, testNow.Unix()-600, expires, len(artifact), hash))
	digest := sha256.Sum256(raw)
	sig, e := ecdsa.SignASN1(rand.Reader, k, digest[:])
	if e != nil {
		t.Fatal(e)
	}
	return append(raw, []byte("sig="+base64.RawURLEncoding.EncodeToString(sig)+"\n")...)
}

func TestSignaturesVersionsExpiryAndFloor(t *testing.T) {
	k := newKey(t)
	good := signed(t, k, WindowsTarget, 1070000, testNow.Unix()+3600, testAsset)
	m, e := Verify(good, &k.PublicKey, WindowsTarget, 1060000, Floor{}, testNow)
	if e != nil {
		t.Fatal(e)
	}
	if e = CheckArtifact(bytes.NewReader(testAsset), m); e != nil {
		t.Fatal(e)
	}
	forgedManifest := m
	forgedManifest.Digest = sha256.Sum256([]byte("modified"))
	if e = CheckArtifact(bytes.NewReader([]byte("modified")), forgedManifest); !errors.Is(e, ErrIntegrity) {
		t.Fatal(e)
	}
	for _, tt := range []struct {
		label     string
		raw       []byte
		target    string
		installed int64
		floor     Floor
		now       time.Time
		want      error
	}{
		{"mutated byte", bytes.Replace(good, []byte("1.7.0"), []byte("1.7.1"), 1), WindowsTarget, 0, Floor{}, testNow, ErrSignature},
		{"updates are not generic downloads", good, AndroidTarget, 0, Floor{}, testNow, ErrInvalid},
		{"version already installed", good, WindowsTarget, 1070000, Floor{}, testNow, ErrCurrent},
		{"version lower than installed", good, WindowsTarget, 1070001, Floor{}, testNow, ErrRollback},
		{"bad leading zero", bytes.Replace(good, []byte("build=1070000"), []byte("build=01070000"), 1), WindowsTarget, 0, Floor{}, testNow, ErrInvalid},
		{"duplicate field", bytes.Replace(good, []byte("version="), []byte("target=windows-x64\nversion="), 1), WindowsTarget, 0, Floor{}, testNow, ErrInvalid},
		{"CRLF", bytes.ReplaceAll(good, []byte("\n"), []byte("\r\n")), WindowsTarget, 0, Floor{}, testNow, ErrInvalid},
		{"expiration", good, WindowsTarget, 0, Floor{}, testNow.Add(time.Hour), ErrClock},
		{"published too far ahead", good, WindowsTarget, 0, Floor{}, testNow.Add(-16 * time.Minute), ErrClock},
		{"feed advertised earlier", good, WindowsTarget, 0, Floor{Build: 1070001}, testNow, ErrRollback},
		{"signed conflict for same build", signed(t, k, WindowsTarget, 1070000, testNow.Unix()+3600, []byte("other bytes")), WindowsTarget, 0, m.NextFloor(), testNow, ErrRollback},
		{"oversized metadata", append(append([]byte{}, good...), bytes.Repeat([]byte("Z"), MaxManifest)...), WindowsTarget, 0, Floor{}, testNow, ErrInvalid},
		{"signed Windows package cannot substitute Android",
			signed(t, k, AndroidTarget, 1070000, testNow.Unix()+3600, testAsset), WindowsTarget, 0, Floor{}, testNow, ErrInvalid},
	} {
		t.Run(tt.label, func(t *testing.T) {
			_, e := Verify(tt.raw, &k.PublicKey, tt.target, tt.installed, tt.floor, tt.now)
			if !errors.Is(e, tt.want) {
				t.Fatalf("got %v want %v", e, tt.want)
			}
		})
	}
	if _, e = Verify(good, &newKey(t).PublicKey, WindowsTarget, 0, Floor{}, testNow); !errors.Is(e, ErrSignature) {
		t.Fatal(e)
	}
	renewed := signed(t, k, WindowsTarget, 1070000, testNow.Unix()+7200, testAsset)
	if _, e = Verify(renewed, &k.PublicKey, WindowsTarget, 0, m.NextFloor(), testNow); e != nil {
		t.Fatal(e)
	}
	for _, blob := range [][]byte{testAsset[:len(testAsset)-1], append(append([]byte{}, testAsset...), 0), bytes.Repeat([]byte{'x'}, len(testAsset))} {
		if e = CheckArtifact(bytes.NewReader(blob), m); !errors.Is(e, ErrIntegrity) {
			t.Fatal(e)
		}
	}
}
func TestSignedBytesHandoffIsDetachedAndStillRequiresVerification(t *testing.T) {
	k := newKey(t)
	original := signed(t, k, WindowsTarget, 10801, testNow.Unix()+3600, testAsset)
	want := append([]byte(nil), original...)
	m, err := Verify(original, &k.PublicKey, WindowsTarget, 10800, Floor{}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	original[0] ^= 1
	first := m.SignedBytes()
	if !bytes.Equal(want, first) {
		t.Fatal("wire proof changed with caller input")
	}
	first[len(first)-3] ^= 1
	if _, err = Verify(first, &k.PublicKey, WindowsTarget, 10800, m.NextFloor(), testNow); err == nil {
		t.Fatal("mutated handed-off signature was accepted")
	}
	if _, err = Verify(m.SignedBytes(), &k.PublicKey, WindowsTarget, 10800, m.NextFloor(), testNow); err != nil {
		t.Fatal(err)
	}
	m.Version = "9.0.0"
	if m.SignedBytes() != nil {
		t.Fatal("detached proof served from mutated manifest")
	}
}
func TestTLSNoRedirectSizeFailureCleanupAndNormalStage(t *testing.T) {
	k := newKey(t)
	fixture := signed(t, k, AndroidTarget, 1070000, testNow.Unix()+3600, testAsset)
	var mode atomic.Int32
	var destinations atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/updates/stable/android.cbu":
			if mode.Load() == 3 {
				w.Header().Set("Location", "/trap")
				w.WriteHeader(302)
				return
			}
			w.Write(fixture)
		case "/releases/stable/1070000/ClipBridge-Android.apk":
			if mode.Load() == 1 {
				w.Write(bytes.Repeat([]byte{'j'}, len(testAsset)))
				return
			}
			if mode.Load() == 2 {
				w.Header().Set("Content-Encoding", "gzip")
				w.Write(testAsset)
				return
			}
			if mode.Load() == 4 {
				w.Header().Set("Location", "/trap")
				w.WriteHeader(307)
				return
			}
			w.Write(testAsset)
		case "/trap":
			destinations.Add(1)
			w.Write(testAsset)
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	source, e := newSource(s.URL, AndroidTarget, &k.PublicKey, s.Client())
	if e != nil {
		t.Fatal(e)
	}
	for _, origin := range []string{"http://example.com", "https://a.test/path/subpath", "https://a.test?x=y", "https://user@a.test", "https://a.test#anchor"} {
		if _, e := newSource(origin, AndroidTarget, &k.PublicKey, s.Client()); !errors.Is(e, ErrFetch) {
			t.Fatal(origin, e)
		}
	}
	ctx := context.Background()
	m, e := source.Check(ctx, 0, Floor{}, testNow)
	if e != nil {
		t.Fatal(e)
	}
	cache := t.TempDir()
	path, e := source.Stage(ctx, m, cache)
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(b, testAsset) {
		t.Fatal(e)
	}
	for _, v := range []int32{1, 2, 4} {
		mode.Store(v)
		if _, e := source.Stage(ctx, m, cache); e == nil {
			t.Fatal("asset unexpectedly accepted", v)
		}
		files, e := os.ReadDir(cache)
		if e != nil || len(files) != 1 {
			t.Fatal("bad download was left in cache")
		}
	}
	mode.Store(3)
	if _, e := source.Check(ctx, 0, Floor{}, testNow); !errors.Is(e, ErrFetch) {
		t.Fatal(e)
	}
	if destinations.Load() != 0 {
		t.Fatal("unexpected redirect follow")
	}
	m.Build++
	if _, e := source.Stage(ctx, m, cache); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
}

func TestProjectPagesBaseKeepsBothRequestsUnderFixedPrefix(t *testing.T) {
	key := newKey(t)
	metadata := signed(t, key, WindowsTarget, 1070000, testNow.Unix()+3600, testAsset)
	var reqs atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected user authentication in update request")
		}
		switch r.URL.Path {
		case "/clipbridge/updates/stable/windows-x64.cbu":
			w.Header().Set("Set-Cookie", "unused=test")
			w.Write(metadata)
		case "/clipbridge/releases/stable/1070000/ClipBridge-Windows-x64.exe":
			w.Write(testAsset)
		default:
			t.Errorf("escaped prefix: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	for _, suffix := range []string{"/clipbridge", "/clipbridge/"} {
		source, e := newSource(s.URL+suffix, WindowsTarget, &key.PublicKey, s.Client())
		if e != nil {
			t.Fatal(e)
		}
		m, e := source.Check(context.Background(), 1060000, Floor{}, testNow)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = source.Stage(context.Background(), m, t.TempDir()); e != nil {
			t.Fatal(e)
		}
	}
	if reqs.Load() != 4 {
		t.Fatal("incomplete release flow")
	}
	for _, bad := range []string{"/clipbridge/..", "/clipbridge//", "//clipbridge", "/clipbridge/other", "/%63lipbridge", "/clipbridge%2F", "/a%5Cb", "/./", "/../", "/clipbridge?", "/clipbridge#", "/clipbridge?x=1", "/%2E%2E"} {
		if _, e := newSource(s.URL+bad, WindowsTarget, &key.PublicKey, s.Client()); !errors.Is(e, ErrFetch) {
			t.Fatalf("accepted %q", bad)
		}
	}
}

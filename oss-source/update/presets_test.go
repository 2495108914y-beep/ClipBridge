package update

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestPresetExactPreFillDoesNotRelaxCustomURLs(t *testing.T) {
	p := MirrorPresets()
	if len(p) != 2 || p[0].ID != "gh-proxy-org" || !p[0].ThirdParty || p[1].ID != "github-raw" || p[1].ThirdParty {
		t.Fatal(p)
	}
	p[0].Base = "https://changed.invalid"
	if MirrorPresets()[0].Base != presetGHProxyBase {
		t.Fatal("list mutated product whitelist")
	}
	for _, v := range MirrorPresets() {
		normalized, e := NormalizeMirrorChoice(" " + v.Base + "/ ")
		if e != nil || normalized != v.Base {
			t.Fatal(v, normalized, e)
		}
		if _, e = NormalizeMirror(v.Base); !errors.Is(e, ErrMirrorConfiguration) {
			t.Fatal(e)
		}
		if _, e = NewSource(v.Base, AndroidTarget, &newKey(t).PublicKey); !errors.Is(e, ErrFetch) {
			t.Fatal(e)
		}
		if _, e = NewRoutedSource("https://example.com/Other", v.Base, AndroidTarget, &newKey(t).PublicKey, true); !errors.Is(e, ErrMirrorConfiguration) {
			t.Fatal(e)
		}
	}
	for _, bad := range []string{
		strings.Replace(presetGHProxyBase, "gh-proxy.org", "gh-proxy.com", 1),
		strings.Replace(presetGHProxyBase, "gh-proxy.org", "gh-proxy.org.evil.com", 1),
		strings.Replace(presetGHProxyBase, "2495108914y-beep", "attacker", 1),
		strings.Replace(presetGHProxyBase, "/main/", "/other/", 1),
		presetGHProxyBase + "//", presetGHProxyBase + "?dest=https://example.com", presetGHProxyBase + "/../docs",
		presetRawBase + "/releases", "https://cdn.jsdelivr.net/gh/2495108914y-beep/ClipBridge@main/docs",
	} {
		if _, e := NormalizeMirrorChoice(bad); !errors.Is(e, ErrMirrorConfiguration) {
			t.Fatalf("accepted modified preset %q: %v", bad, e)
		}
	}
	if normal, e := NormalizeMirrorChoice("https://CDN.example.com:443/clipbridge/"); e != nil || normal != "https://cdn.example.com/clipbridge" {
		t.Fatal(normal, e)
	}
}

type presetRoundTripper func(*http.Request) (*http.Response, error)

func (r presetRoundTripper) RoundTrip(q *http.Request) (*http.Response, error) { return r(q) }

func TestPresetExactOnWireShapeNoNetwork(t *testing.T) {
	key := newKey(t)
	tracking := []string{}
	for _, target := range []string{WindowsTarget, AndroidTarget} {
		for _, preset := range MirrorPresets() {
			tracking = nil
			route, e := NewRoutedSource(presetOfficialBase+"/", preset.Base, target, &key.PublicKey, true)
			if e != nil || route.mirror.base != preset.Base {
				t.Fatal(route, e)
			}
			inactive, e := NewRoutedSource(presetOfficialBase, preset.Base, target, &key.PublicKey, false)
			if e != nil || inactive.mirror != nil {
				t.Fatal(inactive, e)
			}
			approved := signed(t, key, target, 1070000, testNow.Unix()+3600, testAsset)
			capturedClient := &http.Client{Transport: presetRoundTripper(func(q *http.Request) (*http.Response, error) {
				if q.Header.Get("Cookie") != "" || q.Header.Get("Authorization") != "" || q.URL.RawQuery != "" || q.URL.User != nil || q.Method != http.MethodGet {
					t.Fatalf("unexpected request fields: %#v", q)
				}
				tracking = append(tracking, q.URL.String())
				body := testAsset
				if strings.HasSuffix(q.URL.Path, ".cbu") {
					body = approved
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}, nil
			})}
			route.mirror, e = newPresetSource(presetOfficialBase, preset, target, &key.PublicKey, capturedClient)
			if e != nil {
				t.Fatal(e)
			}
			candidate, e := route.Check(context.Background(), 0, Floor{}, testNow)
			if e != nil || candidate.Source != MirrorSource {
				t.Fatal(candidate, e)
			}
			got, e := route.Stage(context.Background(), candidate, t.TempDir())
			if e != nil || got.Source != MirrorSource {
				t.Fatal(got, e)
			}
			want := []string{preset.Base + "/updates/stable/" + target + ".cbu", preset.Base + candidate.Manifest.ArtifactPath()}
			if !reflect.DeepEqual(tracking, want) {
				t.Fatal(tracking, want)
			}
			u, _ := url.Parse(preset.Base)
			if (preset.ThirdParty && u.Host != "gh-proxy.org") || (!preset.ThirdParty && u.Host != "raw.githubusercontent.com") {
				t.Fatal(u)
			}
			for _, bad := range []string{
				"/https://attacker.test/a", "/updates/stable/android.cbu?next=evil", "/releases/stable/01/ClipBridge-Android.apk",
				"/releases/stable/1070000/ClipBridge-Android.apk?ref=x", "/releases/stable/1070000/../ClipBridge-Windows-x64.exe",
			} {
				if _, e = route.mirror.read(context.Background(), bad); !errors.Is(e, ErrFetch) {
					t.Fatal(bad, e)
				}
			}
			if len(tracking) != 2 {
				t.Fatal("unexpected nested destination")
			}
		}
	}
}

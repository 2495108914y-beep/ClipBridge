package update

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestNormalizeMirrorFixedHTTPS(t *testing.T) {
	for _, tt := range []struct{ raw, want string }{
		{"", ""}, {"  https://MIRROR.Example.com:443/clipbridge/  ", "https://mirror.example.com/clipbridge"},
		{"https://releases.mirror.cn/", "https://releases.mirror.cn"},
	} {
		got, e := NormalizeMirror(tt.raw)
		if e != nil || got != tt.want {
			t.Fatal(tt, got, e)
		}
	}
	for _, v := range []string{
		"http://mirror.example.com", "https://mirrors.example.com:9443", "https://mirror.example.com:", "https://mirror.example.com:0443",
		"https://127.0.0.1", "https://[::1]", "https://mirror", "https://host.local", "https://localhost.localdomain/repo",
		"https://home.arpa", "https://xyz.onion", "https://mirror.internal", "https://user@mirror.example.com",
		"https://mirror.example.com/content/other", "https://mirror.example.com/../", "https://mirror.example.com/abc%2fdef",
		"https://mirror.example.com/?x=1", "https://mirror.example.com/#fragment", "https://mirror.example.com./", "https://10.2.1.5:443",
	} {
		if _, e := NormalizeMirror(v); !errors.Is(e, ErrMirrorConfiguration) {
			t.Fatalf("accepted %s: %v", v, e)
		}
	}
}

func TestMirrorFallbackNeverHidesIdentityOrIntegrity(t *testing.T) {
	key := newKey(t)
	valid := signed(t, key, AndroidTarget, 1070000, testNow.Unix()+3600, testAsset)
	tampered := bytes.Replace(valid, []byte("version=1.7.0"), []byte("version=1.8.0"), 1)
	stale := signed(t, key, AndroidTarget, 1050000, testNow.Unix()+3600, testAsset)
	latestFloor := Floor{Build: 1060000}
	var mu sync.Mutex
	var requests []string
	var scenario string
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		from, kind := parts[0], parts[1]
		requests = append(requests, from+"-"+kind)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credentials attached to anonymous update request")
		}
		if kind == "updates" {
			if from == "mirror" {
				switch scenario {
				case "metadata404", "officialStageNoPingPong":
					w.WriteHeader(http.StatusNotFound)
					return
				case "offline":
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				case "bad signature":
					w.Write(tampered)
					return
				case "rollback":
					w.Write(stale)
					return
				case "redirect":
					w.Header().Set("Location", "/official/updates/stable/android.cbu")
					w.WriteHeader(302)
					return
				case "auth denied":
					w.WriteHeader(401)
					return
				}
			} else if scenario == "offline" {
				w.WriteHeader(503)
				return
			}
			w.Write(valid)
			return
		}
		if from == "mirror" {
			if scenario == "asset missing" {
				w.WriteHeader(404)
				return
			}
			if scenario == "asset altered" {
				w.Write(bytes.Repeat([]byte{'!'}, len(testAsset)))
				return
			}
			if scenario == "asset truncated" {
				w.Header().Set("Content-Length", fmt.Sprint(len(testAsset)))
				w.Write(testAsset[:5])
				return
			}
		} else if scenario == "officialStageNoPingPong" {
			w.WriteHeader(503)
			return
		}
		w.Write(testAsset)
	}))
	defer s.Close()
	newRoutes := func(mirror bool) *RoutedSource {
		off, e := newSource(s.URL+"/official", AndroidTarget, &key.PublicKey, s.Client())
		if e != nil {
			t.Fatal(e)
		}
		route := &RoutedSource{official: off}
		if mirror {
			route.mirror, e = newSource(s.URL+"/mirror", AndroidTarget, &key.PublicKey, s.Client())
			if e != nil {
				t.Fatal(e)
			}
		}
		return route
	}
	for _, tt := range []struct {
		scenario     string
		mirror       bool
		check, stage RouteID
		wantError    error
		seq          string
	}{
		{"direct", false, OfficialSource, OfficialSource, nil, "official-updates,official-releases"},
		{"preferred", true, MirrorSource, MirrorSource, nil, "mirror-updates,mirror-releases"},
		{"metadata404", true, OfficialSource, OfficialSource, nil, "mirror-updates,official-updates,official-releases"},
		{"asset missing", true, MirrorSource, OfficialSource, nil, "mirror-updates,mirror-releases,official-releases"},
		{"asset altered", true, MirrorSource, "", ErrIntegrity, "mirror-updates,mirror-releases"},
		{"asset truncated", true, MirrorSource, "", ErrIntegrity, "mirror-updates,mirror-releases"},
		{"bad signature", true, "", "", ErrSignature, "mirror-updates"},
		{"rollback", true, "", "", ErrRollback, "mirror-updates"},
		{"redirect", true, "", "", ErrFetch, "mirror-updates"},
		{"auth denied", true, "", "", ErrFetch, "mirror-updates"},
		{"offline", true, "", "", ErrSourceUnavailable, "mirror-updates,official-updates"},
		{"officialStageNoPingPong", true, OfficialSource, "", ErrSourceUnavailable, "mirror-updates,official-updates,official-releases"},
	} {
		t.Run(tt.scenario, func(t *testing.T) {
			mu.Lock()
			scenario = tt.scenario
			requests = nil
			mu.Unlock()
			route := newRoutes(tt.mirror)
			cand, e := route.Check(context.Background(), 1060000, latestFloor, testNow)
			if cand.Source != tt.check {
				t.Fatalf("check source=%q want %q error=%v", cand.Source, tt.check, e)
			}
			if e == nil {
				result, err := route.Stage(context.Background(), cand, t.TempDir())
				e = err
				if result.Source != tt.stage {
					t.Fatalf("stage source=%q want %q error=%v", result.Source, tt.stage, e)
				}
				if result.Path != "" {
					altered := cand
					altered.Source = alternate(cand.Source)
					if _, err = route.Stage(context.Background(), altered, t.TempDir()); !errors.Is(err, ErrInvalid) {
						t.Fatal(err)
					}
				}
			}
			if !errors.Is(e, tt.wantError) {
				t.Fatalf("got %v want %v", e, tt.wantError)
			}
			mu.Lock()
			sequence := strings.Join(requests, ",")
			mu.Unlock()
			if sequence != tt.seq {
				t.Fatalf("network attempts=%q want %q", sequence, tt.seq)
			}
		})
	}
	t.Run("untrusted TLS cert must not fall back", func(t *testing.T) {
		mu.Lock()
		requests = nil
		mu.Unlock()
		route := newRoutes(false)
		var e error
		route.mirror, e = NewSource(s.URL+"/mirror", AndroidTarget, &key.PublicKey)
		if e != nil {
			t.Fatal(e)
		}
		_, e = route.Check(context.Background(), 1060000, latestFloor, testNow)
		if e == nil || errors.Is(e, ErrSourceUnavailable) {
			t.Fatalf("unsafe TLS fallback: %v", e)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(requests) != 0 {
			t.Fatal(fmt.Sprint(requests))
		}
	})
}

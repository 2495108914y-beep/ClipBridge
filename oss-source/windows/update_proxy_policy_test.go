package main

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"clipbridge.local/update"
)

func TestWindowsProxyPolicy(t *testing.T) {
	target, _ := url.Parse("https://owner.github.io/ClipBridge/updates/stable/windows-x64.cbu")
	for _, tc := range []struct {
		name    string
		cfg     updateProxySettings
		pac     updatePACResult
		pacErr  error
		calls   int
		want    string
		wantErr error
	}{
		{name: "disabled"},
		{name: "loopback", cfg: updateProxySettings{manual: "127.0.0.1:7890"}, want: "http://127.0.0.1:7890"},
		{name: "https-select", cfg: updateProxySettings{manual: "http=first:8080;https=127.0.0.1:7891"}, want: "http://127.0.0.1:7891"},
		{name: "explicit-proxy-tls", cfg: updateProxySettings{manual: "https://proxy.example.com:8443/"}, want: "https://proxy.example.com:8443"},
		{name: "manual-before-wpad", cfg: updateProxySettings{auto: true, manual: "127.0.0.1:7890"}, want: "http://127.0.0.1:7890"},
		{name: "matching-bypass", cfg: updateProxySettings{manual: "proxy.example.com:3128", bypass: "*.github.io:443;<local>"}},
		{name: "different-port", cfg: updateProxySettings{manual: "proxy.example.com:3128", bypass: "*.github.io:80;<local>"}, want: "http://proxy.example.com:3128"},
		{name: "explicit-pac", cfg: updateProxySettings{auto: true, pac: "https://admin.example.com/w.pac", manual: "127.0.0.1:7890"}, pac: updatePACResult{proxy: "PROXY 127.0.0.1:10809; DIRECT"}, calls: 1, want: "http://127.0.0.1:10809"},
		{name: "pac-direct", cfg: updateProxySettings{pac: "https://admin.example.com/w.pac"}, pac: updatePACResult{direct: true}, calls: 1},
		{name: "pac-fail-no-direct", cfg: updateProxySettings{pac: "https://admin.example.com/w.pac", manual: "127.0.0.1:7890"}, pacErr: update.ErrProxyTimeout, calls: 1, wantErr: update.ErrProxyTimeout},
		{name: "pac-unconfigured-not-found", cfg: updateProxySettings{auto: true}, pacErr: errNoWPAD, calls: 1},
		{name: "pac-file-not-found-is-failure", cfg: updateProxySettings{pac: "https://admin.example.com/w.pac"}, pacErr: errNoWPAD, calls: 1, wantErr: errNoWPAD},
		{name: "no-proxy-credentials", cfg: updateProxySettings{manual: "http://secret:secret@127.0.0.1:7890"}, wantErr: update.ErrProxyConfiguration},
		{name: "no-proxy-http-only", cfg: updateProxySettings{manual: "http=proxy.example.com:8080"}, wantErr: update.ErrProxyConfiguration},
		{name: "invalid-proxy-not-direct", cfg: updateProxySettings{manual: "socks5://proxy.example.com:1080"}, wantErr: update.ErrProxyConfiguration},
		{name: "no-unspecified", cfg: updateProxySettings{manual: "0.0.0.0:7890"}, wantErr: update.ErrProxyConfiguration},
		{name: "no-query", cfg: updateProxySettings{manual: "http://localhost:7890?secret.stub=x"}, wantErr: update.ErrProxyConfiguration},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := 0
			got, err := proxyForUpdate(context.Background(), target, tc.cfg, func(_ context.Context, u *url.URL, pac string) (updatePACResult, error) {
				called++
				if u.String() != target.String() || pac != tc.cfg.pac {
					t.Fatalf("wrong per-resource PAC arguments")
				}
				return tc.pac, tc.pacErr
			})
			if called != tc.calls || !errors.Is(err, tc.wantErr) {
				t.Fatalf("calls=%d error=%v", called, err)
			}
			out := ""
			if got != nil {
				out = got.String()
			}
			if out != tc.want {
				t.Fatalf("unexpected proxy %q", out)
			}
		})
	}
}

func TestMalformedUpdateTargetNeverConsultsSystemProxy(t *testing.T) {
	u, _ := url.Parse("http://example.com/")
	_, err := proxyForUpdate(context.Background(), u, updateProxySettings{auto: true}, func(context.Context, *url.URL, string) (updatePACResult, error) {
		t.Fatal("proxy consulted for a non-HTTPS target")
		return updatePACResult{}, nil
	})
	if !errors.Is(err, update.ErrProxyConfiguration) {
		t.Fatalf("unexpected %v", err)
	}
}

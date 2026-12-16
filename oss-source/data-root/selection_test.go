package dataroot

import (
	"errors"
	"strings"
	"testing"
)

func TestWindowsCandidatePathsDoNotNormalizeUnsafeAliases(t *testing.T) {
	for _, tt := range []struct{ in, out string }{
		{`d:\剪桥\数据`, `D:\剪桥\数据`}, {`C:\Users\me\Personal Folder`, `C:\Users\me\Personal Folder`},
	} {
		got, e := NormalizeLocalWindowsPath(tt.in)
		if e != nil || got != tt.out {
			t.Fatal(tt, got, e)
		}
	}
	for _, raw := range []string{
		"", "  ", `C:`, `D:..`, `C:relative`, `C:\`, `D:\data\`, `D:\data\.`, `D:\logs\..\data`,
		`D:\data.`, `D:\space \hello`, `\\server\share\dir`, `\\?\C:\data`, `\\?\UNC\server\share`, `\\.\C:\data`,
		`C:\My dir:stream`, `D:\NUL.txt\data`, `D:\COM²\hello`, `D:\LPT3.in`, `D:\con \next`,
		`D:\.. \next`, `D:\%USERPROFILE%\wrong`, "D:\\x\u202eexe", "D:\\x\x00a",
		`D:\` + strings.Repeat("家", 240), `D:\` + strings.Repeat("🫧", 120),
	} {
		if _, e := NormalizeLocalWindowsPath(raw); !errors.Is(e, ErrPath) {
			t.Errorf("unsafe alias accepted %q: %v", raw, e)
		}
	}
}

func TestVersionedLocationDefaultCompatibilityAndCorruption(t *testing.T) {
	stable := `C:\Users\Me\AppData\Local\ClipBridge`
	selection := `D:\Private\ClipBridge`
	raw, e := encodeLocator(selection, false)
	if e != nil {
		t.Fatal(e)
	}
	current, e := selectPlacement(stable, LocatorV1Reader, true, raw)
	if e != nil || current.DataRoot != selection || current.StableRoot != stable || current.IsDefault {
		t.Fatal(current, e)
	}
	prior, e := selectPlacement(stable, LegacyDefaultReader, true, raw)
	if e != nil || !prior.IsDefault || prior.StableRoot != stable || prior.DataRoot != stable {
		t.Fatal(prior, e)
	}
	absent, e := selectPlacement(stable, LocatorV1Reader, false, nil)
	if e != nil || absent.DataRoot != stable || !absent.IsDefault {
		t.Fatal(absent, e)
	}
	for _, bad := range [][]byte{
		nil, []byte("invalid"), []byte(`{"version":9,"mode":"default"}`), []byte(`{"version":1,"mode":"unknown"}`),
		[]byte(`{"version":1,"mode":"default","path":"D:\\stale"}`),
		[]byte(`{"version":1,"mode":"custom","path":""}`),
		[]byte(`{"version":1,"version":1,"mode":"default"}`),
		append(append([]byte{}, raw...), ' '),
		[]byte(`{"version":1,"mode":"custom","path":"D:\\add","foreign":0}`),
	} {
		out, e := selectPlacement(stable, LocatorV1Reader, true, bad)
		if !errors.Is(e, ErrLocator) || out.DataRoot != "" {
			t.Fatalf("unsafe fallback for %s: %+v %v", bad, out, e)
		}
		old, e := selectPlacement(stable, LegacyDefaultReader, true, bad)
		if e != nil || old.DataRoot != stable {
			t.Fatal("legacy behavior changed", e)
		}
	}
	if _, e := selectPlacement(stable, ReaderVersion(44), false, nil); !errors.Is(e, ErrLocator) {
		t.Fatal("unknown reader assumed default")
	}
	for _, op := range []string{strings.ToLower(stable), stable + `\nested`, `C:\Users\Me\AppData\Local`} {
		b, e := encodeLocator(op, false)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = selectPlacement(stable, LocatorV1Reader, true, b); !errors.Is(e, ErrLocator) {
			t.Fatal(op, e)
		}
	}
	also := stable + "-elsewhere"
	b, e := encodeLocator(also, false)
	if e != nil {
		t.Fatal(e)
	}
	if p, e := selectPlacement(stable, LocatorV1Reader, true, b); e != nil || p.DataRoot != also {
		t.Fatal("side-by-side folder mistaken for descendant", p, e)
	}
	def, e := encodeLocator("", true)
	if e != nil {
		t.Fatal(e)
	}
	if p, e := selectPlacement(stable, LocatorV1Reader, true, def); e != nil || !p.IsDefault {
		t.Fatal(p, e)
	}
}

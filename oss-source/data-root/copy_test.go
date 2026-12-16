package dataroot

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func put(t *testing.T, d, n, v string) {
	t.Helper()
	if e := os.WriteFile(filepath.Join(d, n), []byte(v), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestCopiesSelectedBytesAndNeverDeletesOriginal(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	put(t, a, "identity.bin", "synthetic dpapi")
	put(t, a, "history-plain.txt", "synthetic history")
	for _, n := range []string{"temporary-output-mute.bin", "update-floor.bin", "unexpected.exe"} {
		put(t, a, n, "excluded")
	}
	did := false
	err := CopyToEmpty(a, b, Options{Commit: func(x, y string) error { did = x == a && y == b; return nil }})
	if err != nil || !did {
		t.Fatal(err, did)
	}
	for _, n := range []string{"identity.bin", "history-plain.txt"} {
		x, e := os.ReadFile(filepath.Join(a, n))
		y, f := os.ReadFile(filepath.Join(b, n))
		if e != nil || f != nil || string(x) != string(y) {
			t.Fatal(n, e, f)
		}
	}
	out, _ := os.ReadDir(b)
	if len(out) != 2 {
		t.Fatal(out)
	}
}
func TestExistingOrAliasedDestinationRejected(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	put(t, b, "settings.json", "old")
	opt := Options{Commit: func(x, y string) error { t.Fatal("unsafe commit"); return nil }}
	if e := CopyToEmpty(a, b, opt); !errors.Is(e, ErrNotEmpty) {
		t.Fatal(e)
	}
	if e := CopyToEmpty(a, a, opt); !errors.Is(e, ErrPath) {
		t.Fatal(e)
	}
	linked := filepath.Join(t.TempDir(), "link")
	if os.Symlink(a, linked) == nil {
		if e := CopyToEmpty(linked, b, opt); !errors.Is(e, ErrPath) {
			t.Fatal(e)
		}
	}
}
func TestLocatorCommitFailureKeepsBoth(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	put(t, a, "settings.json", "active")
	e := CopyToEmpty(a, b, Options{Commit: func(x, y string) error { return os.ErrPermission }})
	if !errors.Is(e, os.ErrPermission) {
		t.Fatal(e)
	}
	for _, d := range []string{a, b} {
		z, e := os.ReadFile(filepath.Join(d, "settings.json"))
		if e != nil || string(z) != "active" {
			t.Fatal(e)
		}
	}
}
func TestNativeValidationHookBlocks(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	if e := CopyToEmpty(a, b, Options{VerifyDirectory: func(x string, _ os.FileInfo) error {
		if x == b {
			return ErrPath
		}
		return nil
	}, Commit: func(x, y string) error { t.Fatal("committed"); return nil }}); !errors.Is(e, ErrPath) {
		t.Fatal(e)
	}
}

func TestNativeCreateHookAndNewKnownFileRejectCommit(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	if e := os.WriteFile(filepath.Join(a, "identity.bin"), []byte("DPAPI protected test identity"), 0600); e != nil {
		t.Fatal(e)
	}
	committed := false
	count := 0
	e := CopyToEmpty(a, b, Options{
		CreateExclusive: func(path string) (*os.File, error) {
			count++
			if filepath.Base(path) != "identity.bin" {
				t.Fatal("unexpected file opened", path)
			}
			f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if e != nil {
				return nil, e
			}
			return f, nil
		},
		Commit: func(old, next string) error { committed = true; return nil },
		VerifyDirectory: func(path string, _ os.FileInfo) error {
			// Simulate a writer which failed to quiesce and creates a formerly
			// absent known file AFTER that file's copy phase already passed.
			if path == b && count > 0 {
				return os.WriteFile(filepath.Join(a, "history.bin"), []byte("late"), 0600)
			}
			return nil
		},
	})
	// Recheck both snapshots after native validation. No locator change
	// should be reported if a writer appeared during this transaction.
	if !errors.Is(e, ErrChanged) || committed || count != 1 {
		t.Fatal(e, committed, count)
	}
}

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestExistingIdentityLoadNeverCreatesAndFreshCreationCannotReplace(t *testing.T) {
	p := filepath.Join(t.TempDir(), "identity.bin")
	if id, e := loadExistingIdentity(p); e == nil || id != nil {
		t.Fatal("missing legacy identity silently created")
	}
	if _, e := os.Lstat(p); !os.IsNotExist(e) {
		t.Fatal("strict load changed scratch path", e)
	}
	old := []byte("invalid synthetic blob, do not replace")
	if e := os.WriteFile(p, old, 0600); e != nil {
		t.Fatal(e)
	}
	if id, e := freshDefaultIdentity(p); e == nil || id != nil {
		t.Fatal("fresh creation overwrote existing identity")
	}
	got, e := os.ReadFile(p)
	if e != nil || !bytes.Equal(old, got) {
		t.Fatal("original data modified", e)
	}
}

func TestSeparatedProfileNativeCallSites(t *testing.T) {
	d := t.TempDir()
	paths := appDataPaths{stable: stableDataRoot{dir: d}, profileDir: t.TempDir()}
	a := ui{paths: paths}
	if a.prefPath() != filepath.Join(paths.profileDir, "settings.json") || a.publicRelayPath() != filepath.Join(paths.profileDir, "relay-config.bin") ||
		a.mutePath() != filepath.Join(d, "temporary-output-mute.bin") {
		t.Fatal("UI paths mixed data roots")
	}
	// The scratch bootstrap uses dummy synthetic folders only; this doesn't
	// call KnownFolderPath, update sources, the real clipboard or audio system.
	stage := plainStagePrefix + "test.tmp"
	for _, root := range []string{paths.profileDir, d} {
		if err := os.WriteFile(filepath.Join(root, stage), []byte("temporary synthetic fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a.prefs.RememberPlainHistory = true
	a.initHistory()
	if a.plainHS.path != filepath.Join(paths.profileDir, plainHistoryName) {
		t.Fatal("history mixed data roots")
	}
	if _, err := os.Stat(filepath.Join(paths.profileDir, stage)); err != nil {
		t.Fatal("opening selected profile deleted a retained snapshot", err)
	}
	if _, err := os.Stat(filepath.Join(d, stage)); err != nil {
		t.Fatal("cleaned an unrelated fixed-root file", err)
	}
	if _, err := os.Stat(paths.stable.updateFloorPath()); !os.IsNotExist(err) {
		t.Fatal("untouched fixed floor was initialized")
	}
}

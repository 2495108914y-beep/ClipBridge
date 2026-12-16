package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestUnconfiguredUpdateCannotCheck(t *testing.T) {
	if windowsUpdateOrigin != "" || windowsUpdatePublic64 != "" {
		t.Skip("release binding supplied to this build")
	}
	s, err := newWindowsUpdateStore(stableDataRoot{dir: t.TempDir()})
	if !errors.Is(err, errUpdateUnconfigured) || s.source != nil {
		t.Fatal("placeholder source was initialized")
	}
}
func TestNativeStageDoesNotReplaceExistingCandidateOrRunningExe(t *testing.T) {
	dir := t.TempDir()
	if !lexicalFixedPath(dir) {
		t.Skip("isolated test path not on a fixed drive")
	}
	installed := filepath.Join(dir, "synthetic-existing.exe")
	old := []byte("untouched installed fixture")
	if err := os.WriteFile(installed, old, 0600); err != nil {
		t.Fatal(err)
	}
	g, err := guardInstalledUpdate(installed)
	if err != nil {
		t.Fatal(err)
	}
	defer g.close()
	work, err := os.MkdirTemp(dir, "stage-test-")
	if err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(work, "raw")
	synthetic := peFixture()
	if err = os.WriteFile(original, synthetic, 0600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, windowsUpdateName)
	sentinel := []byte("preexisting stage, don't overwrite")
	if err = os.WriteFile(dest, sentinel, 0600); err != nil {
		t.Fatal(err)
	}
	h, err := openCheckedUpdateHandle(original, windows.GENERIC_READ|windows.DELETE, windows.FILE_SHARE_READ, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if h != 0 {
			windows.CloseHandle(h)
		}
	}()
	if err = renameVerifiedUpdate(h, g.parent, windowsUpdateName); err == nil {
		t.Fatal("renamed over existing candidate")
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, sentinel) {
		t.Fatal("existing candidate changed")
	}
	if err = os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	if err = renameVerifiedUpdate(h, g.parent, windowsUpdateName); err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(h)
	h = 0
	got, err = os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, synthetic) {
		t.Fatal("wrong verified object published", err)
	}
	got, err = os.ReadFile(installed)
	if err != nil || !bytes.Equal(got, old) {
		t.Fatal("existing EXE replaced", err)
	}
}
func TestNativeStagingRejectsReparse(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real.exe")
	if err := os.WriteFile(real, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.exe")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("this Windows account cannot create a disposable symlink")
	}
	if g, err := guardInstalledUpdate(link); err == nil {
		g.close()
		t.Fatal("updater allowed a linked executable")
	}
}

func TestMirrorPresetDraftDoesNotChangeActiveRoute(t *testing.T) {
	var a ui
	a.prefs.UpdateMirror = "https://mirror.example.com/previous"
	a.prefs.UpdatePreferMirror = true
	a.updater.usingMirror = true
	before := a.prefs
	a.updater.setMirrorDraft("https://mirror.example.net/preset", "测试预填", true)
	if a.prefs != before || !a.updater.usingMirror || a.updater.busy || a.updater.store.source != nil || a.updater.cancel != nil {
		t.Fatal("preview changed durable or active update state")
	}
	if a.updater.mirrorDraft == "" || !a.updater.mirrorDraftThirdParty {
		t.Fatal("preview did not store a labelled unsaved draft")
	}
}

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPlainHistoryStoreDoesNotRewriteArchive(t *testing.T) {
	dir := t.TempDir()
	archive := initStore(dir, func() {})
	plain := initPlainStore(dir, func() {})
	defer close(archive.requests)
	defer close(plain.requests)
	secret := []byte("这是旧版里的合成记录 🔒")
	if err := archive.flush([]historyItem{{Text: secret, At: 32}}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(archive.path)
	if err != nil || bytes.Contains(before, secret) {
		t.Fatal("legacy fixture not encrypted")
	}
	visible := []byte("这是新版里的合成记录 📖")
	if err = plain.flush([]historyItem{{Text: visible, At: 64}}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(plain.path)
	if err != nil || !bytes.Contains(raw, visible) || bytes.Contains(raw, secret) {
		t.Fatal("plaintext not present or archive accidentally converted")
	}
	got, err := readPlainHistory(plain.path)
	if err != nil || len(got) != 1 || !bytes.Equal(got[0].Text, visible) {
		t.Fatal("plain load failed")
	}
	partial := filepath.Join(dir, plainStagePrefix+"stale.tmp")
	if err = os.WriteFile(partial, []byte("interrupted staged plaintext"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = plain.flush(nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{partial, plain.path} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("clear leaves plaintext on disk")
		}
	}
	after, err := os.ReadFile(archive.path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("legacy archive altered by clear")
	}
}

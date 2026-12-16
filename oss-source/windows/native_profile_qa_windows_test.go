//go:build windows

package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestNativePreviewAppIdentityRoundTripNoImplicitOverwrite(t *testing.T) {
	if os.Getenv("CLIPBRIDGE_EPHEMERAL_NATIVE_QA") != "1" {
		t.Skip("requires an explicitly isolated Windows runner")
	}
	p := filepath.Join(t.TempDir(), "identity.bin")
	first, e := freshDefaultIdentity(p)
	if e != nil {
		t.Fatal(e)
	}
	cipher, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	second, e := loadExistingIdentity(p)
	if e != nil || second == nil || !bytes.Equal(first.Cert, second.Cert) || !bytes.Equal(first.Token, second.Token) || !bytes.Equal(first.Secret, second.Secret) {
		t.Fatalf("existing same-user identity did not roundtrip: %v (%s)", e, qaIdentityPathDiagnostic(p))
	}
	if v, e := freshDefaultIdentity(p); e == nil || v != nil {
		t.Fatal("existing identity could be replaced without explicit reset")
	}
	again, e := os.ReadFile(p)
	if e != nil || !bytes.Equal(cipher, again) {
		t.Fatal("run changed prior identity")
	}
}

// Read metadata of the wholly synthetic fixture only, and only on failure.
// This is diagnostic—not an alternate loader or a weakened path validation.
func qaIdentityPathDiagnostic(path string) string {
	h, e := windows.CreateFile(wide(path), windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return fmt.Sprintf("fixture=%q metadataOpen=%v", path, e)
	}
	defer windows.CloseHandle(h)
	var st windows.ByHandleFileInformation
	metaErr := windows.GetFileInformationByHandle(h, &st)
	var final [32768]uint16
	n, pathErr := windows.GetFinalPathNameByHandle(h, &final[0], uint32(len(final)), 0)
	resolved := ""
	if n > 0 && n < uint32(len(final)) {
		resolved = windows.UTF16ToString(final[:n])
	}
	return fmt.Sprintf("fixture=%q final=%q flags=0x%x links=%d driveType=%d metaError=%v finalError=%v",
		path, resolved, st.FileAttributes, st.NumberOfLinks, windows.GetDriveType(wide(filepath.VolumeName(path)+`\`)),
		metaErr, pathErr)
}

func TestNativePreviewProfileHistoryReadOnlyStartupAndQuit(t *testing.T) {
	if os.Getenv("CLIPBRIDGE_EPHEMERAL_NATIVE_QA") != "1" {
		t.Skip("requires an explicitly isolated Windows runner")
	}
	for _, enabled := range []bool{false, true} {
		label := "missing or disabled profile preference"
		if enabled {
			label = "enabled preference with no history edits"
		}
		t.Run(label, func(t *testing.T) {
			stable, selected := t.TempDir(), t.TempDir()
			history := []byte("{\"version\":1,\"entries\":[{\"text\":\"synthetic draft history note\",\"unixSeconds\":1700000000,\"fromPhone\":false}]}\r\n")
			for _, dir := range []string{stable, selected} {
				if e := os.WriteFile(filepath.Join(dir, plainHistoryName), history, 0600); e != nil {
					t.Fatal(e)
				}
			}
			a := ui{paths: appDataPaths{stable: stableDataRoot{dir: stable}, profileDir: selected}}
			a.prefs.RememberPlainHistory = enabled
			a.initHistory()
			a.flushHistory()
			// Former startup cleanup queued an asynchronous destructive write.
			// Poll long enough to include its 210ms deliberate coalescing delay.
			deadline := time.Now().Add(750 * time.Millisecond)
			for {
				for _, dir := range []string{stable, selected} {
					b, e := os.ReadFile(filepath.Join(dir, plainHistoryName))
					if e != nil || !bytes.Equal(b, history) {
						t.Fatalf("mere startup/quit changed retained plaintext history: %v", e)
					}
				}
				if !time.Now().Before(deadline) {
					break
				}
				time.Sleep(30 * time.Millisecond)
			}
			if enabled {
				a.appendHistory("new synthetic clipboard note", false)
				a.flushHistory()
				got, e := readPlainHistory(filepath.Join(selected, plainHistoryName))
				if e != nil || len(got) != 2 || string(got[0].Text) != "new synthetic clipboard note" || string(got[1].Text) != "synthetic draft history note" {
					t.Fatalf("an explicit mutation lost valid retained records: %v", e)
				}
				raw, e := os.ReadFile(filepath.Join(stable, plainHistoryName))
				if e != nil || !bytes.Equal(raw, history) {
					t.Fatalf("edit modified other profile: %v", e)
				}
			}
		})
	}
}

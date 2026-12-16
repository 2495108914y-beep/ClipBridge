package main

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"

	"clipbridge.local/update"
)

// This fixture does not execute a PE, launch another process or use user folders.
func TestNativeApplyRenameAndRollback(t *testing.T) {
	for _, injection := range []string{"none", "unverified candidate", "preexisting backup"} {
		t.Run(injection, func(t *testing.T) {
			dir := t.TempDir()
			g, e := guardUpdateDirectory(dir)
			if e != nil {
				t.Skipf("isolated scratch directory not supported: %v", e)
			}
			defer g.close()
			exe, stage, backup, rescue := filepath.Join(dir, "ClipBridge fixture.exe"), filepath.Join(dir, windowsUpdateName), filepath.Join(dir, "backup.exe"), filepath.Join(dir, "failed.exe")
			newBytes := peFixture()
			oldBytes := append([]byte(nil), newBytes...)
			oldBytes[len(oldBytes)-1] ^= 1
			m := update.Manifest{Size: int64(len(newBytes)), Digest: sha256.Sum256(newBytes), Expires: time.Now().Add(time.Hour).Unix()}
			d := sha256.Sum256(oldBytes)
			if e = os.WriteFile(exe, oldBytes, 0600); e != nil {
				t.Fatal(e)
			}
			var reserved []byte
			switch injection {
			case "unverified candidate":
				newBytes = append([]byte(nil), oldBytes...)
			case "preexisting backup":
				reserved = []byte("never overwrite")
				if e = os.WriteFile(backup, reserved, 0600); e != nil {
					t.Fatal(e)
				}
			}
			if e = os.WriteFile(stage, newBytes, 0600); e != nil {
				t.Fatal(e)
			}
			moved, e := swapApplyLocked(g, exe, stage, backup, d, m)
			if injection != "none" {
				if moved || e == nil {
					t.Fatalf("unsafe swap %v %v", moved, e)
				}
				got, x := os.ReadFile(exe)
				if x != nil || !bytes.Equal(got, oldBytes) {
					t.Fatal("original changed", x)
				}
				if reserved != nil {
					got, x = os.ReadFile(backup)
					if x != nil || !bytes.Equal(got, reserved) {
						t.Fatal("preexisting backup changed", x)
					}
				}
				return
			}
			if !moved || e != nil {
				t.Fatalf("swap failed %v %v", moved, e)
			}
			got, x := os.ReadFile(exe)
			if x != nil || !bytes.Equal(got, newBytes) {
				t.Fatal("candidate not moved", x)
			}
			got, x = os.ReadFile(backup)
			if x != nil || !bytes.Equal(got, oldBytes) {
				t.Fatal("different old bytes in backup", x)
			}
			if e = rollbackApply(g, exe, backup, rescue, d, m.Digest); e != nil {
				t.Fatal(e)
			}
			got, x = os.ReadFile(exe)
			if x != nil || !bytes.Equal(got, oldBytes) {
				t.Fatal("original not recovered", x)
			}
			got, x = os.ReadFile(rescue)
			if x != nil || !bytes.Equal(got, newBytes) {
				t.Fatal("rejected candidate not isolated", x)
			}
		})
	}
}

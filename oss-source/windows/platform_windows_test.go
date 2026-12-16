package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestPrivateHistoryStore(t *testing.T) {
	dir := t.TempDir()
	s := initStore(dir, func() {})
	defer close(s.requests)
	value := "合成剪贴板历史🖇️ 与 emoji"
	sample := []historyItem{{Text: []byte(value), At: time.Now().Unix(), FromPhone: true}}
	if err := s.flush(sample); err != nil {
		t.Fatal(err)
	}
	cipher, err := os.ReadFile(s.path)
	if err != nil || len(cipher) == 0 || bytes.Contains(cipher, []byte(value)) {
		t.Fatal("file is missing or text isn't encrypted")
	}
	v, err := loadHistory(s.path)
	if err != nil || len(v) != 1 || string(v[0].Text) != value {
		t.Fatal("DPAPI round-trip failed")
	}
	if err = s.flush(nil); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(s.path); !os.IsNotExist(err) {
		t.Fatal("clear didn't remove stored data")
	}
}
func TestDefaultDestinationDoesNotClobber(t *testing.T) {
	dir := t.TempDir()
	if !validLocalFolder(dir) {
		t.Skip("isolated temp directory is not a normal local directory")
	}
	p, err := defaultDestination(dir, "分镜📎.txt")
	if err != nil {
		t.Fatal(err)
	}
	if p != filepath.Join(dir, "分镜📎.txt") {
		t.Fatal("unexpected destination")
	}
	if os.WriteFile(p, []byte("sentinel"), 0600) != nil {
		t.Fatal("couldn't set up collision")
	}
	second, err := defaultDestination(dir, "分镜📎.txt")
	if err != nil || second == p || filepath.Dir(second) != dir {
		t.Fatal("existing file not avoided")
	}
	dst, err := newDiskSink(second)
	if err != nil {
		t.Fatal(err)
	}
	defer dst.abort()
	dst.Write([]byte("fake contents"))
	if os.WriteFile(second, []byte("another sentinel"), 0600) != nil {
		t.Fatal("couldn't set up commit race")
	}
	if dst.commit() == nil {
		t.Fatal("existing file was overwritten")
	}
	b, err := os.ReadFile(second)
	if err != nil || string(b) != "another sentinel" {
		t.Fatal("existing file changed")
	}
}
func TestWin32NativeClipboardSmoke(t *testing.T) {
	if os.Getenv("CLIPBRIDGE_RUN_CLIPBOARD_SMOKE") != "1" {
		t.Skip("opt in only in an isolated desktop; this WILL replace its clipboard with synthetic text")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	wnd, _, _ := user.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(wide("STATIC"))), uintptr(unsafe.Pointer(wide("ClipBridge synthetic test"))), 0, 0, 0, 1, 1, 0, 0, 0, 0)
	if wnd == 0 {
		t.Fatal("couldn't create test window")
	}
	defer destroy.Call(wnd)
	var cb clipboard
	if !cb.init(wnd) {
		t.Fatal("clipboard privacy formats unavailable")
	}
	s := "中文 📎\nSecond line"
	if !cb.write(s, false) {
		t.Fatal("native copy failed")
	}
	if !cb.tryOpen() {
		t.Fatal("clipboard was not closed after copy")
	}
	got, ok := clipboardText(64)
	private := has(cb.exclude) && has(cb.ignore) && blocked(cb.history) && blocked(cb.cloud)
	closeClipboard.Call()
	if !ok || got != strings.ReplaceAll(s, "\n", "\r\n") || !private {
		t.Fatal("native paste value or private flags differ")
	}
	if cb.put("outdated synthetic input", false, false, clipSeq()+1) != putNewer {
		t.Fatal("stale write wasn't rejected")
	}
	if cb.put("另一个普通句子 🧪", false, true, clipSeq()) != putOK {
		t.Fatal("Win+V eligible publish failed")
	}
	if !cb.tryOpen() {
		t.Fatal("clipboard remains occupied")
	}
	permittedHistory := has(cb.history) && !blocked(cb.history) && !has(cb.exclude) && !has(cb.ignore) && blocked(cb.cloud)
	empty.Call()
	closeClipboard.Call()
	if !permittedHistory {
		t.Fatal("Win+V history or no-cloud flags are incorrect")
	}
	_ = windows.Handle(wnd)
}

func TestReadLegacyRoutingDoesNotTouchAudio(t *testing.T) {
	path := filepath.Join(t.TempDir(), "virtual-output.bin")
	data := []byte(`{"Version":1,"Plan":{"Target":"fake-cable","Console":"fake-speakers-1","Multimedia":"fake-speakers-2","Touched":3}}`)
	encrypted, err := transform(data, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, encrypted, 0600); err != nil {
		t.Fatal(err)
	}
	rec, err := readLegacyAudioRoute(path)
	if err != nil || rec.Plan.Target != "fake-cable" || rec.Plan.Touched != 3 {
		t.Fatal("cannot read prior version's routing journal", err)
	}
	persisted, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(persisted, encrypted) {
		t.Fatal("legacy journal was modified")
	}
}

func TestPhoneOnlyDefaultAndOptOut(t *testing.T) {
	var app ui
	if !app.phoneOnly() {
		t.Fatal("phone-only should be on with the system default capture option")
	}
	app.prefs.SoundLocalToo = true
	if app.phoneOnly() {
		t.Fatal("explicit opt-out ignored")
	}
	app.prefs.SoundLocalToo = false
	app.prefs.SoundMode = audioFixed
	app.prefs.SoundID = "synthetic manual endpoint"
	if app.phoneOnly() {
		t.Fatal("manual endpoint must be protected from automatic mute")
	}
}

package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"clipbridge.local/update"
	"golang.org/x/sys/windows"
)

const applySwitch = "--clipbridge-private-apply-v1"
const helperPrefix = ".clipbridge-apply-"
const waitObject = 0
const appByteLimit = 128 << 20

var (
	errAutoApply     = errors.New("无法安全启动更新助手")
	errLaunchUnknown = errors.New("无法确认新版本是否已启动")
	applyKernel      = windows.NewLazySystemDLL("kernel32.dll")
	applyShell       = windows.NewLazySystemDLL("shell32.dll")
)

func updateApplyHash(h windows.Handle, name string) ([32]byte, error) {
	f := os.NewFile(uintptr(h), name)
	if f == nil {
		windows.CloseHandle(h)
		return [32]byte{}, errAutoApply
	}
	defer f.Close()
	return hashApplyFile(f)
}
func hashApplyFile(f io.Reader) ([32]byte, error) {
	var sum [32]byte
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, appByteLimit+1))
	if err != nil || n < 128 || n > appByteLimit {
		return sum, errAutoApply
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}
func hashApplyPath(path string) ([32]byte, error) {
	h, err := openCheckedUpdateHandle(path, windows.GENERIC_READ, windows.FILE_SHARE_READ, false)
	if err != nil {
		return [32]byte{}, err
	}
	return updateApplyHash(h, path)
}
func lockApplyPath(path string, want [32]byte) (*os.File, error) {
	h, e := openCheckedUpdateHandle(path, windows.GENERIC_READ, windows.FILE_SHARE_READ, false)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		windows.CloseHandle(h)
		return nil, errAutoApply
	}
	got, e := hashApplyFile(f)
	if e != nil || got != want {
		f.Close()
		return nil, errUpdateChanged
	}
	return f, nil
}
func verifyLocalApply(raw []byte, stage string) (update.Manifest, error) {
	k, e := releaseKey(windowsUpdateOrigin, windowsUpdatePublic64)
	if e != nil {
		return update.Manifest{}, e
	}
	stable, e := windowsStableDataRoot()
	if e != nil {
		return update.Manifest{}, e
	}
	store := windowsUpdateStore{floorPath: stable.updateFloorPath()}
	floor, e := store.floor()
	if e != nil {
		return update.Manifest{}, e
	}
	m, e := update.Verify(raw, k, update.WindowsTarget, windowsBuild, floor, time.Now())
	if e != nil {
		return update.Manifest{}, e
	}
	if m.NextFloor() != floor {
		return update.Manifest{}, errUpdateChanged
	}
	f, e := lockApplyPath(stage, m.Digest)
	if e != nil {
		return update.Manifest{}, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || st.Size() != m.Size {
		return update.Manifest{}, update.ErrIntegrity
	}
	return m, checkUpdatePE(f, m.Size)
}
func applySuffix(self string) (string, bool) {
	n := filepath.Base(self)
	if !strings.HasPrefix(n, helperPrefix) || !strings.HasSuffix(n, ".exe") {
		return "", false
	}
	s := strings.TrimSuffix(strings.TrimPrefix(n, helperPrefix), ".exe")
	raw, e := hex.DecodeString(s)
	return s, e == nil && len(raw) == 16 && hex.EncodeToString(raw) == s
}
func applyChildImagePath(h windows.Handle) (string, error) {
	var b [32768]uint16
	n := uint32(len(b))
	if e := windows.QueryFullProcessImageName(h, 0, &b[0], &n); e != nil {
		return "", e
	}
	if n == 0 || n >= uint32(len(b)) {
		return "", errUpdateLocation
	}
	p := windows.UTF16ToString(b[:n])
	if !lexicalFixedPath(p) {
		return "", errUpdateLocation
	}
	return p, nil
}
func inheritApplyHandle(h windows.Handle, access uint32, flags uint32) (windows.Handle, error) {
	var inheritable windows.Handle
	p := windows.CurrentProcess()
	e := windows.DuplicateHandle(p, h, p, &inheritable, access, true, flags)
	return inheritable, e
}
func deleteOwnHelper(path string, want [32]byte) {
	h, e := openCheckedUpdateHandle(path, windows.GENERIC_READ|windows.DELETE, windows.FILE_SHARE_READ, false)
	if e != nil {
		return
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	got, e := hashApplyFile(f)
	if e == nil && got == want {
		removeStagedHandle(h)
	}
}
func launchUpdateApply(stage string, approved update.Manifest) error {
	exe, e := os.Executable()
	if e != nil || len(exe) > 235 || !lexicalFixedPath(exe) || !strings.EqualFold(filepath.Ext(exe), ".exe") {
		return errUpdateLocation
	}
	if _, yes := applySuffix(exe); yes || strings.EqualFold(filepath.Base(exe), windowsUpdateName) {
		return errUpdateLocation
	}
	dir := filepath.Dir(exe)
	if stage != filepath.Join(dir, windowsUpdateName) {
		return errUpdateLocation
	}
	g, e := guardInstalledUpdate(exe)
	if e != nil {
		return e
	}
	defer g.close()
	raw := approved.SignedBytes()
	m, e := verifyLocalApply(raw, stage)
	if e != nil {
		return e
	}
	if m.NextFloor() != approved.NextFloor() {
		return errUpdateChanged
	}
	digest, e := hashApplyPath(exe)
	if e != nil {
		return e
	}
	var nonce [16]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return e
	}
	helper := filepath.Join(dir, helperPrefix+hex.EncodeToString(nonce[:])+".exe")
	if len(helper) > 247 {
		return errUpdateLocation
	}
	// Copy the running release, not the staged download. CopyFile keeps NTFS named
	// streams (including any Zone.Identifier) and refuses an existing destination.
	r, _, e := applyKernel.NewProc("CopyFileW").Call(uintptr(unsafe.Pointer(wide(exe))), uintptr(unsafe.Pointer(wide(helper))), 1)
	if r == 0 {
		return fmt.Errorf("%w: %v", errAutoApply, e)
	}
	keep := false
	defer func() {
		if !keep {
			deleteOwnHelper(helper, digest)
		}
	}()
	helperLock, e := lockApplyPath(helper, digest)
	if e != nil {
		return e
	}
	defer helperLock.Close()
	read, write, e := os.Pipe()
	if e != nil {
		return e
	}
	defer read.Close()
	defer write.Close()
	in, e := inheritApplyHandle(windows.Handle(read.Fd()), 0, windows.DUPLICATE_SAME_ACCESS)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(in)
	parent, e := inheritApplyHandle(windows.CurrentProcess(), windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(parent)
	publicReady, e := windows.CreateEvent(nil, 1, 0, nil)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(publicReady)
	ready, e := inheritApplyHandle(publicReady, windows.EVENT_MODIFY_STATE, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(ready)
	parentCommit, e := windows.CreateEvent(nil, 1, 0, nil)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(parentCommit)
	commit, e := inheritApplyHandle(parentCommit, windows.SYNCHRONIZE, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(commit)
	// Bounded body fits the local pipe's buffer before spawning; never write secrets.
	body := make([]byte, 2+sha256.Size+len(raw))
	binary.BigEndian.PutUint16(body[:2], uint16(len(raw)))
	copy(body[2:], digest[:])
	copy(body[2+sha256.Size:], raw)
	if n, err := write.Write(body); err != nil || n != len(body) {
		return errAutoApply
	}
	write.Close()
	args := []string{helper, applySwitch, strconv.FormatUint(uint64(in), 16), strconv.FormatUint(uint64(parent), 16), strconv.FormatUint(uint64(ready), 16), strconv.FormatUint(uint64(commit), 16)}
	pid, h, e := syscall.StartProcess(helper, args, &syscall.ProcAttr{Dir: dir, Files: []uintptr{0, 0, 0}, Sys: &syscall.SysProcAttr{
		AdditionalInheritedHandles: []syscall.Handle{syscall.Handle(in), syscall.Handle(parent), syscall.Handle(ready), syscall.Handle(commit)},
	}})
	if e != nil {
		return fmt.Errorf("%w: %v", errAutoApply, e)
	}
	defer windows.CloseHandle(windows.Handle(h))
	if pid == 0 {
		return errAutoApply
	}
	wait, e := windows.WaitForSingleObject(publicReady, 8000)
	if e != nil || wait != waitObject {
		return errAutoApply
	}
	// A late helper Ready cannot arm a GUI start which has already timed out.
	if e = windows.SetEvent(parentCommit); e != nil {
		return errAutoApply
	}
	keep = true
	return nil
}
func updateHelperHandle(s string) (windows.Handle, error) {
	if len(s) == 0 || len(s) > 16 {
		return 0, errAutoApply
	}
	n, e := strconv.ParseUint(s, 16, 64)
	if e != nil || n < 4 || n >= uint64(^uintptr(0))-16 {
		return 0, errAutoApply
	}
	return windows.Handle(n), nil
}
func readUpdateEnvelope(in windows.Handle) ([]byte, [32]byte, error) {
	var digest [32]byte
	kind, e := windows.GetFileType(in)
	if e != nil || kind != windows.FILE_TYPE_PIPE {
		return nil, digest, errAutoApply
	}
	f := os.NewFile(uintptr(in), "private-update-pipe")
	if f == nil {
		return nil, digest, errAutoApply
	}
	defer f.Close()
	var header [2 + sha256.Size]byte
	if _, e = io.ReadFull(f, header[:]); e != nil {
		return nil, digest, errAutoApply
	}
	n := int(binary.BigEndian.Uint16(header[:2]))
	if n == 0 || n > update.MaxManifest {
		return nil, digest, errAutoApply
	}
	raw := make([]byte, n)
	if _, e = io.ReadFull(f, raw); e != nil {
		return nil, digest, errAutoApply
	}
	copy(digest[:], header[2:])
	return raw, digest, nil
}
func maybeRunUpdateHelper() bool {
	if len(os.Args) < 2 || os.Args[1] != applySwitch {
		return false
	}
	if len(os.Args) != 6 {
		return true
	}
	in, e1 := updateHelperHandle(os.Args[2])
	parent, e2 := updateHelperHandle(os.Args[3])
	ready, e3 := updateHelperHandle(os.Args[4])
	commit, e4 := updateHelperHandle(os.Args[5])
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil || in == parent || parent == ready || in == ready || commit == in || commit == parent || commit == ready {
		return true
	}
	self, e := os.Executable()
	suffix, ok := applySuffix(self)
	if e != nil || !ok || !lexicalFixedPath(self) || len(self) > 247 {
		return true
	}
	pid, e := windows.GetProcessId(parent)
	if e != nil || int(pid) != os.Getppid() || pid == 0 {
		return true
	}
	defer windows.CloseHandle(parent)
	defer windows.CloseHandle(ready)
	defer windows.CloseHandle(commit)
	for _, h := range []windows.Handle{in, parent, ready, commit} {
		if windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, 0) != nil {
			return true
		}
	}
	exe, e := applyChildImagePath(parent)
	if e != nil || !strings.EqualFold(filepath.Dir(self), filepath.Dir(exe)) || !strings.EqualFold(filepath.Ext(exe), ".exe") ||
		strings.EqualFold(self, exe) || strings.EqualFold(filepath.Base(exe), windowsUpdateName) {
		return true
	}
	g, e := guardUpdateDirectory(filepath.Dir(exe))
	if e != nil {
		return true
	}
	defer g.close()
	raw, old, e := readUpdateEnvelope(in)
	if e != nil {
		return true
	}
	if d, z := hashApplyPath(self); z != nil || d != old {
		return true
	}
	if d, z := hashApplyPath(exe); z != nil || d != old {
		return true
	}
	stage := filepath.Join(g.dir, windowsUpdateName)
	if _, e = verifyLocalApply(raw, stage); e != nil {
		return true
	}
	if !sameApplyPermissions(exe, stage) {
		return true
	}
	backup := filepath.Join(g.dir, ".clipbridge-backup-"+suffix+".exe")
	rescue := filepath.Join(g.dir, ".clipbridge-failed-"+suffix+".exe")
	for _, p := range []string{backup, rescue} {
		if _, e = os.Lstat(p); !errors.Is(e, os.ErrNotExist) {
			return true
		}
	}
	if e = windows.SetEvent(ready); e != nil {
		return true
	}
	wait, e := windows.WaitForSingleObject(commit, 10000)
	if e != nil || wait != waitObject {
		return true
	}
	wait, e = windows.WaitForSingleObject(parent, 30000)
	var exit uint32
	if e != nil || wait != waitObject || windows.GetExitCodeProcess(parent, &exit) != nil || exit != 0 {
		reportUpdateApply("原程序未正常退出，未安装更新。请重新打开剪桥后重试。", nil, "")
		return true
	}
	m, e := verifyLocalApply(raw, stage)
	if e != nil {
		result := shellApplyWithCOM(exe, old)
		reportUpdateApply("重新验签失败，未替换原程序。", result, "")
		return true
	}
	if d, z := hashApplyPath(exe); z != nil || d != old {
		reportUpdateApply("原程序状态已经变化，未安装更新。请确认目录和程序。", nil, "")
		return true
	}
	runApplySwap(g, exe, stage, backup, rescue, old, m)
	return true
}
func updateFileSecurity(h windows.Handle) (string, error) {
	d, e := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.GROUP_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if e != nil || d == nil {
		return "", errUpdateLocation
	}
	s := d.String()
	if s == "" {
		return "", errUpdateLocation
	}
	return s, nil
}
func sameApplyPermissions(a, b string) bool {
	const access = windows.GENERIC_READ | windows.READ_CONTROL
	x, e := openCheckedUpdateHandle(a, access, windows.FILE_SHARE_READ, false)
	if e != nil {
		return false
	}
	defer windows.CloseHandle(x)
	y, e := openCheckedUpdateHandle(b, access, windows.FILE_SHARE_READ, false)
	if e != nil {
		return false
	}
	defer windows.CloseHandle(y)
	xs, e := updateFileSecurity(x)
	ys, e2 := updateFileSecurity(y)
	return e == nil && e2 == nil && xs == ys
}

type applyLockedFile struct {
	f   *os.File
	acl string
}

func openApplyForRename(path string, want [32]byte) (applyLockedFile, error) {
	h, e := openCheckedUpdateHandle(path, windows.GENERIC_READ|windows.READ_CONTROL|windows.DELETE, windows.FILE_SHARE_READ, false)
	if e != nil {
		return applyLockedFile{}, e
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		windows.CloseHandle(h)
		return applyLockedFile{}, errUpdateLocation
	}
	d, e := hashApplyFile(f)
	if e != nil || d != want {
		f.Close()
		return applyLockedFile{}, errUpdateChanged
	}
	acl, e := updateFileSecurity(h)
	if e != nil {
		f.Close()
		return applyLockedFile{}, e
	}
	return applyLockedFile{f, acl}, nil
}
func applyRenameLocked(g *updateDirGuard, f applyLockedFile, path string) error {
	if filepath.Dir(path) != g.dir || !lexicalFixedPath(path) {
		return errUpdateLocation
	}
	name, e := windows.UTF16FromString(filepath.Base(path))
	if e != nil {
		return e
	}
	b := make([]byte, 20+len(name)*2)
	binary.LittleEndian.PutUint64(b[8:16], uint64(g.parent))
	binary.LittleEndian.PutUint32(b[16:20], uint32(len(name)*2-2))
	for i, v := range name {
		binary.LittleEndian.PutUint16(b[20+i*2:], v)
	}
	// Rename only the already-open, hashed source. ReplaceIfExists stays false.
	return windows.SetFileInformationByHandle(windows.Handle(f.f.Fd()), fileRenameInfoClass, &b[0], uint32(len(b)))
}
func rollbackApply(g *updateDirGuard, exe, backup, rescue string, old, newHash [32]byte) error {
	b, e := openApplyForRename(backup, old)
	if e != nil {
		return e
	}
	defer b.f.Close()
	n, e := openApplyForRename(exe, newHash)
	if errors.Is(e, os.ErrNotExist) {
		return applyRenameLocked(g, b, exe)
	}
	if e != nil {
		return e
	}
	defer n.f.Close()
	if n.acl != b.acl {
		return errUpdateLocation
	}
	if e = applyRenameLocked(g, n, rescue); e != nil {
		return e
	}
	return applyRenameLocked(g, b, exe)
}
func swapApplyLocked(g *updateDirGuard, exe, stage, backup string, old [32]byte, m update.Manifest) (bool, error) {
	a, e := openApplyForRename(exe, old)
	if e != nil {
		return false, e
	}
	defer a.f.Close()
	n, e := openApplyForRename(stage, m.Digest)
	if e != nil {
		return false, e
	}
	defer n.f.Close()
	stat, e := n.f.Stat()
	if e != nil || stat.Size() != m.Size || a.acl != n.acl {
		return false, errUpdateLocation
	}
	if e = checkUpdatePE(n.f, m.Size); e != nil {
		return false, e
	}
	if m.Expires <= time.Now().Unix() {
		return false, update.ErrClock
	}
	if e = applyRenameLocked(g, a, backup); e != nil {
		return false, e
	}
	if e = applyRenameLocked(g, n, exe); e != nil {
		if rollback := applyRenameLocked(g, a, exe); rollback != nil {
			return true, rollback
		}
		return false, e
	}
	return true, nil
}
func runApplySwap(g *updateDirGuard, exe, stage, backup, rescue string, old [32]byte, m update.Manifest) {
	moved, e := swapApplyLocked(g, exe, stage, backup, old, m)
	if !moved {
		result := shellApplyWithCOM(exe, old)
		reportUpdateApply("未应用更新；原版本未修改或已恢复。", result, "")
		return
	}
	if e != nil {
		reportUpdateApply("无法归位旧程序；未覆盖当前目录中的其他文件。", e, backup)
		return
	}
	b, e := hashApplyPath(backup)
	if e != nil || b != old {
		reportUpdateApply("备份状态变化；未启动新版。", errUpdateChanged, backup)
		return
	}
	if e = shellApplyWithCOM(exe, m.Digest); e == nil {
		return
	}
	if errors.Is(e, errLaunchUnknown) {
		reportUpdateApply("无法确认新版已就绪，已保留旧版备份；为避免与可能仍在启动的进程冲突，未自动回退。", e, backup)
		return
	}
	if e := rollbackApply(g, exe, backup, rescue, old, m.Digest); e != nil {
		reportUpdateApply("未能自动修复更新后的程序位置。未覆盖无法核对的文件。", e, backup)
		return
	}
	e = shellApplyWithCOM(exe, old)
	reportUpdateApply("未应用更新；原版本已保留或恢复。", e, "")
}

type applyShellExecuteInfo struct {
	size, mask                        uint32
	hwnd                              uintptr
	verb, file, parameters, directory *uint16
	show                              int32
	instance, idlist                  uintptr
	class                             *uint16
	classKey                          uintptr
	hotKey                            uint32
	icon, process                     uintptr
}

func shellApplyWithCOM(exe string, digest [32]byte) error {
	f, e := lockApplyPath(exe, digest)
	if e != nil {
		return e
	}
	// Keep the validated image locked through launch, even if the user is deciding
	// on a Windows/SmartScreen prompt. Never use NOZONECHECKS, runas, or script.
	appDone := make(chan error, 1)
	go func() {
		defer f.Close()
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if e := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); e != nil {
			appDone <- e
			return
		}
		defer windows.CoUninitialize()
		appDone <- shellApplyStart(exe)
	}()
	select {
	case e = <-appDone:
		return e
	case <-time.After(25 * time.Second):
		return errLaunchUnknown
	}
}
func shellApplyStart(exe string) error {
	i := applyShellExecuteInfo{mask: 0x40 | 0x100, verb: wide("open"), file: wide(exe), directory: wide(filepath.Dir(exe)), show: 1}
	i.size = uint32(unsafe.Sizeof(i))
	r, _, e := applyShell.NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&i)))
	runtime.KeepAlive(i)
	if r == 0 {
		return e
	}
	if i.process == 0 {
		return errLaunchUnknown
	}
	h := windows.Handle(i.process)
	defer windows.CloseHandle(h)
	pid, e := windows.GetProcessId(h)
	if e != nil || pid == 0 {
		return errLaunchUnknown
	}
	if p, e := applyChildImagePath(h); e != nil || !strings.EqualFold(p, exe) {
		return errLaunchUnknown
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		wait, e := windows.WaitForSingleObject(h, 100)
		if e != nil {
			return errLaunchUnknown
		}
		if wait == waitObject {
			return errAutoApply
		}
		w, _, _ := user.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(wide(className))), 0)
		var winPID uint32
		if w != 0 {
			user.NewProc("GetWindowThreadProcessId").Call(w, uintptr(unsafe.Pointer(&winPID)))
			visible, _, _ := user.NewProc("IsWindowVisible").Call(w)
			if winPID == pid && visible != 0 {
				return nil
			}
		}
	}
	return errLaunchUnknown
}
func reportUpdateApply(message string, err error, backup string) {
	if err != nil {
		message += "\r\n如未出现窗口，请检查系统提示；不会绕过 Windows 的拦截。"
	}
	if backup != "" {
		message += "\r\n备份位置（若已生成）：\r\n" + backup
	}
	popup(0, message, 0x10)
}

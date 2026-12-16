package main

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"clipbridge.local/dataroot"
	"golang.org/x/sys/windows"
)

const (
	folderSwitch   = "--clipbridge-private-folder-v1"
	folderExisting = "existing"
	folderDefault  = "default"
	folderRecover  = "recover"
)

func (a *ui) dataFolderMenu(at point) {
	switch a.menu([]menuItem{
		{"查看当前数据目录", false},
		{"使用已有数据目录…", false},
		{"切回原默认目录…", false},
		{"退出目录菜单", false},
	}, at) {
	case 0:
		popup(a.hwnd, "当前剪桥数据目录：\r\n"+a.paths.profileDir+
			"\r\n\r\nWindows 固定位置：\r\n"+a.paths.stable.dir+
			"\r\n\r\n可更换 EXE，不会随之移动此目录。早于目录功能的版本只看原默认目录。", 0x40)
	case 1:
		a.quitToFolderTool(folderExisting)
	case 2:
		if strings.EqualFold(a.paths.profileDir, a.paths.stable.dir) {
			popup(a.hwnd, "当前已经使用原默认数据目录。没有修改数据。", 0x40)
			return
		}
		a.quitToFolderTool(folderDefault)
	}
}
func (a *ui) quitToFolderTool(mode string) {
	tx, rx := a.fileViews()
	if a.picking || a.updater.busy || a.muteRecovering || tx.ID != "" || rx.ID != "" {
		popup(a.hwnd, "请先结束文件请求、更新或声音恢复。没有切换数据目录。", 0x30)
		return
	}
	what := "切回原默认目录（仅使用那里原有的数据，不合并或迁移）。"
	if mode == folderExisting {
		what = "使用另一个已有配对数据的专用目录（不复制、不合并）。"
	}
	if !popup(a.hwnd, "剪桥需要先完整退出。\r\n"+what+
		"\r\n\r\n确定退出并打开离线目录工具？", 0x124) {
		return
	}
	if a.flushHistory() != nil {
		popup(a.hwnd, "现有历史写入没有成功，未退出或切换目录。", 0x10)
		return
	}
	if launchOfflineFolder(mode) != nil {
		popup(a.hwnd, "无法启动离线目录工具，原数据目录未修改。", 0x10)
		return
	}
	destroy.Call(a.hwnd)
}

func folderMode(mode string) bool {
	return mode == folderExisting || mode == folderDefault || mode == folderRecover
}

// Parent holds the app's two instance guards. Only a fixed enum and its own
// inheritable process handle are passed. The helper acquires its own guards
// after the exact parent has cleanly finished normal app shutdown.
func launchOfflineFolder(mode string) error {
	if !folderMode(mode) {
		return dataroot.ErrPath
	}
	exe, e := os.Executable()
	if e != nil || !lexicalFixedPath(exe) || !strings.EqualFold(filepath.Ext(exe), ".exe") {
		return dataroot.ErrPath
	}
	g, e := guardInstalledUpdate(exe)
	if e != nil {
		return e
	}
	defer g.close()
	parent, e := inheritApplyHandle(windows.CurrentProcess(), windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(parent)
	ready, e := windows.CreateEvent(nil, 1, 0, nil)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(ready)
	commit, e := windows.CreateEvent(nil, 1, 0, nil)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(commit)
	childReady, e := inheritApplyHandle(ready, windows.EVENT_MODIFY_STATE, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(childReady)
	childCommit, e := inheritApplyHandle(commit, windows.SYNCHRONIZE, 0)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(childCommit)
	args := []string{exe, folderSwitch, mode, strconv.FormatUint(uint64(parent), 16),
		strconv.FormatUint(uint64(childReady), 16), strconv.FormatUint(uint64(childCommit), 16)}
	pid, h, e := syscall.StartProcess(exe, args, &syscall.ProcAttr{Dir: filepath.Dir(exe),
		Files: []uintptr{0, 0, 0}, Sys: &syscall.SysProcAttr{AdditionalInheritedHandles: []syscall.Handle{
			syscall.Handle(parent), syscall.Handle(childReady), syscall.Handle(childCommit)}}})
	if h != 0 {
		windows.CloseHandle(windows.Handle(h))
	}
	if e != nil {
		return e
	}
	if pid == 0 {
		return dataroot.ErrBusy
	}
	if sig, e := windows.WaitForSingleObject(ready, 6000); e != nil || sig != waitObject {
		return dataroot.ErrBusy
	}
	return windows.SetEvent(commit)
}

func maybeRunOfflineFolder() bool {
	if len(os.Args) < 2 || os.Args[1] != folderSwitch {
		return false
	}
	if len(os.Args) != 6 || !folderMode(os.Args[2]) {
		return true
	}
	h, e := updateHelperHandle(os.Args[3])
	ready, e2 := updateHelperHandle(os.Args[4])
	commit, e3 := updateHelperHandle(os.Args[5])
	if e != nil || e2 != nil || e3 != nil || h == ready || h == commit || ready == commit {
		return true
	}
	defer windows.CloseHandle(h)
	defer windows.CloseHandle(ready)
	defer windows.CloseHandle(commit)
	for _, handle := range []windows.Handle{h, ready, commit} {
		if windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, 0) != nil {
			return true
		}
	}
	pid, e := windows.GetProcessId(h)
	if e != nil || pid == 0 || int(pid) != os.Getppid() {
		return true
	}
	exe, e := os.Executable()
	p, e2 := applyChildImagePath(h)
	if e != nil || e2 != nil || !strings.EqualFold(exe, p) {
		return true
	}
	if windows.SetEvent(ready) != nil {
		return true
	}
	if sig, e := windows.WaitForSingleObject(commit, 8000); e != nil || sig != waitObject {
		return true
	}
	wait, e := windows.WaitForSingleObject(h, 30000)
	var exit uint32
	if e != nil || wait != waitObject || windows.GetExitCodeProcess(h, &exit) != nil || exit != 0 {
		popup(0, "原程序未正常退出。没有切换数据目录。", 0x10)
		return true
	}
	changeOfflineProfile(os.Args[2])
	return true
}

func chooseOfflineFolder() string {
	buf := make([]uint16, 32768)
	info := browseInfo{Display: &buf[0], Title: wide("选择一个已经含有剪桥数据的专用本机文件夹"), Flags: 0x0001 | 0x0040 | 0x0200}
	id, _, _ := shell.NewProc("SHBrowseForFolderW").Call(uintptr(unsafe.Pointer(&info)))
	if id == 0 {
		return ""
	}
	defer windows.NewLazySystemDLL("ole32.dll").NewProc("CoTaskMemFree").Call(id)
	clear(buf)
	ok, _, _ := shell.NewProc("SHGetPathFromIDListEx").Call(id, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0)
	if ok == 0 {
		popup(0, "请选普通本机目录。数据未修改。", 0x30)
		return ""
	}
	path, e := dataroot.NormalizeLocalWindowsPath(windows.UTF16ToString(buf))
	if e != nil {
		popup(0, "该目录不受支持。数据未修改。", 0x30)
		return ""
	}
	return path
}

func changeOfflineProfile(mode string) {
	r, e := dataroot.CurrentUserResolver()
	if e != nil {
		reportOfflineFolder(e)
		return
	}
	if mode == folderRecover {
		b, _, _ := user.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(wide(
			"选择离线恢复方式：\r\n是：使用另一个已有配对数据的本机目录\r\n否：使用原默认目录已保存的数据（不是最新自选数据）\r\n取消：保持不变"))),
			uintptr(unsafe.Pointer(wide(title))), 0x223)
		switch b {
		case 6:
			mode = folderExisting
		case 7:
			mode = folderDefault
		default:
			return
		}
	}
	var target string
	var confirm string
	switch mode {
	case folderExisting:
		target = chooseOfflineFolder()
		if target == "" {
			return
		}
		confirm = "仅使用下列已有数据，不会复制或合并：\r\n" + target
	case folderDefault:
		confirm = "切回原默认目录已有的数据：\r\n" + r.StableRoot() +
			"\r\n不会带回自选目录之后的新记录。旧版也只读取此默认位置。"
	default:
		return
	}
	if !popup(0, confirm+"\r\n\r\n是否保存选择？原文件不会删除或覆盖。", 0x124) {
		return
	}
	h, e := acquireWindowsProfileLock()
	if e != nil {
		reportOfflineFolder(e)
		return
	}
	defer windows.CloseHandle(h)
	e = r.WithExclusive(func() (func(), error) {
		// Exact parent exited before this call. The library holds the legacy
		// same-session mutex (guards all old apps there), and our per-user
		// lock guards new apps on other logons. No profile content is copied.
		return func() {}, nil
	}, func(s *dataroot.SelectionSession) error {
		if mode == folderDefault {
			return s.UseDefault()
		}
		return s.UseExisting(target)
	})
	if e != nil {
		reportOfflineFolder(e)
		return
	}
	popup(0, "已保存目录选择，未复制或合并数据。请重新打开剪桥。", 0x40)
}

func reportOfflineFolder(e error) {
	msg := "无法安全更改数据目录；选择保持不变。"
	switch {
	case errors.Is(e, dataroot.ErrBusy):
		msg = "剪桥或另一个目录工具仍在运行。请退出同一 Windows 用户的剪桥后再试。"
	case errors.Is(e, dataroot.ErrIdentity):
		msg = "选中的位置没有可用的剪桥身份，或不是此 Windows 用户的数据。未更改选择。"
	case errors.Is(e, dataroot.ErrUnsafeACL):
		msg = "需要当前 Windows 用户可访问的专用、私有本机目录。未修改权限或目录选择。"
	}
	popup(0, msg, 0x10)
}

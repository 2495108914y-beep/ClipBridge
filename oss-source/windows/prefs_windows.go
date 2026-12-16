package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const runPath = "Software\\Microsoft\\Windows\\CurrentVersion\\Run"
const runName = "ClipBridge"

type binding struct{ Name, IP, Subnet string }
type preferences struct {
	DeviceGrants                   *deviceGrants             `json:"deviceFileGrants,omitempty"`
	AutoReceive                    [networkInvalid]fileGrant `json:"autoReceiveFilesV1,omitempty"`
	UpdateMirror                   string
	UpdatePreferMirror             bool
	RelayMode                      bool
	VPNMode                        bool
	VPNAdapter, VPNLocal, VPNPhone string
	RememberPlainHistory           bool
	SoundAutoOff                   bool // Zero value allows explicitly requested audio on the authenticated phone.
	SoundLocalToo                  bool // The default is phone-only when the phone acknowledges playback.
	SoundMode, SoundID, SoundName  string
	WinHistory                     bool
	ReceiveFolder                  string
	RememberHistory                bool
	ResumeLAN                      bool
	Last                           binding
}

func grab(e endpoint) binding {
	if e.ip == nil || e.subnet == nil {
		return binding{}
	}
	return binding{e.name, e.ip.String(), e.subnet.String()}
}
func (b binding) match(e endpoint) bool {
	return e.ip != nil && e.subnet != nil && b.Name == e.name && net.ParseIP(b.IP).Equal(e.ip) && b.Subnet == e.subnet.String()
}
func persist(path string, in []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, "cb-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(in); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return windows.MoveFileEx(wide(f.Name()), wide(path), windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
func limited(path string, cap int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, cap+1))
	if err != nil || int64(len(b)) > cap {
		return nil, errors.New("local settings could not be read")
	}
	return b, nil
}
func (a *ui) prefPath() string { return a.paths.settingsPath() }
func (a *ui) savePrefs(next preferences) bool {
	if next.ReceiveFolder != a.prefs.ReceiveFolder {
		next.DeviceGrants = nil
	}
	b, err := json.Marshal(next)
	if len(b) > 64<<10 {
		err = errors.New("settings too large")
	}
	if err == nil {
		err = persist(a.prefPath(), b)
	}
	if err != nil {
		a.say("无法保存设置，原设置保留")
		return false
	}
	changed := a.prefs.DeviceGrants != next.DeviceGrants || a.prefs.AutoReceive != next.AutoReceive || a.prefs.ReceiveFolder != next.ReceiveFolder || a.prefs.networkMode() != next.networkMode()
	a.prefs = next
	if changed {
		a.fileAutoSince = time.Now()
		if a.active != nil && a.active.files != nil {
			a.active.files.revokeAutomatic()
		}
	}
	return true
}
func (a *ui) loadPrefs() {
	b, err := limited(a.prefPath(), 64<<10)
	if err == nil {
		var next preferences
		if json.Unmarshal(b, &next) == nil {
			a.prefs = next
		}
	}
	a.runningAtLogin = winLogin()
}
func winLogin() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	s, _, err := k.GetStringValue(runName)
	return err == nil && s != ""
}
func switchLogin(on bool) error {
	if !on {
		k, err := registry.OpenKey(registry.CURRENT_USER, runPath, registry.SET_VALUE)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer k.Close()
		err = k.DeleteValue(runName)
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	path, err := os.Executable()
	if err != nil || !localPath(path) {
		return errors.New("program is not on a local drive")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runPath, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(runName, fmt.Sprintf("\"%s\" --login", path))
}
func (a *ui) loginStart() {
	if a.prefs.networkMode() != networkLAN {
		a.say("已随登录启动；组网穿透和公网中继需手动开启")
		return
	}
	if !a.runningAtLogin || !a.prefs.ResumeLAN || a.prefs.Last.IP == "" {
		a.say("已随登录启动，保持暂停")
		return
	}
	for _, e := range endpoints() {
		if a.prefs.Last.match(e) {
			a.ep = e
			a.start()
			return
		}
	}
	a.say("登录时未找到原局域网地址；已保持暂停")
}
func (a *ui) toggleResume() {
	if a.prefs.networkMode() != networkLAN {
		a.say("只有局域网直连支持登录后自动恢复")
		return
	}
	next := a.prefs
	next.ResumeLAN = !next.ResumeLAN
	if next.ResumeLAN {
		if !a.runningAtLogin || a.srv == nil {
			a.say("请先启用登录启动，并在首页开启同步")
			return
		}
		next.Last = grab(a.ep)
	} else {
		next.Last = binding{}
	}
	if a.savePrefs(next) {
		if next.ResumeLAN {
			a.say("下次登录仅在匹配的原局域网地址恢复同步")
		} else {
			a.say("登录时保持暂停")
		}
	}
}

type browseInfo struct {
	Wnd, Root       uintptr
	Display, Title  *uint16
	Flags           uint32
	Callback, Param uintptr
	Image           int32
}

func localPath(path string) bool {
	if !filepath.IsAbs(path) || strings.HasPrefix(path, "\\\\") {
		return false
	}
	vol := filepath.VolumeName(path)
	if len(vol) != 2 || vol[1] != ':' {
		return false
	}
	typ := windows.GetDriveType(wide(vol + "\\"))
	return typ == 2 || typ == 3
}
func validLocalFolder(dir string) bool {
	if !localPath(dir) {
		return false
	}
	for p := filepath.Clean(dir); ; p = filepath.Dir(p) {
		attrs, err := windows.GetFileAttributes(wide(p))
		if err != nil || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return false
		}
		if filepath.Dir(p) == p {
			return true
		}
	}
}
func (a *ui) selectFolder() {
	if a.picking {
		return
	}
	a.picking = true
	defer func() { a.picking = false; a.redraw() }()
	buffer := make([]uint16, 32768)
	info := browseInfo{Wnd: a.hwnd, Display: &buffer[0], Title: wide("选择文件接收的默认目录（本机普通文件夹）"), Flags: 0x0001 | 0x0040 | 0x0200}
	pidl, _, _ := shell.NewProc("SHBrowseForFolderW").Call(uintptr(unsafe.Pointer(&info)))
	if pidl == 0 {
		return
	}
	defer windows.NewLazySystemDLL("ole32.dll").NewProc("CoTaskMemFree").Call(pidl)
	clear(buffer)
	ok, _, _ := shell.NewProc("SHGetPathFromIDListEx").Call(pidl, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), 0)
	if ok == 0 {
		a.say("只能选择本机普通文件夹")
		return
	}
	dir := windows.UTF16ToString(buffer)
	if !validLocalFolder(dir) {
		a.say("不支持网络位置或重定向的文件夹")
		return
	}
	next := a.prefs
	if next.ReceiveFolder != dir {
		next.AutoReceive = [networkInvalid]fileGrant{}
	}
	next.ReceiveFolder = dir
	if a.savePrefs(next) {
		a.say("已设置默认接收目录；更换目录后需重新开启自动接收")
	}
}

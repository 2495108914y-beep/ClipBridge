package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// One grant per authenticated phone and route, never per name, source address or group.
// Changing the desktop certificate, Android profile or folder invalidates it.
type fileGrant struct {
	Desktop, Phone, Folder string
}

func fileDigest(b []byte) string {
	hash := sha256.Sum256(b)
	return hex.EncodeToString(hash[:])
}
func (a *ui) fileGrantFor(phone string) fileGrant {
	if a.id == nil || len(a.id.Cert) == 0 || len(phone) != 64 || a.prefs.ReceiveFolder == "" {
		return fileGrant{}
	}
	return fileGrant{fileDigest(a.id.Cert), phone, fileDigest([]byte(a.prefs.ReceiveFolder))}
}

// Immutable, copied on write so outer preferences remain comparable.
type deviceGrants map[string]fileGrant

func setDeviceGrant(next *preferences, mode int, pin string, g fileGrant) {
	if mode >= networkInvalid {
		return
	}
	if pin == "" {
		next.AutoReceive[mode] = g
		return
	}
	grants := deviceGrants{}
	if next.DeviceGrants != nil {
		grants = maps.Clone(*next.DeviceGrants)
	}
	k := deviceRoute(mode) + ":" + pin
	if g.Phone == "" {
		delete(grants, k)
	} else {
		grants[k] = g
	}
	next.DeviceGrants = &grants
}
func (a *ui) selectedDevicePin() string {
	if a.newPhone {
		return ""
	}
	p, _ := a.selectedPhone()
	return p.Pin
}
func (a *ui) approvedFilePhone() string {
	mode := a.prefs.networkMode()
	if mode >= networkInvalid {
		return ""
	}
	if a.newPhone {
		return ""
	}
	g := a.prefs.AutoReceive[mode]
	if pin := a.selectedDevicePin(); pin != "" {
		if a.prefs.DeviceGrants == nil {
			return ""
		}
		g = (*a.prefs.DeviceGrants)[deviceRoute(mode)+":"+pin]
	}
	if g.Phone == "" || g != a.fileGrantFor(g.Phone) {
		return ""
	}
	return g.Phone
}
func fileCode(pin string) string {
	if len(pin) != 64 {
		return ""
	}
	return strings.ToUpper(pin[:4] + " " + pin[4:8] + " " + pin[8:12] + " " + pin[12:16])
}
func (a *ui) fileAutoHint() (bool, string) {
	phone := a.approvedFilePhone()
	if phone == "" {
		return false, "按所选手机和线路保存；关闭后逐次确认。"
	}
	if a.active != nil && a.active.filePhonePin != phone {
		return true, "当前手机未授权，仍需确认。换手机请先关闭。"
	}
	return true, "仅限手机 " + fileCode(phone) + "；不会自动打开。"
}
func (a *ui) toggleFileAuto() {
	mode := a.prefs.networkMode()
	if mode >= networkInvalid || a.picking {
		return
	}
	if a.approvedFilePhone() != "" {
		next := a.prefs
		setDeviceGrant(&next, mode, a.selectedDevicePin(), fileGrant{})
		if a.savePrefs(next) {
			a.say("已关闭自动接收，后续文件请逐次确认")
		}
		return
	}
	p := a.active
	if !a.canVerifyFilePhone(p) {
		a.say("请先连接支持文件身份核对的新版手机")
		return
	}
	if a.prefs.ReceiveFolder == "" {
		a.selectFolder()
	}
	dir := a.prefs.ReceiveFolder
	if dir == "" {
		return
	}
	if !a.safeAutoFolder(dir) {
		a.say("请选择可用的本机普通接收目录")
		return
	}
	g := a.fileGrantFor(p.filePhonePin)
	if !a.canVerifyFilePhone(p) || g.Phone == "" || a.prefs.networkMode() != mode {
		return
	}
	message := "请在手机「设置 › 文件接收」核对本机文件指纹：\n\n" + fileCode(g.Phone) + "\n\n" +
		"仅当指纹一致时开启。今后此手机通过当前连接方式发送的文件将无需逐次确认，自动保存到：\n" + dir + "\n\n" +
		"不会覆盖已有文件或自动打开。确认开启？"
	// A modal Win32 dialog may pump other connection events. Recheck this
	// precise socket and folder after the one-time authorization returns.
	if !popup(a.hwnd, message, 0x124) {
		return
	}
	if a.prefs.networkMode() != mode || !a.canVerifyFilePhone(p) || g != a.fileGrantFor(p.filePhonePin) || !a.safeAutoFolder(dir) {
		a.say("手机或目录已变更，未开启自动接收")
		return
	}
	next := a.prefs
	setDeviceGrant(&next, mode, a.selectedDevicePin(), g)
	if a.savePrefs(next) {
		a.say("已开启，仅自动接收这台手机后续发来的文件")
	}
}
func (a *ui) canVerifyFilePhone(p *peer) bool {
	return p != nil && a.active == p && a.srv != nil && a.srv.active() == p && p.fileV2 &&
		len(p.filePhonePin) == 64 && p.files.alive()
}
func (a *ui) safeAutoFolder(dir string) bool {
	if !validLocalFolder(dir) || filepath.Clean(dir) != dir || filepath.Dir(dir) == dir {
		return false
	}
	// Never create unreviewed files in launch locations or in the program
	// and configuration directories (also compare filesystem aliases).
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	blocked := []string{filepath.Dir(exe), a.paths.profileDir, a.paths.stable.dir}
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Startup, windows.FOLDERID_CommonStartup} {
		folder, err := windows.KnownFolderPath(id, 0x4000) // KF_FLAG_DONT_VERIFY
		if err != nil || folder == "" {
			return false
		}
		blocked = append(blocked, folder)
	}
	stat, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for _, bad := range blocked {
		if strings.EqualFold(dir, bad) {
			return false
		}
		if localPath(bad) {
			if other, e := os.Stat(bad); e == nil && os.SameFile(stat, other) {
				return false
			}
		}
	}
	return true
}
func autoFileName(name string) bool {
	if !localFilename(name) || strings.HasPrefix(name, ".") {
		return false
	}
	switch strings.ToLower(name) {
	case "desktop.ini", "autorun.inf":
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".lnk", ".url", ".scf", ".library-ms", ".search-ms":
		return false
	}
	return true
}

// The automatic path uses the same staging, route cap, hash and atomic
// no-replace move as manual saves. No save dialog, launching or overwrites.
type autoFileSink struct {
	*diskSink
	parent os.FileInfo
}

func (*autoFileSink) automaticReceipt() {}
func (s *autoFileSink) commit() error {
	dir := filepath.Dir(s.path)
	latest, err := os.Stat(dir)
	if err != nil || !validLocalFolder(dir) || !os.SameFile(s.parent, latest) {
		return errors.New("接收目录已变更")
	}
	return s.diskSink.commit()
}
func (a *ui) tryAutoFile(p *peer, rx fileView) bool {
	if a.picking || !rx.Waiting || rx.offered.Before(a.fileAutoSince) || rx.ticket == nil || !a.canVerifyFilePhone(p) ||
		a.approvedFilePhone() != p.filePhonePin || !autoFileName(rx.Name) ||
		rx.Size < 0 || rx.Size > p.fileLimit() {
		return false
	}
	dir := a.prefs.ReceiveFolder
	if !a.safeAutoFolder(dir) {
		return false
	}
	parent, err := os.Stat(dir)
	if err != nil {
		return false
	}
	var free uint64
	if windows.GetDiskFreeSpaceEx(wide(dir), &free, nil, nil) != nil || free < uint64(rx.Size)+(32<<20) {
		return false
	}
	path, err := defaultDestination(dir, rx.Name)
	if err != nil || filepath.Dir(path) != dir || !autoFileName(filepath.Base(path)) {
		return false
	}
	dst, err := newDiskSink(path)
	if err != nil {
		return false
	}
	if !a.canVerifyFilePhone(p) || a.approvedFilePhone() != p.filePhonePin || a.prefs.ReceiveFolder != dir {
		dst.abort()
		return false
	}
	if !p.files.acceptTicket(rx.ID, rx.ticket, &autoFileSink{dst, parent}) {
		return false
	}
	a.say("正在接收文件 · 自动保存到默认目录")
	return true
}
func (a *ui) fileNotice(title, detail string) {
	if !a.tray {
		return
	}
	info := notifyIconData{Wnd: a.hwnd, ID: 1, Flags: 16, InfoFlags: 1}
	info.Size = uint32(unsafe.Sizeof(info))
	copy(info.InfoTitle[:], windows.StringToUTF16(title))
	copy(info.Info[:], windows.StringToUTF16(detail))
	trayIcon.Call(1, uintptr(unsafe.Pointer(&info)))
}

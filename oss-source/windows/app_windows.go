package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/skip2/go-qrcode"
	"golang.org/x/sys/windows"
	"net"
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

const (
	className           = "ClipBridgeDesktop.v1"
	title               = "剪桥  ·  ClipBridge"
	winStyle            = 0x00CA0000 // WS_CAPTION | WS_SYSMENU | WS_MINIMIZEBOX
	appTray             = 0x8010
	appEvent            = 0x8011
	appShow             = 0x8012
	appHistoryError     = 0x8013
	clipboardWriteTimer = 5
	clipboardReadTimer  = 6
	qrTimeout           = 1
	pairTimeout         = 2
	networkCheck        = 3
	trayRetry           = 4
)

type point struct{ X, Y int32 }
type rect struct{ L, T, R, B int32 }
type msg struct {
	Wnd     uintptr
	ID      uint32
	W, L    uintptr
	Time    uint32
	Pt      point
	Private uint32
}
type wndClass struct {
	Size, Style                        uint32
	WndProc                            uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	Menu, Name                         *uint16
	SmallIcon                          uintptr
}
type notifyIconData struct {
	Size                uint32
	Wnd                 uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Timeout             uint32
	InfoTitle           [64]uint16
	InfoFlags           uint32
	GUID                [16]byte
	BalloonIcon         uintptr
}

var (
	post             = user.NewProc("PostMessageW")
	show             = user.NewProc("ShowWindow")
	foreground       = user.NewProc("SetForegroundWindow")
	destroy          = user.NewProc("DestroyWindow")
	setTimer         = user.NewProc("SetTimer")
	killTimer        = user.NewProc("KillTimer")
	invalidate       = user.NewProc("InvalidateRect")
	trayIcon         = shell.NewProc("Shell_NotifyIconW")
	loadIcon         = user.NewProc("LoadImageW")
	loadCursor       = user.NewProc("LoadCursorW")
	setCursor        = user.NewProc("SetCursor")
	registerListener = user.NewProc("AddClipboardFormatListener")
	removeListener   = user.NewProc("RemoveClipboardFormatListener")
	desktop          ui
)

type pendingClip struct {
	text   string
	who    *peer
	before uintptr
	tried  int
}
type ui struct {
	book                  phoneBook
	bookBlocked, newPhone bool
	listenID              *identity

	fileAutoSince  time.Time
	updater        windowsUpdateUI
	relayConfig    *relayConfig
	relayStatus    relayStatus
	stopRelay      context.CancelFunc
	stopRelayAudio context.CancelFunc
	vpnEP          vpnEndpoint
	activeVPN      vpnScope

	plainHS                             *historyStore
	plainClips                          []historyItem
	plainHistoryError                   bool
	computerName                        string
	localSound                          string
	muteRecoveryPending, muteRecovering bool

	sound                                        *audioSession
	soundPhase                                   string
	audioGen                                     uint64
	audioQueue                                   chan audioNotice
	audioEnding, audioDetails, audioFormat       string
	legacyOutput                                 string
	legacyChecking, audioDevicesLoading          bool
	lastReceived                                 string
	prefs                                        preferences
	clips                                        []historyItem
	runningAtLogin                               bool
	historyPage, historySelection, screen        int
	inbound                                      *pendingClip
	readRetries                                  int
	hwnd, instance, icon, smallIcon, arrow, hand uintptr
	taskbar                                      uint32
	tray, listener, picking                      bool
	paths                                        appDataPaths
	id                                           *identity
	ep                                           endpoint
	srv                                          *server
	active                                       *peer
	queue                                        chan event
	cb                                           clipboard
	qr                                           [][]bool
	note                                         string
	focus, hover, pressed                        int
	tracking                                     bool
	dpi                                          int
}

func popup(hwnd uintptr, message string, style uintptr) bool {
	r, _, _ := user.NewProc("MessageBoxW").Call(hwnd, uintptr(unsafe.Pointer(wide(message))), uintptr(unsafe.Pointer(wide(title))), style)
	return r == 6
}
func (a *ui) redraw()         { invalidate.Call(a.hwnd, 0, 0) }
func (a *ui) scale(v int) int { return (v*a.dpi + 48) / 96 }
func (a *ui) say(s string)    { a.note = s; a.redraw() }
func (a *ui) updateTray(op uintptr) {
	info := notifyIconData{Wnd: a.hwnd, ID: 1, Flags: 7, Callback: appTray, Icon: a.smallIcon}
	info.Size = uint32(unsafe.Sizeof(info))
	status := "已暂停"
	if a.active != nil {
		status = "已连接"
	} else if a.srv != nil {
		status = "等待手机连接"
	}
	if a.soundPhase == "stopping" {
		status += " / 正在停止"
	} else if a.soundPhase == "playing" {
		status += " / 正在传声音"
	} else if a.sound != nil {
		status += " / 等待收听"
	}
	if a.localSound == "muted" {
		status += " / 本机静音"
	}
	if a.muteRecoveryPending || a.legacyOutput != "" {
		status += " / 检查播放输出"
	}
	label, _ := windows.UTF16FromString("剪桥 · " + status)
	copy(info.Tip[:], label)
	ok, _, _ := trayIcon.Call(op, uintptr(unsafe.Pointer(&info)))
	a.tray = ok != 0 && op != 2
	if op != 2 {
		if !a.tray {
			setTimer.Call(a.hwnd, trayRetry, 4500, 0)
		} else {
			killTimer.Call(a.hwnd, trayRetry)
		}
	}
}
func (a *ui) reveal() {
	show.Call(a.hwnd, 9)
	foreground.Call(a.hwnd)
	a.redraw()
}
func (a *ui) conceal() {
	if a.qr != nil {
		a.note = "配对码已隐藏"
	}
	a.qr = nil
	killTimer.Call(a.hwnd, qrTimeout)
	a.redraw()
}
func (a *ui) hide() {
	a.conceal()
	if a.screen == screenHistory {
		a.changeScreen(screenHome)
	}
	if a.tray {
		show.Call(a.hwnd, 0)
		return
	}
	if popup(a.hwnd, "系统托盘暂不可用。要退出剪桥吗？", 0x124) {
		destroy.Call(a.hwnd)
	}
}

type menuItem struct {
	text     string
	selected bool
}

func (a *ui) menu(items []menuItem, pt point) int {
	h, _, _ := user.NewProc("CreatePopupMenu").Call()
	if h == 0 {
		return -1
	}
	defer user.NewProc("DestroyMenu").Call(h)
	for i, it := range items {
		var flags uintptr
		if it.selected {
			flags = 8
		}
		user.NewProc("AppendMenuW").Call(h, flags, uintptr(i+1), uintptr(unsafe.Pointer(wide(it.text))))
	}
	foreground.Call(a.hwnd)
	id, _, _ := user.NewProc("TrackPopupMenu").Call(h, 0x0102, uintptr(pt.X), uintptr(pt.Y), 0, a.hwnd, 0)
	post.Call(a.hwnd, 0, 0, 0)
	return int(id) - 1
}
func (a *ui) trayMenu() {
	var pt point
	user.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
	toggle := "开启同步"
	audio := "开启电脑声音"
	if a.sound != nil {
		audio = "停止电脑声音"
	}
	if a.srv != nil {
		toggle = "暂停同步"
	}
	switch a.menu([]menuItem{{"打开剪桥", false}, {toggle, false}, {"本机历史", false}, {"设置", false}, {audio, false}, {"数据目录…", false}, {"退出", false}}, pt) {
	case 0:
		a.reveal()
	case 1:
		if a.srv != nil {
			a.pause()
		} else {
			a.reveal()
			a.start()
		}
	case 2:
		a.reveal()
		a.changeScreen(screenHistory)
	case 3:
		a.reveal()
		a.changeScreen(screenSettings)
	case 4:
		a.allowAudio()
	case 5:
		a.dataFolderMenu(pt)
	case 6:
		destroy.Call(a.hwnd)
	}
}
func (a *ui) listenClipboard(on bool) bool {
	a.endAudio()
	a.active = nil
	a.inbound = nil
	a.lastReceived = ""
	killTimer.Call(a.hwnd, clipboardWriteTimer)
	killTimer.Call(a.hwnd, clipboardReadTimer)
	if a.listener {
		removeListener.Call(a.hwnd)
		a.listener = false
	}
	if !on {
		return true
	}
	a.cb.baselineNow()
	ok, _, _ := registerListener.Call(a.hwnd)
	a.listener = ok != 0
	return a.listener
}
func (a *ui) start() {
	if a.srv != nil {
		return
	}
	if a.id == nil {
		a.say("无法读取凭据，请先重置配对")
		return
	}
	var bindIP net.IP
	var bindNet *net.IPNet
	mode := a.prefs.networkMode()
	selected, gate := a.checkedIdentity(mode)
	if selected == nil {
		a.say("请先点「设备」选择或添加手机；未开启连接")
		return
	}
	var ve vpnEndpoint
	var scope vpnScope
	switch mode {
	case networkVPN:
		e, v, err := a.selectedVPN()
		if err != nil {
			a.say(err.Error())
			return
		}
		ve, scope = e, v
		bindIP = net.IP(scope.local.AsSlice())
	case networkRelay:
		if a.relayConfig == nil || !a.relayConfig.distinctFrom(selected) {
			a.say("请先在连接设置导入独立的中继凭据")
			return
		}
		bindIP, bindNet = a.publicBinding()
	case networkInvalid:
		a.say("连接模式设置冲突；请重新选择，当前保持暂停")
		return
	default:
		list := endpoints()
		if len(list) == 0 {
			a.say("请先连接局域网，再选择网络地址")
			return
		}
		if a.ep.ip == nil {
			a.ep = list[0]
		}
		found := false
		for _, e := range list {
			if a.ep.ip.Equal(e.ip) {
				a.ep = e
				found = true
				break
			}
		}
		if !found {
			a.ep = list[0]
			a.say("网络地址有变化，请确认地址后再开启")
			return
		}
		bindIP, bindNet = a.ep.ip, a.ep.subnet
	}
	if bindIP == nil {
		a.say("本机网络地址不可用，保持暂停")
		return
	}
	tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: bindIP, Port: port})
	if err != nil {
		a.say("无法监听此地址，请检查网络或端口 45873")
		return
	}
	var ln net.Listener = tcp
	if mode == networkVPN {
		ln, err = newVPNListener(tcp, scope, func() bool { return vpnRouteReady(ve, scope.phone) })
		if err != nil {
			a.say("无法限定组网监听地址，保持暂停")
			return
		}
	}
	hwnd, queue := a.hwnd, a.queue
	srv, err := listenSelected(ln, bindNet, selected, func(e event) bool {
		if e.kind == "files" && e.text == "progress" && len(queue) >= 8 {
			return true
		}
		if (e.kind == "clip" || e.kind == "sent") && len(queue) >= 16 {
			return false
		}
		select {
		case queue <- e:
			ok, _, _ := post.Call(hwnd, appEvent, 0, 0)
			return ok != 0
		default:
			return false
		}
	}, mode == networkLAN && physicalLAN(a.ep), a.audioAutoAllowed(), gate, a.computerName)
	if err != nil {
		a.say("无法启动加密服务，请重置配对")
		return
	}
	a.srv = srv
	a.listenID = selected
	if mode == networkVPN {
		a.vpnEP, a.activeVPN = ve, scope
		if timer, _, _ := setTimer.Call(a.hwnd, networkCheck, 3000, 0); timer == 0 {
			a.stop("无法监测组网路由变化；保持暂停")
			return
		}
		a.updateTray(1)
		a.say("组网穿透已开启，仅允许已设安卓地址；请在手机上扫码")
		return
	}
	if mode == networkRelay {
		a.beginRelayClipboard(srv, *a.relayConfig)
		a.updateTray(1)
		a.say("正在主动连接自建中继；无需开放电脑的入站端口")
		return
	}
	if a.prefs.ResumeLAN {
		next := a.prefs
		next.Last = grab(a.ep)
		if next.Last != a.prefs.Last && !a.savePrefs(next) {
			a.stop("无法保存登录恢复地址，同步已暂停")
			return
		}
	}
	setTimer.Call(a.hwnd, networkCheck, 12000, 0)
	a.updateTray(1)
	a.say("未标记的密码和验证码也可能同步，请提前暂停")
}
func (a *ui) stop(note string) {
	a.newPhone = false
	a.listenID = nil
	if a.stopRelay != nil {
		a.stopRelay()
		a.stopRelay = nil
	}
	a.endAudio()
	if a.srv != nil {
		a.srv.stop()
		a.srv = nil
	}
	a.vpnEP, a.activeVPN = vpnEndpoint{}, vpnScope{}
	a.listenClipboard(false)
	a.conceal()
	a.cb.expirePair()
	killTimer.Call(a.hwnd, networkCheck)
	a.updateTray(1)
	a.say(note)
}
func (a *ui) handleEvent(e event) {
	if e.source != a.srv || a.srv == nil {
		return
	}
	switch e.kind {
	case "enroll":
		a.approvePhone(e)
	case "relay_0", "relay_1", "relay_2", "relay_3", "relay_4":
		n := relayStatus(e.kind[len(e.kind)-1] - '0')
		if a.relayStatus == relayDenied && n == relayOffline {
			return
		}
		a.relayStatus = n
		if a.active == nil {
			a.updateTray(1)
			a.redraw()
		}
	case "files":
		a.fileEvent(e)
	case "audio_start", "audio_cancel":
		a.handleAutomaticAudio(e)
	case "error":
		if a.prefs.networkMode() == networkVPN {
			a.stop("组网监听已停止；检查原网卡、地址与路由后重新开启")
			return
		}
		a.stop("网络监听中断，请重新开启同步")
	case "up":
		if a.srv.active() != e.who {
			return
		}
		if !a.listenClipboard(true) {
			a.stop("系统剪贴板监听失败，请重试")
			return
		}
		a.active = e.who
		a.phoneConnected(e.who)
		a.conceal()
		a.cb.expirePair()
		a.updateTray(1)
		a.say("已连接「" + e.who.name + "」；可以复制新文字")
	case "down":
		if a.active != e.who {
			return
		}
		a.listenClipboard(false)
		a.updateTray(1)
		a.say("手机已断开，等待自动重连")
	case "sent":
		if a.active == e.who && a.srv.active() == e.who {
			a.say(time.Now().Format("15:04:05") + "   已发往手机")
		}
	case "clip":
		if a.active != e.who || a.srv.active() != e.who {
			return
		}
		a.lastReceived = e.text
		a.inbound = &pendingClip{text: e.text, who: e.who, before: clipSeq()}
		a.writeIncoming()
	}
}
func (a *ui) writeIncoming() {
	killTimer.Call(a.hwnd, clipboardWriteTimer)
	attempt := a.inbound
	if attempt == nil || a.srv == nil || attempt.who != a.active || attempt.who != a.srv.active() {
		a.inbound = nil
		return
	}
	switch a.cb.put(attempt.text, false, a.prefs.WinHistory, attempt.before) {
	case putOK:
		a.appendHistory(attempt.text, true)
		a.say(time.Now().Format("15:04:05") + "   已写入系统剪贴板，可 Ctrl+V")
	case putBusy:
		if attempt.tried < 9 {
			attempt.tried++
			setTimer.Call(a.hwnd, clipboardWriteTimer, uintptr(15+25*attempt.tried), 0)
			return
		}
		a.say("系统剪贴板持续占用，请在手机上重新发送")
	case putNewer:
		a.say("检测到新复制，未覆盖；可从手机再次发送")
	default:
		a.say("写入未完成，请在手机上重新发送")
	}
	a.inbound = nil
}
func (a *ui) localCopy() {
	killTimer.Call(a.hwnd, clipboardReadTimer)
	if a.active == nil || a.srv == nil || a.active != a.srv.active() {
		return
	}
	s, note, busy := a.cb.read()
	if busy {
		if a.readRetries < 7 {
			a.readRetries++
			setTimer.Call(a.hwnd, clipboardReadTimer, uintptr(20+15*a.readRetries), 0)
			return
		}
		a.say("读取剪贴板超时，请重新复制")
	}
	a.readRetries = 0
	if note != "" {
		a.say(note)
		return
	}
	if s != "" {
		if a.active.send(s) {
			a.appendHistory(s, false)
			a.say("正在发送…")
		} else {
			a.say("未能发送，请检查连接或缩短文本")
		}
	}
}
func (a *ui) pause() {
	if a.prefs.ResumeLAN && a.prefs.Last.IP != "" {
		next := a.prefs
		next.Last = binding{}
		if !a.savePrefs(next) {
			if a.runningAtLogin && switchLogin(false) == nil {
				a.runningAtLogin = false
				a.stop("同步和登录启动已关闭；无法保存恢复地址")
			} else {
				a.stop("已暂停；无法更新登录设置，请检查配置目录")
			}
			return
		}
	}
	a.stop("已暂停，连接和监听已关闭")
}

func (a *ui) chooseNetwork() {
	list := endpoints()
	if len(list) == 0 {
		a.say("未发现可用的局域网 IPv4 地址")
		return
	}
	var items []menuItem
	for _, e := range list {
		items = append(items, menuItem{e.ip.String() + "     " + e.name, e.ip.Equal(a.ep.ip)})
	}
	pt := point{int32(a.scale(36)), int32(a.scale(240))}
	user.NewProc("ClientToScreen").Call(a.hwnd, uintptr(unsafe.Pointer(&pt)))
	idx := a.menu(items, pt)
	if idx < 0 || idx >= len(list) {
		return
	}
	if a.ep.ip.Equal(list[idx].ip) {
		a.ep = list[idx]
		a.redraw()
		return
	}
	if a.srv != nil {
		if !popup(a.hwnd, "切换地址会断开当前连接。切换后需重新开启同步，并在手机上更新配对。是否继续？", 0x124) {
			return
		}
		a.pause()
	}
	a.ep = list[idx]
	a.say("地址已更新，请开启同步")
}
func (a *ui) reset() {
	a.conceal()
	if !popup(a.hwnd, "重置后，所有线路的手机将断开，已保存的全部手机配对将失效。确定重置吗？", 0x124) {
		return
	}
	a.pause()
	a.say("正在重置配对…")
	id, err := newIdentity(a.paths.identityPath())
	if err != nil {
		a.say("重置未完成，旧凭据仍可能有效")
		return
	}
	a.id = id
	a.loadPhones()
	// Old grants cannot match the replacement certificate even if saving fails.
	next := a.prefs
	next.AutoReceive = [networkInvalid]fileGrant{}
	next.DeviceGrants = nil
	if !a.savePrefs(next) {
		a.say("配对已重置；旧自动接收授权已失效")
		return
	}
	a.say("配对已重置，请重新开启同步并配对")
}
func (a *ui) activate(id int) {
	switch id {
	case devicesButton:
		a.deviceMenu()
	case updateSettingsButton:
		a.changeScreen(screenUpdate)
	case updateOfficialButton:
		a.updateRouteSet(a.prefs.UpdateMirror, false)
	case updateMirrorButton:
		a.activateUpdateMirror()
	case updatePresetButton:
		a.chooseUpdatePreset()
	case updatePasteMirrorButton:
		a.pasteUpdateMirror()
	case updateClearMirrorButton:
		a.updateRouteSet("", false)
	case updateCheckButton:
		a.checkUpdates()
	case updateDownloadButton:
		a.downloadUpdate()
	case updateFolderButton:
		a.copyUpdateFolder()
	case updateCancelButton:
		a.stopUpdate()
	case updateExitButton:
		a.restartWithUpdate()
	case audioButton:
		a.allowAudio()
	case audioSettingsButton:
		a.changeScreen(screenAudio)
	case audioDefaultButton:
		a.chooseSound(audioDefault)
	case audioFixedButton:
		a.chooseSound(audioFixed)
	case audioWinSettingsButton:
		a.openSoundSettings()
	case audioCopyDiagnosticButton:
		a.copyAudioDetails()
	case audioPhoneOnlyButton:
		a.togglePhoneOnly()
	case audioAutomaticButton:
		a.toggleAudioAutomatic()
	case audioRecoverMuteButton:
		a.recoverMute()
	case audioLegacyButton:
		a.checkLegacyAudio()
		a.say("正在读取旧版设备记录，不会修改系统声音")
	case settingsButton:
		a.changeScreen(screenSettings)
	case historyButton:
		a.changeScreen(screenHistory)
	case backButton, aLoginButton, aResumeButton, aFileAutoButton, aFolderButton, aClearFolderButton, aHistoryToggleButton, aWinHistoryButton, recopyButton, hPrevButton, hNextButton, hRestoreButton, hDeleteButton, hClearButton:
		a.extraButton(id)
	case sendButton, acceptButton, cancelButton, altSaveButton:
		a.handleFileButton(id)
	case toggleButton:
		if a.srv == nil {
			a.start()
		} else {
			a.pause()
		}
	case selectButton:
		a.changeScreen(screenNetwork)
	case networkLANButton:
		a.changeNetworkMode(networkLAN)
	case networkRelayButton:
		a.changeNetworkMode(networkRelay)
	case networkVPNButton:
		a.changeNetworkMode(networkVPN)
	case networkVPNAdapterButton:
		a.chooseVPNAdapter()
	case networkVPNPhoneButton:
		a.pasteVPNPhone()
	case networkAddressButton:
		a.chooseNetwork()
	case networkPasteButton:
		a.pasteRelaySetup()
	case networkClearButton:
		a.clearRelaySetup()
	case qrButton:
		if a.srv == nil {
			return
		}
		if a.qr != nil {
			a.conceal()
			return
		}
		uri := a.pairingURI()
		if uri == "" {
			a.say("网络未就绪，暂不生成配对码")
			return
		}
		q, err := qrcode.New(uri, qrcode.Medium)
		if err != nil {
			a.say("二维码生成失败，请改用配对串")
			return
		}
		a.qr = q.Bitmap()
		setTimer.Call(a.hwnd, qrTimeout, 90000, 0)
		a.say("配对码将在 90 秒后隐藏，请勿分享")
	case copyButton:
		if a.srv == nil {
			return
		}
		uri := a.pairingURI()
		if uri == "" {
			a.say("网络未就绪，暂不生成配对串")
			return
		}
		if a.cb.write(uri, true) {
			setTimer.Call(a.hwnd, pairTimeout, 60000, 0)
			a.say("配对串已复制，若未替换将在 60 秒后清除")
		} else {
			a.say("复制失败，请重试")
		}
	case resetButton:
		a.reset()
	case quitButton:
		destroy.Call(a.hwnd)
	}
}
func (a *ui) timer(id uintptr) {
	switch id {
	case clipboardWriteTimer:
		a.writeIncoming()
	case clipboardReadTimer:
		a.localCopy()
	case qrTimeout:
		a.conceal()
		a.say("配对码已隐藏")
	case pairTimeout:
		a.cb.expirePair()
		if a.cb.pairSeq == 0 {
			killTimer.Call(a.hwnd, pairTimeout)
		}
	case trayRetry:
		a.updateTray(0)
	case networkCheck:
		if a.srv == nil {
			return
		}
		switch a.prefs.networkMode() {
		case networkVPN:
			if !a.vpnReady() {
				a.stop("组网网卡或安卓路由已改变；已暂停，未切换到其他网络")
			}
			return
		case networkLAN:
		default:
			return
		}
		for _, e := range endpoints() {
			if e.ip.Equal(a.ep.ip) && e.name == a.ep.name && e.subnet.String() == a.ep.subnet.String() {
				return
			}
		}
		a.ep = endpoint{}
		a.stop("网络已改变，请重新选择网络地址并开启")
	}
}
func (a *ui) key(k uintptr) {
	if a.screen == screenHistory && (k == 0x26 || k == 0x28) && len(a.clips) > 0 {
		idx := a.historySelection
		if idx < 0 {
			idx = a.historyPage * historyRows
		} else if k == 0x26 {
			idx--
		} else {
			idx++
		}
		a.historySelection = max(0, min(len(a.clips)-1, idx))
		a.historyPage = a.historySelection / historyRows
		a.redraw()
		return
	}
	switch k {
	case 9, 0x25, 0x26, 0x27, 0x28:
		shift, _, _ := user.NewProc("GetKeyState").Call(0x10)
		delta := 1
		if k == 0x25 || k == 0x26 || (k == 9 && shift&0x8000 != 0) {
			delta = -1
		}
		for {
			a.focus += delta
			if a.focus < 1 {
				a.focus = lastButton
			}
			if a.focus > lastButton {
				a.focus = 1
			}
			if a.enabled(a.focus) {
				break
			}
		}
		a.redraw()
	case 0x0D, 0x20:
		if a.focus > 0 && a.enabled(a.focus) {
			a.activate(a.focus)
		}
	case 0x1B:
		if a.screen != screenHome {
			a.changeScreen(screenHome)
			return
		}
		if a.qr != nil {
			a.conceal()
		} else {
			a.hide()
		}
	}
}

type trackMouse struct {
	Size, Flags uint32
	Wnd         uintptr
	Hover       uint32
}

func wndProc(hwnd, m, w, l uintptr) uintptr {
	a := &desktop
	if a.hwnd != 0 && m == uintptr(a.taskbar) && m != 0 {
		a.updateTray(0)
		return 0
	}
	switch m {
	case 0x0F: // WM_PAINT
		if a.hwnd != 0 {
			a.paint()
			return 0
		}
	case 0x14:
		return 1 // erase in back buffer only
	case 0x10:
		a.hide()
		return 0
	case 0x05:
		if w == 1 && a.tray {
			a.hide()
		}
		return 0
	case 0x06:
		if w&0xffff == 0 && a.qr != nil {
			a.conceal()
		}
		return 0
	case 0x02:
		a.stopUpdate()
		a.stop("")
		a.waitAudioExit()
		a.flushHistory()
		a.updateTray(2)
		user.NewProc("PostQuitMessage").Call(0)
		return 0
	case 0x16:
		if w != 0 {
			destroy.Call(hwnd)
		}
		return 0
	case 0x100:
		if l&(1<<30) == 0 {
			a.key(w)
		}
		return 0
	case 0x113:
		a.timer(w)
		return 0
	case 0x31D:
		a.readRetries = 0
		a.localCopy()
		return 0
	case 0x200:
		current := a.hit(l)
		if !a.tracking {
			t := trackMouse{Flags: 2, Wnd: hwnd}
			t.Size = uint32(unsafe.Sizeof(t))
			user.NewProc("TrackMouseEvent").Call(uintptr(unsafe.Pointer(&t)))
			a.tracking = true
		}
		if current > 0 {
			setCursor.Call(a.hand)
		} else {
			setCursor.Call(a.arrow)
		}
		if current != a.hover {
			a.hover = current
			a.redraw()
		}
		return 0
	case 0x2A3:
		a.hover = 0
		a.tracking = false
		a.redraw()
		return 0
	case 0x201:
		if a.screen == screenHistory {
			a.selectHistory(l)
		}
		a.pressed = a.hit(l)
		a.focus = 0
		if a.pressed != 0 {
			user.NewProc("SetCapture").Call(hwnd)
		}
		a.redraw()
		return 0
	case 0x202:
		id := a.pressed
		a.pressed = 0
		user.NewProc("ReleaseCapture").Call()
		if id > 0 && id == a.hit(l) {
			a.activate(id)
		}
		return 0
	case 0x215:
		a.pressed = 0
		a.redraw()
		return 0
	case appEvent:
		select {
		case e := <-a.queue:
			a.handleEvent(e)
		default:
		}
		return 0
	case appUpdate:
		select {
		case r := <-a.updater.events:
			a.applyUpdateResult(r)
		default:
		}
		return 0
	case appAudio:
		select {
		case e := <-a.audioQueue:
			a.handleAudio(e)
		default:
		}
		return 0
	case appHistoryError:
		a.say("无法保存本机历史，可能只能在本次运行查看")
		return 0
	case appShow:
		a.reveal()
		return 0
	case appTray:
		switch l {
		case 0x202, 0x203, 0x405:
			a.reveal()
		case 0x205:
			a.trayMenu()
		}
		return 0
	}
	result, _, _ := user.NewProc("DefWindowProcW").Call(hwnd, m, w, l)
	return result
}

func main() {
	if maybeRunUpdateHelper() {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err == nil {
		defer windows.CoUninitialize()
	}
	if maybeRunOfflineFolder() {
		return
	}
	mutex, err := windows.CreateMutex(nil, false, wide("Local\\ClipBridge.Desktop.v1"))
	if mutex != 0 {
		defer windows.CloseHandle(mutex)
	}
	if err == windows.ERROR_ALREADY_EXISTS {
		hwnd, _, _ := user.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(wide(className))), 0)
		if hwnd != 0 {
			post.Call(hwnd, appShow, 0, 0)
		}
		return
	}
	if err != nil {
		popup(0, "无法创建桌面会话。", 0x10)
		return
	}
	profileLock, err := acquireWindowsProfileLock()
	if err != nil {
		popup(0, "无法独占数据目录。请先退出同一 Windows 用户在其他会话运行的剪桥或数据目录工具。", 0x10)
		return
	}
	defer windows.CloseHandle(profileLock)
	a := &desktop
	var closeDataRoots func()
	a.paths, a.id, closeDataRoots, err = openWindowsAppData()
	if err != nil {
		if popup(0, "无法读取当前数据目录或配对凭据。未创建新配对，也未自动切到默认目录。\r\n\r\n是否退出本次启动，打开离线数据目录工具？", 0x124) {
			if launchOfflineFolder(folderRecover) != nil {
				popup(0, "未能启动离线目录工具。数据未修改。", 0x10)
			}
		}
		return
	}
	defer closeDataRoots()
	a.note = "只同步新复制的纯文本，不保留历史"
	if eps := endpoints(); len(eps) > 0 {
		a.ep = eps[0]
	}
	a.queue = make(chan event, 32)
	a.audioQueue = make(chan audioNotice, 32)
	a.computerName, _ = os.Hostname()
	a.computerName = safeDeviceName(a.computerName, "Windows 电脑")
	a.instance, _, _ = kernel.NewProc("GetModuleHandleW").Call(0)
	a.dpi = 96
	if f := user.NewProc("GetDpiForSystem"); f.Find() == nil {
		v, _, _ := f.Call()
		if v >= 96 {
			a.dpi = int(v)
		}
	}
	var work rect
	if ok, _, _ := user.NewProc("SystemParametersInfoW").Call(48, 0, uintptr(unsafe.Pointer(&work)), 0); ok == 0 {
		work = rect{0, 0, 1024, 768}
	}
	frameDpi := a.dpi
	h, w := int(work.B-work.T), int(work.R-work.L)
	a.dpi = max(66, min(a.dpi, (h-a.scale(56))*96/height, (w-24)*96/width))
	a.icon, _, _ = loadIcon.Call(a.instance, 2, 1, uintptr(a.scale(32)), uintptr(a.scale(32)), 0x8000)
	a.smallIcon, _, _ = loadIcon.Call(a.instance, 2, 1, uintptr(a.scale(16)), uintptr(a.scale(16)), 0x8000)
	if a.icon == 0 {
		a.icon, _, _ = user.NewProc("LoadIconW").Call(0, 32512)
	}
	if a.smallIcon == 0 {
		a.smallIcon = a.icon
	}
	a.arrow, _, _ = loadCursor.Call(0, 32512)
	a.hand, _, _ = loadCursor.Call(0, 32649)
	cls := wndClass{WndProc: syscall.NewCallback(wndProc), Instance: a.instance, Icon: a.icon, SmallIcon: a.smallIcon, Cursor: a.arrow, Name: wide(className)}
	cls.Size = uint32(unsafe.Sizeof(cls))
	if ok, _, _ := user.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&cls))); ok == 0 {
		popup(0, "无法初始化桌面窗口。", 0x10)
		return
	}
	bounds := rect{0, 0, int32(a.scale(width)), int32(a.scale(height))}
	adjust := user.NewProc("AdjustWindowRectExForDpi")
	if adjust.Find() == nil {
		adjust.Call(uintptr(unsafe.Pointer(&bounds)), winStyle, 0, 0, uintptr(frameDpi))
	} else {
		user.NewProc("AdjustWindowRectEx").Call(uintptr(unsafe.Pointer(&bounds)), winStyle, 0, 0)
	}
	ww, wh := int(bounds.R-bounds.L), int(bounds.B-bounds.T)
	a.hwnd, _, _ = user.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(cls.Name)), uintptr(unsafe.Pointer(wide(title))), winStyle, uintptr(int(work.L)+(w-ww)/2), uintptr(int(work.T)+(h-wh)/2), uintptr(ww), uintptr(wh), 0, 0, a.instance, 0)
	if a.hwnd == 0 {
		popup(0, "创建窗口失败。", 0x10)
		return
	}
	if !a.cb.init(a.hwnd) {
		popup(a.hwnd, "无法注册剪贴板保护格式，已停止运行。", 0x10)
		return
	}
	if dark := dwm.NewProc("DwmSetWindowAttribute"); dark.Find() == nil {
		var on uint32 = 1
		dark.Call(a.hwnd, 20, uintptr(unsafe.Pointer(&on)), 4)
		bg := uint32(colorRef(navy))
		dark.Call(a.hwnd, 35, uintptr(unsafe.Pointer(&bg)), 4)
	}
	msgID, _, _ := user.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(wide("TaskbarCreated"))))
	a.taskbar = uint32(msgID)
	a.updateTray(0)
	a.historySelection = -1
	a.loadPrefs()
	a.loadPhones()
	a.setAudioAutoEnabled(a.audioAutoAllowed())
	a.readRelayConfig()
	a.setupUpdates()
	a.initHistory()
	a.checkLegacyAudio()
	a.checkMuteRecord()
	login := len(os.Args) == 2 && os.Args[1] == "--login"
	if login {
		a.loginStart()
	}
	if !login || !a.tray {
		show.Call(a.hwnd, 5)
		user.NewProc("UpdateWindow").Call(a.hwnd)
	}
	get := user.NewProc("GetMessageW")
	translate := user.NewProc("TranslateMessage")
	dispatch := user.NewProc("DispatchMessageW")
	var message msg
	for {
		r, _, _ := get.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		translate.Call(uintptr(unsafe.Pointer(&message)))
		dispatch.Call(uintptr(unsafe.Pointer(&message)))
	}
}
func (a *ui) fingerprint() string {
	if a.id == nil {
		return "—"
	}
	fp := sha256.Sum256(a.id.Cert)
	return fmt.Sprintf("%x", fp[:6])
}

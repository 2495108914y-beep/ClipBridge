package main

import (
	"fmt"
	"unsafe"
)

const (
	width  = 574
	height = 741
	navy   = 0x0c1220
	card   = 0x151f32
	line   = 0x26354a
	mint   = 0x56e6ca
	white  = 0xedf3fa
	muted  = 0x9bacc4
	low    = 0x70839f
	dark   = 0x0d1a2a
)
const (
	toggleButton = iota + 1
	selectButton
	qrButton
	copyButton
	resetButton
	sendButton
	acceptButton
	cancelButton
	quitButton
	settingsButton
	historyButton
	backButton
	aLoginButton
	aResumeButton
	aFolderButton
	aClearFolderButton
	aHistoryToggleButton
	aWinHistoryButton
	hPrevButton
	hNextButton
	hRestoreButton
	hDeleteButton
	hClearButton
	altSaveButton
	recopyButton
	audioButton
	audioSettingsButton
	audioDefaultButton
	audioFixedButton
	audioWinSettingsButton
	audioCopyDiagnosticButton
	audioLegacyButton
	audioPhoneOnlyButton
	audioRecoverMuteButton
	networkLANButton
	networkRelayButton
	networkAddressButton
	networkPasteButton
	networkClearButton
	_ // Retired history tab positions; keep the IDs of all subsequent controls.
	_
	updateSettingsButton
	updateCheckButton
	updateCancelButton
	updateDownloadButton
	updateFolderButton
	updateExitButton
	updateOfficialButton
	updateMirrorButton
	updatePasteMirrorButton
	updateClearMirrorButton
	updatePresetButton
	networkVPNButton
	networkVPNAdapterButton
	networkVPNPhoneButton
	audioAutomaticButton
	aFileAutoButton
	devicesButton
	lastButton = devicesButton
)

type box struct{ x, y, w, h int }

var boxes = [...]box{
	{},
	{421, 101, 108, 44},
	{22, 186, 530, 52},
	{260, 363, 131, 42},
	{400, 363, 130, 42},
	{260, 421, 100, 36},
	{421, 505, 108, 36}, {351, 552, 86, 36}, {465, 552, 64, 36}, {467, 694, 85, 32},
	{465, 20, 82, 34}, {374, 20, 82, 34}, {445, 20, 102, 34},
	{421, 181, 108, 37}, {421, 246, 108, 37}, {379, 332, 69, 36}, {458, 332, 71, 36}, {421, 469, 108, 36}, {421, 535, 108, 36},
	{26, 537, 76, 36}, {111, 537, 76, 36}, {254, 537, 96, 36}, {358, 537, 78, 36}, {444, 537, 100, 36},
	{383, 552, 75, 36}, {399, 421, 131, 36}, {395, 625, 134, 41},
	{311, 625, 76, 41}, {41, 276, 226, 40}, {280, 276, 249, 40},
	{41, 617, 154, 36}, {206, 617, 144, 36}, {361, 617, 169, 36},
	{394, 379, 136, 37}, {377, 656, 153, 32},
	{41, 243, 150, 42}, {379, 243, 150, 42}, {41, 414, 206, 40}, {41, 450, 226, 38}, {280, 450, 249, 38}, {}, {},
	{395, 105, 150, 36}, {42, 402, 223, 39}, {280, 402, 246, 39}, {42, 520, 148, 40}, {202, 520, 172, 40}, {385, 520, 141, 40},
	{42, 207, 223, 37}, {280, 207, 246, 37}, {208, 277, 165, 37}, {381, 277, 149, 37}, {42, 277, 158, 37},
	{210, 243, 150, 42}, {41, 426, 231, 39}, {289, 426, 240, 39}, {394, 433, 136, 37}, {421, 388, 108, 36},
	{293, 20, 73, 34},
}

func (a *ui) bound(id int) box {
	if id == acceptButton && a.prefs.ReceiveFolder != "" {
		return box{280, 552, 96, 36}
	}
	return boxes[id]
}
func (a *ui) enabled(id int) bool {
	if a.screen == screenUpdate {
		u := &a.updater
		switch id {
		case backButton:
			return true
		case updateCancelButton:
			return u.busy
		case updateOfficialButton, updatePasteMirrorButton, updatePresetButton:
			return u.configured && !u.busy
		case updateMirrorButton, updateClearMirrorButton:
			return u.configured && !u.busy && (u.mirrorDraft != "" || a.prefs.UpdateMirror != "")
		case updateCheckButton:
			return u.configured && !u.busy && u.staged == ""
		case updateDownloadButton:
			return u.configured && !u.busy && u.candidate.Build > windowsBuild && u.staged == ""
		case updateFolderButton, updateExitButton:
			return u.configured && !u.busy && u.staged != ""
		default:
			return false
		}
	}

	if a.screen == screenNetwork {
		mode := a.prefs.networkMode()
		switch id {
		case backButton, networkLANButton, networkVPNButton, networkRelayButton:
			return true
		case networkAddressButton:
			return mode == networkLAN
		case networkVPNAdapterButton, networkVPNPhoneButton:
			return mode == networkVPN && a.srv == nil
		case networkPasteButton:
			return mode == networkRelay && a.srv == nil
		case networkClearButton:
			return mode == networkRelay && a.srv == nil && a.relayConfig != nil
		}
		return false
	}

	if a.screen == screenAudio {
		if id == backButton || id == audioWinSettingsButton || id == audioAutomaticButton {
			return true
		}
		if id == audioCopyDiagnosticButton {
			return a.fullAudioDetails() != ""
		}
		if id == audioLegacyButton {
			return !a.legacyChecking
		}
		if id == audioPhoneOnlyButton {
			return a.audioMode() == audioDefault && a.sound == nil && !a.muteRecovering
		}
		if id == audioRecoverMuteButton {
			return a.sound == nil && !a.muteRecovering && a.muteRecoveryPending
		}
		return !a.audioDevicesLoading && a.sound == nil && (id == audioDefaultButton || id == audioFixedButton)
	}
	if a.screen == screenSettings {
		if id == aResumeButton {
			return a.prefs.networkMode() == networkLAN
		}
		return id == aFileAutoButton || id == updateSettingsButton || id == backButton || id == aLoginButton || id == aFolderButton || id == aClearFolderButton && a.prefs.ReceiveFolder != "" || id == aHistoryToggleButton || id == aWinHistoryButton
	}
	if a.screen == screenHistory {
		picked := a.historySelection >= 0 && a.historySelection < len(a.clips)
		return id == backButton || id == hPrevButton && a.historyPage > 0 || id == hNextButton && (a.historyPage+1)*historyRows < len(a.clips) || id == hRestoreButton && picked || id == hDeleteButton && picked || id == hClearButton && a.historyCanClear()
	}
	if id == audioSettingsButton {
		return true
	}
	if id == audioButton {
		return !a.muteRecovering && a.soundPhase != "stopping" && (a.active != nil || a.sound != nil)
	}
	if id == devicesButton {
		return !a.picking && !a.bookBlocked && a.id != nil
	}
	if id >= backButton && id != altSaveButton && id != recopyButton {
		return false
	}
	if id == recopyButton {
		return a.lastReceived != ""
	}
	if id == altSaveButton && a.prefs.ReceiveFolder == "" {
		return false
	}
	if id == sendButton {
		return a.active != nil && !a.picking
	}
	if id == acceptButton || id == cancelButton || id == altSaveButton {
		_, rx := a.fileViews()
		return !a.picking && rx.ID != "" && !rx.Finalizing && (id == cancelButton || rx.Waiting)
	}
	return !((id == qrButton || id == copyButton) && a.srv == nil)
}
func (a *ui) hit(l uintptr) int {
	x, y := int(int16(l)), int(int16(l>>16))
	for id := range boxes {
		r := a.bound(id)
		if id != 0 && a.enabled(id) && x >= a.scale(r.x) && x < a.scale(r.x+r.w) && y >= a.scale(r.y) && y < a.scale(r.y+r.h) {
			return id
		}
	}
	return 0
}

type paintStruct struct {
	DC                 uintptr
	Erase              int32
	Rect               rect
	Restore, IncUpdate int32
	Reserved           [32]byte
}

var (
	beginPaint   = user.NewProc("BeginPaint")
	endPaint     = user.NewProc("EndPaint")
	drawText     = user.NewProc("DrawTextW")
	fillRect     = user.NewProc("FillRect")
	getStock     = gdi.NewProc("GetStockObject")
	createBrush  = gdi.NewProc("CreateSolidBrush")
	selectObject = gdi.NewProc("SelectObject")
	deleteObject = gdi.NewProc("DeleteObject")
	createFont   = gdi.NewProc("CreateFontW")
	colorText    = gdi.NewProc("SetTextColor")
	roundRect    = gdi.NewProc("RoundRect")
	createDC     = gdi.NewProc("CreateCompatibleDC")
	deleteDC     = gdi.NewProc("DeleteDC")
	createBitmap = gdi.NewProc("CreateCompatibleBitmap")
	bitBlt       = gdi.NewProc("BitBlt")
	drawIcon     = user.NewProc("DrawIconEx")
)

type painter struct {
	*ui
	dc      uintptr
	fonts   map[int]uintptr
	brushes map[int]uintptr
}

func colorRef(rgb int) uintptr { return uintptr((rgb&0xff)<<16 | (rgb & 0xff00) | (rgb >> 16)) }
func (p *painter) brush(rgb int) uintptr {
	if b := p.brushes[rgb]; b != 0 {
		return b
	}
	b, _, _ := createBrush.Call(colorRef(rgb))
	p.brushes[rgb] = b
	return b
}
func (p *painter) font(size, weight int) uintptr {
	key := size*1000 + weight
	if f := p.fonts[key]; f != 0 {
		return f
	}
	f, _, _ := createFont.Call(uintptr(-p.scale(size)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(wide("Microsoft YaHei UI"))))
	p.fonts[key] = f
	return f
}
func (p *painter) panel(b box, radius, rgb int) {
	prev, _, _ := selectObject.Call(p.dc, p.brush(rgb))
	rad := uintptr(p.scale(radius * 2))
	roundRect.Call(p.dc, uintptr(p.scale(b.x)), uintptr(p.scale(b.y)), uintptr(p.scale(b.x+b.w)+1), uintptr(p.scale(b.y+b.h)+1), rad, rad)
	selectObject.Call(p.dc, prev)
}
func (p *painter) fill(x, y, w, h, rgb int) {
	b := rect{int32(x), int32(y), int32(x + w), int32(y + h)}
	fillRect.Call(p.dc, uintptr(unsafe.Pointer(&b)), p.brush(rgb))
}
func (p *painter) label(b box, s string, size, weight, color int, align uintptr) {
	r := rect{int32(p.scale(b.x)), int32(p.scale(b.y)), int32(p.scale(b.x + b.w)), int32(p.scale(b.y + b.h))}
	prev, _, _ := selectObject.Call(p.dc, p.font(size, weight))
	colorText.Call(p.dc, colorRef(color))
	drawText.Call(p.dc, uintptr(unsafe.Pointer(wide(s))), 0xffffffff, uintptr(unsafe.Pointer(&r)), 0x8824|align)
	selectObject.Call(p.dc, prev)
}
func (p *painter) text(x, y, w, h int, s string, size, weight, color int) {
	p.label(box{x, y, w, h}, s, size, weight, color, 0)
}
func (p *painter) button(id int, s string, primary, flat bool) {
	b := p.bound(id)
	bg, fg := line, white
	if flat {
		bg = card
		fg = muted
		if id == quitButton {
			bg = navy
		}
	}
	if primary {
		bg = mint
		fg = navy
	}
	if p.hover == id {
		if primary {
			bg = 0x86efdc
		} else {
			bg = 0x34465e
			fg = white
		}
	}
	if p.pressed == id {
		bg = 0x21584f
		fg = white
	}
	if !p.enabled(id) {
		bg = 0x1b283d
		fg = low
	}
	if p.focus == id {
		p.panel(box{b.x - 2, b.y - 2, b.w + 4, b.h + 4}, 12, white)
	}
	p.panel(b, 10, bg)
	size := 14
	if flat {
		size = 13
	}
	p.label(b, s, size, 600, fg, 1)
}
func (p *painter) code() {
	// Paint whole QR modules, including the quiet zone, into a square.
	if p.qr != nil {
		size := p.scale(206)
		n := len(p.qr)
		unit := size / n
		x, y := p.scale(36), p.scale(266)
		p.fill(x, y, size, size, 0xffffff)
		pad := (size - unit*n) / 2
		for row, cols := range p.qr {
			for col := 0; col < n; {
				if !cols[col] {
					col++
					continue
				}
				end := col + 1
				for end < n && cols[end] {
					end++
				}
				p.fill(x+pad+col*unit, y+pad+row*unit, (end-col)*unit, unit, 0)
				col = end
			}
		}
		return
	}
	p.panel(box{36, 266, 206, 206}, 13, navy)
	color := muted
	if p.active != nil {
		color = mint
	}
	p.panel(box{64, 331, 76, 53}, 7, color)
	p.panel(box{67, 334, 70, 47}, 5, navy)
	p.panel(box{98, 383, 8, 8}, 1, color)
	p.panel(box{84, 390, 36, 3}, 1, color)
	p.panel(box{175, 323, 39, 71}, 7, color)
	p.panel(box{178, 326, 33, 65}, 5, navy)
	p.panel(box{188, 385, 13, 3}, 1, color)
	for i := 0; i < 3; i++ {
		p.panel(box{146 + i*10, 356, 4, 4}, 2, mint)
	}
	p.label(box{43, 411, 192, 26}, "Windows   /   Android", 13, 600, muted, 1)
	p.label(box{44, 285, 190, 24}, "LAN     •     TLS", 11, 600, low, 1)
}

// Dual fixed-height lanes: filename/state, exact byte counters, then a progress track.
// No animation timer or duplicate file/network reads are needed.
func (p *painter) fileMeter(v fileView, y, w, tint int) {
	const x = 117
	pct := int(v.barPercent())
	title := v.Status
	if v.Name != "" {
		title += " · " + v.Name
	}
	p.text(x, y, w-49, 18, title, 12, 600, white)
	p.label(box{x + w - 48, y, 48, 18}, fmt.Sprintf("%d%%", pct), 12, 600, tint, 2)
	p.text(x, y+17, w, 18, byteSize(v.Done)+" / "+byteSize(v.Size), 11, 400, muted)
	p.panel(box{x, y + 36, w, 4}, 2, 0x354960)
	if pct > 0 {
		p.panel(box{x, y + 36, w * pct / 100, 4}, 2, tint)
	}
}
func (p *painter) draw() {
	p.fill(0, 0, p.scale(width), p.scale(height), navy)
	side := uintptr(p.scale(40))
	drawIcon.Call(p.dc, uintptr(p.scale(21)), uintptr(p.scale(17)), p.icon, side, side, 0, 0, 3)
	p.text(72, 17, 60, 39, "剪桥", 24, 700, white)
	p.text(134, 23, 160, 33, "CLIPBRIDGE   /   "+windowsVersion, 14, 600, muted)
	switch p.screen {
	case screenUpdate:
		p.updateSettings()
		return
	case screenNetwork:
		p.networkSettings()
		return
	case screenAudio:
		p.audioSettings()
		return
	case screenSettings:
		p.settings()
		return
	case screenHistory:
		p.historyScreen()
		return
	}
	p.button(devicesButton, "设备 ▾", false, false)
	p.button(settingsButton, "设置", false, false)
	p.button(historyButton, "本机历史", false, false)
	p.panel(box{22, 72, 530, 101}, 17, card)
	status, hint, dot, button := "同步已暂停", "开启后，仅接受同一局域网内的配对设备", muted, "开启同步"
	netMode := p.prefs.networkMode()
	switch netMode {
	case networkVPN:
		hint = "只通过已选私有网卡连接指定安卓手机"
		if p.prefs.VPNPhone == "" || p.prefs.VPNLocal == "" {
			status = "组网穿透待设置"
			hint = "请先选择电脑组网网卡、粘贴安卓组网 IP"
		}
	case networkRelay:
		hint = "公网中继 · 连接你自己的 TLS 中继"
	case networkLAN:
		if p.ep.ip == nil {
			status = "未找到局域网"
			hint = "请连接 Wi-Fi 或网线，再选择网络地址"
		}
	default:
		status, hint = "连接设置需要确认", "请选择一种连接方式"
	}
	if p.srv != nil {
		status, hint, dot, button = "等待手机连接", "在安卓端扫码配对，已配对的手机可直接重连", 0xffc97e, "暂停同步"
	}
	if p.srv != nil && netMode == networkRelay && p.active == nil {
		status = p.relayStage()
		hint = "公网中继 · 端到端加密，等待已配对手机"
	}
	if p.active != nil {
		status, hint, dot = "已连接", p.active.name, mint
	}
	if p.active == nil {
		if phone, ok := p.selectedPhone(); ok && !p.newPhone {
			hint = "所选手机 · " + phone.Name + "  ·  " + phone.Pin[:8]
		} else if p.newPhone {
			hint = "请用新手机扫码，并核对两端的设备码"
		}
	}
	p.panel(box{42, 98, 14, 14}, 7, dot)
	p.text(67, 86, 338, 36, status, 22, 700, white)
	p.text(43, 123, 369, 30, hint, 14, 400, muted)
	p.button(toggleButton, button, p.srv == nil, false)
	addr := "选择网络地址"
	if p.ep.ip != nil {
		addr = fmt.Sprintf("%s:%d    ·    %s", p.ep.ip.String(), port, p.ep.name)
	}
	if p.focus == selectButton {
		p.panel(box{20, 184, 534, 56}, 14, white)
	}
	bg := card
	if p.hover == selectButton {
		bg = line
	}
	p.panel(boxes[selectButton], 12, bg)
	mode := "局域网"
	switch netMode {
	case networkVPN:
		mode, addr = "组网穿透", p.vpnEndpointLine()
	case networkRelay:
		mode, addr = "公网中继", p.relayEndpointLine()
	case networkInvalid:
		mode, addr = "连接设置", "尚未选择有效的连接方式"
	}
	p.text(42, 196, 74, 32, mode, 14, 450, muted)
	p.text(119, 196, 336, 32, addr, 14, 600, white)
	p.label(box{458, 196, 72, 32}, "连接设置", 14, 600, mint, 2)
	p.panel(box{22, 252, 530, 234}, 17, card)
	p.code()
	heading, tip := "连接手机", "开启同步后，在手机上扫描配对码。"
	if p.srv != nil {
		heading = "配对手机"
		tip = "只在自己的手机上使用，切勿分享。"
	}
	if p.active != nil {
		heading = "手机已配对"
		tip = "新手机请点「设备 → 添加手机」。"
	}
	p.text(261, 270, 262, 33, heading, 19, 700, white)
	p.text(261, 306, 270, 24, tip, 13, 400, muted)
	p.text(261, 330, 273, 24, "指纹前 12 位    "+p.fingerprint(), 13, 500, muted)
	action := "显示配对码"
	if p.qr != nil {
		action = "隐藏配对码"
	}
	p.button(qrButton, action, p.qr == nil && p.srv != nil && p.active == nil, false)
	p.button(copyButton, "复制配对串", false, false)
	p.button(resetButton, "重置全部", false, true)
	p.button(recopyButton, "重新复制手机文本", false, true)
	p.panel(box{22, 498, 530, 106}, 15, card)
	tx, rx := p.fileViews()
	sendText := "发送文件"
	if tx.ID != "" {
		sendText = "取消发送"
	}
	txLabel := tx.label()
	if txLabel == "" {
		txLabel = p.outgoingFileLimit()
	}
	p.text(41, 506, 67, 34, "发给手机", 14, 600, white)
	if tx.Completed || tx.ID != "" && !tx.Waiting {
		p.fileMeter(tx, 502, 293, 0x8AB9FF)
	} else {
		p.text(117, 506, 293, 34, txLabel, 13, 400, muted)
	}
	p.button(sendButton, sendText, false, false)
	p.panel(box{40, 546, 489, 1}, 0, line)
	p.text(41, 554, 67, 34, "手机发来", 14, 600, white)
	rxLabel := rx.label()
	if rxLabel == "" {
		rxLabel = "收到请求后，选择保存位置"
	}
	if rx.Waiting {
		if p.prefs.ReceiveFolder != "" {
			p.text(117, 552, 156, 36, rxLabel, 13, 500, mint)
			p.button(acceptButton, "保存到默认", true, false)
			p.button(altSaveButton, "另存为", false, false)
		} else {
			p.text(117, 552, 227, 36, rxLabel, 13, 500, mint)
			p.button(acceptButton, "另存为", true, false)
		}
		p.button(cancelButton, "拒绝", false, false)
	} else if rx.ID != "" || rx.Completed {
		p.fileMeter(rx, 551, 335, mint)
		if rx.ID != "" && !rx.Finalizing {
			p.button(cancelButton, "取消", false, false)
		}
	} else {
		p.text(117, 552, 410, 36, rxLabel, 13, 400, muted)
	}
	p.panel(box{22, 613, 530, 70}, 14, card)
	soundTitle, soundHint, soundAction := "电脑声音", "系统默认 · 多声道转立体声", "开启电脑声音"
	accent := white
	if p.phoneOnly() {
		soundHint = "系统默认 · 仅手机播放（兼容时）"
	}
	if p.audioMode() == audioFixed {
		soundHint = "指定设备 · " + p.prefs.SoundName
	}
	if p.legacyOutput != "" && p.sound == nil {
		soundTitle = "检查旧版播放输出"
		soundHint = "在声音设置可查看旧版路由提示"
		accent = 0xffc97e
	}
	if p.sound != nil {
		soundTitle = "等待手机收听"
		soundHint = "请在安卓端点接收电脑声音，授权等候 2 分钟。"
		soundAction = "停止电脑声音"
	}
	if p.soundPhase == "connecting" {
		soundTitle = "正在初始化采集"
		soundHint = "手机已连接，检查播放设备"
	}
	if p.soundPhase == "silent" {
		soundTitle = "已连接 · 未检测到声音"
		soundHint = "请播放一段声音或检查应用的输出"
	}
	if p.soundPhase == "stopping" {
		soundTitle = "正在停止并清理"
		soundHint = "正在关闭采集和声音连接"
		soundAction = "正在停止"
	}
	if p.soundPhase == "playing" {
		soundTitle = "正在发送电脑声音"
		soundHint = "仅送到已配对手机，随时可停止。"
		accent = mint
		switch p.localSound {
		case "waiting":
			soundHint = "等手机确认播放，再尝试静音本机"
		case "muted":
			soundTitle = "仅手机播放"
			soundHint = "电脑本机已临时静音"
		case "legacy":
			soundHint = "旧版安卓；电脑保持播放"
		case "fallback":
			soundTitle = "本机声音已恢复"
			soundHint = "静音后未检测到回环音频"
		case "unavailable":
			soundHint = "无法安全静音；电脑继续播放"
		case "override":
			soundHint = "你已手动调整，剪桥不再控制声音"
		case "pending_recovery":
			soundHint = "尚有旧静音记录，请到设置处理"
		}
	}
	if p.sound == nil && p.muteRecoveryPending {
		soundTitle = "检查上次本机静音"
		soundHint = "在电脑声音设置可恢复或检查"
		accent = 0xffc97e
	}
	p.text(41, 619, 262, 32, soundTitle, 17, 650, accent)
	p.text(41, 648, 266, 24, soundHint, 13, 400, muted)
	p.button(audioSettingsButton, "设置", false, false)
	p.button(audioButton, soundAction, p.sound != nil, false)
	p.text(26, 694, 437, 34, p.note, 13, 400, muted)
	p.button(quitButton, "退出", false, true)
}
func (a *ui) paint() {
	var ps paintStruct
	target, _, _ := beginPaint.Call(a.hwnd, uintptr(unsafe.Pointer(&ps)))
	if target == 0 {
		return
	}
	defer endPaint.Call(a.hwnd, uintptr(unsafe.Pointer(&ps)))
	w, h := uintptr(a.scale(width)), uintptr(a.scale(height))
	dc, _, _ := createDC.Call(target)
	bmp, _, _ := createBitmap.Call(target, w, h)
	old, _, _ := selectObject.Call(dc, bmp)
	nullPen, _, _ := getStock.Call(8)
	selectObject.Call(dc, nullPen)
	gdi.NewProc("SetBkMode").Call(dc, 1)
	p := painter{a, dc, make(map[int]uintptr), make(map[int]uintptr)}
	p.draw()
	bitBlt.Call(target, 0, 0, w, h, dc, 0, 0, 0x00cc0020)
	selectObject.Call(dc, old)
	deleteObject.Call(bmp)
	deleteDC.Call(dc)
	for _, f := range p.fonts {
		deleteObject.Call(f)
	}
	for _, b := range p.brushes {
		deleteObject.Call(b)
	}
}

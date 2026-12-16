package main

import (
	"strings"
	"unsafe"
)

const (
	audioDefault = "default"
	audioFixed   = "fixed"
)

func (a *ui) audioMode() string {
	if a.prefs.SoundMode == audioFixed {
		return audioFixed
	}
	return audioDefault // Defaults from 1.4 use read-only system capture, never auto-route.
}
func (a *ui) chooseSound(mode string) {
	if a.sound != nil || a.audioDevicesLoading {
		return
	}
	if mode == audioDefault {
		next := a.prefs
		next.SoundMode = audioDefault
		next.SoundID = ""
		next.SoundName = ""
		if a.savePrefs(next) {
			a.say("将采集 Windows 默认播放设备，不切换输出设备")
		}
		return
	}
	a.audioDevicesLoading = true
	a.say("正在查找 Windows 播放设备…")
	queue, hwnd := a.audioQueue, a.hwnd
	go func() {
		devices, err := playbackEndpoints()
		queue <- audioNotice{state: "devices", devices: devices, err: err}
		post.Call(hwnd, appAudio, 0, 0)
	}()
}
func (a *ui) offerDevices(e audioNotice) {
	a.audioDevicesLoading = false
	if a.screen != screenAudio || a.sound != nil {
		return
	}
	if e.err != nil {
		a.say("无法读取播放设备，请在系统声音设置确认输出设备")
		return
	}
	var items []menuItem
	for _, d := range e.devices {
		name := d.Name
		if d.Default {
			name += "  ·  当前默认"
		}
		items = append(items, menuItem{name, d.ID == a.prefs.SoundID})
	}
	if len(items) == 0 {
		a.say("没有启用的播放端，请检查 Windows 声音设置")
		return
	}
	pt := point{int32(a.scale(52)), int32(a.scale(251))}
	user.NewProc("ClientToScreen").Call(a.hwnd, uintptr(unsafe.Pointer(&pt)))
	i := a.menu(items, pt)
	if i < 0 || i >= len(e.devices) {
		return
	}
	target := e.devices[i]
	next := a.prefs
	next.SoundMode = audioFixed
	next.SoundID = target.ID
	next.SoundName = target.Name
	if a.savePrefs(next) {
		a.say("已指定播放端；让需要收听的应用从该设备播放")
	}
}
func (a *ui) openSoundSettings() {
	r, _, _ := shell.NewProc("ShellExecuteW").Call(a.hwnd, uintptr(unsafe.Pointer(wide("open"))), uintptr(unsafe.Pointer(wide("ms-settings:sound"))), 0, 0, 1)
	if r <= 32 {
		a.say("请手动打开 Windows 设置 → 系统 → 声音")
	}
}
func (a *ui) audioAutoAllowed() bool { return !a.prefs.SoundAutoOff }

func (a *ui) toggleAudioAutomatic() {
	next := a.prefs
	next.SoundAutoOff = !next.SoundAutoOff
	if !a.savePrefs(next) {
		return
	}
	a.setAudioAutoEnabled(a.audioAutoAllowed())
	if next.SoundAutoOff {
		a.say("已关闭手机一键收听；仍可在电脑手动开启")
	} else {
		a.say("已允许配对手机主动请求收听；连接时不会自动播放")
	}
}

func (p *painter) audioSettings() {
	p.button(backButton, "返回首页", false, false)
	p.text(23, 71, 516, 41, "电脑声音设置", 27, 700, white)
	p.text(23, 112, 518, 29, "便携版 · 不装驱动、不切换默认设备、不读取麦克风。", 14, 400, muted)
	p.panel(box{22, 153, 530, 330}, 15, card)
	p.text(41, 165, 490, 35, "选择播放设备", 19, 700, white)
	p.text(42, 205, 489, 28, "系统默认：采集 Windows 当前默认播放设备。", 13, 400, muted)
	p.text(42, 236, 489, 28, "指定设备：采集你选中的现有播放端，包含已装虚拟端。", 13, 400, muted)
	p.button(audioDefaultButton, "系统默认", p.audioMode() == audioDefault, false)
	p.button(audioFixedButton, "指定设备", p.audioMode() == audioFixed, false)
	chosen := p.prefs.SoundName
	if p.audioMode() == audioDefault {
		chosen = "Windows 当前默认播放设备"
	}
	p.text(43, 330, 497, 32, "当前播放端： "+chosen, 14, 600, white)
	p.text(43, 371, 343, 28, "仅手机播放", 16, 650, white)
	phoneHint := "手机确认后尝试临时静音电脑"
	if p.audioMode() == audioFixed {
		phoneHint = "指定设备模式不会静音电脑"
	}
	p.text(43, 396, 343, 27, phoneHint, 13, 400, muted)
	phoneLabel := "已关闭"
	if p.phoneOnly() {
		phoneLabel = "已开启"
	}
	p.button(audioPhoneOnlyButton, phoneLabel, p.phoneOnly(), false)
	p.text(43, 422, 343, 28, "手机一键收听", 16, 650, white)
	p.text(43, 448, 343, 25, "手机主动请求时开启；只连接不会传声", 13, 400, muted)
	p.button(audioAutomaticButton, aBool(p.audioAutoAllowed()), p.audioAutoAllowed(), false)
	p.panel(box{22, 495, 530, 170}, 15, card)
	p.text(41, 501, 495, 34, "音频诊断", 18, 700, white)
	details := p.fullAudioDetails()
	lines := strings.Split(details, "\n")
	if details == "" {
		p.text(41, 538, 495, 25, "5.1 / 7.1 等多声道转换成手机立体声。", 13, 400, muted)
		p.text(41, 563, 495, 25, "播放端、混音格式和故障会显示在这里，可复制完整诊断。", 13, 400, muted)
	} else {
		for i, l := range lines[:min(3, len(lines))] {
			p.text(41, 536+i*23, 495, 22, l, 13, 500, muted)
		}
	}
	p.button(audioWinSettingsButton, "系统声音设置", false, false)
	p.button(audioCopyDiagnosticButton, "复制诊断", false, false)
	p.button(audioLegacyButton, "检查旧版输出", false, false)
	if p.muteRecoveryPending {
		p.text(32, 661, 338, 26, "发现未清理的静音记录；恢复前不会再次静音。", 13, 500, 0xffc97e)
		p.button(audioRecoverMuteButton, "恢复电脑声音", true, false)
	} else if p.legacyOutput != "" {
		p.text(32, 661, 510, 26, "旧版可能仍指向虚拟声卡；请在系统声音设置手动选回扬声器。", 13, 500, 0xffc97e)
	}
	p.text(26, 692, 522, 35, p.note, 13, 400, muted)
}

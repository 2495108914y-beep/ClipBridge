package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const appAudio = 0x8014

type audioNotice struct {
	gen               uint64
	state, text, mode string
	devices           []playbackEndpoint
	err               error
}

func (a *ui) endAudio() {
	if a.sound != nil {
		a.denyAudioGrant(a.sound.grant)
	}
	if a.stopRelayAudio != nil {
		a.stopRelayAudio()
		a.stopRelayAudio = nil
	}
	if a.sound != nil && a.soundPhase != "stopping" {
		a.soundPhase = "stopping"
		a.sound.stop()
		a.updateTray(1)
		a.redraw()
	}
}
func (a *ui) waitAudioExit() {
	if a.sound == nil {
		return
	}
	select {
	case <-a.sound.done:
	case <-time.After(4500 * time.Millisecond):
	}
}
func (a *ui) allowAudio() {
	if a.muteRecovering {
		a.say("正在处理上次静音，请稍后开启电脑声音")
		return
	}
	if a.sound != nil {
		if a.soundPhase != "stopping" {
			a.endAudio()
			a.say("正在停止电脑声音")
		}
		return
	}
	a.prepareAudio(nil)
}

func (a *ui) validAudioRequest(e event) bool {
	return e.source != nil && a.srv == e.source && e.who != nil &&
		a.active == e.who && e.source.active() == e.who && e.who.audioAuto && fileID(e.text)
}

func (a *ui) denyAudioGrant(g *audioGrant) {
	if g == nil || g.replied {
		return
	}
	g.replied = true
	if a.validAudioRequest(g.request) {
		g.request.who.enqueue(frame{T: "audio_denied", ID: g.request.text})
	}
}

func (a *ui) replyAudioPrepared() {
	if a.sound == nil || !a.sound.relayReady || a.sound.grant == nil {
		return
	}
	g := a.sound.grant
	if g.replied {
		return
	}
	if !a.validAudioRequest(g.request) || a.sound.owner != g.request.who ||
		!a.sound.waiting() || (g.automatic && !a.audioAutoAllowed()) {
		a.denyAudioGrant(g)
		if g.automatic {
			a.endAudio()
		}
		return
	}
	if _, fresh := g.request.who.audioGate.ageForGrant(g.request.text, time.Now()); !fresh {
		a.denyAudioGrant(g)
		if g.automatic {
			a.endAudio()
		}
		return
	}
	f := frame{T: "audio_prepared", ID: g.request.text}
	if g.automatic {
		f.AudioProof = 1
	}
	g.replied = true
	if !g.request.who.enqueue(f) && g.automatic {
		// A blocked control channel must not leave an automatic lease open.
		a.endAudio()
	}
}

func (a *ui) handleAutomaticAudio(e event) {
	if !a.validAudioRequest(e) {
		return
	}
	if e.kind == "audio_cancel" {
		if a.sound != nil && a.sound.grant != nil {
			g := a.sound.grant
			if g.request.text == e.text && g.request.who == e.who && g.request.source == e.source {
				g.replied = true // the phone already abandoned this action
				if g.automatic {
					a.endAudio()
				} else {
					// Don't stop audio the desktop explicitly armed. A
					// subsequent phone tap can request a new acknowledgement.
					a.sound.grant = nil
				}
			}
		}
		return
	}
	if e.kind != "audio_start" {
		return
	}
	g := &audioGrant{request: e}
	if _, fresh := e.who.audioGate.ageForGrant(e.text, time.Now()); !fresh {
		a.denyAudioGrant(g)
		return
	}
	if a.sound != nil {
		if a.sound.owner == e.who && a.soundPhase == "waiting" && a.sound.waiting() &&
			(a.sound.grant == nil || (!a.sound.grant.automatic && a.sound.grant.replied)) {
			// Legacy manual authorization already exists. This ACK is a
			// compatibility signal, not a new grant to start capture.
			a.sound.grant = g
			a.replyAudioPrepared()
		} else {
			a.denyAudioGrant(g)
		}
		return
	}
	if a.muteRecovering || !a.audioAutoAllowed() {
		a.denyAudioGrant(g)
		return
	}
	g.automatic = true
	if !a.prepareAudio(g) {
		a.denyAudioGrant(g)
	}
}

func (a *ui) setAudioAutoEnabled(enabled bool) {
	if a.srv != nil {
		a.srv.setAudioAutoEnabled(enabled)
	}
	if !enabled {
		a.cancelAutomaticAudio()
	}
}

func (a *ui) cancelAutomaticAudio() {
	if a.sound != nil && a.sound.grant != nil && a.sound.grant.automatic {
		a.endAudio()
	}
}

func (a *ui) prepareAudio(g *audioGrant) bool {
	p := a.active
	if a.srv == nil || p == nil || a.srv.active() != p {
		a.say("请先让安卓连接剪桥，再开启电脑声音")
		return false
	}
	if g != nil && (!g.automatic || !a.validAudioRequest(g.request) || !a.audioAutoAllowed()) {
		return false
	}
	remote, remoteOK := p.raw.RemoteAddr().(*net.TCPAddr)
	local, localOK := p.raw.LocalAddr().(*net.TCPAddr)
	if !remoteOK || remote == nil || remote.IP.To4() == nil ||
		!localOK || local == nil || local.IP.To4() == nil {
		a.say("当前会话无法开启声音")
		return false
	}
	bindIP := a.ep.ip
	netMode := a.prefs.networkMode()
	switch netMode {
	case networkVPN:
		if !a.activeVPN.accepts(p.raw.LocalAddr(), remote) || !a.vpnReady() {
			a.stop("组网网卡或安卓路由已改变；已暂停同步")
			return false
		}
		bindIP = net.IP(a.activeVPN.local.AsSlice())
	case networkRelay:
		if a.relayConfig == nil || !remote.IP.Equal(net.IPv4(127, 0, 0, 1)) ||
			!local.IP.Equal(net.IPv4(127, 0, 0, 1)) {
			a.say("请先建立公网配对连接")
			return false
		}
		bindIP, _ = a.publicBinding()
	case networkLAN:
		if a.ep.ip == nil || !local.IP.Equal(a.ep.ip) || a.ep.subnet == nil ||
			!remote.IP.IsPrivate() || !a.ep.subnet.Contains(remote.IP) {
			a.say("只向已配对的同局域网手机发送电脑声音")
			return false
		}
	default:
		a.say("请先选择有效的连接方式")
		return false
	}
	mode, id := a.audioMode(), a.prefs.SoundID
	if mode != audioDefault && id == "" {
		a.say("在电脑声音的设置里先选定播放设备")
		return false
	}
	token, wait := a.id.Token, audioWait
	if p.devicePin != "" {
		if len(p.deviceAudio) != 32 {
			return false
		}
		token = p.deviceAudio
	}
	var proof [32]byte
	if g != nil {
		var ok bool
		proof, ok = automaticAudioProof(token, g.request.text)
		if !ok {
			return false
		}
		defer clear(proof[:])
		token, wait = proof[:], audioAutoLease
	}
	tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: bindIP, Port: audioPort})
	if err != nil {
		switch {
		case errors.Is(err, windows.WSAEADDRINUSE):
			a.say("声音端口 45874 被占用，请退出旧版或预览程序")
		case errors.Is(err, windows.WSAEACCES):
			a.say("Windows 阻止打开 45874；检查专用网络或系统策略")
		default:
			a.say("无法监听声音端口 45874，请确认当前连接地址")
		}
		a.audioDetails = "网络: 无法绑定 TCP 45874；" + err.Error()
		return false
	}
	var ln net.Listener = tcp
	if netMode == networkVPN {
		e, v := a.vpnEP, a.activeVPN
		ln, err = newVPNListener(tcp, v, func() bool { return vpnRouteReady(e, v.phone) })
		if err != nil {
			a.say("无法限定组网声音监听；未开始采集")
			return false
		}
	}
	if g != nil {
		// Count the lease from the authenticated phone request, not from
		// when the desktop finally processed its UI queue.
		age, fresh := p.audioGate.ageForGrant(g.request.text, time.Now())
		if !fresh {
			ln.Close()
			return false
		}
		wait = audioAutoLease - age
	}
	a.audioGen++
	a.audioEnding = ""
	a.audioDetails = ""
	a.audioFormat = ""
	a.localSound = ""
	if a.phoneOnly() {
		if a.muteRecoveryPending {
			a.localSound = "pending_recovery"
		} else if !p.audioReady {
			a.localSound = "legacy"
		} else {
			a.localSound = "waiting"
		}
	}
	gen, hwnd, queue := a.audioGen, a.hwnd, a.audioQueue
	send := func(e audioNotice) {
		// One attempt has a small set of lifecycle messages. Source signal
		// changes are bounded; if the UI is occupied, only those may drop.
		select {
		case queue <- e:
			post.Call(hwnd, appAudio, 0, 0)
		default:
			if e.state != "audible" && e.state != "silent" {
				go func() {
					select {
					case queue <- e:
						post.Call(hwnd, appAudio, 0, 0)
					case <-time.After(time.Second):
					}
				}()
			}
		}
	}
	notify := func(state string) { send(audioNotice{gen: gen, state: state}) }
	signal := func(audible bool) {
		if audible {
			notify("audible")
		} else {
			notify("silent")
		}
	}
	device := func(name, mix string) {
		send(audioNotice{gen: gen, state: "format", text: fmt.Sprintf("播放端: %s\n混音: %s", name, mix)})
	}
	if mode == audioDefault {
		id = ""
	}
	var phoneReady chan struct{}
	if p.audioReady {
		phoneReady = make(chan struct{})
	}
	source := captureEndpointWithDiagnostics(id, signal, device)
	if a.phoneOnly() && !a.muteRecoveryPending && phoneReady != nil {
		source = captureEndpointWithPhoneOnly(id, signal, device, notify, a.mutePath(), phoneReady)
	}
	// Record the underlying render/WASAPI failure locally, not secrets or
	// audio. Transport still returns the same preview protocol / EOF.
	wrapped := func(ctx context.Context, rate chan<- int, frames chan []byte) error {
		err := source(ctx, rate, frames)
		if err != nil && !errors.Is(err, context.Canceled) {
			state := "source_error"
			if errors.Is(err, errAudioFormat) {
				state = "format_error"
			}
			send(audioNotice{gen: gen, state: state, text: err.Error()})
		}
		return err
	}
	a.sound = beginAudioTimed(ln, a.srv.cfg, token, remote.IP, p.end, wrapped, notify, phoneReady, wait)
	a.sound.owner = p
	a.sound.grant = g
	a.sound.relayReady = netMode != networkRelay
	done := a.sound.done
	if netMode == networkRelay {
		ctx, cancel := context.WithCancel(context.Background())
		a.stopRelayAudio = cancel
		cfg := *a.relayConfig
		go runRelay(ctx, cfg, relaySound, func(state relayStatus) {
			switch state {
			case relayStandby:
				notify("relay_audio_standby")
			case relayConnecting, relayOffline:
				notify("relay_audio_not_ready")
			case relayDenied:
				notify("relay_audio_denied")
			}
		})
		go func() { <-done; cancel(); notify("cleaned") }()
	} else {
		go func() { <-done; notify("cleaned") }()
	}

	a.soundPhase = "waiting"
	a.updateTray(1)
	if g != nil {
		a.say("已配对手机请求接收电脑声音；正在准备")
		a.replyAudioPrepared()
	} else {
		a.say("请在已配对的安卓端点「接收电脑声音」")
	}
	return true
}
func (a *ui) handleAudio(e audioNotice) {
	if e.gen == 0 {
		if a.handleMuteRecovery(e) {
			return
		}
		switch e.state {
		case "devices":
			a.offerDevices(e)
			a.redraw()
		case "legacy_checked":
			a.legacyChecking = false
			a.legacyOutput = e.text
			if e.err != nil && e.text == "" {
				a.legacyOutput = "无法读取旧版输出；请在 Windows 手动选择常用扬声器"
			}
			if a.note == "正在读取旧版设备记录，不会修改系统声音" {
				if e.err != nil {
					a.say("无法检查旧版输出，请在 Windows 确认当前设备")
				} else if e.text != "" {
					a.say("仍指向旧虚拟端；请在系统声音设置手动切回")
				} else {
					a.say("未发现旧版遗留的虚拟播放输出")
				}
			}
			a.updateTray(1)
			a.redraw()

		}
		return
	}
	if a.sound == nil || a.audioGen != e.gen {
		return
	}
	switch e.state {
	case "waiting":
		return
	case "relay_audio_standby":
		a.sound.relayReady = true
		a.replyAudioPrepared()
	case "relay_audio_not_ready":
		a.sound.relayReady = false
	case "auth_error":
		a.say("手机声音身份校验未通过，请核对当前配对")
	case "connected":
		if a.soundPhase != "stopping" {
			a.soundPhase = "connecting"
			a.say("连接成功，正在启动播放端采集")
		}
	case "format":
		a.audioFormat = e.text
		a.redraw()
	case "playing":
		if a.soundPhase == "stopping" {
			return
		}
		if a.soundPhase != "silent" {
			a.soundPhase = "playing"
		}
		a.updateTray(1)
		a.trayAudioPrompt()
		switch a.localSound {
		case "legacy":
			a.say("手机可收听；旧版安卓不会确认播放，本机不静音")
		case "pending_recovery":
			a.say("手机可收听；先处理上次静音记录，再用仅手机播放")
		default:
			a.say("采集已启动，已连接的手机可后台收听")
		}
	case "audible":
		if a.soundPhase == "silent" {
			a.soundPhase = "playing"
			a.updateTray(1)
			a.say("已检测到播放声音，正在发送")
		}
	case "silent":
		if a.soundPhase == "stopping" {
			return
		}
		a.soundPhase = "silent"
		if !strings.Contains(a.audioDetails, "未检测到非静音") {
			a.addAudioDetail("信号: 至少 2.5 秒未检测到非静音，可检查应用的固定输出。")
		}
		a.updateTray(1)
		if a.localSound != "fallback" && a.localSound != "muted" {
			a.say("已连通但没有声音；请播放测试音，检查应用的输出")
		}
	case "local_muted":
		a.localSound = "muted"
		a.updateTray(1)
		a.say("仅手机播放：电脑本机输出已临时静音")
	case "local_fallback":
		a.localSound = "fallback"
		a.updateTray(1)
		a.addAudioDetail("仅手机播放：静音后回环未检测到有效音频，已恢复电脑声音")
		a.say("静音后未检测到有效音频；已恢复电脑声音")
	case "local_unavailable":
		a.localSound = "unavailable"
		a.updateTray(1)
		a.addAudioDetail("仅手机播放：没有修改电脑静音；该设备无法安全使用此功能")
		a.say("无法安全临时静音电脑；手机仍可继续收听")
	case "local_restored":
		if a.localSound != "fallback" {
			a.localSound = "restored"
		}
		a.updateTray(1)
		a.addAudioDetail("停止收听时已恢复原电脑输出状态")
		if a.soundPhase == "stopping" && (a.audioEnding == "" || a.audioEnding == "电脑声音已停止；如需继续请再次开启") {
			a.audioEnding = "电脑声音已停止，原电脑输出已恢复"
		}
	case "local_override":
		a.localSound = "override"
		a.updateTray(1)
		a.say("检测到你手动调整了设备或声音，剪桥不再控制本机静音")
	case "local_already_muted":
		a.localSound = "already_muted"
		a.updateTray(1)
		a.say("电脑播放端本来已静音，剪桥没有更动")
	case "local_restore_error":
		a.localSound = "restore_error"
		a.checkMuteRecord()
		a.updateTray(1)
		a.audioEnding = "电脑声音没有恢复，请在 Windows 音量里检查静音"
		a.say(a.audioEnding)
	case "expired":
		a.endAudio()
		if a.sound.grant != nil && a.sound.grant.automatic {
			a.audioEnding = "本次手机声音请求已超时，请在安卓端重新点按"
		} else {
			a.audioEnding = "手机未连上；请检查当前连接方式"
		}
	case "format_error":
		a.addAudioDetail("混音格式：" + e.text)
		a.audioEnding = "播放端混音格式不支持；在声音设置查看或复制诊断"
	case "source_error":
		a.addAudioDetail("采集阶段：" + e.text)
		if a.audioEnding == "" {
			a.audioEnding = "系统采集失败；在声音设置查看或复制诊断"
		}
	case "capture_error":
		a.endAudio()
		if a.audioEnding == "" {
			a.addAudioDetail("WASAPI：初始化未返回已知采样率，可能达到 8 秒启动时限。")
			a.audioEnding = "播放端采集未完成；请检查设备，或复制诊断"
		}
	case "relay_audio_denied":
		a.say("中继拒绝了声音会话，请检查中继配置")
		a.sound.relayReady = false
		if a.sound.grant != nil && a.sound.grant.automatic {
			a.endAudio()
		}
	case "listener_error":
		a.endAudio()
		a.audioEnding = "声音监听已中断；请检查 45874 后重新开启"
	case "ended":
		a.endAudio()
		if a.audioEnding == "" {
			a.audioEnding = "电脑声音已停止；如需继续请再次开启"
		}
	case "cleaned":
		a.denyAudioGrant(a.sound.grant)
		if a.stopRelayAudio != nil {
			a.stopRelayAudio()
			a.stopRelayAudio = nil
		}
		a.sound = nil
		a.soundPhase = ""
		if a.localSound == "muted" {
			a.localSound = ""
		}
		a.checkMuteRecord()
		a.updateTray(1)
		if a.audioEnding != "" {
			a.say(a.audioEnding)
		} else {
			a.redraw()
		}
	}
}
func (a *ui) addAudioDetail(s string) {
	detail := strings.TrimSpace(s)
	if len(detail) > 1800 {
		detail = detail[:1800]
	}
	if detail == "" {
		return
	}
	if a.audioDetails != "" {
		a.audioDetails += "\n"
	}
	a.audioDetails += detail
	if len(a.audioDetails) > 6600 {
		a.audioDetails = a.audioDetails[len(a.audioDetails)-6600:]
	}
}
func (a *ui) fullAudioDetails() string {
	return strings.TrimSpace(a.audioFormat + "\n" + a.audioDetails + "\n" + a.legacyOutput)
}
func (a *ui) copyAudioDetails() {
	data := a.fullAudioDetails()
	if data == "" {
		return
	}
	if a.cb.write(data, false) {
		a.say("已复制本机音频诊断，不会发给手机")
	} else {
		a.say("系统剪贴板正忙，请稍后再复制诊断")
	}
}
func (a *ui) trayAudioPrompt() {
	if !a.tray {
		return
	}
	info := notifyIconData{Wnd: a.hwnd, ID: 1, Flags: 16, InfoFlags: 1}
	info.Size = uint32(unsafe.Sizeof(info))
	title, _ := windows.UTF16FromString("剪桥 · 正在传输电脑声音")
	desc, _ := windows.UTF16FromString("仅限当前已配对手机，可从剪桥托盘停止。")
	copy(info.InfoTitle[:], title)
	copy(info.Info[:], desc)
	trayIcon.Call(1, uintptr(unsafe.Pointer(&info)))
}

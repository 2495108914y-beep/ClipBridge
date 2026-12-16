package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
)

func (a *ui) publicRelayPath() string { return a.paths.relayConfigPath() }
func (a *ui) readRelayConfig() {
	b, err := limited(a.publicRelayPath(), 16<<10)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		a.say("无法读取已有中继配置，请重新导入")
		return
	}
	raw, err := transform(b, false)
	if err != nil {
		a.say("无法解密已有中继配置，请重新导入")
		return
	}
	defer clear(raw)
	var cfg relayConfig
	if json.Unmarshal(raw, &cfg) != nil || !cfg.valid() || !cfg.distinctFrom(a.id) {
		a.say("已有中继配置不匹配，请重新导入")
		return
	}
	a.relayConfig = &cfg
}
func (a *ui) saveRelayConfig(cfg relayConfig) error {
	if !cfg.valid() {
		return errRelayInput
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	defer clear(raw)
	b, err := transform(raw, true)
	if err != nil {
		return err
	}
	return persist(a.publicRelayPath(), b)
}
func (a *ui) pasteRelaySetup() {
	if a.srv != nil {
		a.say("请先暂停同步，再导入新的中继配置")
		return
	}
	if !a.cb.tryOpen() {
		a.say("剪贴板正在使用，请稍后再试")
		return
	}
	val, ok := clipboardText(1025)
	closeClipboard.Call()
	if !ok {
		a.say("先复制自建中继的 /setup 私有配置串")
		return
	}
	cfg, err := parseRelaySetup(val)
	if err != nil {
		a.say("配置格式不对；需要自建 TLS 域名、443 端口及 /setup 私有串")
		return
	}
	if !cfg.distinctFrom(a.id) {
		a.say("中继角色密钥不能使用剪桥的设备配对密钥")
		return
	}
	if err = a.saveRelayConfig(cfg); err != nil {
		a.say("无法在本机安全保存中继配置")
		return
	}
	a.relayConfig = &cfg
	a.say("已加密保存中继配置；请选择公网模式")
}
func (a *ui) clearRelaySetup() {
	if a.srv != nil {
		a.say("请先暂停同步，再清除中继配置")
		return
	}
	if a.relayConfig == nil {
		return
	}
	if !popup(a.hwnd, "清除本机保存的中继配置？之后使用公网模式时需要重新导入。", 0x124) {
		return
	}
	err := os.Remove(a.publicRelayPath())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		a.say("配置未清除，请重试")
		return
	}
	a.relayConfig = nil
	a.say("已清除本机中继配置")
}
func (a *ui) pairingURI() string {
	id := a.listenID
	if id == nil && a.srv != nil && a.srv.gate == nil {
		id = a.id
	}
	if id == nil || a.srv == nil {
		return ""
	}
	switch a.prefs.networkMode() {
	case networkInvalid:
		return ""
	case networkVPN:
		return id.vpnURI(a.activeVPN.local)
	case networkRelay:
		if a.relayConfig == nil || !a.relayConfig.distinctFrom(id) {
			return ""
		}
		return a.relayConfig.pair(id)
	}
	if a.ep.ip == nil {
		return ""
	}
	return id.uri(a.ep.ip.String())
}
func (a *ui) beginRelayClipboard(srv *server, cfg relayConfig) {
	ctx, cancel := context.WithCancel(context.Background())
	a.stopRelay = cancel
	a.relayStatus = relayConnecting
	go runRelay(ctx, cfg, relayClip, func(state relayStatus) {
		srv.notify(event{srv, nil, fmt.Sprintf("relay_%d", state), ""})
	})
}
func (a *ui) publicBinding() (net.IP, *net.IPNet) {
	ip, nb, _ := net.ParseCIDR("127.0.0.1/32")
	return ip, nb
}
func (a *ui) relayEndpointLine() string {
	if a.relayConfig == nil {
		return "未导入中继配置"
	}
	return a.relayConfig.Host
}
func (a *ui) relayStage() string {
	switch a.relayStatus {
	case relayStandby, relayConnected:
		return "已连接中继"
	case relayDenied:
		return "中继拒绝配置"
	case relayOffline:
		return "中继暂不可用"
	default:
		return "正在连接中继"
	}
}
func (p *painter) networkSettings() {
	p.button(backButton, "返回首页", false, false)
	p.text(23, 69, 516, 40, "连接设置", 27, 700, white)
	p.text(23, 111, 518, 28, "选择一种连接方式，剪桥不会在它们之间自动切换。", 14, 400, muted)
	p.panel(box{22, 151, 530, 155}, 15, card)
	p.text(41, 163, 487, 35, "连接方式", 18, 700, white)
	p.text(41, 195, 487, 29, "切换后，请在手机上选择对应方式并使用相应配对码。", 13, 400, muted)
	mode := p.prefs.networkMode()
	p.button(networkLANButton, "局域网直连", mode == networkLAN, false)
	p.button(networkVPNButton, "组网穿透", mode == networkVPN, false)
	p.button(networkRelayButton, "公网中继", mode == networkRelay, false)
	switch mode {
	case networkLAN:
		p.panel(box{22, 320, 530, 162}, 15, card)
		p.text(41, 333, 485, 38, "同一局域网", 18, 700, white)
		p.text(41, 368, 487, 25, "只监听选定的私有 IPv4，只接受同一子网的设备。", 13, 400, muted)
		p.button(networkAddressButton, "选择局域网网卡", false, false)
	case networkVPN:
		p.panel(box{22, 320, 530, 170}, 15, card)
		p.text(41, 330, 485, 34, "私有组网", 18, 700, white)
		p.text(41, 365, 485, 27, "电脑  ·  "+p.vpnEndpointLine(), 14, 600, mint)
		phone := p.prefs.VPNPhone
		if phone == "" {
			phone = "尚未配置"
		}
		p.text(41, 392, 485, 27, "安卓  ·  "+phone, 14, 600, muted)
		p.button(networkVPNAdapterButton, "选择电脑组网网卡", false, false)
		p.button(networkVPNPhoneButton, "粘贴手机组网 IP", false, false)
		p.panel(box{22, 504, 530, 150}, 15, card)
		p.text(41, 516, 485, 35, "先把两台设备加入同一私有 VPN", 17, 700, white)
		p.text(41, 554, 485, 24, "支持识别 Tailscale、ZeroTier、WireGuard 等网卡。", 13, 400, muted)
		p.text(41, 582, 485, 24, "从手机组网工具复制 IPv4，不填 Wi-Fi 地址或公网 IP。", 13, 400, muted)
		p.text(41, 611, 485, 24, "不映射端口、不改防火墙；修改组网配置前请先暂停。", 13, 400, muted)
	case networkRelay:
		p.panel(box{22, 320, 530, 192}, 15, card)
		p.text(41, 331, 485, 35, "自建中继配置", 18, 700, white)
		p.text(41, 367, 485, 27, p.relayEndpointLine(), 14, 600, mint)
		p.text(41, 395, 487, 26, "复制部署工具给出的 Windows 私有串，再点导入。", 13, 400, muted)
		p.button(networkPasteButton, "从剪贴板导入", false, false)
		p.button(networkClearButton, "移除中继配置", false, false)
	}
	p.text(26, 692, 522, 35, p.note, 13, 400, muted)
}

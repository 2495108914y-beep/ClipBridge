package main

import (
	"errors"
	"fmt"
	"net/netip"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	networkLAN = iota
	networkRelay
	networkVPN
	networkInvalid
)

func (p preferences) networkMode() int {
	switch {
	case p.RelayMode && p.VPNMode:
		return networkInvalid // Edited or inconsistent settings must not silently expose a listener.
	case p.VPNMode:
		return networkVPN
	case p.RelayMode:
		return networkRelay
	default:
		return networkLAN
	}
}

var getBestVPNInterface = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetBestInterfaceEx")

func windowsVPNAdapters() ([]vpnAdapter, error) {
	size := uint32(15000)
	const flags = windows.GAA_FLAG_SKIP_ANYCAST | windows.GAA_FLAG_SKIP_MULTICAST | windows.GAA_FLAG_SKIP_DNS_SERVER
	for attempt := 0; attempt < 3 && size <= 2<<20; attempt++ {
		b := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&b[0]))
		err := windows.GetAdaptersAddresses(windows.AF_INET, flags, 0, first, &size)
		if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) && size > uint32(len(b)) {
			continue
		}
		if errors.Is(err, windows.ERROR_NO_DATA) || err == nil && size == 0 {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var out []vpnAdapter
		for a := first; a != nil; a = a.Next {
			if a.IfIndex == 0 {
				continue
			}
			item := vpnAdapter{
				id: windows.BytePtrToString(a.AdapterName), index: a.IfIndex,
				name: windows.UTF16PtrToString(a.FriendlyName), driver: windows.UTF16PtrToString(a.Description),
				up: a.OperStatus == windows.IfOperStatusUp, loopback: a.IfType == windows.IF_TYPE_SOFTWARE_LOOPBACK,
			}
			for x := a.FirstUnicastAddress; x != nil; x = x.Next {
				if x.DadState != windows.IpDadStatePreferred || x.Address.Sockaddr == nil || x.Address.SockaddrLength < int32(unsafe.Sizeof(windows.RawSockaddrInet4{})) {
					continue
				}
				if ip := x.Address.IP().To4(); ip != nil {
					item.ips = append(item.ips, netip.AddrFrom4([4]byte(ip)))
				}
			}
			out = append(out, item)
		}
		runtime.KeepAlive(b)
		return out, nil
	}
	return nil, errors.New("无法读取组网网卡列表")
}

func windowsVPNRoute(phone netip.Addr, index uint32) bool {
	if !isVPNIPv4(phone) || index == 0 || getBestVPNInterface.Find() != nil {
		return false
	}
	to := windows.RawSockaddrInet4{Family: windows.AF_INET, Addr: phone.As4()}
	var actual uint32
	result, _, _ := getBestVPNInterface.Call(uintptr(unsafe.Pointer(&to)), uintptr(unsafe.Pointer(&actual)))
	return result == 0 && actual == index
}

func vpnRouteReady(e vpnEndpoint, phone netip.Addr) bool {
	all, err := windowsVPNAdapters()
	if err != nil {
		return false
	}
	current, ok := findVPNEndpoint(vpnCandidates(all), e.id, e.ip.String())
	return ok && current.index == e.index && windowsVPNRoute(phone, e.index)
}

func (a *ui) selectedVPN() (vpnEndpoint, vpnScope, error) {
	phone, ok := parseVPNIPv4(a.prefs.VPNPhone)
	if !ok {
		return vpnEndpoint{}, vpnScope{}, errors.New("请先在连接设置粘贴安卓的组网 IPv4")
	}
	adapters, err := windowsVPNAdapters()
	if err != nil {
		return vpnEndpoint{}, vpnScope{}, errors.New("无法读取组网网卡；保持暂停")
	}
	e, ok := findVPNEndpoint(vpnCandidates(adapters), a.prefs.VPNAdapter, a.prefs.VPNLocal)
	if !ok {
		return vpnEndpoint{}, vpnScope{}, errors.New("请先连接组网并选择电脑组网网卡")
	}
	scope := vpnScope{e.ip, phone}
	if !scope.valid() {
		return vpnEndpoint{}, vpnScope{}, errors.New("电脑与安卓的组网 IP 必须不同")
	}
	if !windowsVPNRoute(phone, e.index) {
		return vpnEndpoint{}, vpnScope{}, errors.New("安卓 IP 未经所选组网网卡；请检查两端 VPN 路由")
	}
	return e, scope, nil
}

// A changed interface index (e.g. after removing/recreating a tunnel) cannot
// inherit an active authorization. An explicit new start validates its state.
func (a *ui) vpnReady() bool {
	return a.activeVPN.valid() && vpnRouteReady(a.vpnEP, a.activeVPN.phone)
}

func (a *ui) changeNetworkMode(mode int) {
	if mode < networkLAN || mode > networkVPN || a.prefs.networkMode() == mode {
		return
	}
	if a.srv != nil && !popup(a.hwnd, "切换连接方式会断开手机并暂停。目前的文字、文件和声音传输将停止。继续吗？", 0x124) {
		return
	}
	next := a.prefs
	next.RelayMode = mode == networkRelay
	next.VPNMode = mode == networkVPN
	if mode == networkVPN {
		// An older binary does not know VPNMode: even after downgrading
		// it must not resume a stale LAN listener at login.
		next.Last = binding{}
	}
	if !a.savePrefs(next) {
		return
	}
	if a.srv != nil {
		a.stop("已切换连接方式，请重新开启同步")
	}
	switch mode {
	case networkRelay:
		if a.relayConfig == nil {
			a.say("请先导入自建中继私有配置")
		} else {
			a.say("公网模式已选择，请回首页开启，再用公网配对码")
		}
	case networkVPN:
		a.say("先选电脑组网网卡并填入安卓组网 IP，再回首页开启")
	default:
		a.say("局域网模式已选择，请回首页开启同步")
	}
}

func (a *ui) chooseVPNAdapter() {
	if a.srv != nil {
		a.say("请先暂停同步，再调整组网配置")
		return
	}
	all, err := windowsVPNAdapters()
	if err != nil {
		a.say("无法读取组网网卡")
		return
	}
	list := vpnCandidates(all)
	if len(list) == 0 {
		a.say("未发现可用组网 IPv4；请先在电脑连接 Tailscale、ZeroTier 或 WireGuard")
		return
	}
	items := make([]menuItem, 0, len(list))
	for _, e := range list {
		name := safeDeviceName(e.name, e.driver)
		items = append(items, menuItem{fmt.Sprintf("%s  ·  %s", name, e.ip), strings.EqualFold(e.id, a.prefs.VPNAdapter) && e.ip.String() == a.prefs.VPNLocal})
	}
	b := a.bound(networkVPNAdapterButton)
	pt := point{int32(a.scale(b.x)), int32(a.scale(b.y + b.h))}
	user.NewProc("ClientToScreen").Call(a.hwnd, uintptr(unsafe.Pointer(&pt)))
	i := a.menu(items, pt)
	// TrackPopupMenu runs a nested message loop.
	if i < 0 || i >= len(list) || a.srv != nil {
		return
	}
	e := list[i]
	if e.ip.String() == a.prefs.VPNPhone {
		a.say("电脑与安卓的组网 IP 必须不同")
		return
	}
	next := a.prefs
	next.VPNAdapter = e.id
	next.VPNLocal = e.ip.String()
	if a.savePrefs(next) {
		a.say("已保存电脑组网地址；回首页开启同步")
	}
}

func (a *ui) pasteVPNPhone() {
	if a.srv != nil {
		a.say("请先暂停同步，再调整组网配置")
		return
	}
	if !a.cb.tryOpen() {
		a.say("剪贴板正在使用，请稍后再试")
		return
	}
	val, ok := clipboardText(64)
	closeClipboard.Call()
	ip, valid := parseVPNIPv4(strings.TrimSpace(val))
	if !ok || !valid {
		a.say("请从手机组网工具复制 IPv4；不接受公网 IP、域名或网段")
		return
	}
	if ip.String() == a.prefs.VPNLocal {
		a.say("请复制安卓的组网 IP，不是电脑地址")
		return
	}
	next := a.prefs
	next.VPNPhone = ip.String()
	if a.savePrefs(next) {
		a.say("已保存安卓组网 IP；只允许该地址尝试配对")
	}
}

func (a *ui) vpnEndpointLine() string {
	if a.prefs.VPNLocal == "" {
		return "尚未选择电脑组网网卡"
	}
	if e := a.vpnEP; e.ip.IsValid() {
		return fmt.Sprintf("%s  ·  %s", e.ip, safeDeviceName(e.name, e.driver))
	}
	return a.prefs.VPNLocal + "  ·  已设电脑组网地址"
}

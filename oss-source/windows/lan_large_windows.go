package main

import (
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getLANIfEntry = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetIfEntry2")

// Existing LAN synchronization still accepts its original known subnet.
// Only opt in to unbounded transfers when Windows confirms the selected
// interface owns this address, is up and is real wired/Wi-Fi hardware.
func physicalLAN(e endpoint) bool {
	if e.ip == nil || e.ip.To4() == nil || !e.ip.IsPrivate() || e.rank > 0 || getLANIfEntry.Find() != nil {
		return false
	}
	dev, err := net.InterfaceByName(e.name)
	if err != nil || dev.Flags&net.FlagUp == 0 || dev.Flags&net.FlagLoopback != 0 || dev.Index < 1 {
		return false
	}
	row := windows.MibIfRow2{InterfaceIndex: uint32(dev.Index)}
	result, _, _ := getLANIfEntry.Call(uintptr(unsafe.Pointer(&row)))
	// The first bit is the Windows SDK HardwareInterface bit. TunnelType
	// should be TUNNEL_TYPE_NONE for both supported physical media.
	if result != 0 || row.OperStatus != windows.IfOperStatusUp || row.InterfaceAndOperStatusFlags&1 == 0 || row.TunnelType != 0 ||
		(row.Type != windows.IF_TYPE_ETHERNET_CSMACD && row.Type != windows.IF_TYPE_IEEE80211) {
		return false
	}
	addrs, err := dev.Addrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		if n, ok := addr.(*net.IPNet); ok && e.ip.Equal(n.IP) && e.subnet != nil && n.String() == e.subnet.String() {
			return true
		}
	}
	return false
}

func peerFileLimitText(p *peer) string {
	switch {
	case p != nil && p.fileLarge:
		return "应用不限单文件大小，受磁盘和文件系统限制"
	case p != nil && !p.fileV2:
		return "旧版设备单文件上限 128 MiB"
	default:
		return "当前连接单文件上限 2 GiB"
	}
}

func (a *ui) outgoingFileLimit() string {
	if a.active == nil && a.prefs.networkMode() == networkLAN {
		return "手动选择文件；连接后显示本次上限"
	}
	return peerFileLimitText(a.active)
}

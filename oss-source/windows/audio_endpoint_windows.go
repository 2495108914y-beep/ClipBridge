//go:build windows && amd64

package main

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const (
	renderFlow   = 0
	activeDevice = 1
	clsctxInproc = 1
	clsctxAll    = 23
	stgmRead     = 0
	vtLPWSTR     = 31
)

// Read-only endpoint enumeration. No PolicyConfig/default-output setter.
type playbackEndpoint struct {
	ID, Name string
	Default  bool
}
type renderRole uint32

const (
	consoleRole renderRole = iota
	multimediaRole
)

func (r renderRole) String() string {
	if r == consoleRole {
		return "系统播放"
	}
	if r == multimediaRole {
		return "多媒体播放"
	}
	return "未知"
}
func routeIDOK(s string) bool { return s != "" && len(s) <= 4096 && !strings.ContainsRune(s, 0) }

type propertyKey struct {
	fmtid syscall.GUID
	pid   uint32
}

// x64 PROPVARIANT: 4 ushorts then the 16-byte union.
type propVariant struct {
	vt    uint16
	_     [3]uint16
	value uintptr
	_     uintptr
}

var (
	clearVariant = ole.NewProc("PropVariantClear")
	endpointName = propertyKey{syscall.GUID{Data1: 0xa45c254e, Data2: 0xdf1c, Data3: 0x4efd, Data4: [8]byte{0x80, 0x20, 0x67, 0xd1, 0x46, 0xa8, 0x50, 0xe0}}, 14}
	adapterName  = propertyKey{syscall.GUID{Data1: 0x026e516e, Data2: 0xb814, Data3: 0x414b, Data4: [8]byte{0x83, 0xcd, 0x85, 0x6d, 0x6f, 0xef, 0x48, 0x22}}, 2}
)

func useAudioCOM(fn func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := initCOM.Call(0, 2) // COINIT_APARTMENTTHREADED
	if uint32(hr) != 0x80010106 {  // RPC_E_CHANGED_MODE: caller already owns an apartment.
		if e := check("初始化 Windows 音频 COM", hr); e != nil {
			return e
		}
		defer uninitCOM.Call()
	}
	return fn()
}
func newAudioCOM(class, id *syscall.GUID, name string) (*iface, error) {
	var o *iface
	hr, _, _ := create.Call(uintptr(unsafe.Pointer(class)), 0, clsctxInproc, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&o)))
	if e := check(name, hr); e != nil {
		return nil, e
	}
	if o == nil {
		return nil, fmt.Errorf("%s：未返回接口", name)
	}
	return o, nil
}
func openEnumerator() (*iface, error) {
	return newAudioCOM(&enumClass, &enumID, "打开 Windows 播放设备列表")
}
func copyUTF16(p *uint16, limit int) string {
	if p == nil {
		return ""
	}
	a := make([]uint16, 0, 64)
	for i := 0; i < limit; i++ {
		v := *(*uint16)(unsafe.Add(unsafe.Pointer(p), i*2))
		if v == 0 {
			return syscall.UTF16ToString(a)
		}
		a = append(a, v)
	}
	return ""
}
func getDeviceID(device *iface) (string, error) {
	var p *uint16
	if e := check("读取播放设备标识", device.call(5, uintptr(unsafe.Pointer(&p)))); e != nil {
		return "", e
	}
	defer free.Call(uintptr(unsafe.Pointer(p)))
	id := copyUTF16(p, 4096)
	if !routeIDOK(id) {
		return "", errors.New("无法读取此播放设备标识")
	}
	return id, nil
}
func defaultDevice(enumerator *iface, role renderRole) (*iface, error) {
	if role != consoleRole && role != multimediaRole {
		return nil, errors.New("不允许更改通话或录音设备")
	}
	var device *iface
	if e := check("读取默认"+role.String()+"设备", enumerator.call(4, renderFlow, uintptr(role), uintptr(unsafe.Pointer(&device)))); e != nil {
		return nil, e
	}
	if device == nil {
		return nil, errors.New("Windows 未返回默认播放设备")
	}
	return device, nil
}
func getDefaultID(enumerator *iface, role renderRole) (string, error) {
	device, e := defaultDevice(enumerator, role)
	if e != nil {
		return "", e
	}
	defer device.call(2)
	return getDeviceID(device)
}
func deviceProp(store *iface, key *propertyKey) string {
	var v propVariant
	hr := store.call(5, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&v)))
	defer clearVariant.Call(uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 || v.vt != vtLPWSTR {
		return ""
	}
	return copyUTF16(*(**uint16)(unsafe.Pointer(&v.value)), 512)
}
func describeEndpoint(device *iface, id string) (playbackEndpoint, error) {
	var store *iface
	if e := check("读取播放端点属性", device.call(4, stgmRead, uintptr(unsafe.Pointer(&store)))); e != nil {
		return playbackEndpoint{}, e
	}
	if store == nil {
		return playbackEndpoint{}, errors.New("Windows 未返回播放端点属性")
	}
	defer store.call(2)
	friendly := deviceProp(store, &endpointName)
	adapter := deviceProp(store, &adapterName)
	display := friendly
	if display == "" {
		display = adapter
	}
	if display == "" {
		display = "未命名的播放设备"
	}
	return playbackEndpoint{ID: id, Name: display}, nil
}

func eachActiveRender(enumerator *iface, fn func(dev *iface, id string) (bool, error)) error {
	var collection *iface
	if e := check("枚举活动播放设备", enumerator.call(3, renderFlow, activeDevice, uintptr(unsafe.Pointer(&collection)))); e != nil {
		return e
	}
	if collection == nil {
		return errors.New("Windows 未返回播放设备列表")
	}
	defer collection.call(2)
	var n uint32
	if e := check("读取播放设备数量", collection.call(3, uintptr(unsafe.Pointer(&n)))); e != nil {
		return e
	}
	if n > 1024 {
		return errors.New("播放设备列表异常")
	}
	for i := uint32(0); i < n; i++ {
		var device *iface
		if e := check("读取列表中的播放设备", collection.call(4, uintptr(i), uintptr(unsafe.Pointer(&device)))); e != nil || device == nil {
			continue
		}
		id, e := getDeviceID(device)
		var stop bool
		if e == nil {
			stop, e = fn(device, id)
		}
		device.call(2)
		if stop {
			return e
		}
	}
	return nil
}
func findRender(enumerator *iface, id string) (*iface, error) {
	if !routeIDOK(id) {
		return nil, errors.New("播放设备标识无效，请重新选择")
	}
	var match *iface
	err := eachActiveRender(enumerator, func(dev *iface, actual string) (bool, error) {
		if actual != id {
			return false, nil
		}
		dev.call(1) // Return one owned reference beyond collection callback.
		match = dev
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	if match == nil {
		return nil, errors.New("所选播放设备已断开或已禁用，请重新选择")
	}
	return match, nil
}
func playbackEndpoints() ([]playbackEndpoint, error) {
	var result []playbackEndpoint
	e := useAudioCOM(func() error {
		en, e := openEnumerator()
		if e != nil {
			return e
		}
		defer en.call(2)
		current, _ := getDefaultID(en, multimediaRole)
		return eachActiveRender(en, func(dev *iface, id string) (bool, error) {
			entry, e := describeEndpoint(dev, id)
			if e != nil {
				entry = playbackEndpoint{ID: id, Name: "未命名的播放设备"}
			}
			entry.Default = id == current
			result = append(result, entry)
			return false, nil
		})
	})
	return result, e
}

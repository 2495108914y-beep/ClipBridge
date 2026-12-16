//go:build windows && amd64

package main

import (
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	endpointVolumeIID = syscall.GUID{Data1: 0x5cdf2c82, Data2: 0x841e, Data3: 0x4546, Data4: [8]byte{0x97, 0x22, 0x0c, 0xf7, 0x40, 0x78, 0x22, 0x9a}}
	volumeCallbackIID = syscall.GUID{Data1: 0x657804fa, Data2: 0xd6ad, Data3: 0x4496, Data4: [8]byte{0x8a, 0x60, 0x35, 0x27, 0x52, 0xaf, 0x4f, 0x89}}
	iUnknownIID       = syscall.GUID{Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	makeMuteGUID      = ole.NewProc("CoCreateGuid")
	muteCallbacks     sync.Map // *muteCallbackObject → *muteCallbackState
	muteVTable        = [4]uintptr{
		windows.NewCallback(muteCallbackQuery), windows.NewCallback(muteCallbackAddRef),
		windows.NewCallback(muteCallbackRelease), windows.NewCallback(muteCallbackNotify),
	}
)

// The callback object points only to static native trampolines. Pin it for
// the lifetime of the COM references; store Go state outside that object.
type muteCallbackObject struct{ v uintptr }
type muteCallbackState struct {
	pin          runtime.Pinner
	refs         atomic.Int32
	context      syscall.GUID
	override     atomic.Uint32
	master       atomic.Uint32
	expectedMute atomic.Bool
}

// Only the fixed header is needed; per-channel volume values are not read.
type endpointVolumeNotification struct {
	context  syscall.GUID
	muted    int32
	master   uint32
	channels uint32
}

func muteCallbackQuery(this *muteCallbackObject, iid *syscall.GUID, out **muteCallbackObject) uintptr {
	if out == nil {
		return 0x80004003
	}
	*out = nil
	if iid == nil || (*iid != iUnknownIID && *iid != volumeCallbackIID) {
		return 0x80004002
	}
	if muteCallbackAddRef(this) == 0 {
		return 0x80004003
	}
	*out = this
	return 0
}
func muteCallbackAddRef(this *muteCallbackObject) uintptr {
	v, ok := muteCallbacks.Load(this)
	if !ok {
		return 0
	}
	return uintptr(v.(*muteCallbackState).refs.Add(1))
}
func muteCallbackRelease(this *muteCallbackObject) uintptr {
	v, ok := muteCallbacks.Load(this)
	if !ok {
		return 0
	}
	s := v.(*muteCallbackState)
	n := s.refs.Add(-1)
	if n == 0 {
		muteCallbacks.Delete(this)
		s.pin.Unpin()
	}
	return uintptr(n)
}
func muteCallbackNotify(this *muteCallbackObject, n *endpointVolumeNotification) uintptr {
	v, ok := muteCallbacks.Load(this)
	if !ok || n == nil {
		return 0
	}
	s := v.(*muteCallbackState)
	oldMaster := s.master.Swap(n.master)
	if n.context == s.context {
		return 0
	}
	var change muteChange
	if s.expectedMute.Load() != (n.muted != 0) {
		change |= muteChangedExternally
	}
	if oldMaster != n.master {
		change |= volumeChangedExternally
	}
	if change != 0 {
		s.override.Or(uint32(change))
	}
	return 0
}

type winMuteEndpoint struct {
	volume, en *iface
	id         string
	obj        *muteCallbackObject
	cb         *muteCallbackState
}

func openEndpointVolume(dev *iface) (*iface, error) {
	var v *iface
	if e := check("访问播放端的静音控制 (IAudioEndpointVolume)", dev.call(3, uintptr(unsafe.Pointer(&endpointVolumeIID)), clsctxAll, 0, uintptr(unsafe.Pointer(&v)))); e != nil {
		return nil, e
	}
	if v == nil {
		return nil, errors.New("当前播放端不支持音量/静音控制")
	}
	return v, nil
}
func endpointMuted(v *iface) (bool, error) {
	var isMuted int32
	e := check("读取播放端静音 (GetMute)", v.call(15, uintptr(unsafe.Pointer(&isMuted))))
	return isMuted != 0, e
}
func endpointSetMute(v *iface, on bool, id *syscall.GUID) error {
	var flag uintptr
	if on {
		flag = 1
	}
	return check("设置播放端静音 (SetMute)", v.call(14, flag, uintptr(unsafe.Pointer(id))))
}

func newWinMuteEndpoint(en, dev *iface) (*winMuteEndpoint, error) {
	id, e := getDeviceID(dev)
	if e != nil {
		return nil, e
	}
	v, e := openEndpointVolume(dev)
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			v.call(2)
		}
	}()
	var state muteCallbackState
	hr, _, _ := makeMuteGUID.Call(uintptr(unsafe.Pointer(&state.context)))
	if e = check("生成静音会话标识", hr); e != nil {
		return nil, e
	}
	initial, e := endpointMuted(v)
	if e != nil {
		return nil, e
	}
	state.expectedMute.Store(initial)
	var level uint32
	if e = check("读取播放端音量状态", v.call(9, uintptr(unsafe.Pointer(&level)))); e != nil {
		return nil, e
	}
	state.master.Store(level)
	o := &muteCallbackObject{v: uintptr(unsafe.Pointer(&muteVTable[0]))}
	state.pin.Pin(o)
	state.refs.Store(1)
	muteCallbacks.Store(o, &state)
	if e = check("监听手动静音和音量操作", v.call(3, uintptr(unsafe.Pointer(o)))); e != nil {
		muteCallbackRelease(o)
		return nil, e
	}
	ok = true
	return &winMuteEndpoint{volume: v, en: en, id: id, obj: o, cb: &state}, nil
}
func (v *winMuteEndpoint) close() {
	v.volume.call(4, uintptr(unsafe.Pointer(v.obj)))
	muteCallbackRelease(v.obj)
	v.volume.call(2)
}
func (v *winMuteEndpoint) muted() (bool, error) { return endpointMuted(v.volume) }
func (v *winMuteEndpoint) setMuted(on bool) error {
	v.cb.expectedMute.Store(on)
	return endpointSetMute(v.volume, on, &v.cb.context)
}
func (v *winMuteEndpoint) changes() muteChange { return muteChange(v.cb.override.Load()) }
func (v *winMuteEndpoint) sameDefault() bool {
	id, e := getDefaultID(v.en, multimediaRole)
	return e == nil && id == v.id
}

type savedMuteRecord struct {
	Version        int
	OpenedEndpoint string
}
type winMuteStore struct{ path, id string }

func (s winMuteStore) save() error {
	if s.path == "" || !routeIDOK(s.id) {
		return errors.New("无效的静音恢复路径")
	}
	if _, e := os.Lstat(s.path); !errors.Is(e, os.ErrNotExist) {
		return errors.New("需先处理上次静音恢复记录")
	}
	plain, e := json.Marshal(savedMuteRecord{1, s.id})
	if e != nil {
		return e
	}
	defer clear(plain)
	raw, e := transform(plain, true)
	if e != nil {
		return e
	}
	return persist(s.path, raw)
}
func (s winMuteStore) clear() error {
	e := os.Remove(s.path)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	return e
}

// Explicit recovery only. After a process crash notifications are gone,
// so never infer that an existing mute is still owned without user approval.
func recoverEndpointMute(path string) (bool, error) {
	raw, e := limited(path, 64<<10)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return true, e
	}
	plain, e := transform(raw, false)
	if e != nil {
		return true, e
	}
	defer clear(plain)
	var record savedMuteRecord
	if e = json.Unmarshal(plain, &record); e != nil {
		return true, e
	}
	if record.Version != 1 || !routeIDOK(record.OpenedEndpoint) {
		return true, errors.New("无法读取此静音恢复记录")
	}
	e = useAudioCOM(func() error {
		en, e := openEnumerator()
		if e != nil {
			return e
		}
		defer en.call(2)
		dev, e := findRender(en, record.OpenedEndpoint)
		if e != nil {
			return e
		}
		defer dev.call(2)
		v, e := openEndpointVolume(dev)
		if e != nil {
			return e
		}
		defer v.call(2)
		current, e := endpointMuted(v)
		if e != nil || !current {
			return e
		}
		var context syscall.GUID
		hr, _, _ := makeMuteGUID.Call(uintptr(unsafe.Pointer(&context)))
		if e = check("生成手动恢复会话标识", hr); e != nil {
			return e
		}
		if e = endpointSetMute(v, false, &context); e != nil {
			return e
		}
		current, e = endpointMuted(v)
		if e == nil && current {
			return errors.New("Windows 仍将原播放端标成静音")
		}
		return e
	})
	if e != nil {
		return true, e
	}
	return true, (winMuteStore{path: path}).clear()
}

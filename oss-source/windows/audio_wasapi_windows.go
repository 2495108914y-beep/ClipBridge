//go:build windows && amd64

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// IUnknown-derived COM interfaces, x64 ABI only. No input device is enumerated.
type iface struct{ v *[16]uintptr }

var (
	ole       = windows.NewLazySystemDLL("ole32.dll")
	initCOM   = ole.NewProc("CoInitializeEx")
	uninitCOM = ole.NewProc("CoUninitialize")
	create    = ole.NewProc("CoCreateInstance")
	free      = ole.NewProc("CoTaskMemFree")
	enumClass = syscall.GUID{Data1: 0xbcde0395, Data2: 0xe52f, Data3: 0x467c, Data4: [8]byte{0x8e, 0x3d, 0xc4, 0x57, 0x92, 0x91, 0x69, 0x2e}}
	enumID    = syscall.GUID{Data1: 0xa95664d2, Data2: 0x9614, Data3: 0x4f35, Data4: [8]byte{0xa7, 0x46, 0xde, 0x8d, 0xb6, 0x36, 0x17, 0xe6}}
	audioID   = syscall.GUID{Data1: 0x1cb9ad4c, Data2: 0xdbfa, Data3: 0x4c32, Data4: [8]byte{0xb1, 0x78, 0xc2, 0xf5, 0x68, 0xa7, 0x03, 0xb2}}
	captureID = syscall.GUID{Data1: 0xc8adbd64, Data2: 0xe71e, Data3: 0x48a0, Data4: [8]byte{0xa4, 0xde, 0x18, 0x5c, 0x39, 0x5c, 0xd3, 0x17}}
)

func check(name string, hr uintptr) error {
	if int32(hr) < 0 {
		return fmt.Errorf("%s 失败 · 0x%08X", name, uint32(hr))
	}
	return nil
}

//go:uintptrescapes
func (o *iface) call(idx int, params ...uintptr) uintptr {
	args := append([]uintptr{uintptr(unsafe.Pointer(o))}, params...)
	hr, _, _ := syscall.SyscallN(o.v[idx], args...)
	runtime.KeepAlive(o)
	return hr
}

func activateAudio(endpoint *iface) (*iface, error) {
	var client *iface
	if e := check("启用播放端点的 IAudioClient", endpoint.call(3, uintptr(unsafe.Pointer(&audioID)), clsctxAll, 0, uintptr(unsafe.Pointer(&client)))); e != nil {
		return nil, e
	}
	if client == nil {
		return nil, errors.New("Windows 未返回音频客户端")
	}
	return client, nil
}
func getMix(client *iface) (*byte, mixFormat, error) {
	var wf *byte
	if e := check("读取端点混音格式 (GetMixFormat)", client.call(8, uintptr(unsafe.Pointer(&wf)))); e != nil {
		return nil, mixFormat{}, e
	}
	if wf == nil {
		return nil, mixFormat{}, errors.New("Windows 未返回端点混音格式")
	}
	raw := unsafe.Slice(wf, 18)
	if binary.LittleEndian.Uint16(raw) == extensibleTag && binary.LittleEndian.Uint16(raw[16:]) >= 22 {
		raw = unsafe.Slice(wf, 40)
	}
	format, e := parseMixFormat(raw)
	return wf, format, e
}
func formatDetail(wf *byte, f mixFormat) string {
	v := unsafe.Slice(wf, 18)
	le := binary.LittleEndian
	const unknown = "未知"
	tag := le.Uint16(v)
	extension := ""
	if tag == extensibleTag && le.Uint16(v[16:]) >= 22 {
		b := unsafe.Slice(wf, 40)
		tag = le.Uint16(b[24:])
		extension = fmt.Sprintf(" / 扩展，%d 位有效 / 声道掩码 0x%X", le.Uint16(b[18:]), le.Uint32(b[20:]))
	}
	name := unknown
	if tag == pcmTag {
		name = "PCM"
	}
	if tag == floatTag {
		name = "Float"
	}
	if name == unknown {
		name = fmt.Sprintf("格式 0x%04X", tag)
	}
	if f.channels > 2 {
		if f.assumedMask {
			extension += fmt.Sprintf("（缺失或无效，按 0x%X 推断）", f.channelMask)
		}
		extension += " → 双声道 PCM16"
	}
	return fmt.Sprintf("%d Hz / %d 声道 / %d-bit %s%s", le.Uint32(v[4:]), le.Uint16(v[2:]), le.Uint16(v[14:]), name, extension)
}

func captureEndpoint(id string) audioSource  { return captureEndpointWithDiagnostics(id, nil, nil) }
func loopbackEndpoint(id string) audioSource { return captureEndpoint(id) }
func captureEndpointWithSignal(id string, signal func(bool)) audioSource {
	return captureEndpointWithDiagnostics(id, signal, nil)
}
func captureEndpointWithDiagnostics(id string, signal func(bool), details func(name, mix string)) audioSource {
	return func(ctx context.Context, ready chan<- int, q chan []byte) error {
		return useAudioCOM(func() error { return captureRender(ctx, id, ready, q, signal, details, nil) })
	}
}

type phoneOnlyOption struct {
	ready       <-chan struct{}
	journalPath string
	status      func(string)
}

func captureEndpointWithPhoneOnly(id string, signal func(bool), details func(name, mix string), status func(string), journalPath string, phoneReady <-chan struct{}) audioSource {
	if id != "" || phoneReady == nil {
		return captureEndpointWithDiagnostics(id, signal, details)
	}
	only := &phoneOnlyOption{ready: phoneReady, journalPath: journalPath, status: status}
	return func(ctx context.Context, ready chan<- int, q chan []byte) error {
		return useAudioCOM(func() error { return captureRender(ctx, id, ready, q, signal, details, only) })
	}
}

// Retain the old platform entry point for existing callers.
func loopback(ctx context.Context, ready chan<- int, q chan []byte) error {
	return captureEndpoint("")(ctx, ready, q)
}

func captureRender(ctx context.Context, id string, ready chan<- int, q chan []byte, signal func(bool), details func(name, mix string), phoneOnly *phoneOnlyOption) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	enumerator, e := openEnumerator()
	if e != nil {
		return e
	}
	defer enumerator.call(2)
	var device *iface
	if id == "" {
		device, e = defaultDevice(enumerator, multimediaRole)
	} else {
		device, e = findRender(enumerator, id)
	}
	if e != nil {
		return e
	}
	defer device.call(2)
	name := "Windows 播放设备"
	if d, e := describeEndpoint(device, id); e == nil {
		name = d.Name
	}
	if details != nil {
		details(name, "")
	}
	client, e := activateAudio(device)
	if e != nil {
		return e
	}
	defer client.call(2)
	wf, format, e := getMix(client)
	if wf != nil {
		defer free.Call(uintptr(unsafe.Pointer(wf)))
		if details != nil {
			details(name, formatDetail(wf, format))
		}
	}
	if e != nil {
		return e
	}
	// Shared render loopback. There is no capture endpoint, mic permission,
	// exclusive mode, registry change, or kernel component here.
	if e := check("初始化共享回环 (WASAPI Initialize)", client.call(3, 0, 0x20000, 400000, 0, uintptr(unsafe.Pointer(wf)), 0)); e != nil {
		return e
	}
	var capture *iface
	if e := check("取得回环采集服务 (GetService)", client.call(14, uintptr(unsafe.Pointer(&captureID)), uintptr(unsafe.Pointer(&capture)))); e != nil {
		return e
	}
	if capture == nil {
		return errors.New("Windows 未返回共享回环采集服务")
	}
	defer capture.call(2)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e := check("启动共享回环 (WASAPI Start)", client.call(10)); e != nil {
		return e
	}
	defer client.call(11)
	select {
	case ready <- format.rate:
	case <-ctx.Done():
		return ctx.Err()
	}
	poll := time.NewTicker(5 * time.Millisecond)
	defer poll.Stop()
	lastSignal := time.Now()
	var lastUseful time.Time
	var quiet *muteGuard
	var closeMute func()
	var attempted bool
	defer func() {
		if quiet != nil {
			quiet.end("local_restored")
			closeMute()
		}
	}()
	// -1 waiting for first useful packet, 0 silent for at least 2.5s, 1 playing.
	hasSignal := -1
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-poll.C:
		}
		if phoneOnly != nil && !attempted && !lastUseful.IsZero() && time.Since(lastUseful) <= muteFresh && ctx.Err() == nil {
			select {
			case <-phoneOnly.ready:
				attempted = true
				control, e := newWinMuteEndpoint(enumerator, device)
				if e != nil {
					if phoneOnly.status != nil {
						phoneOnly.status("local_unavailable")
					}
				} else {
					closeMute = control.close
					quiet = &muteGuard{ep: control, store: winMuteStore{path: phoneOnly.journalPath, id: control.id},
						report: phoneOnly.status, clock: time.Now, allowed: func() bool { return ctx.Err() == nil }}
				}
			default:
			}
		}
		if quiet != nil {
			quiet.tick(time.Now(), lastUseful, true)
		}
		if signal != nil && hasSignal != 0 && time.Since(lastSignal) > 2500*time.Millisecond {
			hasSignal = 0
			signal(false)
		}
		for ctx.Err() == nil {
			var frames, flags uint32
			var data *byte
			if e := check("读取回环包长度 (GetNextPacketSize)", capture.call(5, uintptr(unsafe.Pointer(&frames)))); e != nil {
				return e
			}
			if frames == 0 {
				break
			}
			hr := capture.call(3, uintptr(unsafe.Pointer(&data)), uintptr(unsafe.Pointer(&frames)), uintptr(unsafe.Pointer(&flags)), 0, 0)
			if e := check("读取回环音频 (GetBuffer)", hr); e != nil {
				return e
			}
			if frames == 0 {
				break
			}
			silent := flags&2 != 0
			if frames > uint32(format.rate) || (!silent && data == nil) {
				capture.call(4, uintptr(frames))
				return errors.New("回环设备返回了不合法的音频缓冲")
			}
			var src []byte
			if !silent {
				src = unsafe.Slice(data, int(frames)*format.stride)
			}
			for pos := 0; pos < int(frames) && ctx.Err() == nil; {
				n := min(int(frames)-pos, format.rate/50)
				var span []byte
				if !silent {
					span = src[pos*format.stride : (pos+n)*format.stride]
				}
				p, audible, e := format.packet(span, n, silent)
				if e != nil {
					capture.call(4, uintptr(frames))
					return e
				}
				if audible {
					lastUseful = time.Now()
					lastSignal = lastUseful
					if signal != nil && hasSignal != 1 {
						hasSignal = 1
						signal(true)
					}
				}
				enqueue(q, p)
				pos += n
			}
			if e := check("归还回环音频缓冲 (ReleaseBuffer)", capture.call(4, uintptr(frames))); e != nil {
				return e
			}
		}
	}
}

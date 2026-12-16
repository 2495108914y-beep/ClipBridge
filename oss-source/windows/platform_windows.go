package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user           = windows.NewLazySystemDLL("user32.dll")
	kernel         = windows.NewLazySystemDLL("kernel32.dll")
	gdi            = windows.NewLazySystemDLL("gdi32.dll")
	shell          = windows.NewLazySystemDLL("shell32.dll")
	dwm            = windows.NewLazySystemDLL("dwmapi.dll")
	copyMem        = kernel.NewProc("RtlMoveMemory")
	globalLock     = kernel.NewProc("GlobalLock")
	globalUnlock   = kernel.NewProc("GlobalUnlock")
	globalSize     = kernel.NewProc("GlobalSize")
	globalFree     = kernel.NewProc("GlobalFree")
	openClipboard  = user.NewProc("OpenClipboard")
	closeClipboard = user.NewProc("CloseClipboard")
	sequence       = user.NewProc("GetClipboardSequenceNumber")
	owner          = user.NewProc("GetClipboardOwner")
	getData        = user.NewProc("GetClipboardData")
	setData        = user.NewProc("SetClipboardData")
	hasFormat      = user.NewProc("IsClipboardFormatAvailable")
	empty          = user.NewProc("EmptyClipboard")
)

func wide(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

// DPAPI in the current Windows user's scope, with no machine-level key,
// prompts or plaintext copies on disk.
func transform(input []byte, protect bool) ([]byte, error) {
	if len(input) == 0 || len(input) > 20<<20 {
		return nil, errors.New("bad identity length")
	}
	in := windows.DataBlob{Size: uint32(len(input)), Data: &input[0]}
	var out windows.DataBlob
	var err error
	if protect {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	buf := unsafe.Slice(out.Data, out.Size)
	defer clear(buf)
	return append([]byte(nil), buf...), nil
}
func newIdentity(path string) (*identity, error) {
	return writeIdentity(path, true) // explicit reset only
}
func freshDefaultIdentity(path string) (*identity, error) {
	return writeIdentity(path, false) // cannot overwrite a late-arriving profile
}
func writeIdentity(path string, replace bool) (*identity, error) {
	id, err := generate()
	if err != nil {
		return nil, err
	}
	input, err := json.Marshal(id)
	if err != nil {
		return nil, err
	}
	defer clear(input)
	encrypted, err := transform(input, true)
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "identity-*.tmp")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(encrypted)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, err
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if replace {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	err = windows.MoveFileEx(wide(f.Name()), wide(path), flags)
	if err != nil {
		return nil, err
	}
	return id, nil
}
func loadExistingIdentity(path string) (*identity, error) {
	h, err := openCheckedUpdateHandle(path, windows.GENERIC_READ, windows.FILE_SHARE_READ, false)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	if f == nil {
		windows.CloseHandle(h)
		return nil, errors.New("invalid identity file handle")
	}
	defer f.Close()
	const cap = 1 << 20
	b, err := io.ReadAll(io.LimitReader(f, cap+1))
	if err != nil || len(b) == 0 || len(b) > cap {
		return nil, errors.New("invalid identity file size")
	}
	defer clear(b)
	raw, err := transform(b, false)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	var id identity
	if err = json.Unmarshal(raw, &id); err != nil {
		return nil, err
	}
	if _, err = id.config(); err != nil {
		return nil, err
	}
	return &id, nil
}

type endpoint struct {
	name   string
	ip     net.IP
	subnet *net.IPNet
	rank   int
}

func endpoints() []endpoint {
	var out []endpoint
	list, _ := net.Interfaces()
	for _, dev := range list {
		if dev.Flags&net.FlagUp == 0 || dev.Flags&net.FlagLoopback != 0 {
			continue
		}
		rank := 0
		lname := strings.ToLower(dev.Name)
		for _, tag := range []string{"virtual", "vethernet", "vmware", "vbox", "wsl", "docker", "hyper-v", "vpn", "tun", "tap", "虚拟", "zerotier", "tailscale"} {
			if strings.Contains(lname, tag) {
				rank = 5
				break
			}
		}
		if rank == 0 && (strings.Contains(lname, "wi-fi") || strings.Contains(lname, "wlan") || strings.Contains(lname, "无线")) {
			rank = -1
		}
		addrs, _ := dev.Addrs()
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP.To4()
			prefix, bits := ipnet.Mask.Size()
			if ip == nil || !ip.IsPrivate() || bits != 32 || prefix < 8 || prefix > 31 {
				continue
			}
			out = append(out, endpoint{dev.Name, ip, ipnet, rank})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].rank < out[j].rank })
	return out
}

const cfUnicodeText = 13

type clipboard struct {
	window                          uintptr
	exclude, ignore, history, cloud uintptr
	baseline, pairSeq               uintptr
}

func regFormat(name string) uintptr {
	n, _, _ := user.NewProc("RegisterClipboardFormatW").Call(uintptr(unsafe.Pointer(wide(name))))
	return n
}
func (c *clipboard) init(hwnd uintptr) bool {
	c.window = hwnd
	c.exclude = regFormat("ExcludeClipboardContentFromMonitorProcessing")
	c.ignore = regFormat("Clipboard Viewer Ignore")
	c.history = regFormat("CanIncludeInClipboardHistory")
	c.cloud = regFormat("CanUploadToCloudClipboard")
	return c.exclude != 0 && c.ignore != 0 && c.history != 0 && c.cloud != 0
}
func (c *clipboard) baselineNow() { c.baseline, _, _ = sequence.Call() }
func (c *clipboard) open() bool {
	for i := 0; i < 6; i++ {
		ok, _, _ := openClipboard.Call(c.window)
		if ok != 0 {
			return true
		}
		if i < 5 {
			time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
		}
	}
	return false
}
func has(id uintptr) bool { v, _, _ := hasFormat.Call(id); return v != 0 }
func blocked(id uintptr) bool {
	if !has(id) {
		return false
	}
	ref, _, _ := getData.Call(id)
	n, _, _ := globalSize.Call(ref)
	if n < 4 {
		return true
	}
	ptr, _, _ := globalLock.Call(ref)
	if ptr == 0 {
		return true
	}
	defer globalUnlock.Call(ref)
	var flag uint32
	copyMem.Call(uintptr(unsafe.Pointer(&flag)), ptr, 4)
	return flag != 1
}
func clipSeq() uintptr { v, _, _ := sequence.Call(); return v }

// Read the same Win32 CF_UNICODETEXT representation used by Ctrl+V consumers.
func clipboardText(limit uintptr) (string, bool) {
	ref, _, _ := getData.Call(cfUnicodeText)
	size, _, _ := globalSize.Call(ref)
	if size < 2 {
		return "", false
	}
	n := min(size/2, limit)
	ptr, _, _ := globalLock.Call(ref)
	if ptr == 0 {
		return "", false
	}
	defer globalUnlock.Call(ref)
	values := make([]uint16, n)
	defer clear(values)
	copyMem.Call(uintptr(unsafe.Pointer(&values[0])), ptr, n*2)
	for i, v := range values {
		if v == 0 {
			return string(utf16.Decode(values[:i])), true
		}
	}
	return "", false
}
func (c *clipboard) tryOpen() bool {
	ok, _, _ := openClipboard.Call(c.window)
	return ok != 0
}
func (c *clipboard) read() (string, string, bool) {
	if seq := clipSeq(); seq == 0 || seq == c.baseline {
		return "", "", false
	}
	if !c.tryOpen() {
		return "", "", true
	}
	defer closeClipboard.Call()
	seq := clipSeq()
	if seq == 0 || seq == c.baseline {
		return "", "", false
	}
	c.baseline = seq
	src, _, _ := owner.Call()
	if src == c.window || !has(cfUnicodeText) {
		return "", "", false
	}
	if has(c.exclude) || has(c.ignore) || blocked(c.cloud) || blocked(c.history) {
		return "", "已跳过有保护标记的内容", false
	}
	s, ok := clipboardText(2*maxText + 1)
	if !ok {
		return "", "已跳过过长或无效的文本", false
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if len(s) > maxText {
		return "", "文本超过 64 KiB，未发送", false
	}
	if !permitted(s) {
		return "", "", false
	}
	return s, "", false
}
func mem(data []byte) uintptr {
	h, _, _ := kernel.NewProc("GlobalAlloc").Call(0x42, uintptr(len(data)))
	if h == 0 {
		return 0
	}
	ptr, _, _ := globalLock.Call(h)
	if ptr == 0 {
		globalFree.Call(h)
		return 0
	}
	copyMem.Call(ptr, uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
	runtime.KeepAlive(data)
	globalUnlock.Call(h)
	return h
}

type putResult uint8

const (
	putFailed putResult = iota
	putOK
	putBusy
	putNewer
)

func (c *clipboard) put(text string, pairing, winHistory bool, expected uintptr) putResult {
	if !pairing && !permitted(text) {
		return putFailed
	}
	if !c.tryOpen() {
		return putBusy
	}
	closed := false
	defer func() {
		if !closed {
			closeClipboard.Call()
		}
	}()
	if clipSeq() != expected {
		return putNewer
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")
	utf, err := windows.UTF16FromString(normalized)
	if err != nil {
		return putFailed
	}
	defer clear(utf)
	// CF_UNICODETEXT always owns a movable, null-terminated HGLOBAL. Set all
	// private markers and verify the contents while no other process can open
	// the Clipboard; report success only after CloseClipboard commits them.
	formats := []struct{ id, h uintptr }{
		{cfUnicodeText, mem(unsafe.Slice((*byte)(unsafe.Pointer(&utf[0])), len(utf)*2))},
		{c.cloud, mem([]byte{0, 0, 0, 0})},
	}
	if winHistory && !pairing && safeHistory(text) {
		formats = append(formats, struct{ id, h uintptr }{c.history, mem([]byte{1, 0, 0, 0})})
	} else {
		formats = append(formats, struct{ id, h uintptr }{c.exclude, mem([]byte{1, 0, 0, 0})}, struct{ id, h uintptr }{c.ignore, mem([]byte{1, 0, 0, 0})}, struct{ id, h uintptr }{c.history, mem([]byte{0, 0, 0, 0})})
	}
	defer func() {
		for _, f := range formats {
			if f.h != 0 {
				globalFree.Call(f.h)
			}
		}
	}()
	for _, f := range formats {
		if f.h == 0 {
			return putFailed
		}
	}
	if ok, _, _ := empty.Call(); ok == 0 {
		return putFailed
	}
	for i, f := range formats {
		if ok, _, _ := setData.Call(f.id, f.h); ok == 0 {
			empty.Call()
			return putFailed
		}
		formats[i].h = 0 // Windows now owns the memory.
	}
	if got, ok := clipboardText(uintptr(len(utf))); !ok || got != normalized {
		empty.Call()
		return putFailed
	}
	committedSeq := clipSeq()
	ok, _, _ := closeClipboard.Call()
	if ok == 0 {
		return putFailed
	}
	closed = true
	c.baseline = committedSeq
	c.pairSeq = 0
	if pairing {
		c.pairSeq = committedSeq
	}
	return putOK
}
func (c *clipboard) write(text string, pairing bool) bool {
	target := clipSeq()
	for i := 0; i < 6; i++ {
		switch c.put(text, pairing, false, target) {
		case putOK:
			return true
		case putBusy:
			time.Sleep(time.Duration(i+1) * 10 * time.Millisecond)
		default:
			return false
		}
	}
	return false
}

func (c *clipboard) expirePair() {
	if c.pairSeq == 0 || !c.open() {
		return
	}
	defer closeClipboard.Call()
	seq, _, _ := sequence.Call()
	src, _, _ := owner.Call()
	if src == c.window && seq == c.pairSeq {
		empty.Call()
		c.baselineNow()
	}
	c.pairSeq = 0
}

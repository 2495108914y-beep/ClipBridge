package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type openFilename struct {
	Size                                 uint32
	Owner, Instance                      uintptr
	Filter, CustomFilter                 *uint16
	MaxCustom, FilterIndex               uint32
	Path                                 *uint16
	Capacity                             uint32
	FileTitle                            *uint16
	MaxTitle                             uint32
	InitialDir, Title                    *uint16
	Flags                                uint32
	FileOffset, ExtensionOffset          uint16
	DefaultExtension                     *uint16
	CustomData, Hook, Template, Reserved uintptr
	ReservedDword, FlagsEx               uint32
}

func localFilename(name string) bool {
	return validName(name) && filepath.IsLocal(name) &&
		!strings.ContainsAny(name, "<>:\"|?*") && strings.TrimRight(name, ". ") == name
}
func suggested(name string) string {
	if !localFilename(name) {
		return "剪桥文件.bin"
	}
	return name
}

// A remote filename is never a path. Both dialogs are opened only after a
// direct user action, and all source/destination paths come from the OS UI.
func (a *ui) pick(save bool, name string) (string, error) {
	dll := windows.NewLazySystemDLL("comdlg32.dll")
	entry := "GetOpenFileNameW"
	prompt := "发送一个文件至手机 · " + a.outgoingFileLimit()
	buf := make([]uint16, 32768)
	filter := []uint16{'所', '有', '文', '件', 0, '*', '.', '*', 0, 0}
	flags := uint32(0x00000004 | 0x00000008 | 0x00000800 | 0x00010000 | 0x00080000 | 0x00100000 | 0x02000000) // hide RO, no cwd, path exists, no test creates, Explorer, no deref, no MRU
	if save {
		entry = "GetSaveFileNameW"
		prompt = "接收手机文件 · 请选择新文件名（不会覆盖现有文件）"
		base, _ := windows.UTF16FromString(suggested(name))
		copy(buf, base)
	} else {
		flags |= 0x1000
	}
	opt := openFilename{Owner: a.hwnd, Filter: &filter[0], FilterIndex: 1, Path: &buf[0], Capacity: uint32(len(buf)), Title: wide(prompt), Flags: flags}
	if save && validLocalFolder(a.prefs.ReceiveFolder) {
		opt.InitialDir = wide(a.prefs.ReceiveFolder)
	}
	opt.Size = uint32(unsafe.Sizeof(opt))
	ok, _, _ := dll.NewProc(entry).Call(uintptr(unsafe.Pointer(&opt)))
	if ok == 0 {
		code, _, _ := dll.NewProc("CommDlgExtendedError").Call()
		if code != 0 {
			return "", errors.New("无法打开文件选择窗口")
		}
		return "", nil
	}
	path := windows.UTF16ToString(buf)
	if !localPath(path) || !localFilename(filepath.Base(path)) {
		return "", errors.New("请选择本机上的普通文件，不支持网络路径或设备路径")
	}
	return path, nil
}

func defaultDestination(dir, name string) (string, error) {
	if !validLocalFolder(dir) {
		return "", errors.New("默认目录不可用，请点另存为")
	}
	base := suggested(name)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for n := 0; n < 1000; n++ {
		variant := base
		if n > 0 {
			short := []rune(stem)
			for len(short) > 0 && len(string(short))+len(ext) > 238 {
				short = short[:len(short)-1]
			}
			variant = fmt.Sprintf("%s (%d)%s", string(short), n, ext)
		}
		if !localFilename(variant) {
			return "", errors.New("默认文件名无效，请点另存为")
		}
		p := filepath.Join(dir, variant)
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			return p, nil
		} else if err != nil {
			break
		}
	}
	return "", errors.New("默认位置无法创建不重名文件，请点另存为")
}

type diskSink struct {
	f          *os.File
	path, temp string
}

func newDiskSink(path string) (*diskSink, error) {
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("目标已存在或不可写，请另选一个新文件名")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".ClipBridge-*.part")
	if err != nil {
		return nil, errors.New("无法在该位置写入文件，请另选文件夹")
	}
	return &diskSink{f, path, f.Name()}, nil
}
func (s *diskSink) Write(data []byte) (int, error) { return s.f.Write(data) }
func (s *diskSink) commit() error {
	if err := s.f.Sync(); err != nil {
		return err
	}
	if err := s.f.Close(); err != nil {
		return err
	}
	// Deliberately do not pass MOVEFILE_REPLACE_EXISTING, even if a file
	// appeared *after* the user chose the destination.
	if err := windows.MoveFileEx(wide(s.temp), wide(s.path), windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return err
	}
	s.temp = ""
	return nil
}
func (s *diskSink) abort() {
	s.f.Close()
	if s.temp != "" {
		os.Remove(s.temp)
	}
}
func (a *ui) fileViews() (fileView, fileView) {
	if a.active == nil {
		return fileView{}, fileView{}
	}
	return a.active.files.snapshot()
}
func (a *ui) handleFileButton(id int) {
	p := a.active
	if p == nil || a.srv == nil || a.srv.active() != p || a.picking {
		return
	}
	tx, rx := p.files.snapshot()
	if id == cancelButton && rx.ID != "" {
		p.files.cancel(rx.ID, "已取消接收", true)
		return
	}
	if id == sendButton && tx.ID != "" {
		p.files.cancel(tx.ID, "已取消发送", true)
		return
	}
	save := id == acceptButton || id == altSaveButton
	if save && !rx.Waiting {
		return
	}
	a.picking = true
	a.redraw()
	var path string
	var err error
	if id == acceptButton && a.prefs.ReceiveFolder != "" {
		path, err = defaultDestination(a.prefs.ReceiveFolder, rx.Name)
	} else {
		path, err = a.pick(save, rx.Name)
	}
	a.picking = false
	a.redraw()
	if err != nil {
		a.say(err.Error())
		return
	}
	if path == "" {
		return
	}
	if a.active != p || a.srv == nil || a.srv.active() != p {
		a.say("连接已更改，未开始传输")
		return
	}
	if save {
		_, current := a.fileViews()
		if current.ticket != rx.ticket || current.ID != rx.ID || !current.Waiting {
			a.say("文件请求已过期")
			return
		}
		var free uint64
		if windows.GetDiskFreeSpaceEx(wide(filepath.Dir(path)), &free, nil, nil) == nil && free < uint64(rx.Size)+(32<<20) {
			a.say("目标磁盘空间不足，请另选保存位置")
			return
		}
		dst, err := newDiskSink(path)
		if err != nil {
			a.say(err.Error())
			return
		}
		if !p.files.acceptTicket(rx.ID, rx.ticket, dst) {
			a.say("文件请求已失效")
			return
		}
		a.say("正在接收，完整写入后才会保存")
		return
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		a.say("请选择一个可读取的普通文件")
		return
	}
	if info.Size() < 0 || info.Size() > p.fileLimit() {
		a.say("所选文件超过当前连接的上限；" + peerFileLimitText(p))
		return
	}
	src, err := os.Open(path)
	if err != nil {
		a.say("所选文件不可读，请另选文件")
		return
	}
	stat, err := src.Stat()
	if err != nil || !stat.Mode().IsRegular() || !os.SameFile(info, stat) {
		src.Close()
		a.say("文件已变更，请重新选择")
		return
	}
	if err = p.files.offer(filepath.Base(path), stat.Size(), src); err != nil {
		a.say(err.Error())
		return
	}
	a.say("已发出文件请求，等待手机接收")
}
func (a *ui) fileEvent(e event) {
	if a.active != e.who || a.srv.active() != e.who {
		return
	}
	a.redraw()
	if e.text == "auto-saved" {
		a.say("文件已自动保存到默认目录")
		a.fileNotice("剪桥 · 自动接收完成", "已保存到默认接收目录，未自动打开。")
		return
	}
	if e.text != "offer" {
		if e.text == "update" {
			tx, rx := a.fileViews()
			if rx.ID == "" && (strings.HasPrefix(a.note, "手机发来一个文件") || strings.HasPrefix(a.note, "正在接收")) {
				a.say(rx.Status)
			}
			if tx.ID == "" && strings.HasPrefix(a.note, "已发出文件请求") {
				a.say(tx.Status)
			}
		}
		return
	}
	_, rx := a.fileViews()
	if !rx.Waiting || a.tryAutoFile(e.who, rx) {
		return
	}
	_, current := a.fileViews()
	if current.ticket != rx.ticket || !current.Waiting {
		return
	}
	a.say("手机发来一个文件，请在 90 秒内确认")
	a.fileNotice("剪桥 · 文件请求", "手机想发送文件，请在 90 秒内打开剪桥确认。")
}

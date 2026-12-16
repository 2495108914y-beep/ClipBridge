package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"clipbridge.local/update"
	"golang.org/x/sys/windows"
)

const (
	updateShareReader        = windows.FILE_SHARE_READ
	updateDirFlags           = windows.FILE_FLAG_BACKUP_SEMANTICS | windows.FILE_FLAG_OPEN_REPARSE_POINT
	fileRenameInfoClass      = 3
	fileDispositionInfoClass = 4
)

var (
	errUpdateLocation = errors.New("程序必须位于本机固定磁盘的普通目录，不支持网络路径或链接")
	errUpdateExists   = errors.New("同目录已有 ClipBridge-Update.exe，请核对后手动移走或改名")
	errUpdateChanged  = errors.New("已验证版本的本机状态变化，请重新检查更新")
)

type updateFloorState struct {
	Format int
	Origin string
	Floor  update.Floor
}
type windowsUpdateStore struct {
	source    *update.RoutedSource
	floorPath string
}

type windowsMirrorPreference struct {
	base   string
	prefer bool
}

func newWindowsUpdateStore(stable stableDataRoot, wants ...windowsMirrorPreference) (windowsUpdateStore, error) {
	var want windowsMirrorPreference
	if len(wants) > 0 {
		want = wants[0]
	}
	src, err := windowsRoutedSource(want.base, want.prefer)
	if err != nil {
		return windowsUpdateStore{}, err
	}

	return windowsUpdateStore{src, stable.updateFloorPath()}, nil
}
func (s windowsUpdateStore) floor() (update.Floor, error) {
	// A corrupt/foreign floor is not the same as a fresh installation.
	g, err := guardUpdateDirectory(filepath.Dir(s.floorPath))
	if err != nil {
		return update.Floor{}, err
	}
	defer g.close()
	h, err := openCheckedUpdateHandle(s.floorPath, windows.GENERIC_READ, windows.FILE_SHARE_READ, false)
	if errors.Is(err, os.ErrNotExist) {
		return update.Floor{}, nil
	}
	if err != nil {
		return update.Floor{}, err
	}
	f := os.NewFile(uintptr(h), s.floorPath)
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(raw) > 4096 {
		return update.Floor{}, errors.New("更新记录无法安全读取")
	}
	plain, err := transform(raw, false)
	if err != nil {
		return update.Floor{}, err
	}
	defer clear(plain)
	var record updateFloorState
	if json.Unmarshal(plain, &record) != nil || record.Format != 1 || record.Origin != windowsUpdateOrigin ||
		record.Floor.Build < 1 || record.Floor.Build > update.MaxBuild || record.Floor.Digest == ([32]byte{}) {
		return update.Floor{}, errors.New("无法读取或信任以前的更新记录")
	}
	return record.Floor, nil
}
func (s windowsUpdateStore) check(ctx context.Context) (update.Candidate, error) {
	floor, err := s.floor()
	if err != nil {
		return update.Candidate{}, err
	}
	cand, err := s.source.Check(ctx, windowsBuild, floor, time.Now())
	if err != nil {
		return update.Candidate{}, err
	}
	m := cand.Manifest
	if floor != m.NextFloor() {
		plain, err := json.Marshal(updateFloorState{Format: 1, Origin: windowsUpdateOrigin, Floor: m.NextFloor()})
		if err != nil {
			return update.Candidate{}, err
		}
		sealed, err := transform(plain, true)
		clear(plain)
		if err != nil {
			return update.Candidate{}, err
		}
		if err = persistReleaseFloor(s.floorPath, sealed); err != nil {
			return update.Candidate{}, err
		}
	}
	return cand, nil
}

type updateDirGuard struct {
	dir     string
	parent  windows.Handle
	handles []windows.Handle
}

func (g *updateDirGuard) close() {
	for i := len(g.handles) - 1; i >= 0; i-- {
		windows.CloseHandle(g.handles[i])
	}
}
func lexicalFixedPath(name string) bool {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name || strings.HasPrefix(name, "\\\\") || strings.ContainsRune(name, 0) {
		return false
	}
	vol := filepath.VolumeName(name)
	if len(vol) != 2 || vol[1] != ':' || len(name) <= 2 || strings.ContainsAny(name[2:], ":*?<>|\"") {
		return false
	}
	for _, part := range strings.Split(name[3:], "\\") {
		if part == "" || part == "." || part == ".." || strings.TrimRight(part, ". ") != part {
			return false
		}
	}
	drive := windows.GetDriveType(wide(vol + "\\"))
	return drive == 3 // DRIVE_FIXED, rejecting UNC/maps and removable drives.
}
func openCheckedUpdateHandle(path string, access uint32, sharing uint32, dir bool) (windows.Handle, error) {
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if dir {
		flags = updateDirFlags
	}
	w, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, errUpdateLocation
	}
	h, err := windows.CreateFile(w, access, sharing, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return 0, err
	}
	valid := false
	defer func() {
		if !valid {
			windows.CloseHandle(h)
		}
	}()
	var stat windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(h, &stat); err != nil {
		return 0, err
	}
	if stat.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
		((stat.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir) || (!dir && stat.NumberOfLinks != 1) {
		return 0, errUpdateLocation
	}
	// The handle, including ancestors, must still name the exact local path.
	var real [32768]uint16
	n, err := windows.GetFinalPathNameByHandle(h, &real[0], uint32(len(real)), 0)
	if err != nil || n == 0 || n >= uint32(len(real)) {
		return 0, errUpdateLocation
	}
	raw := windows.UTF16ToString(real[:n])
	if !strings.HasPrefix(raw, "\\\\?\\") || !strings.EqualFold(raw[4:], path) {
		return 0, errUpdateLocation
	}
	valid = true
	return h, nil
}
func guardUpdateDirectory(dir string) (*updateDirGuard, error) {
	if dir != filepath.VolumeName(dir)+"\\" && !lexicalFixedPath(dir) {
		return nil, errUpdateLocation
	}
	// A root path pattern alone does not demonstrate a fixed disk.
	root := filepath.VolumeName(dir) + "\\"
	if len(root) != 3 || root[1] != ':' || windows.GetDriveType(wide(root)) != 3 {
		return nil, errUpdateLocation
	}
	chain := []string{dir}
	for filepath.Dir(chain[len(chain)-1]) != chain[len(chain)-1] {
		chain = append(chain, filepath.Dir(chain[len(chain)-1]))
	}
	g := &updateDirGuard{dir: dir}
	for i := len(chain) - 1; i >= 0; i-- {
		// Hold all ancestors against rename while rejecting reparse points.
		h, err := openCheckedUpdateHandle(chain[i], windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, true)
		if err != nil {
			g.close()
			return nil, errUpdateLocation
		}
		g.handles = append(g.handles, h)
		g.parent = h
	}
	return g, nil
}
func persistReleaseFloor(path string, b []byte) error {
	g, err := guardUpdateDirectory(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer g.close()
	current, err := openCheckedUpdateHandle(path, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ, false)
	if err == nil {
		windows.CloseHandle(current)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return persist(path, b)
}
func guardInstalledUpdate(exe string) (*updateDirGuard, error) {
	if !lexicalFixedPath(exe) || !strings.EqualFold(filepath.Ext(exe), ".exe") {
		return nil, errUpdateLocation
	}
	g, err := guardUpdateDirectory(filepath.Dir(exe))
	if err != nil {
		return nil, err
	}
	installed, err := openCheckedUpdateHandle(exe, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, false)
	if err != nil {
		g.close()
		return nil, errUpdateLocation
	}
	g.handles = append(g.handles, installed)
	return g, nil
}

func renameVerifiedUpdate(h, dir windows.Handle, base string) error {
	// FILE_RENAME_INFO for Windows x64. Use the retained verified handle
	// and an already-open folder. ReplaceIfExists (byte 0) stays false.
	if base != windowsUpdateName {
		return errUpdateLocation
	}
	name, err := windows.UTF16FromString(base)
	if err != nil {
		return err
	}
	n := len(name) * 2
	buffer := make([]byte, 20+n)
	binary.LittleEndian.PutUint64(buffer[8:16], uint64(dir))
	binary.LittleEndian.PutUint32(buffer[16:20], uint32(n-2)) // exclude UTF-16 NUL
	for i, v := range name {
		binary.LittleEndian.PutUint16(buffer[20+i*2:], v)
	}
	if err = windows.SetFileInformationByHandle(h, fileRenameInfoClass, &buffer[0], uint32(len(buffer))); err != nil {
		if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			return errUpdateExists
		}
		return err
	}
	return nil
}
func removeStagedHandle(h windows.Handle) {
	yes := byte(1)
	_ = windows.SetFileInformationByHandle(h, fileDispositionInfoClass, &yes, 1)
}

type windowsStagedUpdate struct {
	path     string
	mirrored bool
}

func (s windowsUpdateStore) stage(ctx context.Context, checked update.Candidate) (windowsStagedUpdate, error) {
	exe, err := os.Executable()
	if err != nil {
		return windowsStagedUpdate{}, errUpdateLocation
	}
	g, err := guardInstalledUpdate(exe)
	if err != nil {
		return windowsStagedUpdate{}, err
	}
	defer g.close()
	dest := filepath.Join(g.dir, windowsUpdateName)
	if strings.EqualFold(dest, exe) {
		return windowsStagedUpdate{}, errUpdateExists
	}
	if _, err = os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return windowsStagedUpdate{}, errUpdateExists
	}
	// Keep the exact signed Candidate approved in UI. Re-check the common
	// rollback floor and freshness without fetching a new route decision.
	high, err := s.floor()
	if err != nil {
		return windowsStagedUpdate{}, err
	}
	m := checked.Manifest
	if m.Target != update.WindowsTarget || m.Build <= windowsBuild || m.NextFloor() != high {
		return windowsStagedUpdate{}, errUpdateChanged
	}
	if m.Expires <= time.Now().Unix() {
		return windowsStagedUpdate{}, update.ErrClock
	}
	work, err := os.MkdirTemp(g.dir, ".clipbridge-update-")
	if err != nil {
		return windowsStagedUpdate{}, err
	}
	defer os.Remove(work) // Never recursively delete; an unexpected file remains untouched.
	dir, err := openCheckedUpdateHandle(work, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, true)
	if err != nil {
		return windowsStagedUpdate{}, errUpdateLocation
	}
	defer windows.CloseHandle(dir)
	saved, err := s.source.Stage(ctx, checked, work)
	if err != nil {
		return windowsStagedUpdate{}, err
	}
	staged := saved.Path
	if filepath.Dir(staged) != work || !strings.HasPrefix(filepath.Base(staged), ".clipbridge-update-") {
		return windowsStagedUpdate{}, errUpdateLocation
	}
	stable, err := openCheckedUpdateHandle(staged, windows.GENERIC_READ|windows.DELETE, updateShareReader, false)
	if err != nil {
		return windowsStagedUpdate{}, err
	}
	f := os.NewFile(uintptr(stable), staged)
	kept := false
	defer func() {
		if !kept {
			removeStagedHandle(stable)
		}
		f.Close()
	}()
	if err = update.CheckArtifact(f, checked.Manifest); err != nil {
		return windowsStagedUpdate{}, err
	}
	if err = checkUpdatePE(f, checked.Manifest.Size); err != nil {
		return windowsStagedUpdate{}, err
	}
	if err = ctx.Err(); err != nil {
		return windowsStagedUpdate{}, err
	}
	// Use a fixed Zone.Identifier only on the already-open verified candidate.
	// Never start the staged EXE, even if this safety annotation fails.
	zone, err := os.OpenFile(staged+":Zone.Identifier", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err == nil {
		_, _ = io.WriteString(zone, "[ZoneTransfer]\r\nZoneId=3\r\n")
		_ = zone.Close()
	}
	if checked.Manifest.Expires <= time.Now().Unix() {
		return windowsStagedUpdate{}, update.ErrClock
	}
	if err = renameVerifiedUpdate(stable, g.parent, windowsUpdateName); err != nil {
		return windowsStagedUpdate{}, err
	}
	kept = true
	return windowsStagedUpdate{dest, saved.Source == update.MirrorSource}, nil
}

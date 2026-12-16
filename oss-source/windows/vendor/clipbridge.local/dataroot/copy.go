// Package dataroot models the data-folder copy transaction independently of the installer.
package dataroot

import (
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

var (
	ErrPath     = errors.New("data folder path is invalid, aliases the source, or is unsafe")
	ErrNotEmpty = errors.New("copy destination must be empty; no existing data changed")
	ErrChanged  = errors.New("source or destination data changed during verification")
)

type fileRule struct {
	name  string
	limit int64
}

var dataFiles = [...]fileRule{
	{"identity.bin", 1 << 20},
	{"settings.json", 64 << 10},
	{"history.bin", 20 << 20},
	{"history-plain.txt", 27 << 20},
	{"relay-config.bin", 256 << 10},
}

type Options struct {
	// VerifyDirectory must additionally reject native reparse points, network
	// drives, and other unsuitable locations before production Windows use.
	VerifyDirectory func(string, os.FileInfo) error
	// CreateExclusive may install the OS security attributes at creation.
	// It must fail if the file already exists; default uses O_EXCL and 0600.
	CreateExclusive func(string) (*os.File, error)
	// Commit atomically compares the old locator and selects the new path.
	// It must leave the old locator unchanged if it returns an error.
	Commit func(oldPath, newPath string) error
}

func within(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))))
}

func folder(path string, verify func(string, os.FileInfo) error) (os.FileInfo, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, ErrPath
	}
	p, err := filepath.EvalSymlinks(path)
	if err != nil || (p != path && !(runtime.GOOS == "windows" && strings.EqualFold(p, path))) {
		return nil, ErrPath
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, ErrPath
	}
	if verify != nil {
		if err = verify(path, fi); err != nil {
			return nil, err
		}
	}
	return fi, nil
}

type manifestEntry struct {
	path     string
	rule     fileRule
	identity os.FileInfo
	sum      [sha256.Size]byte
}

func fingerprint(path string, limit int64, match os.FileInfo) ([sha256.Size]byte, error) {
	var out [sha256.Size]byte
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() < 0 || fi.Size() > limit {
		return out, ErrChanged
	}
	if match != nil && (!os.SameFile(fi, match) || fi.Size() != match.Size()) {
		return out, ErrChanged
	}
	fd, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer fd.Close()
	s, err := fd.Stat()
	if err != nil || !os.SameFile(fi, s) || fi.Size() != s.Size() {
		return out, ErrChanged
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(fd, limit+1))
	if err != nil {
		return out, err
	}
	if n != s.Size() {
		return out, ErrChanged
	}
	copy(out[:], h.Sum(nil))
	return out, nil
}

// CopyToEmpty copies only bounded, known data files, verifies both copies,
// then commits the new directory selection. The old directory is never
// removed. The caller must already have stopped all data writers and hold
// the application-wide lock over the source and the locator.
func CopyToEmpty(source, dest string, opt Options) error {
	if opt.Commit == nil || within(source, dest) || within(dest, source) {
		return ErrPath
	}
	si, err := folder(source, opt.VerifyDirectory)
	if err != nil {
		return err
	}
	di, err := folder(dest, opt.VerifyDirectory)
	if err != nil {
		return err
	}
	if os.SameFile(si, di) {
		return ErrPath
	}
	current, err := os.ReadDir(dest)
	if err != nil {
		return err
	}
	if len(current) != 0 {
		return ErrNotEmpty
	}
	var changes []manifestEntry
	var absent []string
	for _, rule := range dataFiles {
		src := filepath.Join(source, rule.name)
		dst := filepath.Join(dest, rule.name)
		fi, err := os.Lstat(src)
		if errors.Is(err, os.ErrNotExist) {
			absent = append(absent, src)
			continue
		}
		if err != nil {
			return err
		}
		pin, err := fingerprint(src, rule.limit, fi)
		if err != nil {
			return err
		}
		fd, err := os.Open(src)
		if err != nil {
			return err
		}
		cur, err := fd.Stat()
		if err != nil || !os.SameFile(fi, cur) || fi.Size() != cur.Size() {
			fd.Close()
			return ErrChanged
		}
		var out *os.File
		if opt.CreateExclusive != nil {
			out, err = opt.CreateExclusive(dst)
		} else {
			out, err = os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		}
		if err != nil || out == nil {
			fd.Close()
			if err == nil {
				err = ErrChanged
			}
			return err
		}
		var n int64
		n, err = io.Copy(out, io.LimitReader(fd, rule.limit+1))
		fd.Close()
		if err == nil && n != fi.Size() {
			err = ErrChanged
		}
		if err == nil {
			err = out.Sync()
		}
		err = errors.Join(err, out.Close())
		if err != nil {
			return err
		}
		dstat, err := os.Lstat(dst)
		if err != nil {
			return err
		}
		got, err := fingerprint(dst, rule.limit, dstat)
		if err != nil {
			return err
		}
		if got != pin {
			return ErrChanged
		}
		changes = append(changes, manifestEntry{src, rule, dstat, pin})
	}
	// If a writer, swap, or unexpected file appeared, don't switch or merge.
	current, err = os.ReadDir(dest)
	if err != nil {
		return err
	}
	if len(current) != len(changes) {
		return ErrChanged
	}
	for _, e := range changes {
		orig, err := fingerprint(e.path, e.rule.limit, nil)
		if err != nil || orig != e.sum {
			return ErrChanged
		}
		next, err := fingerprint(filepath.Join(dest, e.rule.name), e.rule.limit, e.identity)
		if err != nil || next != e.sum {
			return ErrChanged
		}
	}
	newSI, err := folder(source, opt.VerifyDirectory)
	if err != nil || !os.SameFile(si, newSI) {
		return ErrChanged
	}
	newDI, err := folder(dest, opt.VerifyDirectory)
	if err != nil || !os.SameFile(di, newDI) {
		return ErrChanged
	}
	for _, p := range absent {
		if _, e := os.Lstat(p); !errors.Is(e, os.ErrNotExist) {
			return ErrChanged
		}
	}
	return opt.Commit(source, dest)
}

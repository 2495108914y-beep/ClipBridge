//go:build windows

package dataroot

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

const legacyMutexName = `Local\ClipBridge.Desktop.v1`

// SelectionSession is valid only inside WithExclusive. Use dedicated
// adapter-owned worker lifetimes, not a writable web or CLI endpoint.
type SelectionSession struct {
	mu    sync.Mutex
	r     *Resolver
	valid bool
}

// WithExclusive models an OUT-OF-PROCESS selector for this Windows session.
// It never continues if the same legacy/new ClipBridge singleton is alive.
// A running UI must instead integrate with its already-owned lock and stop
// all writers before calling transaction internals; don't bypass the guard.
func (r *Resolver) WithExclusive(quiesce func() (resume func(), err error), operation func(*SelectionSession) error) error {
	if r == nil || quiesce == nil || operation == nil {
		return ErrBusy
	}
	mutex, e := windows.CreateMutex(nil, false, wide(legacyMutexName))
	if mutex == 0 || e != nil {
		if mutex != 0 {
			windows.CloseHandle(mutex)
		}
		return ErrBusy
	}
	defer windows.CloseHandle(mutex)
	// The existing app rejects ERROR_ALREADY_EXISTS. Retaining this handle
	// blocks that startup while we verify copies and publish the locator.
	resume, e := quiesce()
	if e != nil || resume == nil {
		return ErrBusy
	}
	defer resume()
	guard, e := r.guardDir(r.stable, false)
	if e != nil {
		return ErrStable
	}
	defer guard.close()
	session := &SelectionSession{r: r, valid: true}
	defer func() { session.mu.Lock(); session.valid = false; session.mu.Unlock() }()
	return operation(session)
}

func (s *SelectionSession) run(fn func(r *Resolver) error) error {
	if s == nil {
		return ErrBusy
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.valid || s.r == nil {
		return ErrBusy
	}
	return fn(s.r)
}

// Verify known files without touching unrelated names. Protected optional
// files are additionally checked for the same account's DPAPI readability.
func (r *Resolver) verifyKnown(root string, private bool) error {
	if e := r.identityAt(root, private); e != nil {
		return e
	}
	for _, entry := range dataFiles {
		if entry.name == IdentityName {
			continue
		}
		b, e := r.readSmall(filepath.Join(root, entry.name), entry.limit, private)
		if isMissing(e) {
			continue
		}
		if e != nil {
			return fmt.Errorf("%s: %w", entry.name, e)
		}
		if entry.name == "history.bin" || entry.name == "relay-config.bin" {
			payload, e := dpapi(b, false, int(entry.limit), nil)
			clear(payload)
			if e != nil {
				clear(b)
				return fmt.Errorf("%s: %w", entry.name, ErrIdentity)
			}
		}
		clear(b)
	}
	return nil
}

func (r *Resolver) privateTemp(dir, stem string) (*os.File, string, error) {
	var rnd [16]byte
	if _, e := rand.Read(rnd[:]); e != nil {
		return nil, "", e
	}
	path := filepath.Join(dir, stem+hex.EncodeToString(rnd[:])+".tmp")
	f, e := r.privateNewFile(path)
	return f, path, e
}

func (r *Resolver) privateNewFile(path string) (*os.File, error) {
	if _, e := NormalizeLocalWindowsPath(path); e != nil {
		return nil, ErrPath
	}
	// Establish the user-only DACL before writing even an optional
	// plaintext-history archive. 0600 alone is no DACL on Windows.
	sid := r.user.String()
	sd, e := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;" + sid + ")")
	if e != nil {
		return nil, ErrUnsafeACL
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	h, e := windows.CreateFile(wide(path), windows.GENERIC_WRITE, 0, &sa, windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(h), filepath.Base(path))
	if f == nil {
		windows.CloseHandle(h)
		_ = os.Remove(path)
		return nil, ErrUnsafeACL
	}
	return f, nil
}
func (r *Resolver) verifyWritable(dir string) error {
	probe, path, e := r.privateTemp(dir, ".clipbridge-write-")
	if e != nil {
		return ErrUnsafeACL
	}
	_, writeErr := probe.Write([]byte("write probe\n"))
	if writeErr == nil {
		writeErr = probe.Sync()
	}
	closeErr := probe.Close()
	removeErr := os.Remove(path)
	if writeErr != nil || closeErr != nil || removeErr != nil {
		return ErrUnsafeACL
	}
	return nil
}
func (r *Resolver) publish(prior []byte, existed bool, target string, useDefault bool) error {
	root, e := r.guardDir(r.stable, false)
	if e != nil {
		return ErrStable
	}
	defer root.close()
	plain, e := encodeLocator(target, useDefault)
	if e != nil {
		return e
	}
	defer clear(plain)
	cipher, e := dpapi(plain, true, maxLocatorSealed, locatorEntropy)
	if e != nil {
		return ErrLocator
	}
	defer clear(cipher)
	f, temp, e := r.privateTemp(r.stable, ".data-location-")
	if e != nil {
		return e
	}
	defer os.Remove(temp)
	n, e := f.Write(cipher)
	if e == nil && n != len(cipher) {
		e = ErrChanged
	}
	if e == nil {
		e = f.Sync()
	}
	e = errors.Join(e, f.Close())
	if e != nil {
		return e
	}
	backed, e := r.readSmall(temp, maxLocatorSealed, true)
	if e != nil || !bytes.Equal(backed, cipher) {
		return ErrChanged
	}
	live, present, e := r.readLocator()
	if e != nil || present != existed || !bytes.Equal(live, prior) {
		return ErrChanged
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if existed {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	if e = windows.MoveFileEx(wide(temp), wide(filepath.Join(r.stable, LocatorName)), flags); e != nil {
		return fmt.Errorf("%w: %w", ErrLocator, e)
	}
	return nil
}

// UseExisting switches only the locator to an explicitly selected already
// initialized private folder. Nothing is merged, overwritten or copied.
func (s *SelectionSession) UseExisting(raw string) error {
	return s.run(func(r *Resolver) error {
		target, e := r.customPath(raw)
		if e != nil {
			return e
		}
		prior, exists, e := r.readLocator()
		if e != nil {
			return e
		}
		guard, e := r.guardDir(target, true)
		if e != nil {
			return e
		}
		defer guard.close()
		if e = r.verifyKnown(target, true); e != nil {
			return e
		}
		if e = r.verifyWritable(target); e != nil {
			return e
		}
		return r.publish(prior, exists, target, false)
	})
}

// UseDefault selects the previous initialized default as-is, allowing
// legacy releases to use it. It does not replace old default data with
// changed custom data or silently repair a missing identity.
func (s *SelectionSession) UseDefault() error {
	return s.run(func(r *Resolver) error {
		prior, exists, e := r.readLocator()
		if e != nil {
			return e
		}
		if e = r.verifyKnown(r.stable, false); e != nil {
			return e
		}
		return r.publish(prior, exists, "", true)
	})
}

// CopyToNew uses the same allowlisted, bounded byte-copy transaction as the
// pure core. No cleanup touches user files in the target on error, and the
// existing locator/old profile stays untouched until the final compare+move.
func (s *SelectionSession) CopyToNew(raw string) error {
	return s.run(func(r *Resolver) error {
		target, e := r.customPath(raw)
		if e != nil {
			return e
		}
		prior, exists, e := r.readLocator()
		if e != nil {
			return e
		}
		source, e := r.Resolve(LocatorV1Reader)
		if e != nil {
			return e
		}
		if source.FirstRun || pathsOverlapWindows(source.DataRoot, target) {
			return ErrPath
		}
		sg, e := r.keepRoot(source)
		if e != nil {
			return e
		}
		defer sg.close()
		tg, e := r.guardDir(target, true)
		if e != nil {
			return e
		}
		defer tg.close()
		if e = r.verifyKnown(source.DataRoot, !source.IsDefault); e != nil {
			return e
		}
		return CopyToEmpty(source.DataRoot, target, Options{
			CreateExclusive: r.privateNewFile,
			VerifyDirectory: func(p string, _ os.FileInfo) error {
				if p != source.DataRoot && p != target {
					return ErrPath
				}
				guard, err := r.guardDir(p, !source.IsDefault || p == target)
				if err == nil {
					guard.close()
				}
				return err
			},
			Commit: func(old, next string) error {
				if old != source.DataRoot || next != target {
					return ErrChanged
				}
				if e = r.verifyKnown(next, true); e != nil {
					return e
				}
				return r.publish(prior, exists, next, false)
			},
		})
	})
}

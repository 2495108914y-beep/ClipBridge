//go:build windows

package dataroot

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type Resolver struct {
	stable                          string
	profile                         string
	protected                       []string
	user, system, admins, installer *windows.SID
}

func CurrentUserResolver() (*Resolver, error) {
	local, e := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if e != nil {
		return nil, ErrStable
	}
	local, e = NormalizeLocalWindowsPath(local)
	if e != nil {
		return nil, ErrStable
	}
	stable, e := NormalizeLocalWindowsPath(filepath.Join(local, "ClipBridge"))
	if e != nil {
		return nil, ErrStable
	}
	profile, e := windows.KnownFolderPath(windows.FOLDERID_Profile, 0)
	if e != nil {
		return nil, ErrStable
	}
	profile, e = NormalizeLocalWindowsPath(profile)
	if e != nil {
		return nil, ErrStable
	}
	user, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil || user.User.Sid == nil {
		return nil, ErrStable
	}
	system, e := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if e != nil {
		return nil, ErrStable
	}
	admins, e := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if e != nil {
		return nil, ErrStable
	}
	// This built-in Windows servicing identity may own trusted system
	// ancestors. It is NOT accepted as the user owner of a custom folder.
	installer, e := windows.StringToSid("S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464")
	if e != nil {
		return nil, ErrStable
	}
	r := &Resolver{stable: stable, profile: profile, user: user.User.Sid, system: system, admins: admins, installer: installer}
	for _, id := range []*windows.KNOWNFOLDERID{
		windows.FOLDERID_Windows, windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86,
		windows.FOLDERID_ProgramData, windows.FOLDERID_Public,
	} {
		p, e := windows.KnownFolderPath(id, 0x4000) // KF_FLAG_DONT_VERIFY; do not create protected folders.
		if e != nil {
			return nil, ErrStable
		}
		p, e = NormalizeLocalWindowsPath(p)
		if e != nil {
			return nil, ErrStable
		}
		r.protected = append(r.protected, p)
	}
	exe, e := os.Executable()
	if e != nil {
		return nil, ErrStable
	}
	exeDir := filepath.Dir(exe)
	if len(exeDir) != 3 {
		exeDir, e = NormalizeLocalWindowsPath(exeDir)
		if e != nil {
			return nil, ErrStable
		}
		r.protected = append(r.protected, exeDir)
	}
	return r, nil
}

func wide(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }
func isMissing(e error) bool {
	return errors.Is(e, os.ErrNotExist) || errors.Is(e, windows.ERROR_FILE_NOT_FOUND) || errors.Is(e, windows.ERROR_PATH_NOT_FOUND)
}
func (r *Resolver) StableRoot() string {
	if r == nil {
		return ""
	}
	return r.stable
}
func (r *Resolver) customPath(raw string) (string, error) {
	p, e := NormalizeLocalWindowsPath(raw)
	if e != nil || strings.EqualFold(p, r.profile) || pathsOverlapWindows(r.stable, p) {
		return "", ErrPath
	}
	for _, q := range r.protected {
		if pathsOverlapWindows(q, p) {
			return "", ErrPath
		}
	}
	return p, nil
}
func localFixedNTFS(path string) error {
	root := path[:3]
	if windows.GetDriveType(wide(root)) != windows.DRIVE_FIXED {
		return ErrPath
	}
	var flags uint32
	var ntfs [64]uint16
	if e := windows.GetVolumeInformation(wide(root), nil, 0, nil, nil, &flags, &ntfs[0], uint32(len(ntfs))); e != nil {
		return ErrPath
	}
	kind := windows.UTF16ToString(ntfs[:])
	if flags&windows.FILE_PERSISTENT_ACLS == 0 ||
		(!strings.EqualFold(kind, "NTFS") && !strings.EqualFold(kind, "ReFS")) {
		return ErrPath
	}
	return nil
}
func (r *Resolver) trusted(sid *windows.SID) bool {
	return sid != nil && (sid.Equals(r.user) || sid.Equals(r.system) || sid.Equals(r.admins) || sid.Equals(r.installer))
}

// Custom data and the locator cannot grant access to unknown principals.
// Ancestors needn't be private (C:\Users is traversable) but ordinary users
// must not be able to change/delete the opened ancestor or its child entries.
func (r *Resolver) checkACL(h windows.Handle, private bool) error {
	sd, e := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if e != nil {
		return ErrUnsafeACL
	}
	owner, _, e := sd.Owner()
	if e != nil || !r.trusted(owner) || private && !owner.Equals(r.user) {
		return ErrUnsafeACL
	}
	acl, _, e := sd.DACL()
	if e != nil || acl == nil || acl.AceCount > 512 {
		return ErrUnsafeACL
	}
	var userAllow bool
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if e = windows.GetAce(acl, i, &ace); e != nil || ace == nil {
			return ErrUnsafeACL
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceSize < 20 {
			return ErrUnsafeACL
		}
		who := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !who.IsValid() {
			return ErrUnsafeACL
		}
		inheritOnly := ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0
		// A CREATOR OWNER template by itself grants no access to this
		// object. Every relevant copied child is independently verified.
		if inheritOnly && who.IsWellKnown(windows.WinCreatorOwnerSid) {
			continue
		}
		if who.Equals(r.user) && !inheritOnly {
			userAllow = true
		}
		if r.trusted(who) {
			continue
		}
		if private && ace.Mask != 0 {
			return ErrUnsafeACL
		}
		const dangerous = windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER | 0x0040 /* FILE_DELETE_CHILD */ |
			windows.FILE_WRITE_ATTRIBUTES | windows.FILE_WRITE_EA | windows.GENERIC_ALL | windows.GENERIC_WRITE
		if !inheritOnly && uint32(ace.Mask)&uint32(dangerous) != 0 {
			return ErrUnsafeACL
		}
	}
	if private && !userAllow {
		return ErrUnsafeACL
	}
	return nil
}

type dirGuard struct{ handles []windows.Handle }

func (g *dirGuard) close() {
	for i := len(g.handles) - 1; i >= 0; i-- {
		windows.CloseHandle(g.handles[i])
	}
	g.handles = nil
}
func checkedHandle(path string, directory, read bool) (windows.Handle, windows.ByHandleFileInformation, error) {
	var meta windows.ByHandleFileInformation
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	rights := uint32(windows.FILE_READ_ATTRIBUTES | windows.READ_CONTROL)
	share := uint32(windows.FILE_SHARE_READ)
	if directory {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
		share |= windows.FILE_SHARE_WRITE // pin against delete/rename, don't lock all writers to the ancestor.
	} else if read {
		rights |= windows.GENERIC_READ
	}
	h, e := windows.CreateFile(wide(path), rights, share, nil, windows.OPEN_EXISTING, flags, 0)
	if e != nil {
		return 0, meta, e
	}
	accepted := false
	defer func() {
		if !accepted {
			windows.CloseHandle(h)
		}
	}()
	e = windows.GetFileInformationByHandle(h, &meta)
	deny := uint32(windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_OFFLINE |
		windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS)
	if e != nil || meta.FileAttributes&deny != 0 || directory != (meta.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) ||
		!directory && meta.NumberOfLinks != 1 {
		return 0, meta, ErrPath
	}
	var final [1000]uint16
	n, e := windows.GetFinalPathNameByHandle(h, &final[0], uint32(len(final)), 0)
	if e != nil || n < 7 || n >= uint32(len(final)) {
		return 0, meta, ErrPath
	}
	dos := windows.UTF16ToString(final[:n])
	if !strings.HasPrefix(dos, `\\?\`) || !strings.EqualFold(strings.TrimPrefix(dos, `\\?\`), path) {
		return 0, meta, ErrPath
	}
	accepted = true
	return h, meta, nil
}
func (r *Resolver) guardDir(path string, private bool) (*dirGuard, error) {
	canonical, e := NormalizeLocalWindowsPath(path)
	if e != nil || canonical != path || localFixedNTFS(path) != nil {
		return nil, ErrPath
	}
	g := &dirGuard{}
	ready := false
	defer func() {
		if !ready {
			g.close()
		}
	}()
	parts := strings.Split(path[3:], "\\")
	current := path[:3]
	for i := 0; i <= len(parts); i++ {
		h, _, e := checkedHandle(current, true, false)
		if e != nil {
			return nil, e
		}
		g.handles = append(g.handles, h)
		// Require private custom destination. Preserve the old default's
		// privacy semantics; during reads the known LocalAppData is already
		// a Windows-account-scoped location. Locator is checked separately.
		if private {
			if e = r.checkACL(h, i == len(parts)); e != nil {
				return nil, e
			}
		}
		if i < len(parts) {
			current = filepath.Join(current, parts[i])
		}
	}
	ready = true
	return g, nil
}
func (r *Resolver) readSmall(path string, limit int64, private bool) ([]byte, error) {
	h, meta, e := checkedHandle(path, false, true)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(h), filepath.Base(path))
	if f == nil {
		windows.CloseHandle(h)
		return nil, ErrPath
	}
	defer f.Close()
	if private {
		if e = r.checkACL(h, true); e != nil {
			return nil, e
		}
	}
	size := uint64(meta.FileSizeHigh)<<32 | uint64(meta.FileSizeLow)
	if size > uint64(limit) {
		return nil, ErrChanged
	}
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || uint64(len(b)) != size {
		return nil, ErrChanged
	}
	return b, nil
}

func dpapi(b []byte, sealing bool, limit int, extra []byte) ([]byte, error) {
	if len(b) == 0 || len(b) > limit {
		return nil, ErrIdentity
	}
	input := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var optional windows.DataBlob
	var entropy *windows.DataBlob
	if len(extra) > 0 {
		optional = windows.DataBlob{Size: uint32(len(extra)), Data: &extra[0]}
		entropy = &optional
	}
	var out windows.DataBlob
	var e error
	if sealing {
		e = windows.CryptProtectData(&input, nil, entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		e = windows.CryptUnprotectData(&input, nil, entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if e != nil || out.Data == nil {
		return nil, ErrIdentity
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	buf := unsafe.Slice(out.Data, out.Size)
	defer clear(buf)
	if len(buf) == 0 || len(buf) > limit {
		return nil, ErrIdentity
	}
	return bytes.Clone(buf), nil
}

var locatorEntropy = []byte("ClipBridge/current-user/data-location/1")

func (r *Resolver) readLocator() ([]byte, bool, error) {
	b, e := r.readSmall(filepath.Join(r.stable, LocatorName), maxLocatorSealed, true)
	if isMissing(e) {
		return nil, false, nil
	}
	if e != nil {
		return nil, true, ErrLocator
	}
	return b, true, nil
}
func (r *Resolver) keepRoot(p Placement) (*dirGuard, error) {
	if p.IsDefault {
		return r.guardDir(r.stable, false)
	}
	target, e := r.customPath(p.DataRoot)
	if e != nil || target != p.DataRoot {
		return nil, ErrPath
	}
	return r.guardDir(target, true)
}

func (r *Resolver) identityAt(root string, private bool) error {
	enc, e := r.readSmall(filepath.Join(root, IdentityName), 1<<20, private)
	if e != nil {
		return fmt.Errorf("%w: %w", ErrIdentity, e)
	}
	defer clear(enc)
	b, e := dpapi(enc, false, 1<<20, nil) // preserve the old app's original DPAPI format.
	if e != nil {
		return ErrIdentity
	}
	defer clear(b)
	var identity struct{ Cert, Secret, Token []byte }
	if json.Unmarshal(b, &identity) != nil || len(identity.Token) != 32 {
		return ErrIdentity
	}
	defer clear(identity.Secret)
	defer clear(identity.Token)
	key, e := x509.ParseECPrivateKey(identity.Secret)
	if e != nil {
		return ErrIdentity
	}
	cert, e := x509.ParseCertificate(identity.Cert)
	if e != nil {
		return ErrIdentity
	}
	pk, ok := cert.PublicKey.(*ecdsa.PublicKey)
	if !ok || !key.PublicKey.Equal(pk) || time.Now().After(cert.NotAfter) {
		return ErrIdentity
	}
	return nil
}
func (r *Resolver) hasKnownData(root string) bool {
	for _, file := range dataFiles {
		if file.name == IdentityName {
			continue
		}
		if _, e := os.Lstat(filepath.Join(root, file.name)); !isMissing(e) {
			return true
		}
	}
	for _, name := range []string{StableUpdateFloor, StableMuteRecovery, StableLegacyOutputRecovery, LocatorName} {
		if _, e := os.Lstat(filepath.Join(root, name)); !isMissing(e) {
			return true
		}
	}
	return false
}

// Resolve only reads. An invalid custom selection never silently falls
// back or tells a loader to create a new pairing. A legacy reader ignores
// this feature and sees the same old default root as before.
func (r *Resolver) Resolve(reader ReaderVersion) (Placement, error) {
	if r == nil {
		return Placement{}, ErrStable
	}
	if reader != LegacyDefaultReader && reader != LocatorV1Reader {
		return Placement{}, ErrLocator
	}
	base, e := r.guardDir(r.stable, false)
	if isMissing(e) {
		p, e2 := selectPlacement(r.stable, reader, false, nil)
		if e2 == nil {
			p.FirstRun = true
		}
		return p, e2
	}
	if e != nil {
		return Placement{}, ErrStable
	}
	defer base.close()
	var present bool
	var plain []byte
	if reader == LocatorV1Reader {
		cipher, found, e := r.readLocator()
		if e != nil {
			return Placement{}, e
		}
		present = found
		if found {
			plain, e = dpapi(cipher, false, maxLocatorSealed, locatorEntropy)
			if e != nil || len(plain) > maxLocatorPlain {
				return Placement{}, ErrLocator
			}
			defer clear(plain)
		}
	}
	p, e := selectPlacement(r.stable, reader, present, plain)
	if e != nil {
		return Placement{}, e
	}
	if !p.IsDefault {
		current, e := r.keepRoot(p)
		if e != nil {
			return Placement{}, fmt.Errorf("%w: %w", ErrLocator, e)
		}
		defer current.close()
	}
	if e = r.identityAt(p.DataRoot, !p.IsDefault); e != nil {
		if p.IsDefault && !present && isMissing(e) && !r.hasKnownData(p.DataRoot) {
			p.FirstRun = true
			return p, nil
		}
		return Placement{}, e
	}
	return p, nil
}

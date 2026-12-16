package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"

	"clipbridge.local/dataroot"
	"golang.org/x/sys/windows"
)

// This root is shared with pre-1.8.2 builds and the private update helper.
// Never derive it from the selected profile, executable, working directory,
// arguments, or an environment override.
func windowsStableDataRoot() (stableDataRoot, error) {
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return stableDataRoot{}, err
	}
	return stableDataRoot{dir: filepath.Join(local, "ClipBridge")}, nil
}

// openWindowsAppData runs before settings/clipboard/network initialization
// and only while holding both the legacy session and the new per-user locks.
func openWindowsAppData() (appDataPaths, *identity, func(), error) {
	s, e := windowsStableDataRoot()
	if e != nil {
		return appDataPaths{}, nil, nil, e
	}
	r, e := dataroot.CurrentUserResolver()
	if e != nil {
		return appDataPaths{}, nil, nil, e
	}
	p, e := r.Resolve(dataroot.LocatorV1Reader)
	if e != nil {
		return appDataPaths{}, nil, nil, e
	}
	paths, e := applyPlacement(s, p)
	if e != nil {
		return appDataPaths{}, nil, nil, e
	}
	if p.FirstRun {
		// FirstRun is exclusive to an untouched default. Keep its already
		// existing parent pinned and never replace any existing root/object.
		parent, e := guardUpdateDirectory(filepath.Dir(s.dir))
		if e != nil {
			return appDataPaths{}, nil, nil, e
		}
		defer parent.close()
		if e = os.Mkdir(s.dir, 0700); e != nil && !errors.Is(e, os.ErrExist) {
			return appDataPaths{}, nil, nil, e
		}
	}
	stable, e := guardUpdateDirectory(s.dir)
	if e != nil {
		return appDataPaths{}, nil, nil, e
	}
	var profile *updateDirGuard
	cleanup := func() {
		if profile != nil {
			profile.close()
		}
		stable.close()
	}
	ok := false
	defer func() {
		if !ok {
			cleanup()
		}
	}()
	if !p.IsDefault {
		profile, e = guardUpdateDirectory(paths.profileDir)
		if e != nil {
			return appDataPaths{}, nil, nil, e
		}
	}
	// Pin root components before loading, then verify the locator, selection,
	// identity and default-initialization decision are still the same.
	confirmed, e := r.Resolve(dataroot.LocatorV1Reader)
	if e != nil {
		return appDataPaths{}, nil, nil, e
	}
	if confirmed != p {
		return appDataPaths{}, nil, nil, dataroot.ErrChanged
	}
	var id *identity
	if p.FirstRun {
		entries, auditErr := os.ReadDir(s.dir)
		if auditErr != nil || len(entries) != 0 {
			return appDataPaths{}, nil, nil, dataroot.ErrIdentity
		}
		id, e = freshDefaultIdentity(paths.identityPath())
	} else {
		id, e = loadExistingIdentity(paths.identityPath())
	}
	if e != nil || id == nil {
		return appDataPaths{}, nil, nil, dataroot.ErrIdentity
	}
	ok = true
	return paths, id, cleanup, nil
}

// New versions serialize the same Windows user's profile across logon
// sessions. Pre-selector versions still only know the legacy Local lock;
// explicitly selecting a folder does not copy or write that older data.
func acquireWindowsProfileLock() (windows.Handle, error) {
	u, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil || u.User.Sid == nil {
		return 0, dataroot.ErrStable
	}
	d := sha256.Sum256([]byte(u.User.Sid.String()))
	name := `Global\ClipBridge.WindowsProfile.v1.` + hex.EncodeToString(d[:16])
	h, e := windows.CreateMutex(nil, false, wide(name))
	if e != nil || h == 0 {
		if h != 0 {
			windows.CloseHandle(h)
		}
		if errors.Is(e, windows.ERROR_ALREADY_EXISTS) {
			return 0, dataroot.ErrBusy
		}
		return 0, dataroot.ErrStable
	}
	return h, nil
}

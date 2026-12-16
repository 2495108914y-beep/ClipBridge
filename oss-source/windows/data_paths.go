package main

import (
	"path/filepath"
	"strings"

	"clipbridge.local/dataroot"
)

// Stable state protects the current Windows user/system, rather than a
// selected Clipboard profile. It must never be redirected by a profile picker.
type stableDataRoot struct{ dir string }

func (s stableDataRoot) updateFloorPath() string {
	return filepath.Join(s.dir, dataroot.StableUpdateFloor)
}
func (s stableDataRoot) muteJournalPath() string {
	return filepath.Join(s.dir, dataroot.StableMuteRecovery)
}
func (s stableDataRoot) legacyOutputPath() string {
	return filepath.Join(s.dir, dataroot.StableLegacyOutputRecovery)
}

type appDataPaths struct {
	stable     stableDataRoot
	profileDir string
}

func (p appDataPaths) identityPath() string {
	return filepath.Join(p.profileDir, dataroot.IdentityName)
}
func (p appDataPaths) settingsPath() string { return filepath.Join(p.profileDir, "settings.json") }
func (p appDataPaths) relayConfigPath() string {
	return filepath.Join(p.profileDir, "relay-config.bin")
}

func applyPlacement(stable stableDataRoot, p dataroot.Placement) (appDataPaths, error) {
	if !filepath.IsAbs(stable.dir) || !filepath.IsAbs(p.DataRoot) ||
		!strings.EqualFold(stable.dir, p.StableRoot) || filepath.Clean(p.DataRoot) != p.DataRoot ||
		p.IsDefault != strings.EqualFold(stable.dir, p.DataRoot) || p.FirstRun && !p.IsDefault {
		return appDataPaths{}, dataroot.ErrLocator
	}
	return appDataPaths{stable: stable, profileDir: p.DataRoot}, nil
}

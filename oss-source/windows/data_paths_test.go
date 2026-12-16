package main

import (
	"path/filepath"
	"testing"

	"clipbridge.local/dataroot"
)

func TestAppPathContractsKeepLegacyNamesAndProfileIsolated(t *testing.T) {
	base := t.TempDir()
	stable := stableDataRoot{dir: filepath.Join(base, "LocalAppData", "ClipBridge")}
	defaultPaths := appDataPaths{stable: stable, profileDir: stable.dir}
	selected := defaultPaths
	selected.profileDir = filepath.Join(base, "selected")
	for _, x := range []struct {
		filename string
		shared   bool
		path     func(p appDataPaths) string
	}{
		{"identity.bin", false, appDataPaths.identityPath},
		{"settings.json", false, appDataPaths.settingsPath},
		{"relay-config.bin", false, appDataPaths.relayConfigPath},
		{"update-floor.bin", true, func(p appDataPaths) string { return p.stable.updateFloorPath() }},
		{"temporary-output-mute.bin", true, func(p appDataPaths) string { return p.stable.muteJournalPath() }},
		{"virtual-output.bin", true, func(p appDataPaths) string { return p.stable.legacyOutputPath() }},
	} {
		if got, want := x.path(defaultPaths), filepath.Join(stable.dir, x.filename); got != want {
			t.Errorf("default %s: %s (%s wanted)", x.filename, got, want)
		}
		root := selected.profileDir
		if x.shared {
			root = stable.dir
		}
		if got, want := x.path(selected), filepath.Join(root, x.filename); got != want {
			t.Errorf("selected %s: %s (%s wanted)", x.filename, got, want)
		}
	}
}

func TestApplyPlacementDisallowsCustomFirstRunAndForgedStableRoot(t *testing.T) {
	base := t.TempDir()
	s := stableDataRoot{dir: filepath.Join(base, "stable")}
	p := filepath.Join(base, "existing")
	for _, tc := range []struct {
		label string
		v     dataroot.Placement
		good  bool
	}{
		{"fresh default", dataroot.Placement{StableRoot: s.dir, DataRoot: s.dir, IsDefault: true, FirstRun: true}, true},
		{"existing default", dataroot.Placement{StableRoot: s.dir, DataRoot: s.dir, IsDefault: true}, true},
		{"existing custom", dataroot.Placement{StableRoot: s.dir, DataRoot: p}, true},
		{"custom cannot initialize", dataroot.Placement{StableRoot: s.dir, DataRoot: p, FirstRun: true}, false},
		{"default cannot target elsewhere", dataroot.Placement{StableRoot: s.dir, DataRoot: p, IsDefault: true}, false},
		{"fixed location cannot be replaced", dataroot.Placement{StableRoot: p, DataRoot: p, IsDefault: true}, false},
		{"relative directory rejected", dataroot.Placement{StableRoot: s.dir, DataRoot: "relative"}, false},
	} {
		paths, e := applyPlacement(s, tc.v)
		if (e == nil) != tc.good {
			t.Fatalf("%s: %v", tc.label, e)
		}
		if tc.good && (paths.stable != s || paths.profileDir != tc.v.DataRoot) {
			t.Fatalf("%s: unexpected placement %#v", tc.label, paths)
		}
	}
}

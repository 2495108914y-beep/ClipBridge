package main

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

type fakeMute struct {
	state, defaultDevice                        bool
	changed                                     muteChange
	calls                                       []bool
	readErr, errorDuringSet, errorDuringRestore error
	onSet                                       func(bool)
}

func (e *fakeMute) muted() (bool, error) { return e.state, e.readErr }
func (e *fakeMute) setMuted(on bool) error {
	e.calls = append(e.calls, on)
	if e.onSet != nil {
		e.onSet(on)
	}
	if on {
		e.state = true
		return e.errorDuringSet
	}
	if e.errorDuringRestore != nil {
		return e.errorDuringRestore
	}
	e.state = false
	return nil
}
func (e *fakeMute) changes() muteChange { return e.changed }
func (e *fakeMute) sameDefault() bool   { return e.defaultDevice }

type fakeMuteStore struct {
	saved             bool
	saveErr, clearErr error
	onSave            func()
}

func (s *fakeMuteStore) save() error {
	if s.saveErr != nil {
		return s.saveErr
	}
	s.saved = true
	if s.onSave != nil {
		s.onSave()
	}
	return nil
}
func (s *fakeMuteStore) clear() error {
	if s.clearErr != nil {
		return s.clearErr
	}
	s.saved = false
	return nil
}
func makeMuteGuard() (*muteGuard, *fakeMute, *fakeMuteStore, *[]string) {
	ep := &fakeMute{defaultDevice: true}
	store := &fakeMuteStore{}
	var notes []string
	return &muteGuard{ep: ep, store: store, report: func(s string) { notes = append(notes, s) }}, ep, store, &notes
}

var muteFixtureTime = time.Unix(1, 1)

func TestAutoMuteRequiresPhonePlaybackAndActualSignal(t *testing.T) {
	t0 := muteFixtureTime
	g, ep, store, notes := makeMuteGuard()
	g.tick(t0, t0, false)         // Legacy phone did not acknowledge playback.
	g.tick(t0, time.Time{}, true) // Silence/heartbeat is not usable playback.
	g.tick(t0, t0.Add(-time.Second), true)
	if len(ep.calls) != 0 || store.saved {
		t.Fatalf("unexpected mute or journal: %v %v", ep.calls, store.saved)
	}
	ep.onSet = func(on bool) {
		if on && !store.saved {
			t.Fatal("mute preceded crash-safe record")
		}
	}
	g.tick(t0, t0, true)
	if !reflect.DeepEqual(ep.calls, []bool{true}) || !ep.state || !store.saved {
		t.Fatalf("lease not acquired: %v", ep.calls)
	}
	// A short packet flushed by the driver once before mute takes effect is insufficient.
	g.tick(t0.Add(100*time.Millisecond), t0.Add(20*time.Millisecond), true)
	if len(*notes) != 0 {
		t.Fatal(*notes)
	}
	g.tick(t0.Add(200*time.Millisecond), t0.Add(190*time.Millisecond), true)
	if !reflect.DeepEqual(*notes, []string{"local_muted"}) {
		t.Fatal(*notes)
	}
	g.end("local_restored")
	if !reflect.DeepEqual(ep.calls, []bool{true, false}) || ep.state || store.saved {
		t.Fatal(ep, store)
	}
	g.tick(t0.Add(time.Second), t0.Add(time.Second), true) // Never re-arm.
	if len(ep.calls) != 2 {
		t.Fatal(ep.calls)
	}
}
func TestAutoMuteRollbackSilentEndpoint(t *testing.T) {
	t0 := muteFixtureTime
	g, ep, store, notes := makeMuteGuard()
	g.tick(t0, t0, true)
	g.tick(t0.Add(muteTrial), t0.Add(10*time.Millisecond), true)
	if !reflect.DeepEqual(ep.calls, []bool{true, false}) || ep.state || store.saved || !reflect.DeepEqual(*notes, []string{"local_fallback"}) {
		t.Fatal(ep, store, *notes)
	}
}
func TestAutoMuteRollbackIfSoundDisappearsAfterTrial(t *testing.T) {
	t0 := muteFixtureTime
	g, ep, store, notes := makeMuteGuard()
	g.tick(t0, t0, true)
	l := t0.Add(200 * time.Millisecond)
	g.tick(l, l, true)
	g.tick(l.Add(muteSignalLoss), l, true)
	if ep.state || store.saved || !reflect.DeepEqual(*notes, []string{"local_muted", "local_fallback"}) {
		t.Fatal(ep, store, *notes)
	}
}
func TestAutoMuteManualMuteAndVolumeOverride(t *testing.T) {
	t0 := muteFixtureTime
	g, ep, store, notes := makeMuteGuard()
	ep.state = true // Already muted by the user. Don't ever unmute it.
	g.tick(t0, t0, true)
	g.end("local_restored")
	if len(ep.calls) != 0 || !ep.state || store.saved || !reflect.DeepEqual(*notes, []string{"local_already_muted"}) {
		t.Fatal(ep, store, *notes)
	}
	g, ep, store, notes = makeMuteGuard()
	g.tick(t0, t0, true)
	ep.changed = muteChangedExternally // User unmuted and then explicitly remuted.
	g.tick(t0.Add(time.Millisecond), t0, true)
	if !reflect.DeepEqual(ep.calls, []bool{true}) || !ep.state || store.saved || !reflect.DeepEqual(*notes, []string{"local_override"}) {
		t.Fatal(ep, store, *notes)
	}
	g, ep, store, notes = makeMuteGuard()
	g.tick(t0, t0, true)
	ep.changed = volumeChangedExternally
	g.tick(t0.Add(time.Millisecond), t0, true)
	if !reflect.DeepEqual(ep.calls, []bool{true, false}) || ep.state || store.saved || !reflect.DeepEqual(*notes, []string{"local_override"}) {
		t.Fatal(ep, store, *notes)
	}
}
func TestAutoMuteDefaultChangeAndPostJournalCancellation(t *testing.T) {
	t0 := muteFixtureTime
	g, ep, store, notes := makeMuteGuard()
	g.tick(t0, t0, true)
	ep.defaultDevice = false // Backend remains bound to the original device.
	g.tick(t0.Add(mutePoll), t0, true)
	if ep.state || store.saved || !reflect.DeepEqual(*notes, []string{"local_override"}) {
		t.Fatal(ep, store, *notes)
	}
	g, ep, store, _ = makeMuteGuard()
	allowed := true
	g.allowed = func() bool { return allowed }
	store.onSave = func() { allowed = false }
	g.tick(t0, t0, true)
	if len(ep.calls) != 0 || ep.state || store.saved {
		t.Fatal(ep, store)
	}
}
func TestAutoMuteStorageAndRestoreErrors(t *testing.T) {
	t0 := muteFixtureTime
	g, ep, store, notes := makeMuteGuard()
	store.saveErr = errors.New("disk full")
	g.tick(t0, t0, true)
	if len(ep.calls) != 0 || ep.state || store.saved || !reflect.DeepEqual(*notes, []string{"local_unavailable"}) {
		t.Fatal(ep, store, *notes)
	}
	g, ep, store, notes = makeMuteGuard()
	ep.errorDuringSet = errors.New("COM says error after changing mixer")
	g.tick(t0, t0, true)
	if !reflect.DeepEqual(ep.calls, []bool{true, false}) || ep.state || store.saved || !reflect.DeepEqual(*notes, []string{"local_fallback"}) {
		t.Fatal(ep, store, *notes)
	}
	g, ep, store, notes = makeMuteGuard()
	g.tick(t0, t0, true)
	ep.errorDuringRestore = errors.New("device unplugged")
	g.end("local_restored")
	if !ep.state || !store.saved || !reflect.DeepEqual(*notes, []string{"local_restore_error"}) {
		t.Fatal(ep, store, *notes)
	}
}

package main

import "time"

const (
	muteSettle     = 180 * time.Millisecond
	muteTrial      = 650 * time.Millisecond
	muteSignalLoss = 1200 * time.Millisecond
	mutePoll       = 250 * time.Millisecond
	muteFresh      = 150 * time.Millisecond
)

type muteChange uint8

const (
	muteChangedExternally muteChange = 1 << iota
	volumeChangedExternally
)

type muteBackend interface {
	muted() (bool, error)
	setMuted(bool) error
	changes() muteChange
	sameDefault() bool
}
type muteStore interface {
	save() error
	clear() error
}

// muteGuard runs on the capture thread. It never changes output devices or
// volume levels and makes at most one auto-mute attempt per authorization.
type muteGuard struct {
	ep                          muteBackend
	store                       muteStore
	report                      func(string)
	allowed                     func() bool
	clock                       func() time.Time
	leased, confirmed, finished bool
	applied, nextPoll           time.Time
}

func (g *muteGuard) status(s string) {
	if g.report != nil {
		g.report(s)
	}
}
func (g *muteGuard) tick(now, lastSignal time.Time, phoneReady bool) {
	if g.finished || (g.allowed != nil && !g.allowed()) {
		return
	}
	if !g.leased {
		if !phoneReady || lastSignal.IsZero() || now.Sub(lastSignal) > muteFresh {
			return
		}
		g.start(now)
		return
	}
	change := g.ep.changes()
	if change != 0 {
		g.end("local_override")
		return
	}
	if !now.Before(g.nextPoll) {
		g.nextPoll = now.Add(mutePoll)
		if !g.ep.sameDefault() {
			g.end("local_override")
			return
		}
		current, e := g.ep.muted()
		if e != nil {
			g.end("local_fallback")
			return
		}
		if !current {
			g.end("local_override")
			return
		}
	}
	if !g.confirmed {
		if !lastSignal.Before(g.applied.Add(muteSettle)) {
			g.confirmed = true
			g.status("local_muted")
		} else if now.Sub(g.applied) >= muteTrial {
			g.end("local_fallback")
		}
		return
	}
	if now.Sub(lastSignal) >= muteSignalLoss {
		g.end("local_fallback")
	}
}
func (g *muteGuard) start(now time.Time) {
	current, e := g.ep.muted()
	if e != nil || !g.ep.sameDefault() {
		g.finished = true
		g.status("local_unavailable")
		return
	}
	if current {
		g.finished = true
		g.status("local_already_muted")
		return
	}
	if g.ep.changes() != 0 {
		// Existing mute/volume control is the user's. Never acquire ownership.
		g.finished = true
		g.status("local_override")
		return
	}
	if e = g.store.save(); e != nil {
		g.finished = true
		g.status("local_unavailable")
		return
	}
	// System calls/hardware events can occur during disk I/O. Recheck before
	// we actually mutate. Only then does the persisted marker own the mute.
	current, e = g.ep.muted()
	if e != nil || current || g.ep.changes() != 0 || !g.ep.sameDefault() || (g.allowed != nil && !g.allowed()) {
		g.finished = true
		if e = g.store.clear(); e != nil {
			g.status("local_restore_error")
		} else {
			g.status("local_override")
		}
		return
	}
	// SetMute may fail after changing the device. Armed journal + lease let
	// the ordinary compare-then-restore path handle both outcomes safely.
	g.leased = true
	if e = g.ep.setMuted(true); e != nil {
		g.end("local_fallback")
		return
	}
	g.applied = now
	if g.clock != nil {
		g.applied = g.clock()
	}
	g.nextPoll = g.applied.Add(mutePoll)
}
func (g *muteGuard) end(status string) {
	g.finished = true
	if !g.leased {
		return
	}
	g.leased = false
	// A foreign mute-state change revoked our ownership. If the user moved
	// the volume slider alone, release only our mute bit, not their new level.
	if g.ep.changes()&muteChangedExternally == 0 {
		current, e := g.ep.muted()
		if e != nil {
			g.status("local_restore_error")
			return
		}
		if current && g.ep.changes()&muteChangedExternally == 0 {
			if e = g.ep.setMuted(false); e != nil {
				g.status("local_restore_error")
				return
			}
			if still, e := g.ep.muted(); e != nil || still {
				g.status("local_restore_error")
				return
			}
		}
	}
	if e := g.store.clear(); e != nil {
		g.status("local_restore_error")
		return
	}
	g.status(status)
}

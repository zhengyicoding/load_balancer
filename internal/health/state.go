package health

import (
	"time"

	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// Thresholds from SPEC.md §4.3.
const (
	downAfter     = 2               // consecutive failed probes: UP/SUSPECT → DOWN
	upAfter       = 3               // consecutive good probes: DOWN → … → UP
	passiveN      = 3               // passive failures …
	passiveWindow = 5 * time.Second // … within this span (inclusive) → DOWN
)

// Event is something that happened to one backend.
type Event uint8

// The events that drive the state machine.
const (
	ProbeOK     Event = iota // active /healthz probe returned 2xx
	ProbeFail                // active probe failed: error, timeout or non-2xx
	PassiveFail              // a proxied request failed: dial/connection error or 502/503/504
)

func (e Event) String() string {
	switch e {
	case ProbeOK:
		return "ProbeOK"
	case ProbeFail:
		return "ProbeFail"
	case PassiveFail:
		return "PassiveFail"
	}
	return "Unknown"
}

// Tracker is one backend's state plus the counters that decide its next
// transition. It is a plain value: Step returns a new one.
type Tracker struct {
	State pool.State
	// Admitted: the backend has been UP since this tracker was created, i.e.
	// since the backend was added or re-addressed (M8.5). Only admitted
	// backends may be used in panic mode. Step sets it on reaching UP and
	// never clears it; a new address gets a new tracker.
	Admitted bool

	fails int // consecutive failed probes while UP or SUSPECT
	oks   int // consecutive good probes while RECOVERING

	// The last passiveN passive-failure times, as a ring. head is the next slot
	// to write; once n == passiveN, passive[head] is the oldest entry.
	passive [passiveN]time.Time
	head    int
	n       int
}

// NewTracker returns a tracker in state s with clear counters. Static backends
// start UP; backends added by discovery start RECOVERING and need upAfter good
// probes before they are routable.
// A static backend (UP) starts admitted.
func NewTracker(s pool.State) Tracker { return Tracker{State: s, Admitted: s == pool.Up} }

// Step applies ev, which happened at now, to t and returns the result. It is a
// pure function: no I/O and no clock reads.
//
//	state       ProbeOK                 ProbeFail                   PassiveFail
//	UP          UP                      SUSPECT (fails=1)           3 in 5 s ? DOWN : SUSPECT
//	SUSPECT     UP (fails=0)            fails+1 ≥ 2 ? DOWN : SUSPECT 3 in 5 s ? DOWN : SUSPECT
//	DOWN        RECOVERING (oks=1)      DOWN                        ignored
//	RECOVERING  oks+1 ≥ 3 ? UP : RECOV. DOWN                        ignored
//
// Passive failures are ignored in DOWN and RECOVERING: neither state receives
// traffic, so such an event can only come from a request dispatched before
// the backend went DOWN, which may finish up to response_header_timeout later.
// The passive window survives SUSPECT → UP, so three passive failures within
// 5 s mark a backend DOWN even with good probes in between. Entering DOWN
// clears every counter.
func Step(t Tracker, ev Event, now time.Time) Tracker {
	switch ev {
	case ProbeOK:
		switch t.State {
		case pool.Up, pool.Suspect:
			t.State, t.fails = pool.Up, 0
		case pool.Down:
			t.State, t.oks = pool.Recovering, 1
		case pool.Recovering:
			t.oks++
			if t.oks >= upAfter {
				t.State, t.oks, t.fails = pool.Up, 0, 0
			}
		}
	case ProbeFail:
		switch t.State {
		case pool.Up, pool.Suspect:
			t.fails++
			if t.fails >= downAfter {
				return down(t)
			}
			t.State = pool.Suspect
		case pool.Recovering:
			return down(t)
		}
	case PassiveFail:
		switch t.State {
		case pool.Up, pool.Suspect:
			t.passive[t.head] = now
			t.head = (t.head + 1) % passiveN
			if t.n < passiveN {
				t.n++
			}
			if t.n == passiveN && now.Sub(t.passive[t.head]) <= passiveWindow {
				return down(t)
			}
			t.State = pool.Suspect
		}
	}
	if t.State == pool.Up {
		t.Admitted = true
	}
	return t
}

// down clears every counter; admission is kept.
func down(t Tracker) Tracker { return Tracker{State: pool.Down, Admitted: t.Admitted} }

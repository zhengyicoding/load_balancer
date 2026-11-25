package health

import (
	"fmt"
	"testing"
	"time"

	"github.com/zhengyicoding/load_balancer/internal/pool"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// steps applies events to a fresh tracker in state s, one second apart
// starting at t0, so the passive window never closes by accident.
func steps(s pool.State, evs ...Event) Tracker {
	t := NewTracker(s)
	for i, ev := range evs {
		t = Step(t, ev, t0.Add(time.Duration(i)*time.Second))
	}
	return t
}

// start states: every state, plus each counter value that changes the outcome.
var starts = []struct {
	name  string
	state pool.State
	t     func() Tracker
}{
	{"UP", pool.Up, func() Tracker { return NewTracker(pool.Up) }},
	{"UP passive=2", pool.Up, func() Tracker { return steps(pool.Up, PassiveFail, PassiveFail, ProbeOK) }},
	{"SUSPECT fails=0 (via passive)", pool.Suspect, func() Tracker { return steps(pool.Up, PassiveFail) }},
	{"SUSPECT fails=1", pool.Suspect, func() Tracker { return steps(pool.Up, ProbeFail) }},
	{"SUSPECT passive=2", pool.Suspect, func() Tracker { return steps(pool.Up, PassiveFail, PassiveFail) }},
	{"DOWN", pool.Down, func() Tracker { return NewTracker(pool.Down) }},
	{"RECOVERING oks=0 (discovered)", pool.Recovering, func() Tracker { return NewTracker(pool.Recovering) }},
	{"RECOVERING oks=1", pool.Recovering, func() Tracker { return steps(pool.Down, ProbeOK) }},
	{"RECOVERING oks=2", pool.Recovering, func() Tracker { return steps(pool.Down, ProbeOK, ProbeOK) }},
}

type want struct {
	state      pool.State
	fails, oks int
}

func TestStepTransitionTable(t *testing.T) {
	events := []Event{ProbeOK, ProbeFail, PassiveFail}
	// Expected result for start × event.
	table := map[string][3]want{
		//                                 ProbeOK                 ProbeFail             PassiveFail
		"UP":                            {{pool.Up, 0, 0}, {pool.Suspect, 1, 0}, {pool.Suspect, 0, 0}},
		"UP passive=2":                  {{pool.Up, 0, 0}, {pool.Suspect, 1, 0}, {pool.Down, 0, 0}},
		"SUSPECT fails=0 (via passive)": {{pool.Up, 0, 0}, {pool.Suspect, 1, 0}, {pool.Suspect, 0, 0}},
		"SUSPECT fails=1":               {{pool.Up, 0, 0}, {pool.Down, 0, 0}, {pool.Suspect, 1, 0}},
		"SUSPECT passive=2":             {{pool.Up, 0, 0}, {pool.Suspect, 1, 0}, {pool.Down, 0, 0}},
		"DOWN":                          {{pool.Recovering, 0, 1}, {pool.Down, 0, 0}, {pool.Down, 0, 0}},
		"RECOVERING oks=0 (discovered)": {{pool.Recovering, 0, 1}, {pool.Down, 0, 0}, {pool.Recovering, 0, 0}},
		"RECOVERING oks=1":              {{pool.Recovering, 0, 2}, {pool.Down, 0, 0}, {pool.Recovering, 0, 1}},
		"RECOVERING oks=2":              {{pool.Up, 0, 0}, {pool.Down, 0, 0}, {pool.Recovering, 0, 2}},
	}

	covered := map[[2]int]bool{}
	for _, s := range starts {
		row, ok := table[s.name]
		if !ok {
			t.Fatalf("no table row for start %q", s.name)
		}
		for i, ev := range events {
			t.Run(fmt.Sprintf("%s/%s", s.name, ev), func(t *testing.T) {
				start := s.t()
				if start.State != s.state {
					t.Fatalf("start tracker is %s, want %s", start.State, s.state)
				}
				// Start trackers are built at t0..t0+2s, so t0+3s keeps any
				// recorded passive failures inside the 5 s window.
				got := Step(start, ev, t0.Add(3*time.Second))
				w := row[i]
				if got.State != w.state || got.fails != w.fails || got.oks != w.oks {
					t.Errorf("got %s fails=%d oks=%d, want %s fails=%d oks=%d",
						got.State, got.fails, got.oks, w.state, w.fails, w.oks)
				}
				if got.State == pool.Down && (got.n != 0 || got.fails != 0 || got.oks != 0) {
					t.Errorf("entering DOWN left counters set: %+v", got)
				}
			})
			covered[[2]int{int(s.state), int(ev)}] = true
		}
	}
	// Every (state, event) pair must be exercised.
	for _, st := range []pool.State{pool.Up, pool.Suspect, pool.Down, pool.Recovering} {
		for _, ev := range events {
			if !covered[[2]int{int(st), int(ev)}] {
				t.Errorf("pair (%s, %s) not covered", st, ev)
			}
		}
	}
}

func TestStepPassiveWindow(t *testing.T) {
	ms := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Millisecond) }
	tests := []struct {
		name  string
		times []time.Time
		want  pool.State
	}{
		{"one", []time.Time{ms(0)}, pool.Suspect},
		{"two", []time.Time{ms(0), ms(100)}, pool.Suspect},
		{"three within 4.9s", []time.Time{ms(0), ms(2000), ms(4900)}, pool.Down},
		{"three at exactly 5.0s", []time.Time{ms(0), ms(2000), ms(5000)}, pool.Down},
		{"three spanning 5.1s", []time.Time{ms(0), ms(2000), ms(5100)}, pool.Suspect},
		{"three in a burst", []time.Time{ms(0), ms(1), ms(2)}, pool.Down},
		{"sliding: first three span 5.1s, last three 4.0s", []time.Time{ms(0), ms(1100), ms(5100), ms(5100)}, pool.Down},
		{"sliding: never three within 5s", []time.Time{ms(0), ms(3000), ms(6000), ms(9000), ms(12000)}, pool.Suspect},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := NewTracker(pool.Up)
			for _, at := range tt.times {
				tr = Step(tr, PassiveFail, at)
			}
			if tr.State != tt.want {
				t.Errorf("state = %s, want %s", tr.State, tt.want)
			}
		})
	}
}

func TestStepSequences(t *testing.T) {
	s := func(n float64) time.Time { return t0.Add(time.Duration(n * float64(time.Second))) }
	type step struct {
		ev   Event
		at   time.Time
		want pool.State
	}
	tests := []struct {
		name  string
		start pool.State
		steps []step
	}{
		{"passive window survives SUSPECT → UP", pool.Up, []step{
			{PassiveFail, s(0), pool.Suspect},
			{ProbeOK, s(0.5), pool.Up},
			{PassiveFail, s(1), pool.Suspect},
			{ProbeOK, s(1.5), pool.Up},
			{PassiveFail, s(2), pool.Down},
		}},
		{"probe success resets the consecutive-failure count", pool.Up, []step{
			{ProbeFail, s(0), pool.Suspect},
			{ProbeOK, s(0.5), pool.Up},
			{ProbeFail, s(1), pool.Suspect},
			{ProbeFail, s(1.5), pool.Down},
		}},
		{"passive then probe failures: two probe failures still needed", pool.Up, []step{
			{PassiveFail, s(0), pool.Suspect},
			{ProbeFail, s(0.5), pool.Suspect},
			{ProbeFail, s(1), pool.Down},
		}},
		{"full cycle", pool.Up, []step{
			{ProbeFail, s(0), pool.Suspect},
			{ProbeFail, s(0.5), pool.Down},
			{ProbeOK, s(1), pool.Recovering},
			{ProbeOK, s(1.5), pool.Recovering},
			{ProbeOK, s(2), pool.Up},
		}},
		{"recovery must be consecutive", pool.Down, []step{
			{ProbeOK, s(0), pool.Recovering},
			{ProbeOK, s(0.5), pool.Recovering},
			{ProbeFail, s(1), pool.Down},
			{ProbeOK, s(1.5), pool.Recovering},
			{ProbeOK, s(2), pool.Recovering},
			{ProbeOK, s(2.5), pool.Up},
		}},
		{"stale passive does not bounce RECOVERING", pool.Down, []step{
			{ProbeOK, s(0), pool.Recovering},
			{PassiveFail, s(0.1), pool.Recovering},
			{PassiveFail, s(0.2), pool.Recovering},
			{PassiveFail, s(0.3), pool.Recovering},
			{ProbeOK, s(0.5), pool.Recovering},
			{ProbeOK, s(1), pool.Up},
		}},
		{"DOWN clears the passive window", pool.Up, []step{
			{PassiveFail, s(0), pool.Suspect},
			{PassiveFail, s(0.1), pool.Suspect},
			{PassiveFail, s(0.2), pool.Down},
			{ProbeOK, s(0.5), pool.Recovering},
			{ProbeOK, s(1), pool.Recovering},
			{ProbeOK, s(1.5), pool.Up},
			{PassiveFail, s(1.6), pool.Suspect}, // one fresh failure, not three
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tr := NewTracker(tt.start)
			for i, st := range tt.steps {
				tr = Step(tr, st.ev, st.at)
				if tr.State != st.want {
					t.Fatalf("step %d (%s): state = %s, want %s", i, st.ev, tr.State, st.want)
				}
			}
		})
	}
}

func TestEventString(t *testing.T) {
	for ev, want := range map[Event]string{ProbeOK: "ProbeOK", ProbeFail: "ProbeFail", PassiveFail: "PassiveFail", Event(9): "Unknown"} {
		if got := ev.String(); got != want {
			t.Errorf("%d.String() = %q, want %q", ev, got, want)
		}
	}
}

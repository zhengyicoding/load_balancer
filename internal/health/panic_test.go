package health

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// TestStepAdmission: Step sets Admitted on reaching UP and no event clears
// it; entering DOWN clears the counters but keeps it.
func TestStepAdmission(t *testing.T) {
	tests := []struct {
		name  string
		start pool.State
		evs   []Event
		want  bool
	}{
		{"static UP starts admitted", pool.Up, nil, true},
		{"discovered RECOVERING starts unadmitted", pool.Recovering, nil, false},
		{"RECOVERING 2 OKs: still unadmitted", pool.Recovering, []Event{ProbeOK, ProbeOK}, false},
		{"RECOVERING 3 OKs: UP, admitted", pool.Recovering, []Event{ProbeOK, ProbeOK, ProbeOK}, true},
		{"RECOVERING fail: DOWN, unadmitted", pool.Recovering, []Event{ProbeFail}, false},
		{"UP then probe DOWN keeps admission", pool.Up, []Event{ProbeFail, ProbeFail}, true},
		{"UP then passive DOWN keeps admission", pool.Up, []Event{PassiveFail, PassiveFail, PassiveFail}, true},
		{"admitted, DOWN, RECOVERING keeps it", pool.Up, []Event{ProbeFail, ProbeFail, ProbeOK}, true},
		{"admitted, DOWN, RECOVERING, DOWN keeps it", pool.Up, []Event{ProbeFail, ProbeFail, ProbeOK, ProbeFail}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := steps(tt.start, tt.evs...); got.Admitted != tt.want {
				t.Errorf("Admitted = %v, want %v (state %s)", got.Admitted, tt.want, got.State)
			}
		})
	}
}

// TestCheckerStaticBackendsStartAdmitted: health.New over the static all-UP
// startup snapshot gives every tracker Admitted, and a published snapshot
// reports all of them admitted.
func TestCheckerStaticBackendsStartAdmitted(t *testing.T) {
	p := testPool(t, nil, "a", "b", "c")
	c := newTestChecker(t, p, &fakeClock{t: t0})
	for id, tr := range c.trackers {
		if !tr.Admitted {
			t.Errorf("tracker %s not admitted at start", id)
		}
	}
	c.handle("a", ProbeFail) // publish a snapshot
	if n := p.Load().NumAdmitted(); n != 3 {
		t.Errorf("NumAdmitted = %d, want 3", n)
	}
}

// TestCheckerReaddressResetsAdmission: same ID with a new address is a new
// host. A backend that was UP (admitted) restarts RECOVERING and unadmitted,
// in the tracker and in the stored snapshot, and is admitted again only after
// upAfter good probes. Panic never selects it in between.
func TestCheckerReaddressResetsAdmission(t *testing.T) {
	addrs := map[string]string{"a": "h:1", "b": "h:2", "c": "h:3"}
	p := pool.New(mustPanicSnapshot(t, addrs, 0.5, "a", "b", "c"))
	c := newTestChecker(t, p, &fakeClock{t: t0})
	builds := 0
	c.Build = panicBuild(testBuild(t, &builds), 0.5)

	if !c.applyMembership(members("a", "h:1", "b", "h:2", "c", "h:9")) {
		t.Fatal("re-addressing c stored no snapshot")
	}
	snap := p.Load()
	ci := index(snap, "c")
	if snap.Health[ci] != pool.Recovering || snap.Admitted(ci) || c.trackers["c"].Admitted {
		t.Fatalf("re-addressed c: state %s, snapshot admitted %v, tracker admitted %v; want RECOVERING, false, false",
			snap.Health[ci], snap.Admitted(ci), c.trackers["c"].Admitted)
	}
	if snap.NumAdmitted() != 2 {
		t.Errorf("NumAdmitted = %d, want 2", snap.NumAdmitted())
	}

	// Kill a and b: zero routable of 2 admitted, so panic, over a and b only.
	for _, id := range []string{"a", "b"} {
		c.handle(id, ProbeFail)
		c.handle(id, ProbeFail)
	}
	snap = p.Load()
	if !snap.Panic() {
		t.Fatal("0 of 2 admitted routable: not in panic")
	}
	if snap.Selectable(index(snap, "c")) {
		t.Error("panic made the re-addressed, unadmitted c selectable")
	}

	// c earns admission again with 3 good probes.
	gen := c.probers["c"].gen
	for i := 0; i < upAfter; i++ {
		c.handleProbe(probeResult{id: "c", gen: gen, ok: true})
	}
	snap = p.Load()
	if ci := index(snap, "c"); snap.Health[ci] != pool.Up || !snap.Admitted(ci) {
		t.Errorf("after %d good probes c is %s, admitted %v; want UP, true", upAfter, snap.Health[ci], snap.Admitted(ci))
	}
	// 1 routable of 3 admitted is still < 50%: panic, now over a, b and c.
	if !snap.Panic() || snap.NumRoutable() != 1 || snap.NumAdmitted() != 3 || snap.NumSelectable() != 3 {
		t.Errorf("panic %v, routable %d, admitted %d, selectable %d; want true, 1, 3, 3",
			snap.Panic(), snap.NumRoutable(), snap.NumAdmitted(), snap.NumSelectable())
	}
}

// TestCheckerPanicEdges: entering and leaving panic each log one line and
// call OnPanic once, after the store; a single kill of 5 never enters panic;
// adding unadmitted backends doesn't either.
func TestCheckerPanicEdges(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "e"}
	p := pool.New(mustPanicSnapshot(t, nil, 0.5, ids...))
	c := newTestChecker(t, p, &fakeClock{t: t0})
	var logs []string
	c.logf = func(f string, a ...any) { logs = append(logs, fmt.Sprintf(f, a...)) }
	type call struct {
		on                 bool
		routable, admitted int
		stored             bool
	}
	var calls []call
	c.OnPanic = func(on bool, r, a int) { calls = append(calls, call{on, r, a, p.Load().Panic() == on}) }
	kill := func(id string) { c.handle(id, ProbeFail); c.handle(id, ProbeFail) }

	kill("a") // 4 of 5
	if len(calls) != 0 {
		t.Fatalf("single kill of 5 entered panic: %v", calls)
	}
	kill("b") // 3 of 5
	if len(calls) != 0 {
		t.Fatalf("3 of 5 routable entered panic: %v", calls)
	}
	kill("c") // 2 of 5: enter
	kill("d") // 1 of 5: still in panic, no new edge
	want := []call{{true, 2, 5, true}}
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Fatalf("OnPanic calls = %v, want %v", calls, want)
	}
	// d recovers: 2 of 5 (no edge), c recovers: 3 of 5, leave.
	for _, id := range []string{"d", "c"} {
		for i := 0; i < upAfter; i++ {
			c.handle(id, ProbeOK)
		}
	}
	want = append(want, call{false, 3, 5, true})
	if fmt.Sprint(calls) != fmt.Sprint(want) {
		t.Fatalf("OnPanic calls = %v, want %v", calls, want)
	}
	var enter, leave int
	for _, l := range logs {
		if strings.Contains(l, "entering panic mode: 2 of 5 admitted backends routable (< 50%)") {
			enter++
		}
		if strings.Contains(l, "leaving panic mode: 3 of 5 admitted backends routable") {
			leave++
		}
	}
	if enter != 1 || leave != 1 {
		t.Errorf("panic log lines: enter %d, leave %d, want 1 each; logs:\n%s", enter, leave, strings.Join(logs, "\n"))
	}
}

func TestCheckerAddingUnadmittedDoesNotPanic(t *testing.T) {
	p := pool.New(mustPanicSnapshot(t, nil, 0.5, "a", "b"))
	c := newTestChecker(t, p, &fakeClock{t: t0})
	builds := 0
	c.Build = panicBuild(testBuild(t, &builds), 0.5)
	panics := 0
	c.OnPanic = func(bool, int, int) { panics++ }
	if !c.applyMembership(members("a", "127.0.0.1:1", "b", "127.0.0.1:1", "c", "h:3", "d", "h:4", "e", "h:5")) {
		t.Fatal("no snapshot stored")
	}
	if snap := p.Load(); snap.Panic() || panics != 0 {
		t.Errorf("2 UP + 3 new RECOVERING: panic %v (%d calls), want none", snap.Panic(), panics)
	}
}

func mustPanicSnapshot(t *testing.T, addrs map[string]string, threshold float64, ids ...string) *pool.Snapshot {
	t.Helper()
	return testPool(t, addrs, ids...).Load().WithPanicThreshold(threshold)
}

func panicBuild(b func([]config.Backend) (*pool.Snapshot, error), threshold float64) func([]config.Backend) (*pool.Snapshot, error) {
	return func(cbs []config.Backend) (*pool.Snapshot, error) {
		s, err := b(cbs)
		if err != nil {
			return nil, err
		}
		return s.WithPanicThreshold(threshold), nil
	}
}

func index(s *pool.Snapshot, id string) int {
	for i, b := range s.Backends {
		if b.ID == id {
			return i
		}
	}
	return -1
}

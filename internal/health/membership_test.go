package health

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/hashring"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// testBuild is a Checker.Build that makes plain backends and a real ring, as
// proxy.NewSnapshot does without the handlers. builds counts calls.
func testBuild(t *testing.T, builds *int) func([]config.Backend) (*pool.Snapshot, error) {
	return func(cbs []config.Backend) (*pool.Snapshot, error) {
		*builds++
		bs := make([]pool.Backend, len(cbs))
		ids := make([]string, len(cbs))
		for i, cb := range cbs {
			bs[i] = pool.Backend{ID: cb.ID, Addr: cb.Addr, URL: mustURL(t, "http://"+cb.Addr)}
			ids[i] = cb.ID
		}
		if len(ids) == 0 {
			return pool.NewSnapshot(nil, nil), nil
		}
		ring, err := hashring.New(ids, 10)
		if err != nil {
			return nil, err
		}
		return pool.NewSnapshot(bs, ring), nil
	}
}

func members(pairs ...string) []config.Backend {
	out := make([]config.Backend, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, config.Backend{ID: pairs[i], Addr: pairs[i+1]})
	}
	return out
}

// states returns id -> state for the current snapshot.
func states(p *pool.Pool) map[string]pool.State {
	snap := p.Load()
	out := make(map[string]pool.State, len(snap.Backends))
	for i, b := range snap.Backends {
		out[b.ID] = snap.Health[i]
	}
	return out
}

// TestCheckerMembershipPreservesHealth: a membership change keeps every
// unchanged backend's tracker, not just its state: probe counters and the
// passive window carry over.
func TestCheckerMembershipPreservesHealth(t *testing.T) {
	addrs := map[string]string{"a": "h:1", "b": "h:2", "c": "h:3"}
	p := testPool(t, addrs, "a", "b", "c")
	clk := &fakeClock{t: t0}
	c := newTestChecker(t, p, clk)
	builds := 0
	c.Build = testBuild(t, &builds)

	c.handle("a", ProbeFail)
	c.handle("a", ProbeFail) // a DOWN
	c.handle("b", ProbeFail) // b SUSPECT, fails=1
	c.handle("c", PassiveFail)
	clk.add(time.Second)
	c.handle("c", PassiveFail) // c SUSPECT, 2 passive failures in the window
	before := p.Load()

	if !c.applyMembership(members("a", "h:1", "b", "h:2", "c", "h:3", "d", "h:4")) {
		t.Fatal("adding d stored no snapshot")
	}
	after := p.Load()
	if after.Ring == before.Ring {
		t.Error("membership change reused the old Ring")
	}
	want := map[string]pool.State{"a": pool.Down, "b": pool.Suspect, "c": pool.Suspect, "d": pool.Recovering}
	if got := states(p); !mapsEqual(got, want) {
		t.Fatalf("states after add = %v, want %v", got, want)
	}
	if after.NumRoutable() != 2 {
		t.Errorf("NumRoutable = %d, want 2 (b, c)", after.NumRoutable())
	}

	tests := []struct {
		name string
		id   string
		ev   Event
		want pool.State
	}{
		// b's fails=1 survived: one more failure reaches downAfter.
		{"probe counter kept", "b", ProbeFail, pool.Down},
		// c's two passive failures survived: a third within 5 s is DOWN.
		{"passive window kept", "c", PassiveFail, pool.Down},
		// a stayed DOWN, so one good probe is RECOVERING, not UP.
		{"down stays down", "a", ProbeOK, pool.Recovering},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clk.add(100 * time.Millisecond)
			c.handle(tt.id, tt.ev)
			if got := states(p)[tt.id]; got != tt.want {
				t.Errorf("%s after %s = %s, want %s", tt.id, tt.ev, got, tt.want)
			}
		})
	}

	// d needs upAfter good probes from its own prober.
	gen := c.probers["d"].gen
	for i := 1; i <= upAfter; i++ {
		c.handleProbe(probeResult{"d", gen, true})
		want := pool.Recovering
		if i == upAfter {
			want = pool.Up
		}
		if got := states(p)["d"]; got != want {
			t.Fatalf("d after %d good probes = %s, want %s", i, got, want)
		}
	}
}

func TestCheckerApplyMembership(t *testing.T) {
	base := members("a", "h:1", "b", "h:2", "c", "h:3")
	type hookLog struct {
		added, removed []string
		counts         []int
		rejected       int
		// removedPresent records, for each OnRemove call, whether the stored
		// snapshot still contained the id (it must not).
		removedPresent []bool
	}
	tests := []struct {
		name      string
		desired   []config.Backend
		buildErr  error
		wantStore bool
		wantBuild int
		wantIDs   []string // snapshot order
		wantState map[string]pool.State
		wantLog   hookLog
	}{
		{"no-op", base, nil, false, 0, []string{"a", "b", "c"},
			map[string]pool.State{"a": pool.Up, "b": pool.Suspect, "c": pool.Up}, hookLog{}},
		{"reorder is a no-op", members("c", "h:3", "a", "h:1", "b", "h:2"), nil, false, 0, []string{"a", "b", "c"},
			map[string]pool.State{"a": pool.Up, "b": pool.Suspect, "c": pool.Up}, hookLog{}},
		{"add", members("a", "h:1", "b", "h:2", "c", "h:3", "d", "h:4"), nil, true, 1, []string{"a", "b", "c", "d"},
			map[string]pool.State{"a": pool.Up, "b": pool.Suspect, "c": pool.Up, "d": pool.Recovering},
			hookLog{added: []string{"d"}, counts: []int{4}}},
		{"remove", members("a", "h:1", "c", "h:3"), nil, true, 1, []string{"a", "c"},
			map[string]pool.State{"a": pool.Up, "c": pool.Up},
			hookLog{removed: []string{"b"}, counts: []int{2}, removedPresent: []bool{false}}},
		{"addr change", members("a", "h:1", "b", "h:9", "c", "h:3"), nil, true, 1, []string{"a", "b", "c"},
			map[string]pool.State{"a": pool.Up, "b": pool.Recovering, "c": pool.Up},
			hookLog{added: []string{"b"}, counts: []int{3}}},
		{"mixed", members("c", "h:30", "a", "h:1", "e", "h:5"), nil, true, 1, []string{"c", "a", "e"},
			map[string]pool.State{"a": pool.Up, "c": pool.Recovering, "e": pool.Recovering},
			hookLog{added: []string{"e", "c"}, removed: []string{"b"}, counts: []int{3}, removedPresent: []bool{false}}},
		{"build error keeps membership", members("a", "h:1"), errors.New("boom"), false, 1, []string{"a", "b", "c"},
			map[string]pool.State{"a": pool.Up, "b": pool.Suspect, "c": pool.Up}, hookLog{rejected: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := testPool(t, map[string]string{"a": "h:1", "b": "h:2", "c": "h:3"}, "a", "b", "c")
			c := newTestChecker(t, p, &fakeClock{t: t0})
			builds := 0
			build := testBuild(t, &builds)
			c.Build = func(bs []config.Backend) (*pool.Snapshot, error) {
				if tt.buildErr != nil {
					builds++
					return nil, tt.buildErr
				}
				return build(bs)
			}
			var log hookLog
			c.OnAdd = func(id string, s pool.State) {
				if s != pool.Recovering {
					t.Errorf("OnAdd(%s) state %s, want RECOVERING", id, s)
				}
				log.added = append(log.added, id)
			}
			c.OnRemove = func(id string) {
				log.removed = append(log.removed, id)
				_, present := states(p)[id]
				log.removedPresent = append(log.removedPresent, present)
			}
			c.OnMembership = func(n int) { log.counts = append(log.counts, n) }
			c.OnRejected = func(error) { log.rejected++ }

			c.handle("b", ProbeFail) // b SUSPECT before the change
			before := p.Load()
			oldGen := map[string]uint64{}
			for id, pr := range c.probers {
				oldGen[id] = pr.gen
			}

			if got := c.applyMembership(tt.desired); got != tt.wantStore {
				t.Fatalf("stored = %v, want %v", got, tt.wantStore)
			}
			if (p.Load() != before) != tt.wantStore {
				t.Fatalf("snapshot pointer changed = %v, want %v", p.Load() != before, tt.wantStore)
			}
			if builds != tt.wantBuild {
				t.Errorf("Build calls = %d, want %d", builds, tt.wantBuild)
			}
			var ids []string
			for _, b := range p.Load().Backends {
				ids = append(ids, b.ID)
			}
			if !slices.Equal(ids, tt.wantIDs) {
				t.Errorf("backends = %v, want %v", ids, tt.wantIDs)
			}
			if got := states(p); !mapsEqual(got, tt.wantState) {
				t.Errorf("states = %v, want %v", got, tt.wantState)
			}
			// Writer bookkeeping matches the snapshot exactly.
			if len(c.trackers) != len(tt.wantIDs) || len(c.probers) != len(tt.wantIDs) {
				t.Errorf("trackers=%d probers=%d, want %d each", len(c.trackers), len(c.probers), len(tt.wantIDs))
			}
			slices.Sort(log.added)
			slices.Sort(tt.wantLog.added)
			if !slices.Equal(log.added, tt.wantLog.added) || !slices.Equal(log.removed, tt.wantLog.removed) ||
				!slices.Equal(log.counts, tt.wantLog.counts) || log.rejected != tt.wantLog.rejected ||
				!slices.Equal(log.removedPresent, tt.wantLog.removedPresent) {
				t.Errorf("hooks = %+v, want %+v", log, tt.wantLog)
			}

			// Old-generation probe results and passive reports for removed or
			// re-addressed backends change nothing.
			for id, g := range oldGen {
				if pr, ok := c.probers[id]; ok && pr.gen == g {
					continue // unchanged backend, same prober
				}
				snap := p.Load()
				if c.handleProbe(probeResult{id, g, false}) || p.Load() != snap {
					t.Errorf("stale probe result for %s was applied", id)
				}
				c.handle(id, PassiveFail)
				if p.Load() != snap {
					t.Errorf("passive report for %s changed the snapshot", id)
				}
			}
		})
	}
}

// TestCheckerHealthSwapAfterMembershipKeepsRing: once a membership change has
// built a new ring, health-only swaps reuse that ring and Backends slice.
func TestCheckerHealthSwapAfterMembershipKeepsRing(t *testing.T) {
	p := testPool(t, map[string]string{"a": "h:1"}, "a")
	c := newTestChecker(t, p, &fakeClock{t: t0})
	builds := 0
	c.Build = testBuild(t, &builds)
	c.applyMembership(members("a", "h:1", "b", "h:2"))
	snap := p.Load()
	if !c.handle("a", ProbeFail) {
		t.Fatal("expected a swap")
	}
	after := p.Load()
	if after.Ring != snap.Ring || &after.Backends[0] != &snap.Backends[0] {
		t.Error("health-only swap rebuilt the ring or copied Backends")
	}
	if builds != 1 {
		t.Errorf("Build calls = %d, want 1", builds)
	}
}

// TestCheckerRunMembershipEndToEnd drives Run with real probes: an added
// backend is probed at once and becomes UP; a removed backend's prober stops.
func TestCheckerRunMembershipEndToEnd(t *testing.T) {
	var hitsA, hitsB atomic.Int64
	srv := func(hits *atomic.Int64) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(200)
		}))
		t.Cleanup(s.Close)
		return s.Listener.Addr().String()
	}
	a, b := srv(&hitsA), srv(&hitsB)
	p := testPool(t, map[string]string{"a": a}, "a")
	// b reaches UP after its immediate first probe plus upAfter-1 more.
	cfg := config.Health{Interval: 20 * time.Millisecond, Timeout: 10 * time.Millisecond, Jitter: 0.1, Path: "/healthz"}
	c := New(p, cfg)
	c.logf = quiet
	builds := 0
	c.Build = testBuild(t, &builds)
	ups := make(chan string, 16)
	c.OnTransition = func(id string, _, to pool.State) {
		if to == pool.Up {
			ups <- id
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	if err := c.SetMembership(ctx, members("a", a, "b", b)); err != nil {
		t.Fatal(err)
	}
	select {
	case id := <-ups:
		if id != "b" {
			t.Fatalf("unexpected UP transition for %s", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("added backend never became UP")
	}

	if err := c.SetMembership(ctx, members("b", b)); err != nil {
		t.Fatal(err)
	}
	// SetMembership returns once the writer has the list; a no-op round trip
	// guarantees it has also been applied.
	if err := c.SetMembership(ctx, members("b", b)); err != nil {
		t.Fatal(err)
	}
	if _, ok := states(p)["a"]; ok {
		t.Fatal("a still in the snapshot after removal")
	}
	settled := hitsA.Load()
	time.Sleep(10 * cfg.Interval)
	// At most one probe that was already in flight when a was removed.
	if extra := hitsA.Load() - settled; extra > 1 {
		t.Errorf("removed backend got %d more probes; its prober did not stop", extra)
	}
	if hitsB.Load() == 0 {
		t.Error("b was never probed")
	}
}

func TestSetMembershipHonorsContext(t *testing.T) {
	p := testPool(t, nil, "a")
	c := newTestChecker(t, p, &fakeClock{t: t0})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	// No Run goroutine: nothing receives.
	if err := c.SetMembership(ctx, members("a", "h:1")); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want DeadlineExceeded", err)
	}
}

func mapsEqual(a, b map[string]pool.State) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// TestAddedBackendProbedImmediately: with a 1 h interval, a backend present at
// startup is not probed within the test, but one added by discovery is.
func TestAddedBackendProbedImmediately(t *testing.T) {
	var hitsA, hitsB atomic.Int64
	srv := func(hits *atomic.Int64) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(200)
		}))
		t.Cleanup(s.Close)
		return s.Listener.Addr().String()
	}
	a, b := srv(&hitsA), srv(&hitsB)
	p := testPool(t, map[string]string{"a": a}, "a")
	c := New(p, config.Health{Interval: time.Hour, Timeout: time.Second, Jitter: 0.1, Path: "/healthz"})
	c.logf = quiet
	builds := 0
	c.Build = testBuild(t, &builds)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	if err := c.SetMembership(ctx, members("a", a, "b", b)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for hitsB.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("added backend was not probed immediately")
		}
		time.Sleep(time.Millisecond)
	}
	if hitsA.Load() != 0 {
		t.Errorf("startup backend probed %d times before its first interval", hitsA.Load())
	}
}

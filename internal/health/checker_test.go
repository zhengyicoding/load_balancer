package health

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/hashring"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// fakeClock is advanced by hand; handle() reads it through Checker.now.
type fakeClock struct{ t time.Time }

func (f *fakeClock) now() time.Time      { return f.t }
func (f *fakeClock) add(d time.Duration) { f.t = f.t.Add(d) }
func quiet(string, ...any)               {}
func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func testPool(t *testing.T, addrs map[string]string, ids ...string) *pool.Pool {
	t.Helper()
	bs := make([]pool.Backend, len(ids))
	for i, id := range ids {
		a := addrs[id]
		if a == "" {
			a = "127.0.0.1:1"
		}
		bs[i] = pool.Backend{ID: id, Addr: a, URL: mustURL(t, "http://"+a)}
	}
	ring, err := hashring.New(ids, 10)
	if err != nil {
		t.Fatal(err)
	}
	return pool.New(pool.NewSnapshot(bs, ring))
}

func newTestChecker(t *testing.T, p *pool.Pool, clk *fakeClock) *Checker {
	c := New(p, config.Default().Health)
	c.now = clk.now
	c.logf = quiet
	return c
}

func TestCheckerHandleSwapsOnlyOnStateChange(t *testing.T) {
	p := testPool(t, nil, "a", "b", "c")
	orig := p.Load()
	clk := &fakeClock{t: t0}
	c := newTestChecker(t, p, clk)
	var transitions []string
	c.OnTransition = func(id string, from, to pool.State) {
		transitions = append(transitions, id+":"+from.String()+"->"+to.String())
	}

	type step struct {
		id      string
		ev      Event
		swapped bool
		want    []pool.State // health after the step
	}
	U, S, D, R := pool.Up, pool.Suspect, pool.Down, pool.Recovering
	seq := []step{
		{"a", ProbeOK, false, []pool.State{U, U, U}},
		{"b", ProbeFail, true, []pool.State{U, S, U}},
		{"b", ProbeFail, true, []pool.State{U, D, U}},
		{"b", ProbeFail, false, []pool.State{U, D, U}},
		{"b", PassiveFail, false, []pool.State{U, D, U}},
		{"c", PassiveFail, true, []pool.State{U, D, S}},
		{"c", PassiveFail, false, []pool.State{U, D, S}}, // counter-only change
		{"b", ProbeOK, true, []pool.State{U, R, S}},
		{"b", ProbeOK, false, []pool.State{U, R, S}},
		{"b", ProbeOK, true, []pool.State{U, U, S}},
		{"nope", ProbeFail, false, []pool.State{U, U, S}}, // unknown id ignored
	}
	for i, st := range seq {
		clk.add(100 * time.Millisecond)
		before := p.Load()
		if got := c.handle(st.id, st.ev); got != st.swapped {
			t.Fatalf("step %d: handle returned %v, want %v", i, got, st.swapped)
		}
		after := p.Load()
		if (after != before) != st.swapped {
			t.Fatalf("step %d: snapshot swapped = %v, want %v", i, after != before, st.swapped)
		}
		if after.Ring != orig.Ring {
			t.Fatalf("step %d: health swap built a new Ring", i)
		}
		if &after.Backends[0] != &orig.Backends[0] {
			t.Fatalf("step %d: health swap copied Backends", i)
		}
		for j, w := range st.want {
			if after.Health[j] != w {
				t.Fatalf("step %d: Health[%d] = %s, want %s", i, j, after.Health[j], w)
			}
		}
	}
	wantTr := []string{"b:UP->SUSPECT", "b:SUSPECT->DOWN", "c:UP->SUSPECT", "b:DOWN->RECOVERING", "b:RECOVERING->UP"}
	if len(transitions) != len(wantTr) {
		t.Fatalf("transitions = %v, want %v", transitions, wantTr)
	}
	for i := range wantTr {
		if transitions[i] != wantTr[i] {
			t.Errorf("transition %d = %s, want %s", i, transitions[i], wantTr[i])
		}
	}
}

func TestCheckerPassiveWindowUsesInjectedClock(t *testing.T) {
	tests := []struct {
		name string
		gaps []time.Duration // before each of the 3 passive failures
		want pool.State
	}{
		{"4.9s", []time.Duration{0, 2 * time.Second, 2900 * time.Millisecond}, pool.Down},
		{"5.1s", []time.Duration{0, 2 * time.Second, 3100 * time.Millisecond}, pool.Suspect},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := testPool(t, nil, "a")
			clk := &fakeClock{t: t0}
			c := newTestChecker(t, p, clk)
			for _, g := range tt.gaps {
				clk.add(g)
				c.handle("a", PassiveFail)
			}
			if got := p.Load().Health[0]; got != tt.want {
				t.Errorf("state = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestCheckerStartsFromSnapshotHealth(t *testing.T) {
	p := testPool(t, nil, "a", "b")
	p.Store(p.Load().WithHealth([]pool.State{pool.Up, pool.Recovering}))
	c := newTestChecker(t, p, &fakeClock{t: t0})
	for i := 0; i < upAfter-1; i++ {
		c.handle("b", ProbeOK)
	}
	if got := p.Load().Health[1]; got != pool.Recovering {
		t.Fatalf("after %d probes state = %s, want RECOVERING", upAfter-1, got)
	}
	c.handle("b", ProbeOK)
	if got := p.Load().Health[1]; got != pool.Up {
		t.Fatalf("after %d probes state = %s, want UP", upAfter, got)
	}
}

func TestReportFailureNeverBlocks(t *testing.T) {
	p := testPool(t, nil, "a")
	c := newTestChecker(t, p, &fakeClock{t: t0})
	// No Run goroutine: nothing drains the channel.
	done := make(chan struct{})
	go func() {
		for i := 0; i < passiveBuffer+10; i++ {
			c.ReportFailure("a")
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ReportFailure blocked on a full channel")
	}
	if got := c.Dropped(); got != 10 {
		t.Errorf("Dropped() = %d, want 10", got)
	}
	if got := len(c.passive); got != passiveBuffer {
		t.Errorf("queued = %d, want %d", got, passiveBuffer)
	}
}

func TestReportFailureAllocs(t *testing.T) {
	p := testPool(t, nil, "a")
	c := newTestChecker(t, p, &fakeClock{t: t0})
	id := "a"
	allocs := testing.AllocsPerRun(100, func() {
		c.ReportFailure(id)
		<-c.passive
	})
	if allocs != 0 {
		t.Errorf("ReportFailure allocates %v per call, want 0", allocs)
	}
}

func TestJitter(t *testing.T) {
	base := 500 * time.Millisecond
	tests := []struct {
		r    float64
		frac float64
		want time.Duration
	}{
		{0, 0.1, 450 * time.Millisecond},
		{0.5, 0.1, 500 * time.Millisecond},
		{0.999999, 0.1, 549999900 * time.Nanosecond},
		{0.25, 0, 500 * time.Millisecond},
		{0, 0.5, 250 * time.Millisecond},
	}
	for _, tt := range tests {
		got := jitter(base, tt.frac, tt.r)
		if d := got - tt.want; d > time.Microsecond || d < -time.Microsecond {
			t.Errorf("jitter(%v, %v, %v) = %v, want %v", base, tt.frac, tt.r, got, tt.want)
		}
	}
	for i := 0; i < 1000; i++ {
		got := jitter(base, 0.1, float64(i)/1000)
		if got < 450*time.Millisecond || got >= 550*time.Millisecond {
			t.Fatalf("jitter out of [450ms, 550ms): %v", got)
		}
	}
}

func TestProbe(t *testing.T) {
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := closed.Addr().String()
	closed.Close()

	handler := func(code int, delay time.Duration) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
			w.WriteHeader(code)
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	tests := []struct {
		name string
		url  string
		want bool
	}{
		{"200", handler(200, 0).URL, true},
		{"204", handler(204, 0).URL, true},
		{"500", handler(500, 0).URL, false},
		{"302 is not followed", handler(302, 0).URL, false},
		{"slower than timeout", handler(200, 500*time.Millisecond).URL, false},
		{"refused", "http://" + closedAddr, false},
	}
	client := newProbeClient(100 * time.Millisecond)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := probe(context.Background(), client, tt.url+"/healthz"); got != tt.want {
				t.Errorf("probe = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestCheckerRunEndToEnd runs real probes on a fast interval: a backend whose
// /healthz starts failing goes DOWN, and comes back UP when it recovers.
func TestCheckerRunEndToEnd(t *testing.T) {
	var failing atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if failing.Load() {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(200)
	}))
	t.Cleanup(srv.Close)
	a := srv.Listener.Addr().String()
	p := testPool(t, map[string]string{"a": a}, "a")
	cfg := config.Health{Interval: 10 * time.Millisecond, Timeout: 5 * time.Millisecond, Jitter: 0.1, Path: "/healthz"}
	c := New(p, cfg)
	c.logf = quiet
	events := make(chan pool.State, 64)
	c.OnTransition = func(_ string, _, to pool.State) { events <- to }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	// waitFor consumes transitions until it sees want, so a brief state can't
	// be missed the way polling the pool could miss it.
	waitFor := func(want pool.State) {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case got := <-events:
				if got == want {
					return
				}
			case <-timeout:
				t.Fatalf("timed out waiting for transition to %s", want)
			}
		}
	}
	failing.Store(true)
	waitFor(pool.Down)
	failing.Store(false)
	waitFor(pool.Up)

	// Passive reports reach the writer too.
	for i := 0; i < passiveN; i++ {
		c.ReportFailure("a")
	}
	waitFor(pool.Down)
}

func TestStatusHandler(t *testing.T) {
	p := testPool(t, nil, "a", "b")
	p.Store(p.Load().WithHealth([]pool.State{pool.Suspect, pool.Down}))
	rec := httptest.NewRecorder()
	StatusHandler(p).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/debug/backends", nil))
	var got []struct{ ID, State string }
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := []struct{ ID, State string }{{"a", "SUSPECT"}, {"b", "DOWN"}}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d = %v, want %v", i, got[i], want[i])
		}
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
}

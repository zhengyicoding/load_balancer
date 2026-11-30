package health

import (
	"context"
	"encoding/json"
	"log"
	"math/rand/v2"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zhengyicoding/load_balancer/internal/config"
	"github.com/zhengyicoding/load_balancer/internal/discovery"
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// passiveBuffer is the capacity of the passive-failure channel.
const passiveBuffer = 1024

type probeResult struct {
	id  string
	gen uint64 // the prober's generation; stale generations are dropped
	ok  bool
}

// prober is the writer's record of one backend's probe goroutine.
type prober struct {
	gen    uint64
	cancel context.CancelFunc // nil until Run launches the goroutine
}

// Checker owns every backend's health state and the backend membership. Only
// its Run goroutine reads or writes the trackers and probers and stores
// snapshots in the pool; everything else talks to it through channels.
// Discovery providers send desired membership lists with SetMembership.
type Checker struct {
	pool   *pool.Pool
	cfg    config.Health
	client *http.Client

	now  func() time.Time // injected for tests
	rand func() float64   // in [0, 1); must be safe for concurrent use
	logf func(format string, args ...any)
	// OnTransition, if set before Run, is called from the writer goroutine on
	// every state change (M5 hooks the transitions counter here).
	OnTransition func(id string, from, to pool.State)

	// Build makes the snapshot (ring and per-backend handlers) for a
	// membership list; in the LB it wraps proxy.NewSnapshot. It must be set
	// before Run if SetMembership is used. Its health is ignored: the checker
	// sets every backend's state before storing.
	Build func([]config.Backend) (*pool.Snapshot, error)
	// The membership hooks below, if set before Run, are called from the
	// writer goroutine after the new snapshot has been stored.
	//   OnAdd: for every added or re-addressed backend, with its initial state.
	//   OnRemove: for every removed backend (M5: metrics.ForgetBackend).
	//   OnMembership: once per applied change, with the new backend count.
	//   OnRejected: when Build fails and the current membership is kept.
	OnAdd        func(id string, s pool.State)
	OnRemove     func(id string)
	OnMembership func(n int)
	OnRejected   func(err error)
	// OnPanic, if set before Run, is called from the writer goroutine after a
	// stored snapshot enters (on) or leaves panic mode, with the new
	// snapshot's routable and admitted counts (M8.5: lb_panic_* metrics).
	OnPanic func(on bool, routable, admitted int)

	passive chan string
	probes  chan probeResult
	members chan []config.Backend
	dropped atomic.Uint64

	// Writer goroutine only.
	trackers map[string]*Tracker
	probers  map[string]*prober
	gen      uint64
	runCtx   context.Context // set by Run; nil means probers are not launched
	wg       sync.WaitGroup
}

// New returns a Checker for the backends in p's current snapshot, starting
// from the health that snapshot records.
func New(p *pool.Pool, cfg config.Health) *Checker {
	c := &Checker{
		pool:     p,
		cfg:      cfg,
		client:   newProbeClient(cfg.Timeout),
		now:      time.Now,
		rand:     rand.Float64,
		logf:     log.Printf,
		passive:  make(chan string, passiveBuffer),
		probes:   make(chan probeResult),
		members:  make(chan []config.Backend),
		trackers: map[string]*Tracker{},
		probers:  map[string]*prober{},
	}
	snap := p.Load()
	for i, b := range snap.Backends {
		t := NewTracker(snap.Health[i])
		c.trackers[b.ID] = &t
		c.probers[b.ID] = c.newProber()
	}
	return c
}

func (c *Checker) newProber() *prober {
	c.gen++
	return &prober{gen: c.gen}
}

// SetMembership hands the desired backend list to the writer goroutine and
// blocks until it is accepted or ctx is done. It implements discovery.Sink.
// The list is copied, so the caller may reuse it.
func (c *Checker) SetMembership(ctx context.Context, backends []config.Backend) error {
	bs := append([]config.Backend(nil), backends...)
	select {
	case c.members <- bs:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ReportFailure records a passive failure for backend id. It is called on the
// request path, so it never blocks: if the writer is behind and the channel is
// full, the event is dropped and counted.
//
// Dropping is safe. Only the writer changes the routing view, so a lost event
// can delay a transition but never route to a DOWN or RECOVERING backend.
// Active probes never drop, so a dead backend still reaches DOWN after two
// failed probes. And a full channel means passiveBuffer failures are already
// queued, far more than the passiveN needed, so what is dropped is redundant.
func (c *Checker) ReportFailure(id string) {
	select {
	case c.passive <- id:
	default:
		c.dropped.Add(1)
	}
}

// Dropped returns how many passive reports were dropped because the channel
// was full.
func (c *Checker) Dropped() uint64 { return c.dropped.Load() }

// Run probes every backend and applies probe results and passive reports until
// ctx is cancelled. It must be called at most once.
func (c *Checker) Run(ctx context.Context) {
	c.runCtx = ctx
	for _, b := range c.pool.Load().Backends {
		c.launch(b, c.probers[b.ID], false)
	}
	defer c.wg.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-c.passive:
			c.handle(id, PassiveFail)
		case r := <-c.probes:
			c.handleProbe(r)
		case bs := <-c.members:
			c.applyMembership(bs)
		}
	}
}

// launch starts b's probe goroutine for generation pr.gen. Before Run (tests
// that drive the writer directly) it only records the generation.
func (c *Checker) launch(b pool.Backend, pr *prober, immediate bool) {
	if c.runCtx == nil {
		return
	}
	ctx, cancel := context.WithCancel(c.runCtx)
	pr.cancel = cancel
	c.wg.Add(1)
	go func(id string, gen uint64, url string) {
		defer c.wg.Done()
		c.probeLoop(ctx, id, gen, url, immediate)
	}(b.ID, pr.gen, b.URL.String()+c.cfg.Path)
}

// handleProbe applies a probe result if it came from the backend's current
// prober. A result from a stopped prober (backend removed, or re-addressed
// with a new prober) is dropped, so a probe of an old address never counts
// toward the new one.
func (c *Checker) handleProbe(r probeResult) bool {
	pr, ok := c.probers[r.id]
	if !ok || pr.gen != r.gen {
		return false
	}
	ev := ProbeFail
	if r.ok {
		ev = ProbeOK
	}
	return c.handle(r.id, ev)
}

// applyMembership makes desired the backend set. It runs on the writer
// goroutine, so it is serialized with every health update. It reports whether
// a new snapshot was stored.
//
//   - Unchanged IDs keep their tracker, counters and passive window included.
//   - Added IDs, and IDs whose addr changed, start RECOVERING with a new
//     prober that probes immediately; they get traffic only after upAfter
//     good probes.
//   - Removed IDs lose their tracker and prober. Requests already dispatched
//     to them hold the old snapshot's handler and finish normally; their
//     passive reports are ignored as unknown IDs.
//
// The new ring and handlers come from Build. Its all-UP health is never
// stored: health is set first, so an added backend is never routable early.
// The hooks run only after the store, as metrics.ForgetBackend requires.
func (c *Checker) applyMembership(desired []config.Backend) bool {
	cur := c.pool.Load()
	current := make([]config.Backend, len(cur.Backends))
	for i, b := range cur.Backends {
		current[i] = config.Backend{ID: b.ID, Addr: b.Addr}
	}
	ch := discovery.Diff(current, desired)
	if ch.Empty() {
		return false
	}
	built, err := c.Build(desired)
	if err != nil {
		c.logf("discovery: membership update rejected, keeping %d backends: %v", len(cur.Backends), err)
		if c.OnRejected != nil {
			c.OnRejected(err)
		}
		return false
	}

	fresh := make(map[string]bool, len(ch.Added)+len(ch.Changed))
	for _, id := range ch.Added {
		fresh[id] = true
	}
	for _, id := range ch.Changed {
		fresh[id] = true
	}
	for _, id := range append(append([]string(nil), ch.Removed...), ch.Changed...) {
		if pr := c.probers[id]; pr != nil && pr.cancel != nil {
			pr.cancel()
		}
		delete(c.probers, id)
		delete(c.trackers, id)
	}
	for id := range fresh {
		t := NewTracker(pool.Recovering)
		c.trackers[id] = &t
		c.probers[id] = c.newProber()
	}

	h := make([]pool.State, len(built.Backends))
	adm := make([]bool, len(built.Backends))
	for i, b := range built.Backends {
		h[i] = c.trackers[b.ID].State
		adm[i] = c.trackers[b.ID].Admitted
	}
	c.store(cur, built.WithHealthAdmitted(h, adm))

	for _, b := range built.Backends {
		if fresh[b.ID] {
			c.launch(b, c.probers[b.ID], true)
		}
	}
	for _, id := range ch.Removed {
		if c.OnRemove != nil {
			c.OnRemove(id)
		}
	}
	for _, id := range append(append([]string(nil), ch.Added...), ch.Changed...) {
		if c.OnAdd != nil {
			c.OnAdd(id, pool.Recovering)
		}
	}
	if c.OnMembership != nil {
		c.OnMembership(len(built.Backends))
	}
	c.logf("discovery: membership changed: added=%v removed=%v readdressed=%v (%d backends)",
		ch.Added, ch.Removed, ch.Changed, len(built.Backends))
	return true
}

// handle applies ev to backend id and, if its state changed, publishes a new
// snapshot that reuses the current Backends and Ring. Only applyMembership
// builds a new Ring. Events for unknown ids (e.g. a backend removed by
// discovery) are ignored. It reports whether a new
// snapshot was stored.
func (c *Checker) handle(id string, ev Event) bool {
	t, ok := c.trackers[id]
	if !ok {
		return false
	}
	from := t.State
	*t = Step(*t, ev, c.now())
	if t.State == from {
		return false
	}
	c.publish()
	c.logf("health: backend %s %s -> %s (%s)", id, from, t.State, ev)
	if c.OnTransition != nil {
		c.OnTransition(id, from, t.State)
	}
	return true
}

func (c *Checker) publish() {
	cur := c.pool.Load()
	h := make([]pool.State, len(cur.Backends))
	adm := make([]bool, len(cur.Backends))
	for i, b := range cur.Backends {
		if t, ok := c.trackers[b.ID]; ok {
			h[i], adm[i] = t.State, t.Admitted
		} else {
			h[i], adm[i] = cur.Health[i], cur.Admitted(i)
		}
	}
	c.store(cur, cur.WithHealthAdmitted(h, adm))
}

// store publishes next, which replaces prev, and reports a change of panic
// mode: one log line and one OnPanic call per edge, after the store.
func (c *Checker) store(prev, next *pool.Snapshot) {
	c.pool.Store(next)
	if prev.Panic() == next.Panic() {
		return
	}
	pct := float64(next.PanicThresholdBP()) / 100
	if next.Panic() {
		c.logf("health: entering panic mode: %d of %d admitted backends routable (< %g%%); routing over all %d admitted backends, ignoring health",
			next.NumRoutable(), next.NumAdmitted(), pct, next.NumAdmitted())
	} else {
		c.logf("health: leaving panic mode: %d of %d admitted backends routable (threshold %g%%)",
			next.NumRoutable(), next.NumAdmitted(), pct)
	}
	if c.OnPanic != nil {
		c.OnPanic(next.Panic(), next.NumRoutable(), next.NumAdmitted())
	}
}

// StatusHandler serves the current snapshot's health as JSON:
// [{"id":"b1","state":"UP"}, ...]. It reads only the published snapshot.
func StatusHandler(p *pool.Pool) http.Handler {
	type entry struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		snap := p.Load()
		out := make([]entry, len(snap.Backends))
		for i, b := range snap.Backends {
			out[i] = entry{b.ID, snap.Health[i].String()}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
}

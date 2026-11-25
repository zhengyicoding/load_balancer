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
	"github.com/zhengyicoding/load_balancer/internal/pool"
)

// passiveBuffer is the capacity of the passive-failure channel.
const passiveBuffer = 1024

type probeResult struct {
	id string
	ok bool
}

// Checker owns every backend's health state. Only its Run goroutine reads or
// writes the trackers and stores snapshots in the pool; everything else talks
// to it through channels.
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

	passive chan string
	probes  chan probeResult
	dropped atomic.Uint64

	trackers map[string]*Tracker // writer goroutine only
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
		trackers: map[string]*Tracker{},
	}
	snap := p.Load()
	for i, b := range snap.Backends {
		t := NewTracker(snap.Health[i])
		c.trackers[b.ID] = &t
	}
	return c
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
	var wg sync.WaitGroup
	for _, b := range c.pool.Load().Backends {
		wg.Add(1)
		go func(id, url string) {
			defer wg.Done()
			c.probeLoop(ctx, id, url)
		}(b.ID, b.URL.String()+c.cfg.Path)
	}
	defer wg.Wait()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-c.passive:
			c.handle(id, PassiveFail)
		case r := <-c.probes:
			ev := ProbeFail
			if r.ok {
				ev = ProbeOK
			}
			c.handle(r.id, ev)
		}
	}
}

// handle applies ev to backend id and, if its state changed, publishes a new
// snapshot that reuses the current Backends and Ring. Events for unknown ids
// (e.g. a backend removed by discovery) are ignored. It reports whether a new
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
	for i, b := range cur.Backends {
		if t, ok := c.trackers[b.ID]; ok {
			h[i] = t.State
		} else {
			h[i] = cur.Health[i]
		}
	}
	c.pool.Store(cur.WithHealth(h))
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

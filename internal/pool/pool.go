// Package pool holds the backend set as immutable snapshots swapped atomically.
//
// A Snapshot is never mutated after construction. Anything that changes the
// backend set or its health builds a new Snapshot and stores it with
// Pool.Store. The health checker is the only writer.
package pool

import (
	"math"
	"net/http"
	"net/url"
	"sync/atomic"
)

// Backend is one upstream. All fields are read-only once in a Snapshot.
type Backend struct {
	ID   string
	Addr string   // host:port
	URL  *url.URL // http://Addr
	// Handler proxies a request to this backend. It is built together with the
	// snapshot so the request path needs no per-request construction or lookup.
	Handler http.Handler
}

// Ring maps a key hash to positions on a consistent-hash ring and positions to
// indices in Snapshot.Backends. It is implemented by hashring.Ring; declaring
// it here keeps pool free of non-stdlib imports.
type Ring interface {
	// Lookup returns the first position at or clockwise of h.
	Lookup(h uint64) int
	// Owner returns the index in Snapshot.Backends that owns position p.
	Owner(p int) int
	// Next returns the first position clockwise of p with a different owner.
	Next(p int) int
	// Len returns the number of positions on the ring.
	Len() int
}

// State is the LB's health belief about one backend. Transitions live in
// package health; the same four states are modelled in tla/LoadBalancer.tla.
type State uint8

// The health states, in the order of the cycle UP → SUSPECT → DOWN → RECOVERING → UP.
const (
	Up State = iota
	Suspect
	Down
	Recovering
)

// String returns the state's upper-case name.
func (s State) String() string {
	switch s {
	case Up:
		return "UP"
	case Suspect:
		return "SUSPECT"
	case Down:
		return "DOWN"
	case Recovering:
		return "RECOVERING"
	}
	return "UNKNOWN"
}

// Routable reports whether a backend in state s may be sent requests. SUSPECT
// is unconfirmed, so it keeps serving; DOWN and RECOVERING never do.
func (s State) Routable() bool { return s == Up || s == Suspect }

// Snapshot is an immutable set of backends and their health.
//
// Ring is built together with Backends, off the request path, and its owner
// indices refer to Backends. A swap that changes only health state keeps the
// same Backends and Ring (see WithHealth); a membership change (M6) builds new
// ones.
//
// Panic mode (M8.5). A backend is admitted once it has been UP since it was
// added (static backends start UP, so they are admitted; backends added or
// re-addressed by discovery start RECOVERING and are not). The snapshot is in
// panic when fewer than the panic threshold's share of the admitted backends
// are routable. In panic, selection ignores health and uses every admitted
// backend; it never uses a backend that is not admitted. All of this is
// computed when the snapshot is built, so the request path reads one
// precomputed slice, as before.
type Snapshot struct {
	Backends []Backend
	Ring     Ring    // nil when no ring was built
	Health   []State // Health[i] is the state of Backends[i]

	admitted  []bool // admitted[i]: Backends[i] has been UP since it was added
	panicBP   int    // panic threshold in basis points (1/10000); 0 disables panic
	panic     bool
	sel       []bool // selectable: admitted if panic, else routable
	nRoutable int
	nAdmitted int
	nSel      int
}

// NewSnapshot copies backends into a new Snapshot with the given ring, which
// may be nil. Every backend starts UP, and so admitted. Panic is disabled
// until WithPanicThreshold sets a threshold.
func NewSnapshot(backends []Backend, ring Ring) *Snapshot {
	adm := make([]bool, len(backends))
	for i := range adm {
		adm[i] = true
	}
	s := &Snapshot{
		Backends: append([]Backend(nil), backends...),
		Ring:     ring,
	}
	s.setHealth(make([]State, len(backends)), adm) // zero value is Up
	return s
}

// WithPanicThreshold returns a snapshot like s whose panic threshold is t, a
// share of the admitted backends in [0, 1]; 0 disables panic mode. Later
// WithHealth* snapshots derived from it keep the threshold.
func (s *Snapshot) WithPanicThreshold(t float64) *Snapshot {
	n := &Snapshot{Backends: s.Backends, Ring: s.Ring, panicBP: int(math.Round(t * 10000))}
	n.setHealth(s.Health, s.admitted)
	return n
}

// WithHealth returns a snapshot with the same Backends, Ring and panic
// threshold as s and a copy of h as its health. A backend is admitted if it
// was admitted in s or is UP in h. It panics if len(h) != len(s.Backends).
// The health checker uses WithHealthAdmitted, which takes admission from its
// trackers (a re-addressed backend loses it).
func (s *Snapshot) WithHealth(h []State) *Snapshot {
	adm := make([]bool, len(h))
	for i := range adm {
		adm[i] = (i < len(s.admitted) && s.admitted[i]) || h[i] == Up
	}
	return s.WithHealthAdmitted(h, adm)
}

// WithHealthAdmitted returns a snapshot with the same Backends, Ring and
// panic threshold as s, and copies of h and adm as its health and admission.
// A routable backend is always admitted, whatever adm says: it can only have
// become UP or SUSPECT by being UP. It panics if a length differs from
// len(s.Backends).
func (s *Snapshot) WithHealthAdmitted(h []State, adm []bool) *Snapshot {
	if len(h) != len(s.Backends) || len(adm) != len(s.Backends) {
		panic("pool: WithHealth length mismatch")
	}
	n := &Snapshot{Backends: s.Backends, Ring: s.Ring, panicBP: s.panicBP}
	n.setHealth(h, adm)
	return n
}

// setHealth copies h and adm into s and computes the derived fields.
func (s *Snapshot) setHealth(h []State, adm []bool) {
	s.Health = append([]State(nil), h...)
	s.admitted = make([]bool, len(h))
	s.nRoutable, s.nAdmitted = 0, 0
	for i, st := range h {
		s.admitted[i] = adm[i] || st.Routable()
		if st.Routable() {
			s.nRoutable++
		}
		if s.admitted[i] {
			s.nAdmitted++
		}
	}
	s.panic = PanicMode(s.nRoutable, s.nAdmitted, s.panicBP)
	s.sel = make([]bool, len(h))
	s.nSel = 0
	for i, st := range h {
		if (s.panic && s.admitted[i]) || (!s.panic && st.Routable()) {
			s.sel[i] = true
			s.nSel++
		}
	}
}

// PanicMode reports whether routable of admitted backends is below the
// threshold thresholdBP (basis points of admitted). It is computed in
// integers, so a count exactly at the threshold is never in panic. With no
// admitted backend (a cold start) or a zero threshold it is false.
func PanicMode(routable, admitted, thresholdBP int) bool {
	return admitted > 0 && routable*10000 < thresholdBP*admitted
}

// Routable reports whether Backends[i] is UP or SUSPECT.
func (s *Snapshot) Routable(i int) bool { return s.Health[i].Routable() }

// NumRoutable returns how many backends are routable.
func (s *Snapshot) NumRoutable() int { return s.nRoutable }

// Admitted reports whether Backends[i] has been UP since it was added.
func (s *Snapshot) Admitted(i int) bool { return s.admitted[i] }

// NumAdmitted returns how many backends are admitted.
func (s *Snapshot) NumAdmitted() int { return s.nAdmitted }

// Panic reports whether the snapshot is in panic mode.
func (s *Snapshot) Panic() bool { return s.panic }

// PanicThresholdBP returns the panic threshold in basis points.
func (s *Snapshot) PanicThresholdBP() int { return s.panicBP }

// Selectable reports whether Select may pick Backends[i]: it is routable, or
// the snapshot is in panic and it is admitted.
func (s *Snapshot) Selectable(i int) bool { return s.sel[i] }

// NumSelectable returns how many backends are selectable.
func (s *Snapshot) NumSelectable() int { return s.nSel }

// Pool publishes the current Snapshot lock-free.
type Pool struct {
	cur atomic.Pointer[Snapshot]
}

// New returns a Pool holding s.
func New(s *Snapshot) *Pool {
	p := &Pool{}
	p.cur.Store(s)
	return p
}

// Load returns the current snapshot. Callers must not modify it.
func (p *Pool) Load() *Snapshot { return p.cur.Load() }

// Store atomically replaces the current snapshot.
func (p *Pool) Store(s *Snapshot) { p.cur.Store(s) }

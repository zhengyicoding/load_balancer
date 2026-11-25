// Package pool holds the backend set as immutable snapshots swapped atomically.
//
// A Snapshot is never mutated after construction. Anything that changes the
// backend set or its health builds a new Snapshot and stores it with
// Pool.Store. The health checker is the only writer.
package pool

import (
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
type Snapshot struct {
	Backends []Backend
	Ring     Ring    // nil when no ring was built
	Health   []State // Health[i] is the state of Backends[i]

	nRoutable int
}

// NewSnapshot copies backends into a new Snapshot with the given ring, which
// may be nil. Every backend starts UP.
func NewSnapshot(backends []Backend, ring Ring) *Snapshot {
	return &Snapshot{
		Backends:  append([]Backend(nil), backends...),
		Ring:      ring,
		Health:    make([]State, len(backends)), // zero value is Up
		nRoutable: len(backends),
	}
}

// WithHealth returns a snapshot with the same Backends and Ring as s and a
// copy of h as its health. It panics if len(h) != len(s.Backends).
func (s *Snapshot) WithHealth(h []State) *Snapshot {
	if len(h) != len(s.Backends) {
		panic("pool: WithHealth length mismatch")
	}
	n := 0
	for _, st := range h {
		if st.Routable() {
			n++
		}
	}
	return &Snapshot{
		Backends:  s.Backends,
		Ring:      s.Ring,
		Health:    append([]State(nil), h...),
		nRoutable: n,
	}
}

// Routable reports whether Backends[i] may be sent requests.
func (s *Snapshot) Routable(i int) bool { return s.Health[i].Routable() }

// NumRoutable returns how many backends are routable.
func (s *Snapshot) NumRoutable() int { return s.nRoutable }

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

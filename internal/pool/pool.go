// Package pool holds the backend set as immutable snapshots swapped atomically.
//
// A Snapshot is never mutated after construction. Anything that changes the
// backend set (health in M4, discovery in M6) builds a new Snapshot, including
// fresh per-backend handlers, and stores it with Pool.Store.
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
}

// Snapshot is an immutable set of backends.
//
// Ring is built together with Backends, off the request path, and its owner
// indices refer to Backends. A swap that changes only health state (M4) keeps
// the same Ring; a membership change (M6) builds a new one.
type Snapshot struct {
	Backends []Backend
	Ring     Ring // nil when no ring was built
}

// NewSnapshot copies backends into a new Snapshot with the given ring, which
// may be nil.
func NewSnapshot(backends []Backend, ring Ring) *Snapshot {
	return &Snapshot{Backends: append([]Backend(nil), backends...), Ring: ring}
}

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
